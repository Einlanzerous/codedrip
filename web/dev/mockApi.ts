// A dev-only stand-in for `codedrip serve`: answers the docs/api.md endpoints from
// fixtures, holding state in memory so the flows work (rate advances, approve moves
// an item, learn creates a proposed card, a job goes queued -> running -> done).
//
// Enabled by CODEDRIP_MOCK=1 in vite.config.ts (CODEDRIP_MOCK_AS=learner or expired for
// the other shapes, below) as a dev-server plugin only. It is not
// imported from web/src and `apply: 'serve'` keeps it out of `vite build`.
import type { IncomingMessage, ServerResponse } from 'node:http'
import type { Plugin } from 'vite'
import type { Item, Job, Message, Thread, User } from '../src/api/types'
import * as fx from './fixtures'

type Handler = (m: RegExpExecArray, q: URLSearchParams, body: Record<string, unknown>) => unknown | Promise<unknown>

class HttpError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message)
  }
}

// CODEDRIP_MOCK_AS picks who the mock says is signed in, so both shapes of the UI
// can be seen: `owner` (the default, the local path), `learner` (an Access user
// who is not the owner: owner-only routes answer 403), or `expired` (every
// request answers 401, as a lapsed Access session does).
const mockAs = process.env.CODEDRIP_MOCK_AS ?? 'owner'
const me: User =
  mockAs === 'learner'
    ? { id: 'learner@example.com', email: 'learner@example.com', owner: false, via: 'access' }
    : { id: 'local', email: '', owner: true, via: 'local' }

// The routes the server wraps in ownerOnly (internal/api).
const ownerOnly: [string, RegExp][] = [
  ['GET', /^\/triage$/],
  ['GET', /^\/jobs$/],
  ['POST', /^\/items\/[^/]+\/(approve|reject|regenerate|reverify|flag)$/],
  ['PATCH', /^\/items\/[^/]+$/],
  ['POST', /^\/propose$/],
  ['POST', /^\/sources\/sync$/],
  ['POST', /^\/threads\/[^/]+\/cards$/],
]

let seq = 100
const nextId = (p: string) => `${p}-${++seq}`
const clone = <T>(v: T): T => structuredClone(v)

