// Hand-mirrored from internal/domain/types.go and docs/api.md. Keep the field
// names and enums identical; a change to the contract is a change here too.

export type Sensitivity = 'public' | 'internal' | 'private'
export type ItemType = 'fact' | 'card'
export type ItemState = 'proposed' | 'blocked' | 'approved' | 'rejected' | 'stale' | 'flagged'
export type CardKind = 'recall' | 'explain_why' | 'spot_risk' | 'trace_path' | 'trade_off'
export type ClaimStatus = 'verified' | 'inferred'
export type CitationKind = 'estate' | 'web'
export type CheckOutcome = 'pass' | 'warn' | 'fail'
export type Rating = 'again' | 'hard' | 'good' | 'easy'
export type JobKind = 'generate' | 'check' | 'grade' | 'chat'
export type JobState = 'queued' | 'waiting' | 'running' | 'done' | 'failed'
export type ThreadMode = 'explain' | 'deeper' | 'revisit'

export const DOMAINS = ['Security', 'Architecture', 'Networking', 'Data', 'Release & ops'] as const

export interface Claim {
  text: string
  status: ClaimStatus
  /** Indexes Item.citations, or null for a claim resting on the excerpt alone. */
  citation: number | null
  note?: string
}

export interface Citation {
  kind: CitationKind
  label: string
  url?: string
  source_id?: string
  path?: string
  sha?: string
  resolved: boolean
}

export interface Excerpt {
  source_id: string
  path: string
  sha: string
  blob_sha: string
  start_line: number
  end_line: number
  text: string
  quote: string
}

export interface Check {
  id: string
  outcome: CheckOutcome
  title: string
  detail: string
}

export interface Item {
  id: string
  type: ItemType
  kind?: CardKind
  state: ItemState
  service: string
  domain: string
  concept?: string
  prompt: string
  answer: string
  origin: string
  excerpt: Excerpt
  claims: Claim[]
  citations: Citation[]
  checks: Check[]
  block_reason?: string
  stale_reason?: string
  flag_reason?: string
  written_by: string
  checked_by: string
  fact_id?: string
  created_at: string
  approved_at: string | null
}

/** An approved fact from GET /facts; `learned` says a card was already made from it. */
/** GET /me: who the request is for. `id` is `local` for the owner, the email otherwise. */
export interface User {
  id: string
  email: string
  owner: boolean
  via: 'local' | 'access'
}

export interface FactItem extends Item {
  learned: boolean
}

export interface Schedule {
  user_id: string
  card_id: string
  due: string
  stability: number
  difficulty: number
  elapsed_days: number
  scheduled_days: number
  reps: number
  lapses: number
  fsrs_state: number
  last_review: string | null
}

export interface Review {
  id: string
  user_id: string
  card_id: string
  rating: Rating
  suggested?: Rating
  answer?: string
  reviewed_at: string
}

export interface ReviewCard {
  item: Item
  schedule: Schedule | null
  new: boolean
  intervals: Record<Rating, string>
  history: { reviews: number; last_rating: Rating | ''; last_interval_days: number }
}

export interface Source {
  id: string
  kind: string
  service: string
  location: string
  pin: string
  sensitivity: Sensitivity
  sha: string
  file_count: number
  synced_at: string | null
  sync_error?: string
  ai_commits: number
  total_commits: number
}

export interface Job {
  id: string
  kind: JobKind
  state: JobState
  sensitivity: Sensitivity
  /** Kind-specific JSON. The Go field is []byte, so it may arrive base64 encoded; see jobResult. */
  payload?: unknown
  result?: unknown
  provider?: string
  redactions?: Record<string, number>
  attempts: number
  error?: string
  created_at: string
  started_at: string | null
  finished_at: string | null
}

export interface Thread {
  id: string
  user_id: string
  mode: ThreadMode
  title: string
  created_at: string
  updated_at: string
}

export interface Message {
  id: string
  thread_id: string
  role: 'user' | 'assistant'
  state: 'done' | 'pending' | 'failed'
  body: string
  claims: Claim[]
  citations: Citation[]
  sources: Excerpt[]
  provider?: string
  error?: string
  created_at: string
}

// ---- response shapes from docs/api.md ----

export interface Page<T> {
  items: T[]
  total: number
}

export interface Peer {
  id: string
  title: string
  meta: string
  url: string
}

export interface Provider {
  id: string
  kind: string
  model: string
  label: string
  max_sensitivity: Sensitivity
  web: boolean
  up: boolean
  detail: string
}

export interface EstateInfo {
  id: string
  title: string
  meta: string
  peers: Peer[]
  store: string
  /** Left out for a user who is not the owner: the file names the owners. */
  config_path?: string
  config_yaml?: string
  sources: Source[]
  providers: Provider[]
  routing: { writer: string[]; checker: string[]; grader: string[]; chat: string[]; rules: string[] }
  review: { target_recall: number; max_new_per_day: number }
  redaction: { classes: string[]; deny_hosts: number }
}

export interface TodayInfo {
  date: string
  fact_count: number
  services: { name: string; count: number }[]
  due: { total: number; review: number; new: number; stale: number; minutes: number; focus: string[] }
  triage: { proposed: number; stale: number; flagged: number }
  recall_30d: number | null
  recent: { service: string; at: string; text: string }[]
  fading: { concept: string; recall: number; services: string[] }[]
}

export type TriageQueue = 'proposed' | 'stale' | 'flagged'

export interface TriageList {
  counts: Record<TriageQueue, number>
  items: Item[]
  total: number
}

export interface DriftEntry {
  source_id: string
  path: string
  old_sha: string
  new_sha: string
  cards: number
  concepts: string[]
  at: string
}

export interface AuthorshipEntry {
  source_id: string
  service: string
  ai_commits: number
  total_commits: number
}

/**
 * docs/api.md says `gaps` is "the transcript-mined list" but does not give the
 * entry's fields. This is what the Stats frame needs (DRIP-7 report).
 */
export interface GapEntry {
  topic: string
  mentions: number
  last_at: string
}

export interface StatsInfo {
  due: { total: number; review: number; new: number }
  recall_30d: number | null
  target_recall: number
  concepts: number
  services: number
  stale: number
  domains: string[]
  grid: { service: string; cells: (number | null)[] }[]
  drift: DriftEntry[]
  authorship: AuthorshipEntry[]
  gaps: GapEntry[]
}

export interface ChatBody {
  message: string
  mentions: string[]
  web: boolean
  provider?: string
}

export interface ThreadView {
  thread: Thread
  messages: Message[]
}

export interface ProposeBody {
  topic?: string
  source_id?: string
  path?: string
}

export interface SuggestResult {
  rating: Rating
  why: string
}
