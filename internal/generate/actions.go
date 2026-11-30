package generate

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// maxPropose bounds how many jobs one request may start; each costs a writer
// call of tens of seconds on the local GPU.
const maxPropose = 20

// ProposeRequest is the body of POST /api/v1/propose: a topic, a named file,
// or neither for the curriculum's own pick. N is how many generate jobs to
// start (default 1): files for the curriculum, best-matching files for a
// topic, repeated windows' worth for a named file.
type ProposeRequest struct {
	Topic    string `json:"topic,omitempty"`
	SourceID string `json:"source_id,omitempty"`
	Path     string `json:"path,omitempty"`
	N        int    `json:"n,omitempty"`
}

// Propose validates a request and enqueues its generate jobs. Each asks the
// writer for at most one fact and one card.
func (s *Service) Propose(ctx context.Context, r ProposeRequest) ([]*domain.Job, error) {
	r.Topic = strings.TrimSpace(r.Topic)
	n := r.N
	if n <= 0 {
		n = 1
	}
	if n > maxPropose {
		return nil, refuse(CodeBadRequest, "n is at most %d", maxPropose)
	}
	switch {
	case r.Topic != "" && (r.SourceID != "" || r.Path != ""):
		return nil, refuse(CodeBadRequest, "give a topic or a file, not both")
	case r.Topic != "":
		var jobs []*domain.Job
		for i := range n {
			j, err := s.queue.Enqueue(ctx, domain.JobGenerate, s.maxSensitivity(), genPayload{
				Mode: modeTopic, Topic: r.Topic, Rank: i, Facts: 1, Cards: 1, Origin: "you asked: " + r.Topic})
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, j)
		}
		return jobs, nil
	case r.SourceID != "" || r.Path != "":
		if r.SourceID == "" || r.Path == "" {
			return nil, refuse(CodeBadRequest, "a named file needs both source_id and path")
		}
		_, spec, err := s.syncedSource(ctx, r.SourceID)
		if err != nil {
			return nil, err
		}
		if _, err := s.store.GetFile(ctx, r.SourceID, r.Path); errors.Is(err, store.ErrNotFound) {
			return nil, refuse(CodeNotFound, "%s is not a synced file of %s", r.Path, r.SourceID)
		} else if err != nil {
			return nil, err
		}
		var jobs []*domain.Job
		for range n {
			j, err := s.queue.Enqueue(ctx, domain.JobGenerate, spec.Sensitivity, genPayload{
				Mode: modeFile, SourceID: r.SourceID, Path: r.Path, Facts: 1, Cards: 1, Origin: "you picked " + r.Path})
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, j)
		}
		return jobs, nil
	}
	return s.enqueueCurriculum(ctx, n, n, n)
}

