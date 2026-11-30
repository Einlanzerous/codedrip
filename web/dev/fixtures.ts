// Development fixtures for the mock API (web/dev/mockApi.ts). The content is the
// sample data from the Claude Design frames, which uses real service names with
// illustrative numbers. It is NOT imported from web/src and never ships.
import type {
  Check,
  EstateInfo,
  FactItem,
  Item,
  Message,
  ReviewCard,
  StatsInfo,
  Thread,
  TodayInfo,
} from '../src/api/types'

const sha = (p: string) => (p + '0123456789abcdef0123456789abcdef01234567').slice(0, 40)
const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString()
const daysAgo = (d: number) => minutesAgo(d * 1440)

const pass = (id: string, title: string, detail: string): Check => ({ id, outcome: 'pass', title, detail })

function checks(over: Partial<Record<string, Check>> = {}): Check[] {
  const base: Check[] = [
    pass('quote_match', 'Quote matches source', 'Excerpt found verbatim at the pinned SHA'),
    pass('citations_resolve', 'Citations resolve', '2 of 2 links return the cited section'),
    pass('claims', 'Claims tagged', 'Every claim is verified'),
    pass('no_secrets', 'No secrets in card', 'Redaction pass found nothing to strip'),
    pass('not_duplicate', 'Not a duplicate', 'Closest card is 41% similar'),
    pass('one_idea', 'One idea per card', 'Answer under 60 words, single concept'),
  ]
  return base.map((c) => over[c.id] ?? c)
}

const traefik = {
  source_id: 'construct-server',
  path: 'traefik/traefik.yml',
  sha: sha('4e1c0aa'),
  blob_sha: sha('b1'),
  start_line: 1,
  end_line: 10,
  text: 'entryPoints:\n  web:\n    address: ":80"\n  websecure:\n    address: ":443"\n  internal:\n    address: ":8443"\n\nproviders:\n  docker:\n    exposedByDefault: false',
  quote: 'websecure:\n    address: ":443"',
}

function item(p: Partial<Item> & Pick<Item, 'id' | 'service' | 'prompt' | 'answer'>): Item {
  return {
    type: 'card',
    kind: 'explain_why',
    state: 'proposed',
    domain: 'Architecture',
    concept: '',
    origin: 'recent merge',
    excerpt: traefik,
    claims: [{ text: 'Traefik selects a router by the request’s Host rule.', status: 'verified', citation: null }],
    citations: [],
    checks: checks(),
    written_by: 'gemma/gemma4:31b',
    checked_by: 'claude/claude-code',
    created_at: daysAgo(1),
    approved_at: null,
    ...p,
  }
}

export const sources: EstateInfo['sources'] = [
  ['construct-server', 'git', 'construct-server', 'internal', 12],
  ['argosy', 'git', 'Argosy', 'internal', 12],
  ['drydock', 'git', 'Drydock', 'internal', 12],
  ['lyceum', 'git', 'Lyceum', 'internal', 60],
  ['switchyard', 'git', 'Switchyard', 'internal', 60],
  ['wiki', 'wiki', 'Wiki', 'internal', 60],
  ['cf-access', 'cloudflare-config', 'Cloudflare edge', 'private', 1440],
].map(([id, kind, service, sens, mins]) => ({
  id: id as string,
  kind: kind as string,
  service: service as string,
  location: id === 'cf-access' ? 'cloudflare://access/apps' : `git@github.com:Einlanzerous/${id}.git`,
  pin: 'main',
  sensitivity: sens as 'internal' | 'private',
  sha: sha((id as string).slice(0, 3)),
  file_count: 84,
  synced_at: minutesAgo(mins as number),
  ai_commits: 130,
  total_commits: 178,
}))