export function mockApi(): Plugin {
  const estate = clone(fx.estate)
  const today = clone(fx.today)
  const facts = clone(fx.facts)
  const queue = clone(fx.reviewQueue)
  const lists = { proposed: clone(fx.triageItems), stale: clone(fx.staleItems), flagged: clone(fx.flaggedItems) }
  const threads = clone(fx.threads)
  const threadMsgs = new Map<string, Message[]>(threads.map((t) => [t.id, fx.threadMessages(t.id)]))
  const pendingChat = new Map<string, { polls: number; reply: Message }>()
  const jobs = new Map<string, { job: Job; polls: number; done: () => void; result?: unknown; waiting?: boolean }>()

  let rated = 0
  const counts = () => ({ proposed: lists.proposed.length, stale: lists.stale.length, flagged: lists.flagged.length })

  function newJob(kind: Job['kind'], done: () => void, result?: unknown, waiting = false): Job {
    const job: Job = {
      id: nextId('job'),
      kind,
      state: 'queued',
      sensitivity: 'internal',
      attempts: 0,
      created_at: new Date().toISOString(),
      started_at: null,
      finished_at: null,
    }
    jobs.set(job.id, { job, polls: 0, done, result, waiting })
    return job
  }

  function find(id: string): { item: Item; list: keyof typeof lists } | null {
    for (const list of ['proposed', 'stale', 'flagged'] as const) {
      const item = lists[list].find((i) => i.id === id)
      if (item) return { item, list }
    }
    return null
  }

  const card = (it: Item): Item => ({ ...clone(fx.triageItems[2] as Item), ...it })

  function addProposed(partial: Partial<Item> & Pick<Item, 'prompt' | 'answer' | 'service'>): Item {
    const it = card({ ...(clone(fx.triageItems[2] as Item)), id: nextId('tri'), domain: 'Architecture', created_at: new Date().toISOString(), ...partial } as Item)
    lists.proposed.unshift(it)
    return it
  }

  const routes: [string, RegExp, Handler][] = [
    ['GET', /^\/me$/, () => me],
    [
      'GET',
      /^\/estate$/,
      () => {
        if (me.owner) return estate
        // The server leaves the file out for a learner: it names the owners.
        const rest: Partial<typeof estate> = { ...estate }
        delete rest.config_yaml
        delete rest.config_path
        return rest
      },
    ],
    [
      'POST',
      /^\/sources\/sync$/,
      () => {
        for (const s of estate.sources) s.synced_at = new Date().toISOString()
        return { started: true }
      },
    ],
    [
      'GET',
      /^\/today$/,
      () => {
        const total = Math.max(0, today.due.total - rated)
        return { ...today, triage: me.owner ? counts() : { proposed: 0, stale: 0, flagged: 0 }, due: { ...today.due, total, new: Math.min(today.due.new, total), review: Math.max(0, total - today.due.new), stale: lists.stale.length } }
      },
    ],
    [
      'GET',
      /^\/facts$/,
      (_m, q) => {
        const svc = q.get('service')
        const items = svc ? facts.filter((f) => f.service === svc) : facts
        return { items, total: items.length }
      },
    ],
    [
      'POST',
      /^\/facts\/([^/]+)\/learn$/,
      (m) => {
        const f = facts.find((x) => x.id === m[1])
        if (!f) throw new HttpError(404, 'not_found', 'no such fact')
        if (f.learned) throw new HttpError(409, 'conflict', 'already learned')
        f.learned = true
        return { job: newJob('generate', () => addProposed({ service: f.service, prompt: `Why: ${f.prompt}`, answer: f.answer, fact_id: f.id, origin: 'learned from a fact' })) }
      },
    ],
    ['GET', /^\/review\/queue$/, () => ({ items: queue, total: queue.length })],
    [
      'POST',
      /^\/review\/([^/]+)\/suggest$/,
      () => ({
        job: newJob('grade', () => {}, { rating: 'hard', why: 'You found the bypass but not the origin-side check.' }),
      }),
    ],
    [
      'POST',
      /^\/review\/([^/]+)\/rate$/,
      (m, _q, body) => {
        const i = queue.findIndex((c) => c.item.id === m[1])
        if (i < 0) throw new HttpError(409, 'conflict', 'the card is not approved')
        queue.splice(i, 1)
        rated++
        const now = new Date().toISOString()
        return {
          schedule: { card_id: m[1], due: now, stability: 2, difficulty: 5, elapsed_days: 0, scheduled_days: 4, reps: 1, lapses: 0, fsrs_state: 2, last_review: now },
          review: { id: nextId('rev'), card_id: m[1], rating: body.rating, suggested: body.suggested, answer: body.answer, reviewed_at: now },
        }
      },
    ],
    [
      'POST',
      /^\/items\/([^/]+)\/flag$/,
      (m, _q, body) => {
        const i = queue.findIndex((c) => c.item.id === m[1])
        if (i < 0) throw new HttpError(404, 'not_found', 'no such card')
        const [c] = queue.splice(i, 1)
        const it = { ...(c as (typeof queue)[number]).item, state: 'flagged' as const, flag_reason: String(body.reason ?? '') }
        lists.flagged.unshift(it)
        return it
      },
    ],
    [
      'GET',
      /^\/triage$/,
      (_m, q) => {
        const queueName = (q.get('queue') ?? 'proposed') as keyof typeof lists
        const type = q.get('type')
        const items = (lists[queueName] ?? []).filter((i) => !type || i.type === type)
        return { counts: counts(), items, total: items.length }
      },
    ],
    [
      'GET',
      /^\/items\/([^/]+)$/,
      (m) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        return f.item
      },
    ],
    [
      'POST',
      /^\/items\/([^/]+)\/approve$/,
      (m) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        if (f.item.state === 'blocked' || f.item.checks.some((c) => c.outcome === 'fail')) {
          throw new HttpError(409, 'blocked', f.item.block_reason ?? 'a grounding check failed')
        }
        lists[f.list].splice(lists[f.list].indexOf(f.item), 1)
        return { ...f.item, state: 'approved', approved_at: new Date().toISOString() }
      },
    ],
    [
      'POST',
      /^\/items\/([^/]+)\/reject$/,
      (m) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        lists[f.list].splice(lists[f.list].indexOf(f.item), 1)
        return { ...f.item, state: 'rejected' }
      },
    ],
    [
      'PATCH',
      /^\/items\/([^/]+)$/,
      (m, _q, body) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        for (const k of ['prompt', 'answer', 'concept', 'domain', 'kind'] as const) {
          if (typeof body[k] === 'string') (f.item as unknown as Record<string, unknown>)[k] = body[k]
        }
        return f.item
      },
    ],
    [
      'POST',
      /^\/items\/([^/]+)\/regenerate$/,
      (m) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        const old = f.item
        return {
          job: newJob('generate', () => {
            lists[f.list].splice(lists[f.list].indexOf(old), 1)
            addProposed({ ...old, id: nextId('tri'), state: 'proposed', stale_reason: undefined, block_reason: undefined, checks: clone(fx.triageItems[2] as Item).checks })
          }),
        }
      },
    ],
    [
      'POST',
      /^\/items\/([^/]+)\/reverify$/,
      (m) => {
        const f = find(m[1] as string)
        if (!f) throw new HttpError(404, 'not_found', 'no such item')
        if (f.item.id === 'stale-3') throw new HttpError(409, 'blocked', 'The quoted text is gone from the file at the current SHA; the item stays stale.')
        lists[f.list].splice(lists[f.list].indexOf(f.item), 1)
        return { ...f.item, state: 'approved' }
      },
    ],
    [
      'POST',
      /^\/propose$/,
      (_m, _q, body) => ({
        jobs: [newJob('generate', () => addProposed({ service: 'Cloudflare edge', prompt: `About: ${String(body.topic ?? 'the curriculum pick')}`, answer: 'Written from the matching estate sources.' }))],
      }),
    ],
    [
      'GET',
      /^\/stats$/,
      () => ({ ...fx.stats, stale: lists.stale.length, due: { ...fx.stats.due, total: Math.max(0, fx.stats.due.total - rated) } }),
    ],
    ['GET', /^\/concepts$/, () => ({ items: [], total: 0 })],
    [
      'GET',
      /^\/jobs\/([^/]+)$/,
      (m) => {
        const j = jobs.get(m[1] as string)
        if (!j) throw new HttpError(404, 'not_found', 'no such job')
        j.polls++
        if (j.waiting) j.job.state = 'waiting'
        else if (j.polls === 1) j.job.state = 'queued'
        else if (j.polls === 2) j.job.state = 'running'
        else if (j.job.state !== 'done') {
          j.job.state = 'done'
          j.job.finished_at = new Date().toISOString()
          if (j.result !== undefined) j.job.result = j.result
          j.done()
        }
        return j.job
      },
    ],
    ['GET', /^\/threads$/, () => ({ items: threads, total: threads.length })],
    [
      'POST',
      /^\/threads$/,
      (_m, _q, body) => {
        const t: Thread = {
          id: nextId('th'),
          user_id: me.id,
          mode: (body.mode as Thread['mode']) ?? 'explain',
          title: String(body.message ?? '').slice(0, 70),
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString(),
        }
        threads.unshift(t)
        threadMsgs.set(t.id, [])
        return exchange(t, body)
      },
    ],
    [
      'GET',
      /^\/threads\/([^/]+)$/,
      (m) => {
        const t = threads.find((x) => x.id === m[1])
        if (!t) throw new HttpError(404, 'not_found', 'no such thread')
        const p = pendingChat.get(t.id)
        if (p && ++p.polls >= 3) {
          p.reply.state = 'done'
          p.reply.body = 'Here is what the mentioned sources say.\n\nThe `websecure` entrypoint listens on :443 and is routed by Host.'
          p.reply.claims = [{ text: 'websecure listens on :443.', status: 'verified', citation: null }]
          p.reply.provider = 'claude/claude-code'
          pendingChat.delete(t.id)
        }
        return { thread: t, messages: threadMsgs.get(t.id) }
      },
    ],
    [
      'POST',
      /^\/threads\/([^/]+)\/messages$/,
      (m, _q, body) => {
        const t = threads.find((x) => x.id === m[1])
        if (!t) throw new HttpError(404, 'not_found', 'no such thread')
        return exchange(t, body)
      },
    ],
    [
      'POST',
      /^\/threads\/([^/]+)\/cards$/,
      () => ({
        jobs: [1, 2, 3].map((n) => newJob('generate', () => addProposed({ service: 'Drydock', prompt: `Card ${n} from the thread`, answer: 'Drafted from the last answer.' }))),
      }),
    ],
  ]

  function exchange(t: Thread, body: Record<string, unknown>) {
    const msgs = threadMsgs.get(t.id) as Message[]
    const now = new Date().toISOString()
    const user: Message = { id: nextId('m'), thread_id: t.id, role: 'user', state: 'done', body: String(body.message ?? ''), claims: [], citations: [], sources: [], created_at: now }
    const reply: Message = { id: nextId('m'), thread_id: t.id, role: 'assistant', state: 'pending', body: '', claims: [], citations: [], sources: [], created_at: now }
    msgs.push(user, reply)
    pendingChat.set(t.id, { polls: 0, reply })
    return { thread: t, messages: [user, reply] }
  }

  function send(res: ServerResponse, status: number, body: unknown) {
    res.statusCode = status
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify(body))
  }

  async function readBody(req: IncomingMessage): Promise<Record<string, unknown>> {
    const chunks: Buffer[] = []
    for await (const c of req) chunks.push(c as Buffer)
    const raw = Buffer.concat(chunks).toString()
    return raw ? (JSON.parse(raw) as Record<string, unknown>) : {}
  }

  return {
    name: 'codedrip-mock-api',
    apply: 'serve',
    configureServer(server) {
      server.middlewares.use('/healthz', (_req, res) => send(res, 200, { status: 'ok', version: 'dev', sha: null }))
      server.middlewares.use('/api/v1', (req, res) => {
        void (async () => {
          const url = new URL(req.url ?? '/', 'http://mock')
          const path = url.pathname
          try {
            if (mockAs === 'expired') throw new HttpError(401, 'unauthorized', 'your sign-in is not valid or has expired; reload the page to sign in again')
            if (!me.owner && ownerOnly.some(([method, re]) => method === req.method && re.test(path))) {
              throw new HttpError(403, 'forbidden', 'only the estate owner can do this')
            }
            for (const [method, re, handler] of routes) {
              if (req.method !== method) continue
              const m = re.exec(path)
              if (!m) continue
              const body = method === 'GET' ? {} : await readBody(req)
              const out = await handler(m, url.searchParams, body)
              // Endpoints that start model work answer 202.
              const accepted = out && typeof out === 'object' && ('job' in out || 'jobs' in out) && method === 'POST'
              const started = path === '/sources/sync' || path === '/threads' || /\/messages$/.test(path)
              return send(res, accepted || started ? 202 : 200, out)
            }
            throw new HttpError(404, 'not_found', 'no such endpoint')
          } catch (e) {
            if (e instanceof HttpError) return send(res, e.status, { error: { code: e.code, message: e.message } })
            return send(res, 400, { error: { code: 'bad_request', message: e instanceof Error ? e.message : 'bad request' } })
          }
        })()
      })
    },
  }
}