// enqueueCurriculum picks n files and enqueues one job per file, sharing out
// the facts and cards asked for.
func (s *Service) enqueueCurriculum(ctx context.Context, n, facts, cards int) ([]*domain.Job, error) {
	busy, err := s.busyFiles(ctx)
	if err != nil {
		return nil, err
	}
	picks, err := s.curriculum(ctx, n, busy)
	if err != nil {
		return nil, err
	}
	if len(picks) == 0 {
		return nil, refuse(CodeConflict, "no synced file is available to write about; sync the sources first")
	}
	jobs := []*domain.Job{}
	for i, p := range picks {
		f, c := share(facts, len(picks), i), share(cards, len(picks), i)
		if f+c == 0 {
			continue
		}
		j, err := s.queue.Enqueue(ctx, domain.JobGenerate, s.specs[p.sourceID].Sensitivity, genPayload{
			Mode: modeCurriculum, SourceID: p.sourceID, Path: p.path, Facts: f, Cards: c, Origin: p.origin})
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// share is job i's part of total spread over n jobs, the remainder going to
// the first jobs.
func share(total, n, i int) int {
	if n == 0 {
		return 0
	}
	q := total / n
	if i < total%n {
		q++
	}
	return q
}

// perJob is how many facts or cards one scheduled job asks for. More per call
// is cheaper, but a long answer from a local model drifts from the excerpt.
const perJob = 2

// DailyRun is the scheduled generation: enough curriculum jobs to aim at the
// estate's facts_per_run and cards_per_run. It returns no jobs and a reason
// when an earlier run's generate jobs are still queued.
func (s *Service) DailyRun(ctx context.Context) ([]*domain.Job, string, error) {
	open, err := s.openJobs(ctx, domain.JobGenerate)
	if err != nil {
		return nil, "", err
	}
	if len(open) > 0 {
		return nil, plural(len(open), "generate job") + " from an earlier run still open", nil
	}
	g := s.est.Generation
	n := (max(g.FactsPerRun, g.CardsPerRun) + perJob - 1) / perJob
	if n == 0 {
		return nil, "facts_per_run and cards_per_run are both zero", nil
	}
	jobs, err := s.enqueueCurriculum(ctx, n, g.FactsPerRun, g.CardsPerRun)
	return jobs, "", err
}

func (s *Service) maxSensitivity() domain.Sensitivity {
	out := domain.Public
	for _, spec := range s.specs {
		if spec.Sensitivity.Rank() > out.Rank() {
			out = spec.Sensitivity
		}
	}
	return out
}

var openStates = []domain.JobState{domain.JobQueued, domain.JobWaiting, domain.JobRunning}

func (s *Service) openJobs(ctx context.Context, kind domain.JobKind) ([]domain.Job, error) {
	jobs, err := s.store.ListJobs(ctx, openStates, 0)
	if err != nil {
		return nil, err
	}
	var out []domain.Job
	for _, j := range jobs {
		if j.Kind == kind {
			out = append(out, j)
		}
	}
	return out, nil
}

// busyFiles are files an open generate job already writes from, so a second
// pick does not queue the same file twice.
func (s *Service) busyFiles(ctx context.Context) (map[store.FileKey]bool, error) {
	open, err := s.openJobs(ctx, domain.JobGenerate)
	if err != nil {
		return nil, err
	}
	out := map[store.FileKey]bool{}
	for _, j := range open {
		var p genPayload
		if json.Unmarshal(j.Payload, &p) == nil && p.Path != "" {
			out[store.FileKey{SourceID: p.SourceID, Path: p.Path}] = true
		}
	}
	return out, nil
}

// Get returns one item.
func (s *Service) Get(ctx context.Context, id string) (domain.Item, error) {
	it, err := s.store.GetItem(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return it, refuse(CodeNotFound, "no such item")
	}
	return it, err
}

// Approve puts a proposed or flagged item in the deck. A blocked item is
// refused here, not only in the handler, and so is one no second model
// checked. It does not create a schedule: a card without one is a new card,
// and the review package schedules it at its first rating.
func (s *Service) Approve(ctx context.Context, id string) (domain.Item, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return it, err
	}
	if fail, failed := firstFail(it.Checks); it.State == domain.StateBlocked || failed {
		reason := it.BlockReason
		if reason == "" && failed {
			reason = blockReason(fail)
		}
		return it, refuse(CodeBlocked, "a blocked item cannot be approved: %s", reason)
	}
	if it.CheckedBy == "" || it.CheckedBy == it.WrittenBy {
		return it, refuse(CodeBlocked, "the item was not checked by a second model and cannot be approved")
	}
	switch it.State {
	case domain.StateProposed, domain.StateFlagged:
	case domain.StateApproved:
		return it, nil
	default:
		return it, refuse(CodeConflict, "a %s item cannot be approved", it.State)
	}
	now := s.now().UTC()
	it.State, it.FlagReason = domain.StateApproved, ""
	if it.ApprovedAt == nil {
		it.ApprovedAt = &now
	}
	return it, s.store.UpdateItem(ctx, &it)
}

// Reject takes an item out of Triage and the deck for good.
func (s *Service) Reject(ctx context.Context, id string) (domain.Item, error) {
	it, err := s.Get(ctx, id)
	if err != nil || it.State == domain.StateRejected {
		return it, err
	}
	if err := s.store.SetItemState(ctx, id, domain.StateRejected, ""); err != nil {
		return it, err
	}
	return s.Get(ctx, id)
}

// Patch is an edit; nil fields are left alone.
type Patch struct {
	Prompt  *string `json:"prompt"`
	Answer  *string `json:"answer"`
	Concept *string `json:"concept"`
	Domain  *string `json:"domain"`
	Kind    *string `json:"kind"`
}

// Edit changes an item's wording and re-runs the deterministic checks on it:
// the quote against the file at the item's SHA, secrets, duplicates and
// length. Citations were resolved when it was written and an edit cannot
// change them, so their row is kept rather than fetched again. An edit that
// now fails blocks the item. A blocked item an edit fixes was never
// model-checked, so it stays blocked and goes to the checker; the check job
// moves it on.
func (s *Service) Edit(ctx context.Context, id string, p Patch) (domain.Item, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return it, err
	}
	switch it.State {
	case domain.StateStale:
		return it, refuse(CodeConflict, "a stale item is re-verified or regenerated, not edited")
	case domain.StateRejected:
		return it, refuse(CodeConflict, "a rejected item cannot be edited")
	}
	if p.Prompt != nil {
		it.Prompt = strings.TrimSpace(*p.Prompt)
	}
	if p.Answer != nil {
		it.Answer = strings.TrimSpace(*p.Answer)
	}
	if p.Concept != nil {
		it.Concept = clip(strings.TrimSpace(*p.Concept), 60)
	}
	if p.Domain != nil {
		d := coerceDomain(*p.Domain)
		if !strings.EqualFold(strings.TrimSpace(*p.Domain), d) {
			return it, refuse(CodeBadRequest, "domain must be one of %s", strings.Join(domain.Domains, ", "))
		}
		it.Domain = d
	}
	if p.Kind != nil {
		if it.Type != domain.TypeCard {
			return it, refuse(CodeBadRequest, "only a card has a kind")
		}
		k := coerceKind(*p.Kind)
		if string(k) != *p.Kind {
			return it, refuse(CodeBadRequest, "kind must be one of %s", strings.Join(cardKinds, ", "))
		}
		it.Kind = k
	}

	f, _, err := s.readRedacted(ctx, it.Excerpt.SourceID, it.Excerpt.SHA, it.Excerpt.Path)
	if err != nil {
		return it, err
	}
	near := window{it.Excerpt.StartLine, it.Excerpt.EndLine}
	setCheck(&it, checkQuote(f, near, it.Excerpt.Quote, 0, 0, &it.Excerpt))
	setCheck(&it, s.checkSecrets(&it))
	dup, err := s.checkDuplicate(ctx, &it, nil)
	if err != nil {
		return it, err
	}
	setCheck(&it, dup)
	setCheck(&it, checkOneIdea(&it))

	fail, failed := firstFail(it.Checks)
	switch {
	case failed:
		it.State, it.BlockReason = domain.StateBlocked, blockReason(fail)
	case it.State == domain.StateBlocked && it.CheckedBy == "":
		it.BlockReason = "edited: the checks pass now and the item waits for a second model's check"
		if err := s.store.UpdateItem(ctx, &it); err != nil {
			return it, err
		}
		_, err := s.queue.Enqueue(ctx, domain.JobCheck, s.specs[it.Excerpt.SourceID].Sensitivity, s.recheck(it))
		return it, err
	case it.State == domain.StateBlocked:
		it.State, it.BlockReason = domain.StateProposed, ""
	}
	return it, s.store.UpdateItem(ctx, &it)
}

