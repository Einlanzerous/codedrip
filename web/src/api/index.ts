// Typed wrappers for every endpoint in docs/api.md.
import { sessionExpired } from '@/state/session'
import { createClient, pollJob, type Client, type PollOptions } from './client'
import type {
  ChatBody,
  EstateInfo,
  FactItem,
  Item,
  Job,
  Page,
  ProposeBody,
  Rating,
  Review,
  ReviewCard,
  Schedule,
  StatsInfo,
  Thread,
  ThreadMode,
  ThreadView,
  TodayInfo,
  TriageList,
  TriageQueue,
  User,
} from './types'

export * from './client'
export type * from './types'

export function createApi(client: Client) {
  const get = <T>(path: string, query?: Record<string, string | number | undefined>, signal?: AbortSignal) =>
    client.request<T>('GET', path, { query, signal })
  const post = <T>(path: string, body?: unknown) => client.request<T>('POST', path, { body: body ?? {} })
  const id = encodeURIComponent

  return {
    client,
    me: (signal?: AbortSignal) => get<User>('/me', undefined, signal),
    estate: (signal?: AbortSignal) => get<EstateInfo>('/estate', undefined, signal),
    syncSources: () => post<{ started: boolean }>('/sources/sync'),
    today: (signal?: AbortSignal) => get<TodayInfo>('/today', undefined, signal),
    facts: (service?: string, signal?: AbortSignal) =>
      get<Page<FactItem>>('/facts', { service, limit: 200 }, signal),
    learn: (factId: string) => post<{ job: Job | null }>(`/facts/${id(factId)}/learn`),

    reviewQueue: (signal?: AbortSignal) => get<Page<ReviewCard>>('/review/queue', undefined, signal),
    suggest: (cardId: string, answer: string) => post<{ job: Job }>(`/review/${id(cardId)}/suggest`, { answer }),
    rate: (cardId: string, body: { rating: Rating; answer?: string; suggested?: Rating }) =>
      post<{ schedule: Schedule; review: Review }>(`/review/${id(cardId)}/rate`, body),
    flag: (itemId: string, reason: string) => post<Item>(`/items/${id(itemId)}/flag`, { reason }),

    triage: (queue: TriageQueue, type?: 'card' | 'fact', signal?: AbortSignal) =>
      get<TriageList>('/triage', { queue, type }, signal),
    item: (itemId: string) => get<Item>(`/items/${id(itemId)}`),
    approve: (itemId: string) => post<Item>(`/items/${id(itemId)}/approve`),
    reject: (itemId: string) => post<Item>(`/items/${id(itemId)}/reject`),
    edit: (itemId: string, patch: Partial<Pick<Item, 'prompt' | 'answer' | 'concept' | 'domain' | 'kind'>>) =>
      client.request<Item>('PATCH', `/items/${id(itemId)}`, { body: patch }),
    regenerate: (itemId: string) => post<{ job: Job }>(`/items/${id(itemId)}/regenerate`),
    reverify: (itemId: string) => post<Item>(`/items/${id(itemId)}/reverify`),
    propose: (body: ProposeBody) => post<{ jobs: Job[] }>('/propose', body),

    stats: (signal?: AbortSignal) => get<StatsInfo>('/stats', undefined, signal),

    job: (jobId: string) => get<Job>(`/jobs/${id(jobId)}`),
    pollJob: (jobId: string, opts?: PollOptions) => pollJob(client, jobId, opts),

    threads: (signal?: AbortSignal) => get<Page<Thread>>('/threads', undefined, signal),
    createThread: (body: ChatBody & { mode: ThreadMode }) => post<ThreadView>('/threads', body),
    thread: (threadId: string, signal?: AbortSignal) => get<ThreadView>(`/threads/${id(threadId)}`, undefined, signal),
    sendMessage: (threadId: string, body: ChatBody) => post<ThreadView>(`/threads/${id(threadId)}/messages`, body),
    threadCards: (threadId: string) => post<{ jobs: Job[] }>(`/threads/${id(threadId)}/cards`),
  }
}

export type Api = ReturnType<typeof createApi>

export const api: Api = createApi(
  createClient(undefined, {
    onUnauthorized: () => {
      sessionExpired.value = true
    },
  }),
)