export const estate: EstateInfo = {
  id: 'home',
  title: 'Home · Imperial Construct',
  meta: '9 services · Ollama + Claude Code',
  peers: [{ id: 'work', title: 'Work · Example Corp', meta: '2 services · Bedrock', url: 'http://localhost:4023/' }],
  store: '~/.codedrip/home.db',
  config_path: '~/.codedrip/estate.yaml',
  config_yaml: `estate: home
store: sqlite://~/.codedrip/home.db
providers:
  gemma:  { kind: ollama, model: "gemma4:31b", max_sensitivity: private }
  claude: { kind: claude-code, max_sensitivity: internal, web: true }
sources:
  - { id: construct-server, kind: git, pin: main, sensitivity: internal }
  - { id: cf-access, kind: cloudflare-config, sensitivity: private }
review: { target_recall: 0.90, max_new_per_day: 8 }`,
  sources,
  providers: [
    { id: 'gemma', kind: 'ollama', model: 'gemma4:31b', label: 'gemma/gemma4:31b', max_sensitivity: 'private', web: false, up: true, detail: 'localhost:11434' },
    { id: 'claude', kind: 'claude-code', model: 'claude-code', label: 'claude/claude-code', max_sensitivity: 'internal', web: true, up: true, detail: 'claude -p · subscription' },
  ],
  routing: {
    writer: ['gemma'],
    checker: ['claude'],
    grader: ['gemma'],
    chat: ['claude', 'gemma'],
    rules: [
      'private sources stay inside this estate’s boundary: local Ollama only at home',
      'Card writing: the configured writer; checking: a different model than the writer',
      'Web research only with Claude Code, and only for vendor docs and decisions',
      'If no allowed model is up, queue the job: never fall back to a disallowed one',
    ],
  },
  review: { target_recall: 0.9, max_new_per_day: 8 },
  redaction: { classes: ['env_value', 'token', 'email', 'host'], deny_hosts: 2 },
}

export const today: TodayInfo = {
  date: '2026-11-29',
  fact_count: 214,
  services: [
    { name: 'construct-server', count: 41 },
    { name: 'Argosy', count: 38 },
    { name: 'Switchyard', count: 33 },
    { name: 'Cloudflare edge', count: 29 },
    { name: 'Drydock', count: 24 },
    { name: 'Lyceum', count: 31 },
    { name: 'Purser', count: 18 },
  ],
  due: { total: 14, review: 9, new: 5, stale: 3, minutes: 11, focus: ['Cloudflare edge', 'release tooling'] },
  triage: { proposed: 5, stale: 3, flagged: 1 },
  recall_30d: 0.87,
  recent: [
    { service: 'argosy', at: daysAgo(3), text: 'The stream route now checks a per-device token instead of forward auth.' },
    { service: 'cf-access', at: daysAgo(2), text: 'The Argosy admin policy gained an include rule. One card about it is now stale.' },
    { service: 'drydock', at: daysAgo(1), text: 'Sessions now get their own Postgres role. That is the fix your RLS decision needed.' },
  ],
  fading: [
    { concept: 'Cloudflare Access policies', recall: 0.44, services: ['Purser admin', 'Argosy'] },
    { concept: 'release-please versioning', recall: 0.47, services: ['Argosy', 'Lyceum Actions'] },
    { concept: 'Origin exposure behind a tunnel', recall: 0.52, services: ['Cloudflare edge'] },
  ],
}

const fact = (
  n: number,
  service: string,
  domain: string,
  prompt: string,
  answer: string,
  path: string,
  at: string,
  learned = false,
): FactItem => ({
  ...item({ id: `fact-${n}`, type: 'fact', kind: undefined, state: 'approved', service, domain, prompt, answer, excerpt: { ...traefik, path, sha: sha(at) } }),
  approved_at: daysAgo(5),
  learned,
})

export const facts: FactItem[] = [
  fact(1, 'construct-server', 'Networking', 'Traefik has 3 entrypoints, and only traffic through the tunnel ever meets Cloudflare Access.', 'Anything that reaches :443 directly is routed by Host header alone. Access protects the tunnel path, not the origin — so the origin should check the Access JWT too.', 'traefik/traefik.yml', '4e1c0aa'),
  fact(2, 'Argosy', 'Architecture', '73% of Argosy’s commits carry an AI co-author trailer.', 'You own and debug this code, but most of it you directed rather than typed. Argosy gets extra code-reading cards, weighted toward recently merged files.', 'git log', '8a77c21'),
  fact(3, 'Switchyard', 'Security', 'An agent token that tries to lower a ticket’s review mode gets a 403.', 'Agents may lift work into the human band but never move it back out. That keeps a decision ticket from being quietly turned into one an agent can finish alone.', 'docs/agents.md', '19be0d4'),
  fact(4, 'Cloudflare edge', 'Security', 'Authentik and Cloudflare Access each need the other to be up.', 'If either one is down, you can’t sign in to fix the other. Flagged in the July 2025 edge review — worth a break-glass path that skips both.', 'access.md', '5d0a9bb'),
  fact(5, 'Drydock', 'Data', 'All agent memory lives in one Postgres, isolated by row-level security per component.', 'RLS only isolates if each component connects with its own role. A table owner or BYPASSRLS role silently skips every policy.', 'architecture/agent-memory.md', 'a19c7e4'),
]

