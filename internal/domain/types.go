// Package domain holds the types every other package shares. They are the
// store's row shapes and the API's JSON shapes at once, so the wire contract in
// docs/api.md is these structs.
package domain

import (
	"encoding/json"
	"time"
)

// Sensitivity orders how far a source's content may travel. A job carries the
// highest sensitivity of anything it quotes.
type Sensitivity string

const (
	Public   Sensitivity = "public"
	Internal Sensitivity = "internal"
	Private  Sensitivity = "private"
)

// Rank orders sensitivities so they can be compared; unknown values rank as
// Private so a typo can only tighten routing.
func (s Sensitivity) Rank() int {
	switch s {
	case Public:
		return 0
	case Internal:
		return 1
	default:
		return 2
	}
}

// ItemType separates a Today fact from a deck card. Both go through the same
// grounding pipeline.
type ItemType string

const (
	TypeFact ItemType = "fact"
	TypeCard ItemType = "card"
)

// ItemState is the lifecycle of a fact or card.
//
//	proposed -> approved | rejected
//	blocked  -> (regenerate) proposed | rejected      never approvable
//	approved -> stale (source moved) | flagged (user says it is wrong)
//	stale    -> approved (re-verified) | proposed (regenerated) | rejected
//	flagged  -> approved (edited) | rejected
type ItemState string

const (
	StateProposed ItemState = "proposed"
	StateBlocked  ItemState = "blocked"
	StateApproved ItemState = "approved"
	StateRejected ItemState = "rejected"
	StateStale    ItemState = "stale"
	StateFlagged  ItemState = "flagged"
)

// CardKind is the question style, shown as the first pill on a card.
type CardKind string

const (
	KindRecall    CardKind = "recall"
	KindExplain   CardKind = "explain_why"
	KindSpotRisk  CardKind = "spot_risk"
	KindTracePath CardKind = "trace_path"
	KindTradeOff  CardKind = "trade_off"
)

// Domains is the closed set of columns in the mastery grid. A writer must pick
// one of these; anything else is coerced to Architecture.
var Domains = []string{"Security", "Architecture", "Networking", "Data", "Release & ops"}

// ClaimStatus says whether a claim is supported by fetched reality.
type ClaimStatus string

const (
	// Verified means the quoted excerpt or a resolved citation supports it.
	Verified ClaimStatus = "verified"
	// Inferred means it is the model's reading and nothing fetched states it.
	Inferred ClaimStatus = "inferred"
)

// Claim is one factual statement an item makes.
type Claim struct {
	Text   string      `json:"text"`
	Status ClaimStatus `json:"status"`
	// Citation indexes Item.Citations, or is nil for a claim resting on the
	// excerpt alone (verified) or on nothing fetched (inferred).
	Citation *int `json:"citation"`
	// Note is the checker's one-line reason, shown beside an inferred claim.
	Note string `json:"note,omitempty"`
}

// CitationKind is where a citation points.
type CitationKind string

const (
	// CiteEstate is a file in an estate source at a pinned SHA.
	CiteEstate CitationKind = "estate"
	// CiteWeb is a primary-source URL, such as a vendor doc.
	CiteWeb CitationKind = "web"
)

// Citation is a pointer to a primary source. Resolved is set by the grounding
// check, never by a model.
type Citation struct {
	Kind     CitationKind `json:"kind"`
	Label    string       `json:"label"`
	URL      string       `json:"url,omitempty"`
	SourceID string       `json:"source_id,omitempty"`
	Path     string       `json:"path,omitempty"`
	SHA      string       `json:"sha,omitempty"`
	Resolved bool         `json:"resolved"`
}

