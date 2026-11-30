package review

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// tableCounts is what "nothing was written" is measured against.
func (e *env) tableCounts() (schedules, reviews int, states map[string]domain.ItemState) {
	e.t.Helper()
	ctx := context.Background()
	ss, err := e.st.ListSchedules(ctx, me)
	if err != nil {
		e.t.Fatal(err)
	}
	rs, err := e.st.ListAllReviews(ctx, me)
	if err != nil {
		e.t.Fatal(err)
	}
	items, _, err := e.st.ListItems(ctx, store.ItemFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	states = map[string]domain.ItemState{}
	for _, it := range items {
		states[it.ID] = it.State
	}
	return len(ss), len(rs), states
}

// waitJob runs the queue worker until the job reaches the wanted state.
func (e *env) waitJob(id string, want domain.JobState) *domain.Job {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.q.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := e.st.GetJob(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if j.State == want {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	j, _ := e.st.GetJob(context.Background(), id)
	e.t.Fatalf("job never reached %s: %+v", want, j)
	return nil
}

func TestSuggestWritesOnlyTheJobResult(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	c := e.card("Svc", "Data", "k", t0)
	rated := e.card("Svc", "Data", "k2", t0)
	e.rate(rated.ID, domain.Good, t0)
	s0, r0, st0 := e.tableCounts()

	job, err := e.svc.Suggest(ctx, c.ID, "8080 I think")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != domain.JobGrade || job.Sensitivity != domain.Internal {
		t.Errorf("job = %+v", job)
	}
	done := e.waitJob(job.ID, domain.JobDone)

	var got Suggestion
	if err := json.Unmarshal(done.Result, &got); err != nil || got.Rating != domain.Good || got.Why == "" {
		t.Errorf("result = %s (%v)", done.Result, err)
	}
	if done.Provider != "g/m" {
		t.Errorf("provider = %q", done.Provider)
	}
	s1, r1, st1 := e.tableCounts()
	if s0 != s1 || r0 != r1 {
		t.Fatalf("grading wrote to schedules or reviews: %d/%d -> %d/%d", s0, r0, s1, r1)
	}
	for id, st := range st0 {
		if st1[id] != st {
			t.Errorf("grading changed item %s: %s -> %s", id, st, st1[id])
		}
	}
	if _, err := e.st.GetSchedule(ctx, me, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Error("grading created a schedule")
	}

	// What the model saw: the card, the typed answer, and the structured schema.
	if len(e.prov.reqs) != 1 {
		t.Fatalf("provider calls = %d", len(e.prov.reqs))
	}
	req := e.prov.reqs[0]
	for _, want := range []string{"Which port does it listen on?", "8080 I think", "Reference answer:\n8080"} {
		if !strings.Contains(req.Prompt.User(), want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt.User())
		}
	}
	if !strings.Contains(string(req.Schema), `"enum"`) {
		t.Errorf("schema = %s", req.Schema)
	}
}

func TestSuggestCarriesTheSourceSensitivity(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	c := e.card("Svc", "Data", "k", t0)
	c.Excerpt.SourceID = "priv"
	if err := e.st.UpdateItem(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	job, err := e.svc.Suggest(context.Background(), c.ID, "x")
	if err != nil || job.Sensitivity != domain.Private {
		t.Fatalf("job = %+v, %v", job, err)
	}
}

func TestSuggestWaitsWhenNoGraderIsUp(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	e.prov.down = true
	c := e.card("Svc", "Data", "k", t0)
	job, err := e.svc.Suggest(context.Background(), c.ID, "x")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(job.ID, domain.JobWaiting)
	if len(e.prov.reqs) != 0 {
		t.Error("a provider that is down was called")
	}
	if s, r, _ := e.tableCounts(); s != 0 || r != 0 {
		t.Errorf("waiting wrote %d schedules, %d reviews", s, r)
	}

	// The handler on its own reports the wait the way the queue expects.
	_, err = e.svc.handleGrade(context.Background(), job)
	if !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("err = %v", err)
	}
}

func TestSuggestRefusesWhatCannotBeReviewed(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	p := e.cardIn(domain.StateStale, "Svc", "Data", "k", t0)
	if _, err := e.svc.Suggest(ctx, p.ID, "x"); !errors.Is(err, ErrNotReviewable) {
		t.Errorf("stale: %v", err)
	}
	if _, err := e.svc.Suggest(ctx, "nope", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestParseSuggestion(t *testing.T) {
	good := map[string]Suggestion{
		"```json\n{\"rating\":\"HARD\",\"why\":\" missing the port \"}\n```": {Rating: domain.Hard, Why: "missing the port"},
		`Sure! {"rating":"again","why":"wrong"} Hope that helps.`:            {Rating: domain.Again, Why: "wrong"},
		`{"rating":"easy","why":"complete"}`:                                 {Rating: domain.Easy, Why: "complete"},
	}
	for in, want := range good {
		if got, err := parseSuggestion(in); err != nil || got != want {
			t.Errorf("%q: %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"I think this is good", `{"rating":"perfect","why":"x"}`, `{"why":"x"}`, `{"rating":"good"`, `["good"]`, "",
	} {
		if got, err := parseSuggestion(in); err == nil {
			t.Errorf("accepted %q: %+v", in, got)
		}
	}
}

func TestGradePromptIsRedacted(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	c := e.card("Svc", "Data", "k", t0)
	job, err := e.svc.Suggest(context.Background(), c.ID, "contact me at owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.handleGrade(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if got := e.prov.reqs[0].Prompt.User(); strings.Contains(got, "owner@example.com") {
		t.Errorf("typed answer reached the provider unredacted:\n%s", got)
	}
	if job.Redactions["email"] != 1 {
		t.Errorf("redactions = %v", job.Redactions)
	}
}