const rc = (it: Item, intervals: ReviewCard['intervals'], history: ReviewCard['history'], isNew = false): ReviewCard => ({
  item: it,
  schedule: null,
  new: isNew,
  intervals,
  history,
})

const spotRisk = item({
  id: 'card-origin',
  kind: 'spot_risk',
  state: 'approved',
  service: 'Cloudflare edge',
  domain: 'Security',
  concept: 'origin exposure behind a tunnel',
  prompt:
    'Cloudflare Access protects argosy.zerogravity.industries through the tunnel. With WAN :443 still forwarded to Traefik, how could a client reach Argosy without passing Access — and what closes it?',
  answer:
    'Connect straight to the home IP on :443 and send `Host: argosy.zerogravity.industries`. Traefik picks the router by Host, so the request never touches the tunnel or Access.\n\nClose it at two layers: drop the WAN forward so only `cloudflared` reaches the origin, and have the origin validate the `Cf-Access-Jwt-Assertion` header so a bypass can’t succeed even if a port reopens.',
  claims: [
    { text: 'Traefik selects a router by the request’s Host rule.', status: 'verified', citation: 0 },
    { text: 'Origins can validate the Access JWT header.', status: 'verified', citation: 1 },
    { text: 'WAN :443 is forwarded to this host.', status: 'inferred', citation: null, note: 'Not in fetched config — it comes from your July 2025 edge review. Check the router.' },
  ],
  citations: [
    { kind: 'web', label: 'Traefik · Routers', url: 'https://doc.traefik.io/traefik/routing/routers/', resolved: true },
    { kind: 'web', label: 'Cloudflare · Validate JWTs', url: 'https://developers.cloudflare.com/cloudflare-one/identity/authorization-cookie/validating-json/', resolved: true },
  ],
  approved_at: '2026-10-14T09:00:00Z',
  written_by: 'claude/claude-code',
  checked_by: 'gemma/gemma4:31b',
})

export const reviewQueue: ReviewCard[] = [
  rc(spotRisk, { again: '10 min', hard: '4 days', good: '16 days', easy: '41 days' }, { reviews: 6, last_rating: 'good', last_interval_days: 9 }),
  rc(
    item({
      id: 'card-stream',
      state: 'approved',
      service: 'Argosy',
      domain: 'Architecture',
      concept: 'native client auth',
      prompt: 'Why does Argosy’s native client skip forward auth, and what protects that route instead?',
      answer:
        'Forward auth answers with a login redirect, which a native media client can’t follow, so playback breaks. The `/api/stream` router is split out without the middleware and checks a per-device token in the service instead.',
      approved_at: '2026-10-20T09:00:00Z',
    }),
    { again: '10 min', hard: '2 days', good: '8 days', easy: '21 days' },
    { reviews: 3, last_rating: 'hard', last_interval_days: 3 },
  ),
  rc(
    item({
      id: 'card-rls',
      kind: 'recall',
      state: 'approved',
      service: 'Drydock',
      domain: 'Data',
      concept: 'row-level security',
      prompt: 'Which kind of Postgres role skips row-level security policies unless FORCE is set?',
      answer: 'Table owners and roles with `BYPASSRLS`. Give each component its own role and use `FORCE ROW LEVEL SECURITY`.',
      approved_at: '2026-10-22T09:00:00Z',
    }),
    { again: '10 min', hard: '1 day', good: '4 days', easy: '12 days' },
    { reviews: 0, last_rating: '', last_interval_days: 0 },
    true,
  ),
]