// recheck rebuilds the check job for an existing item. The writer's claim
// bases are not stored, so a cited claim is taken to rest on its citation and
// every other one on nothing, the strictest reading: it can then be verified
// only from the excerpt.
func (s *Service) recheck(it domain.Item) candidate {
	c := candidate{Item: it, Sensitivity: s.specs[it.Excerpt.SourceID].Sensitivity, Recheck: true}
	for _, cl := range it.Claims {
		if cl.Citation != nil {
			c.Basis = append(c.Basis, basisCitation)
		} else {
			c.Basis = append(c.Basis, basisNone)
		}
	}
	// Web citation text is not stored with the item; without it a citation
	// supports nothing, which the checker enforcement already handles.
	c.RefTexts = map[int]string{}
	return c
}

// Regenerate writes the item again from its file at the source's current SHA.
// The old item is rejected when the new one lands.
func (s *Service) Regenerate(ctx context.Context, id string) (*domain.Job, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if it.State == domain.StateRejected {
		return nil, refuse(CodeConflict, "a rejected item cannot be regenerated")
	}
	if _, _, err := s.syncedSource(ctx, it.Excerpt.SourceID); err != nil {
		return nil, err
	}
	if _, err := s.store.GetFile(ctx, it.Excerpt.SourceID, it.Excerpt.Path); errors.Is(err, store.ErrNotFound) {
		return nil, refuse(CodeConflict, "%s is gone from %s at the current revision", it.Excerpt.Path, it.Excerpt.SourceID)
	} else if err != nil {
		return nil, err
	}
	p := genPayload{Mode: modeRegenerate, Replaces: it.ID, Origin: "regenerated: " + it.Origin}
	if it.Type == domain.TypeFact {
		p.Facts = 1
	} else {
		p.Cards = 1
	}
	return s.queue.Enqueue(ctx, domain.JobGenerate, s.specs[it.Excerpt.SourceID].Sensitivity, p)
}

