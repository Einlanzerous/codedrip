import { describe, expect, it, vi } from 'vitest'
import { ApiError, JobFailedError, SESSION_EXPIRED, createClient, errorText, jobResult, pollJob, type FetchLike } from './client'
import { createApi } from './index'
import type { Job } from './types'

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const job = (state: Job['state'], extra: Partial<Job> = {}): Job => ({
  id: 'j1',
  kind: 'grade',
  state,
  sensitivity: 'internal',
  attempts: 0,
  created_at: '2026-11-29T10:00:00Z',
  started_at: null,
  finished_at: null,
  ...extra,
})

describe('client.request', () => {
  it('builds the URL with the query, sends JSON and parses the answer', async () => {
    const fake = vi.fn<FetchLike>(async () => json(200, { items: [], total: 0 }))
    const client = createClient(fake)
    const out = await client.request('POST', '/threads', { body: { message: 'hi' }, query: { a: 1, b: undefined, c: '' } })
    expect(out).toEqual({ items: [], total: 0 })
    const [url, init] = fake.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/threads?a=1')
    expect(init.method).toBe('POST')
    expect(init.body).toBe('{"message":"hi"}')
    expect((init.headers as Record<string, string>)['Content-Type']).toBe('application/json')
  })

  it('turns the error envelope into an ApiError with status, code and message', async () => {
    const client = createClient(async () => json(409, { error: { code: 'blocked', message: 'quote not found' } }))
    const err = await client.request('POST', '/items/1/approve').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    const e = err as ApiError
    expect([e.status, e.code, e.message, e.blocked, e.noProvider]).toEqual([409, 'blocked', 'quote not found', true, false])
  })

  it('survives an error answer that is not the envelope', async () => {
    const client = createClient(async () => new Response('<html>bad gateway</html>', { status: 502, statusText: 'Bad Gateway' }))
    const e = (await client.request('GET', '/today').catch((x: unknown) => x)) as ApiError
    expect(e.status).toBe(502)
    expect(e.code).toBe('server_error')
    expect(e.message).toBe('Bad Gateway')
  })

  it('reports an unreachable server as a network ApiError', async () => {
    const client = createClient(async () => {
      throw new TypeError('failed to fetch')
    })
    const e = (await client.request('GET', '/today').catch((x: unknown) => x)) as ApiError
    expect(e).toBeInstanceOf(ApiError)
    expect(e.code).toBe('network')
  })

  it('turns a 401 into the session-expired sentence and tells the app', async () => {
    const onUnauthorized = vi.fn()
    const client = createClient(async () => json(401, { error: { code: 'unauthorized', message: 'your sign-in is not valid' } }), { onUnauthorized })
    const e = (await client.request('GET', '/today').catch((x: unknown) => x)) as ApiError
    expect([e.status, e.unauthorized, e.forbidden]).toEqual([401, true, false])
    expect(errorText(e)).toBe(SESSION_EXPIRED)
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
  })

  it("keeps a 403's plain message and does not call it an expired session", async () => {
    const onUnauthorized = vi.fn()
    const client = createClient(async () => json(403, { error: { code: 'forbidden', message: 'only the estate owner can do this' } }), { onUnauthorized })
    const e = (await client.request('POST', '/items/1/approve').catch((x: unknown) => x)) as ApiError
    expect([e.status, e.unauthorized, e.forbidden]).toEqual([403, false, true])
    expect(errorText(e)).toBe('only the estate owner can do this')
    expect(onUnauthorized).not.toHaveBeenCalled()
  })

  it('knows the no_provider code', async () => {
    const client = createClient(async () => json(503, { error: { code: 'no_provider', message: 'x' } }))
    const e = (await client.request('POST', '/review/1/suggest').catch((x: unknown) => x)) as ApiError
    expect(e.noProvider).toBe(true)
    expect(errorText(e)).toBe('queued: no allowed model is up')
  })
})

describe('pollJob', () => {
  const noSleep = async () => {}

  it('polls until done and reports every state, including waiting', async () => {
    const states: Job[] = [job('queued'), job('waiting'), job('running'), job('done', { result: { rating: 'hard', why: 'w' } })]
    const fake = vi.fn<FetchLike>(async () => json(200, states.shift()))
    const seen: string[] = []
    const out = await pollJob(createClient(fake), 'j1', { sleep: noSleep, onUpdate: (j) => seen.push(j.state) })
    expect(out.state).toBe('done')
    expect(seen).toEqual(['queued', 'waiting', 'running', 'done'])
    expect(fake).toHaveBeenCalledTimes(4)
    expect(fake.mock.calls[0]?.[0]).toBe('/api/v1/jobs/j1')
  })

  it('throws JobFailedError with the job error when it fails', async () => {
    const fake = vi.fn<FetchLike>(async () => json(200, job('failed', { error: 'no source matches that topic' })))
    const err = await pollJob(createClient(fake), 'j1', { sleep: noSleep }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(JobFailedError)
    expect((err as JobFailedError).message).toBe('no source matches that topic')
  })

  it('stops when aborted', async () => {
    const ctl = new AbortController()
    ctl.abort()
    await expect(pollJob(createClient(async () => json(200, job('queued'))), 'j1', { signal: ctl.signal, sleep: noSleep })).rejects.toThrow()
  })
})

describe('jobResult', () => {
  it('reads an object result and a base64 encoded one', () => {
    expect(jobResult<{ rating: string }>(job('done', { result: { rating: 'good' } }))).toEqual({ rating: 'good' })
    const b64 = btoa(JSON.stringify({ rating: 'hard', why: 'x' }))
    expect(jobResult(job('done', { result: b64 }))).toEqual({ rating: 'hard', why: 'x' })
    expect(jobResult(job('done'))).toBeUndefined()
  })
})

describe('api wrappers', () => {
  it('sends the typed answer to suggest and PATCHes an edit', async () => {
    const fake = vi.fn<FetchLike>(async () => json(202, { job: job('queued') }))
    const api = createApi(createClient(fake))
    await api.suggest('c 1', 'my answer')
    expect(fake.mock.calls[0]?.[0]).toBe('/api/v1/review/c%201/suggest')
    expect(fake.mock.calls[0]?.[1]?.body).toBe('{"answer":"my answer"}')
    await api.edit('c1', { prompt: 'p' })
    expect(fake.mock.calls[1]?.[1]?.method).toBe('PATCH')
  })
})