export const triageItems: Item[] = [
  item({
    id: 'tri-1',
    service: 'Argosy',
    domain: 'Architecture',
    prompt: 'Why does Argosy’s native client skip forward auth, and what protects that route instead?',
    answer:
      'Forward auth answers with a login redirect, which a native media client can’t follow, so playback breaks. The `/api/stream` router is split out without the middleware and checks a per-device token in the service instead.',
    origin: 'recent merge, 73% AI-authored repo',
    excerpt: { ...traefik, source_id: 'argosy', path: 'internal/stream/router.go', sha: sha('c81f2e0'), text: 'r.Handle("/api/stream", deviceToken(streamHandler))', quote: 'deviceToken(streamHandler)' },
    claims: [
      { text: 'Forward auth answers with a login redirect.', status: 'verified', citation: null },
      { text: 'The stream route checks a per-device token.', status: 'inferred', citation: null, note: '“per-device token” read from code, not docs' },
    ],
    checks: checks({
      claims: { id: 'claims', outcome: 'warn', title: '1 claim inferred', detail: '“per-device token” read from code, not docs — marked' },
      quote_match: pass('quote_match', 'Quote matches source', 'Excerpt found verbatim at argosy@c81f2e0'),
    }),
  }),
  item({
    id: 'tri-2',
    kind: 'spot_risk',
    state: 'blocked',
    service: 'Cloudflare edge',
    domain: 'Security',
    prompt: 'Access groups are evaluated before policies — what does that mean for the admin app?',
    answer: 'Groups are evaluated first, so a user in an allowed group never reaches the policy that would deny them.',
    origin: 'cf-access snapshot',
    block_reason: 'No citation found: nothing in the fetched snapshot says groups are evaluated before policies.',
    claims: [{ text: 'Groups are evaluated before policies.', status: 'inferred', citation: null }],
    checks: checks({
      citations_resolve: { id: 'citations_resolve', outcome: 'fail', title: 'No citation found', detail: '0 of 0 links; a card must cite its source' },
      claims: { id: 'claims', outcome: 'warn', title: '1 claim inferred', detail: 'Nothing fetched states it' },
    }),
  }),
  item({
    id: 'tri-3',
    kind: 'trace_path',
    service: 'construct-server',
    domain: 'Networking',
    prompt: 'Order the hops for a request to switchyard from your phone on Tailscale.',
    answer: 'Phone, tailnet, the host’s Tailscale address, Traefik `internal` entrypoint on :8443, then the switchyard container.',
    origin: 'compose change',
    excerpt: { ...traefik, path: 'docker-compose.yml', sha: sha('9b27d3f') },
  }),
  item({
    id: 'tri-4',
    kind: 'recall',
    service: 'Lyceum',
    domain: 'Data',
    prompt: 'Which migration added row-level security, and what role bypasses it?',
    answer: 'Migration 0007 enabled RLS; roles with `BYPASSRLS` and the table owner skip it.',
    origin: 'recent merge',
    excerpt: { ...traefik, source_id: 'lyceum', path: 'migrations/0007_rls.sql', sha: sha('5d0a9bb') },
    claims: [{ text: 'The owner role also bypasses RLS.', status: 'inferred', citation: null }],
    checks: checks({ claims: { id: 'claims', outcome: 'warn', title: '1 claim inferred', detail: 'Read from SQL, not docs' } }),
  }),
  item({
    id: 'tri-5',
    kind: 'trade_off',
    service: 'Switchyard',
    domain: 'Security',
    prompt: 'Why do agent tokens get a 403 when lowering review_mode?',
    answer: 'Agents may raise work into the human band but never lower it, so a decision ticket cannot be quietly turned into one an agent finishes alone.',
    origin: 'you asked: review mode',
    excerpt: { ...traefik, source_id: 'wiki', path: 'switchyard/review-mode.md', sha: sha('19be0d4') },
  }),
]

export const staleItems: Item[] = [
  item({
    id: 'stale-1',
    state: 'stale',
    service: 'construct-server',
    domain: 'Networking',
    prompt: 'How many entrypoints does Traefik define, and which one faces the WAN?',
    answer: 'Three: `web` on :80, `websecure` on :443 and `internal` on :8443. `websecure` is the one forwarded from the WAN.',
    stale_reason: 'docker-compose.yml moved 4e1c0aa → 9b27d3f',
  }),
  item({
    id: 'stale-2',
    state: 'stale',
    service: 'construct-server',
    domain: 'Networking',
    prompt: 'What does the `internal` entrypoint listen on?',
    answer: 'Port 8443, reachable over Tailscale only.',
    stale_reason: 'docker-compose.yml moved 4e1c0aa → 9b27d3f',
  }),
  item({
    id: 'stale-3',
    state: 'stale',
    service: 'Cloudflare edge',
    domain: 'Security',
    prompt: 'Who can reach the Argosy admin app through Access?',
    answer: 'Members of the admins group, by the app policy’s include rule.',
    stale_reason: 'cf-access snapshot hash changed Nov 27',
  }),
]

export const flaggedItems: Item[] = [
  item({
    id: 'flag-1',
    state: 'flagged',
    service: 'Purser',
    domain: 'Security',
    prompt: 'Which Access policy type guards the Purser admin app?',
    answer: 'A service-token policy.',
    flag_reason: 'It is an email policy now, not a service token.',
  }),
]