// Learn records that a user wants to learn an approved fact. The first time
// anyone asks, it also turns the fact into a proposed card through the same
// pipeline, grounded in the fact's lines, and returns that job; when a card or
// a learn job for the fact already exists the job is nil, because the deck is
// shared and one card serves every learner. A user who has already asked is
// refused with conflict.
func (s *Service) Learn(ctx context.Context, userID, factID string) (*domain.Job, error) {
	it, err := s.Get(ctx, factID)
	if err != nil {
		return nil, err
	}
	if it.Type != domain.TypeFact {
		return nil, refuse(CodeBadRequest, "only a fact can be learned")
	}
	if it.State != domain.StateApproved {
		return nil, refuse(CodeConflict, "only an approved fact can be learned")
	}
	switch err := s.store.AddLearn(ctx, userID, factID, s.now()); {
	case errors.Is(err, store.ErrExists):
		return nil, refuse(CodeConflict, "you already learned this fact")
	case err != nil:
		return nil, err
	}
	carded, err := s.carded(ctx)
	if err != nil {
		return nil, err
	}
	if carded[factID] {
		return nil, nil
	}
	job, err := s.queue.Enqueue(ctx, domain.JobGenerate, s.specs[it.Excerpt.SourceID].Sensitivity, genPayload{
		Mode: modeLearn, FactID: factID, Cards: 1, Origin: "learned from a fact: " + clip(it.Prompt, 80)})
	if err != nil {
		// Without the proposal the learn row would promise a card nobody makes.
		_ = s.store.DeleteLearn(ctx, userID, factID)
		return nil, err
	}
	return job, nil
}

// carded is every fact with a card made from it, or with a learn job still
// open, so however many users ask there is one proposal per fact.
func (s *Service) carded(ctx context.Context) (map[string]bool, error) {
	out, err := s.store.LearnedFactIDs(ctx)
	if err != nil {
		return nil, err
	}
	open, err := s.openJobs(ctx, domain.JobGenerate)
	if err != nil {
		return nil, err
	}
	for _, j := range open {
		var p genPayload
		if json.Unmarshal(j.Payload, &p) == nil && p.Mode == modeLearn {
			out[p.FactID] = true
		}
	}
	return out, nil
}

// Fact is an approved fact as GET /facts lists it.
type Fact struct {
	domain.Item
	// Learned says the requesting user asked to learn it.
	Learned bool `json:"learned"`
}

