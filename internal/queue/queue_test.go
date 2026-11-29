package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/redact"
)

// memStore is an in-memory Store. Like the real one it hands out copies.
type memStore struct {
	mu       sync.Mutex
	jobs     map[string]domain.Job
	requeued int
}

func newMemStore() *memStore { return &memStore{jobs: map[string]domain.Job{}} }

func (m *memStore) CreateJob(_ context.Context, j *domain.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = *j
	return nil
}

func (m *memStore) UpdateJob(_ context.Context, j *domain.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = *j
	return nil
}

func (m *memStore) GetJob(_ context.Context, id string) (*domain.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return &j, nil
}

func (m *memStore) ListJobs(_ context.Context, states []domain.JobState, limit int) ([]domain.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.Job
	for _, j := range m.jobs {
		for _, s := range states {
			if j.State == s {
				out = append(out, j)
			}
		}
	}
	return out, nil
}

func (m *memStore) RequeueRunning(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, j := range m.jobs {
		if j.State == domain.JobRunning {
			j.State = domain.JobQueued
			m.jobs[id] = j
			m.requeued++
		}
	}
	return nil
}

func (m *memStore) get(id string) domain.Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]
}

// clock is a fake time source the tests advance by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func setup(t *testing.T) (*Queue, *memStore, *clock) {
	t.Helper()
	st := newMemStore()
	clk := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	q := New(st, Options{
		Idle: time.Millisecond, BackoffStart: 30 * time.Second, BackoffMax: 10 * time.Minute,
		RetryDelay: time.Second, Now: clk.now,
	})
	return q, st, clk
}

func start(t *testing.T, q *Queue) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = q.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSuccess(t *testing.T) {
	q, st, _ := setup(t)
	q.Handle(domain.JobGrade, func(_ context.Context, j *domain.Job) (any, error) {
		var p struct{ Q string }
		_ = json.Unmarshal(j.Payload, &p)
		return map[string]string{"echo": p.Q}, nil
	})
	start(t, q)
	j, err := q.Enqueue(context.Background(), domain.JobGrade, domain.Internal, map[string]string{"Q": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "done", func() bool { return st.get(j.ID).State == domain.JobDone })
	got := st.get(j.ID)
	if string(got.Result) != `{"echo":"hi"}` || got.FinishedAt == nil || got.StartedAt == nil || got.Attempts != 1 || got.Sensitivity != domain.Internal {
		t.Fatalf("job %+v", got)
	}
}

func TestNoProviderWaitsThenRuns(t *testing.T) {
	q, st, clk := setup(t)
	var up atomic.Bool
	var calls atomic.Int32
	q.Handle(domain.JobGenerate, func(context.Context, *domain.Job) (any, error) {
		calls.Add(1)
		if !up.Load() {
			return nil, fmt.Errorf("%w for writer at private: gemma: down", provider.ErrNoProvider)
		}
		return "ok", nil
	})
	start(t, q)
	j, _ := q.Enqueue(context.Background(), domain.JobGenerate, domain.Private, nil)
	eventually(t, "waiting", func() bool { return st.get(j.ID).State == domain.JobWaiting })
	w := st.get(j.ID)
	if !strings.Contains(w.Error, "gemma: down") || w.Attempts != 0 || w.FinishedAt != nil {
		t.Fatalf("a wait must keep the reason and not count as an attempt: %+v", w)
	}

	// Within the backoff the job is not retried, even when kicked.
	n := calls.Load()
	q.Kick()
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != n {
		t.Fatal("retried inside the backoff window")
	}

	up.Store(true)
	clk.advance(31 * time.Second)
	q.Kick()
	eventually(t, "done after the provider returned", func() bool { return st.get(j.ID).State == domain.JobDone })
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	q, st, clk := setup(t)
	q.Handle(domain.JobGenerate, func(context.Context, *domain.Job) (any, error) {
		return nil, provider.ErrNoProvider
	})
	ctx := context.Background()
	j, _ := q.Enqueue(ctx, domain.JobGenerate, domain.Public, nil)
	var want = []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second, 240 * time.Second, 480 * time.Second, 10 * time.Minute, 10 * time.Minute}
	for i, d := range want {
		if ran, err := q.runOne(ctx); err != nil || !ran {
			t.Fatalf("pass %d ran=%v err=%v", i, ran, err)
		}
		got := q.notBefore[j.ID].Sub(clk.now())
		if got != d {
			t.Fatalf("wait %d: backoff %v, want %v", i, got, d)
		}
		clk.advance(d)
	}
	if st.get(j.ID).Attempts != 0 {
		t.Fatal("waiting must never use up attempts")
	}
}