export const stats: StatsInfo = {
  due: { total: 14, review: 9, new: 5 },
  recall_30d: 0.87,
  target_recall: 0.9,
  concepts: 62,
  services: 9,
  stale: 3,
  domains: ['Security', 'Architecture', 'Networking', 'Data', 'Release & ops'],
  grid: [
    { service: 'Cloudflare edge', cells: [0.52, 0.71, 0.64, null, 0.58] },
    { service: 'construct-server', cells: [0.66, 0.82, 0.55, 0.74, 0.69] },
    { service: 'Argosy', cells: [0.61, 0.88, 0.79, 0.83, 0.47] },
    { service: 'Lyceum', cells: [null, 0.77, 0.9, 0.86, 0.62] },
    { service: 'Switchyard', cells: [0.73, 0.93, 0.87, 0.91, 0.8] },
    { service: 'Drydock', cells: [0.58, 0.69, null, 0.66, 0.72] },
    { service: 'Purser', cells: [0.44, null, null, 0.57, null] },
  ],
  drift: [
    { source_id: 'construct-server', path: 'docker-compose.yml', old_sha: sha('4e1c0aa'), new_sha: sha('9b27d3f'), cards: 2, concepts: ['Traefik entrypoints'], at: daysAgo(2) },
    { source_id: 'cf-access', path: 'argosy app policy', old_sha: sha('c0ffee1'), new_sha: sha('c0ffee2'), cards: 1, concepts: ['Access policies'], at: daysAgo(2) },
  ],
  authorship: [
    { source_id: 'lyceum', service: 'Lyceum', ai_commits: 68, total_commits: 90 },
    { source_id: 'argosy', service: 'Argosy', ai_commits: 130, total_commits: 178 },
    { source_id: 'interlock', service: 'Interlock', ai_commits: 66, total_commits: 100 },
    { source_id: 'drydock', service: 'Drydock', ai_commits: 60, total_commits: 100 },
  ],
  gaps: [],
}

export const threads: Thread[] = [
  { id: 'th-1', user_id: 'local', mode: 'revisit', title: 'Postgres + RLS for agent isolation — still right?', created_at: daysAgo(1), updated_at: daysAgo(1) },
  { id: 'th-2', user_id: 'local', mode: 'explain', title: 'How do Play Console tracks promote?', created_at: daysAgo(6), updated_at: daysAgo(6) },
  { id: 'th-3', user_id: 'local', mode: 'deeper', title: 'Authentik ↔ Access: who trusts whom', created_at: daysAgo(14), updated_at: daysAgo(14) },
]

export const threadMessages = (threadId: string): Message[] => [
  {
    id: `${threadId}-m1`,
    thread_id: threadId,
    role: 'user',
    state: 'done',
    body: 'Drydock now runs parallel agent sessions and Switchyard dispatches runs off-hours. Does one shared Postgres with RLS still hold up, or should agent memory split out?',
    claims: [],
    citations: [],
    sources: [],
    created_at: daysAgo(1),
  },
  {
    id: `${threadId}-m2`,
    thread_id: threadId,
    role: 'assistant',
    state: 'done',
    body: 'The core reason still holds: RLS isolates components without the operational cost of separate databases, and your write volume is small for Postgres. The pressure point is who connects as whom.\n\nRLS only isolates if each agent connects with its own role — a shared pooled role with `BYPASSRLS` or table ownership silently turns it off.\n\nVerdict: holds, with one fix. Keep one instance. Give each agent its own role and add `FORCE ROW LEVEL SECURITY`.',
    claims: [
      { text: 'Table owners and BYPASSRLS roles skip policies unless FORCE is set.', status: 'verified', citation: 0 },
      { text: 'drydock connects with role `construct_app`.', status: 'verified', citation: 1 },
      { text: 'That role also owns the tables — likely from the first migration. Worth checking.', status: 'inferred', citation: null },
    ],
    citations: [
      { kind: 'web', label: 'PostgreSQL · Row Security Policies', url: 'https://www.postgresql.org/docs/current/ddl-rowsecurity.html', resolved: true },
      { kind: 'estate', label: 'drydock/internal/db/pool.go @a19c7e4', source_id: 'drydock', path: 'internal/db/pool.go', sha: sha('a19c7e4'), resolved: true },
    ],
    sources: [],
    provider: 'claude/claude-code',
    created_at: daysAgo(1),
  },
]