// Excerpt is the fetched text an item is grounded in. SHA is the full commit
// the source was pinned to, BlobSHA the git blob of the file at that commit;
// drift compares BlobSHA against the file's blob at the newest sync.
type Excerpt struct {
	SourceID  string `json:"source_id"`
	Path      string `json:"path"`
	SHA       string `json:"sha"`
	BlobSHA   string `json:"blob_sha"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	// Text is the lines shown in the grounding pane.
	Text string `json:"text"`
	// Quote is the part of Text the item rests on. The grounding check
	// requires it to occur verbatim in the file at SHA.
	Quote string `json:"quote"`
}

// CheckOutcome is the result of one grounding check.
type CheckOutcome string

const (
	CheckPass CheckOutcome = "pass"
	CheckWarn CheckOutcome = "warn"
	CheckFail CheckOutcome = "fail"
)

// Check IDs, in the order Triage shows them.
const (
	CheckQuote     = "quote_match"
	CheckCitations = "citations_resolve"
	CheckClaims    = "claims"
	CheckSecrets   = "no_secrets"
	CheckDuplicate = "not_duplicate"
	CheckOneIdea   = "one_idea"
)

// Check is one grounding check's verdict. Any CheckFail blocks the item.
type Check struct {
	ID      string       `json:"id"`
	Outcome CheckOutcome `json:"outcome"`
	Title   string       `json:"title"`
	Detail  string       `json:"detail"`
}

// Item is a Today fact or a deck card. For a fact, Prompt is the front of the
// index card and Answer is "why it matters". For a card, they are the question
// and the answer.
type Item struct {
	ID      string    `json:"id"`
	Type    ItemType  `json:"type"`
	Kind    CardKind  `json:"kind,omitempty"`
	State   ItemState `json:"state"`
	Service string    `json:"service"`
	Domain  string    `json:"domain"`
	Concept string    `json:"concept,omitempty"`
	Prompt  string    `json:"prompt"`
	Answer  string    `json:"answer"`
	// Origin says why this was proposed, for example "recent merge, 73%
	// AI-authored repo" or "you asked: how do Access groups work".
	Origin    string     `json:"origin"`
	Excerpt   Excerpt    `json:"excerpt"`
	Claims    []Claim    `json:"claims"`
	Citations []Citation `json:"citations"`
	Checks    []Check    `json:"checks"`
	// BlockReason is set when State is blocked, and StaleReason when stale.
	BlockReason string `json:"block_reason,omitempty"`
	StaleReason string `json:"stale_reason,omitempty"`
	FlagReason  string `json:"flag_reason,omitempty"`
	// WrittenBy and CheckedBy are "provider/model" labels. They must differ.
	WrittenBy string `json:"written_by"`
	CheckedBy string `json:"checked_by"`
	// FactID links a card made by "Learn this" back to its fact.
	FactID     string     `json:"fact_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ApprovedAt *time.Time `json:"approved_at"`
}

// Rating is the user's recall rating. The values match FSRS.
type Rating string

const (
	Again Rating = "again"
	Hard  Rating = "hard"
	Good  Rating = "good"
	Easy  Rating = "easy"
)

// LocalUserID is the learner a request with no Cloudflare Access assertion
// is, and the learner an owner email through Access resolves to. Everything
// stored before progress became per user belongs to it.
const LocalUserID = "local"

// Schedule is one user's FSRS memory state for one card. Only the review
// package writes it.
type Schedule struct {
	UserID        string     `json:"user_id"`
	CardID        string     `json:"card_id"`
	Due           time.Time  `json:"due"`
	Stability     float64    `json:"stability"`
	Difficulty    float64    `json:"difficulty"`
	ElapsedDays   int        `json:"elapsed_days"`
	ScheduledDays int        `json:"scheduled_days"`
	Reps          int        `json:"reps"`
	Lapses        int        `json:"lapses"`
	FSRSState     int        `json:"fsrs_state"`
	LastReview    *time.Time `json:"last_review"`
}

// Review is one recorded rating. Rating is always the user's pick; Suggested
// is what a model proposed, kept so the two can be compared later.
type Review struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	CardID     string    `json:"card_id"`
	Rating     Rating    `json:"rating"`
	Suggested  Rating    `json:"suggested,omitempty"`
	Answer     string    `json:"answer,omitempty"`
	ReviewedAt time.Time `json:"reviewed_at"`
}