func TestWaitingJobDoesNotBlockLaterOne(t *testing.T) {
	q, st, _ := setup(t)
	q.Handle(domain.JobGenerate, func(context.Context, *domain.Job) (any, error) {
		return nil, provider.ErrNoProvider
	})
	q.Handle(domain.JobGrade, func(context.Context, *domain.Job) (any, error) { return "graded", nil })
	start(t, q)
	ctx := context.Background()
	blocked, _ := q.Enqueue(ctx, domain.JobGenerate, domain.Private, nil)
	eventually(t, "first waiting", func() bool { return st.get(blocked.ID).State == domain.JobWaiting })
	later, _ := q.Enqueue(ctx, domain.JobGrade, domain.Public, nil)
	eventually(t, "later job done while the first waits", func() bool { return st.get(later.ID).State == domain.JobDone })
	if st.get(blocked.ID).State != domain.JobWaiting {
		t.Fatal("the waiting job should still be waiting")
	}
}

func TestThreeFailuresFail(t *testing.T) {
	q, st, clk := setup(t)
	var calls atomic.Int32
	q.Handle(domain.JobCheck, func(context.Context, *domain.Job) (any, error) {
		calls.Add(1)
		return nil, errors.New("model returned garbage")
	})
	start(t, q)
	j, _ := q.Enqueue(context.Background(), domain.JobCheck, domain.Public, nil)
	for i := 1; i <= 2; i++ {
		// The store write comes after the retry delay is recorded, so once the
		// job is back to queued the clock can be moved safely.
		eventually(t, fmt.Sprintf("attempt %d recorded", i), func() bool {
			g := st.get(j.ID)
			return g.State == domain.JobQueued && g.Attempts == i
		})
		clk.advance(2 * time.Second)
		q.Kick()
	}
	eventually(t, "failed", func() bool { return st.get(j.ID).State == domain.JobFailed })
	got := st.get(j.ID)
	if calls.Load() != 3 || got.Attempts != 3 || got.FinishedAt == nil || !strings.Contains(got.Error, "garbage") {
		t.Fatalf("calls %d job %+v", calls.Load(), got)
	}
}

func TestRequeueRunningOnStart(t *testing.T) {
	q, st, _ := setup(t)
	q.Handle(domain.JobChat, func(context.Context, *domain.Job) (any, error) { return "ok", nil })
	_ = st.CreateJob(context.Background(), &domain.Job{ID: "orphan", Kind: domain.JobChat, State: domain.JobRunning})
	start(t, q)
	eventually(t, "orphan finished", func() bool { return st.get("orphan").State == domain.JobDone })
	if st.requeued != 1 {
		t.Fatalf("RequeueRunning calls that moved a job: %d", st.requeued)
	}
}

func TestProviderAndRedactionsPersisted(t *testing.T) {
	q, st, _ := setup(t)
	q.Handle(domain.JobGenerate, func(_ context.Context, j *domain.Job) (any, error) {
		j.Provider = "gemma/gemma4:31b"
		j.Redactions = map[string]int{"token": 2}
		return nil, errors.New("fails after recording")
	})
	q.Handle(domain.JobGrade, func(_ context.Context, j *domain.Job) (any, error) {
		j.Provider = "claude/sonnet"
		j.Redactions = map[string]int{"email": 1}
		return "ok", nil
	})
	start(t, q)
	a, _ := q.Enqueue(context.Background(), domain.JobGrade, domain.Public, nil)
	eventually(t, "done", func() bool { return st.get(a.ID).State == domain.JobDone })
	got := st.get(a.ID)
	if got.Provider != "claude/sonnet" || got.Redactions["email"] != 1 {
		t.Fatalf("job %+v", got)
	}
	// Recorded even when the handler then fails, so the audit trail survives.
	b, _ := q.Enqueue(context.Background(), domain.JobGenerate, domain.Public, nil)
	eventually(t, "recorded on retry", func() bool {
		g := st.get(b.ID)
		return g.Provider == "gemma/gemma4:31b" && g.Redactions["token"] == 2
	})
}