// Facts lists approved facts in an order that is stable within a day and
// different the next, so the Today deck opens on a new fact each morning.
// Learned is the given user's.
func (s *Service) Facts(ctx context.Context, userID, service string, limit, offset int) ([]Fact, int, error) {
	items, total, err := s.store.ListItems(ctx, store.ItemFilter{
		Types: []domain.ItemType{domain.TypeFact}, States: []domain.ItemState{domain.StateApproved}, Service: service})
	if err != nil {
		return nil, 0, err
	}
	day := s.now().Format("2006-01-02")
	rank := func(id string) uint64 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(day + "/" + id))
		return h.Sum64()
	}
	sort.SliceStable(items, func(i, j int) bool { return rank(items[i].ID) < rank(items[j].ID) })
	learned, err := s.store.LearnedBy(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	out := []Fact{}
	for i := offset; i < len(items) && (limit <= 0 || len(out) < limit); i++ {
		out = append(out, Fact{Item: items[i], Learned: learned[items[i].ID]})
	}
	return out, total, nil
}

// Triage queues.
const (
	QueueProposed = "proposed"
	QueueStale    = "stale"
	QueueFlagged  = "flagged"
)

// TriageCounts are the sizes of the three queues.
type TriageCounts struct {
	Proposed int `json:"proposed"`
	Stale    int `json:"stale"`
	Flagged  int `json:"flagged"`
}

// TriagePage is GET /triage.
type TriagePage struct {
	Counts TriageCounts  `json:"counts"`
	Items  []domain.Item `json:"items"`
	Total  int           `json:"total"`
}

// Triage lists one queue. Proposed includes blocked items, which show their
// failing check. typ narrows both the items and the counts.
func (s *Service) Triage(ctx context.Context, queueName string, typ domain.ItemType, limit, offset int) (TriagePage, error) {
	var states []domain.ItemState
	switch queueName {
	case "", QueueProposed:
		states = []domain.ItemState{domain.StateProposed, domain.StateBlocked}
	case QueueStale:
		states = []domain.ItemState{domain.StateStale}
	case QueueFlagged:
		states = []domain.ItemState{domain.StateFlagged}
	default:
		return TriagePage{}, refuse(CodeBadRequest, "queue must be proposed, stale or flagged")
	}
	types := []domain.ItemType{domain.TypeFact, domain.TypeCard}
	switch typ {
	case "":
	case domain.TypeFact, domain.TypeCard:
		types = []domain.ItemType{typ}
	default:
		return TriagePage{}, refuse(CodeBadRequest, "type must be card or fact")
	}
	var page TriagePage
	for _, t := range types {
		n, err := s.store.CountItemsByState(ctx, t)
		if err != nil {
			return page, err
		}
		page.Counts.Proposed += n[domain.StateProposed] + n[domain.StateBlocked]
		page.Counts.Stale += n[domain.StateStale]
		page.Counts.Flagged += n[domain.StateFlagged]
	}
	items, total, err := s.store.ListItems(ctx, store.ItemFilter{Types: types, States: states, Limit: limit, Offset: offset})
	if err != nil {
		return page, err
	}
	page.Items, page.Total = items, total
	return page, nil
}

// Job returns one job.
func (s *Service) Job(ctx context.Context, id string) (*domain.Job, error) {
	j, err := s.store.GetJob(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, refuse(CodeNotFound, "no such job")
	}
	return j, err
}

// Jobs lists jobs, newest first, optionally in one state.
func (s *Service) Jobs(ctx context.Context, state string, limit int) ([]domain.Job, error) {
	var states []domain.JobState
	switch domain.JobState(state) {
	case "":
	case domain.JobQueued, domain.JobWaiting, domain.JobRunning, domain.JobDone, domain.JobFailed:
		states = []domain.JobState{domain.JobState(state)}
	default:
		return nil, refuse(CodeBadRequest, "state must be queued, waiting, running, done or failed")
	}
	return s.store.ListJobs(ctx, states, limit)
}