// Source is one configured source and the state of its latest sync.
type Source struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`
	Service     string      `json:"service"`
	Location    string      `json:"location"`
	Pin         string      `json:"pin"`
	Sensitivity Sensitivity `json:"sensitivity"`
	// SHA is the full commit the pin resolved to at the latest sync.
	SHA       string     `json:"sha"`
	FileCount int        `json:"file_count"`
	SyncedAt  *time.Time `json:"synced_at"`
	SyncError string     `json:"sync_error,omitempty"`
	// AICommits and TotalCommits are the co-author trailer share.
	AICommits    int `json:"ai_commits"`
	TotalCommits int `json:"total_commits"`
}

// File is one tracked file of a source at its synced SHA.
type File struct {
	SourceID string `json:"source_id"`
	Path     string `json:"path"`
	BlobSHA  string `json:"blob_sha"`
	Size     int64  `json:"size"`
	// AICommits and Commits count the commits touching this file, and
	// LastCommitAt is the newest of them; all three weight the curriculum.
	AICommits    int        `json:"ai_commits"`
	Commits      int        `json:"commits"`
	LastCommitAt *time.Time `json:"last_commit_at"`
}

// JobKind names a unit of model work.
type JobKind string

const (
	JobGenerate JobKind = "generate" // write items from an excerpt or a topic
	JobCheck    JobKind = "check"    // a second model tags an item's claims
	JobGrade    JobKind = "grade"    // suggest a rating for a typed answer
	JobChat     JobKind = "chat"     // answer a thread message
)

// JobState is a job's place in the queue. Waiting means no allowed provider
// is up; the job is retried and never rerouted to a disallowed one.
type JobState string

const (
	JobQueued  JobState = "queued"
	JobWaiting JobState = "waiting"
	JobRunning JobState = "running"
	JobDone    JobState = "done"
	JobFailed  JobState = "failed"
)

// Job is one persisted unit of model work.
type Job struct {
	ID          string      `json:"id"`
	Kind        JobKind     `json:"kind"`
	State       JobState    `json:"state"`
	Sensitivity Sensitivity `json:"sensitivity"`
	// Payload and Result are kind-specific JSON.
	Payload json.RawMessage `json:"payload"`
	Result  json.RawMessage `json:"result,omitempty"`
	// Provider is the "provider/model" that ran it, empty until it runs.
	Provider string `json:"provider,omitempty"`
	// Redactions counts what the redaction pass stripped, by class.
	Redactions map[string]int `json:"redactions,omitempty"`
	Attempts   int            `json:"attempts"`
	Error      string         `json:"error,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	StartedAt  *time.Time     `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at"`
}

// ThreadMode is the chat mode from the Chat frame's left rail.
type ThreadMode string

const (
	ModeExplain ThreadMode = "explain"
	ModeDeeper  ThreadMode = "deeper"
	ModeRevisit ThreadMode = "revisit"
)

// Thread is a chat thread. It belongs to the user who started it and is
// invisible to everyone else.
type Thread struct {
	ID        string     `json:"id"`
	UserID    string     `json:"user_id"`
	Mode      ThreadMode `json:"mode"`
	Title     string     `json:"title"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Message is one chat turn. An assistant message starts pending and is filled
// in by a chat job; its claims follow the same verified or inferred rule as an
// item's, and Sources lists the excerpts it was given.
type Message struct {
	ID        string     `json:"id"`
	ThreadID  string     `json:"thread_id"`
	Role      string     `json:"role"`  // user | assistant
	State     string     `json:"state"` // done | pending | failed
	Body      string     `json:"body"`
	Claims    []Claim    `json:"claims"`
	Citations []Citation `json:"citations"`
	Sources   []Excerpt  `json:"sources"`
	Provider  string     `json:"provider,omitempty"`
	Error     string     `json:"error,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}