func TestUnknownKindFailsAndPanicIsContained(t *testing.T) {
	q, st, _ := setup(t)
	q.opt.MaxAttempts = 1
	q.Handle(domain.JobChat, func(context.Context, *domain.Job) (any, error) { panic("boom") })
	start(t, q)
	a, _ := q.Enqueue(context.Background(), domain.JobGrade, domain.Public, nil)
	b, _ := q.Enqueue(context.Background(), domain.JobChat, domain.Public, nil)
	eventually(t, "both failed", func() bool {
		return st.get(a.ID).State == domain.JobFailed && st.get(b.ID).State == domain.JobFailed
	})
	if !strings.Contains(st.get(a.ID).Error, "no handler") || !strings.Contains(st.get(b.ID).Error, "panic") {
		t.Fatalf("errors: %q %q", st.get(a.ID).Error, st.get(b.ID).Error)
	}
}

// recorder is a provider that remembers what reached it.
type recorder struct {
	spec domain.ProviderSpec
	mu   sync.Mutex
	seen []string
}

func (r *recorder) Spec() domain.ProviderSpec { return r.spec }
func (r *recorder) Up(context.Context) error  { return nil }
func (r *recorder) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	r.mu.Lock()
	r.seen = append(r.seen, req.Prompt.System()+"\n"+req.Prompt.User())
	r.mu.Unlock()
	return provider.Response{Text: "ok", Label: r.spec.Label()}, nil
}

// The whole path: only redacted text reaches the provider, and the job records
// the label and counts.
func TestRedactedTextIsWhatReachesTheProvider(t *testing.T) {
	q, st, _ := setup(t)
	rec := &recorder{spec: domain.ProviderSpec{ID: "gemma", Model: "m", MaxSensitivity: domain.Private}}
	router := provider.NewRouter(map[string]provider.Provider{"gemma": rec}, domain.Routing{Writer: []string{"gemma"}})
	red := redact.New(domain.RedactionSettings{DenyHosts: []string{"corp.example.com"}})

	secret := "hunter2-hunter2"
	q.Handle(domain.JobGenerate, func(ctx context.Context, j *domain.Job) (any, error) {
		p, err := router.Pick(ctx, domain.RoleWriter, j.Sensitivity)
		if err != nil {
			return nil, err
		}
		prompt := red.Prompt("write a card", "DB_PASSWORD="+secret+"\nhost git.corp.example.com\nmail me@example.org")
		resp, err := p.Complete(ctx, provider.Request{Prompt: prompt})
		if err != nil {
			return nil, err
		}
		j.Provider = resp.Label
		j.Redactions = prompt.Report()
		return resp.Text, nil
	})
	start(t, q)
	j, _ := q.Enqueue(context.Background(), domain.JobGenerate, domain.Private, nil)
	eventually(t, "done", func() bool { return st.get(j.ID).State == domain.JobDone })

	if len(rec.seen) != 1 {
		t.Fatalf("provider calls: %d", len(rec.seen))
	}
	for _, s := range []string{secret, "git.corp.example.com", "me@example.org"} {
		if strings.Contains(rec.seen[0], s) {
			t.Fatalf("raw %q reached the provider:\n%s", s, rec.seen[0])
		}
	}
	got := st.get(j.ID)
	if got.Provider != "gemma/m" || got.Redactions["env_value"] != 1 || got.Redactions["host"] != 1 || got.Redactions["email"] != 1 {
		t.Fatalf("job %+v", got)
	}
}
