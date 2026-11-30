// The one way the app calls /api/v1: same-origin JSON, the error envelope turned
// into ApiError, and job polling for the endpoints that start model work.
import type { Job } from './types'

export const API_BASE = '/api/v1'

export type FetchLike = (input: string, init?: RequestInit) => Promise<Response>

/** An error answer: `{"error": {"code", "message"}}` with a 4xx or 5xx status. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message)
    this.name = 'ApiError'
  }

  /** The action was refused because the item failed grounding. */
  get blocked(): boolean {
    return this.code === 'blocked'
  }

  /** No allowed model is up; the work was queued, not dropped. */
  get noProvider(): boolean {
    return this.code === 'no_provider'
  }

  /** The Access sign-in is invalid or expired: only a reload can renew it. */
  get unauthorized(): boolean {
    return this.status === 401
  }

  /** An owner-only action, or a caller with no learner (a service token). */
  get forbidden(): boolean {
    return this.status === 403
  }
}

export interface RequestOptions {
  query?: Record<string, string | number | undefined>
  body?: unknown
  signal?: AbortSignal
}

function withQuery(path: string, query?: RequestOptions['query']): string {
  if (!query) return path
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) if (v !== undefined && v !== '') qs.set(k, String(v))
  const s = qs.toString()
  return s ? `${path}?${s}` : path
}

/** Reads the envelope out of an error response; falls back to the status text. */
async function readError(res: Response): Promise<ApiError> {
  let code = res.status >= 500 ? 'server_error' : 'error'
  let message = res.statusText || `request failed (${res.status})`
  try {
    const data: unknown = await res.json()
    if (data && typeof data === 'object' && 'error' in data) {
      const e = (data as { error?: { code?: unknown; message?: unknown } }).error
      if (e && typeof e.code === 'string') code = e.code
      if (e && typeof e.message === 'string') message = e.message
    }
  } catch {
    // not JSON (a proxy's HTML error page, say): keep the status text.
  }
  return new ApiError(res.status, code, message)
}

export interface Client {
  request<T>(method: string, path: string, opts?: RequestOptions): Promise<T>
}

export interface ClientOptions {
  /** Called on every 401, so the app can say the session expired wherever it happened. */
  onUnauthorized?: () => void
}

/** `fetchImpl` is injectable so tests can pass a fake. */
export function createClient(fetchImpl: FetchLike = (i, init) => fetch(i, init), clientOpts: ClientOptions = {}): Client {
  return {
    async request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
      const init: RequestInit = {
        method,
        headers: { Accept: 'application/json', ...(opts.body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
        signal: opts.signal,
      }
      if (opts.body !== undefined) init.body = JSON.stringify(opts.body)
      let res: Response
      try {
        res = await fetchImpl(withQuery(`${API_BASE}${path}`, opts.query), init)
      } catch (e) {
        if (e instanceof DOMException && e.name === 'AbortError') throw e
        throw new ApiError(0, 'network', 'The server could not be reached.')
      }
      if (!res.ok) {
        const err = await readError(res)
        if (err.unauthorized) clientOpts.onUnauthorized?.()
        throw err
      }
      if (res.status === 204) return undefined as T
      try {
        return (await res.json()) as T
      } catch {
        throw new ApiError(res.status, 'bad_response', 'The server answered with something that is not JSON.')
      }
    },
  }
}

// ---- jobs ----

/**
 * A job's `result` is kind-specific JSON. The Go field is []byte, which encoding/json
 * writes as a base64 string unless the field is a json.RawMessage, so accept both.
 */
export function jobResult<T>(job: Job): T | undefined {
  const raw = job.result
  if (raw === undefined || raw === null || raw === '') return undefined
  if (typeof raw !== 'string') return raw as T
  try {
    return JSON.parse(atob(raw)) as T
  } catch {
    try {
      return JSON.parse(raw) as T
    } catch {
      return undefined
    }
  }
}

export class JobFailedError extends Error {
  constructor(readonly job: Job) {
    super(job.error || 'The job failed.')
    this.name = 'JobFailedError'
  }
}

export interface PollOptions {
  intervalMs?: number
  /** Called with every state seen, so the UI can say "queued: no allowed model is up". */
  onUpdate?: (job: Job) => void
  signal?: AbortSignal
  sleep?: (ms: number) => Promise<void>
}

const defaultSleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))

/**
 * Polls GET /jobs/{id} until the job is done (resolved) or failed (JobFailedError).
 * A `waiting` job is not an error: it keeps being polled, and onUpdate reports it.
 */
export async function pollJob(client: Client, id: string, opts: PollOptions = {}): Promise<Job> {
  const sleep = opts.sleep ?? defaultSleep
  const interval = opts.intervalMs ?? 1000
  for (;;) {
    if (opts.signal?.aborted) throw new DOMException('aborted', 'AbortError')
    const job = await client.request<Job>('GET', `/jobs/${encodeURIComponent(id)}`, { signal: opts.signal })
    opts.onUpdate?.(job)
    if (job.state === 'done') return job
    if (job.state === 'failed') throw new JobFailedError(job)
    await sleep(interval)
  }
}

/** What to say about a job that is not finished. */
export function jobStatusText(job: Pick<Job, 'state'> | null | undefined): string {
  switch (job?.state) {
    case 'waiting':
      return 'queued: no allowed model is up'
    case 'queued':
      return 'queued'
    case 'running':
      return 'working'
    case 'failed':
      return 'failed'
    default:
      return ''
  }
}

/** What a 401 means to the reader: the Access session is gone, and a reload signs in again. */
export const SESSION_EXPIRED = 'Your session expired. Reload the page to sign in again.'

/** A user-facing sentence for any thrown value. A 403 keeps the server's plain message. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.unauthorized) return SESSION_EXPIRED
    if (e.noProvider) return 'queued: no allowed model is up'
    if (e.code === 'network') return e.message
    return e.message
  }
  if (e instanceof Error) return e.message
  return 'Something went wrong.'
}
