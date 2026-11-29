package generate

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// The synthetic repository every test writes from. secretToken is
// secret-shaped on purpose: it must never reach a prompt or the store.
const (
	secretToken = "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"
	mainGo      = `package svc

import "time"

// Retry policy for the upstream call. Three attempts is enough to ride out a
// deploy of the upstream, and more would hold the worker past its lease.
const maxAttempts = 3

// The backoff doubles from this base: 200ms, 400ms, 800ms.
const backoffBase = 200 * time.Millisecond

const apiToken = "` + secretToken + `"

// Wait returns the pause before attempt n.
func Wait(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n; i++ {
		d *= 2
	}
	return d
}
`
	configYML = `# Service configuration, read once at startup.
listen: ":8080"
upstream:
  url: "https://upstream.internal.test/v1"
  timeout: 5s
  retries: 3
storage:
  driver: sqlite
  path: /var/lib/svc/svc.db
  wal: true
log:
  level: info
`
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func makeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	for p, body := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	return dir
}

// fakeProv is a provider whose answers a test scripts. It records every
// request so a test can read exactly what was sent.
type fakeProv struct {
	spec    domain.ProviderSpec
	respond func(req provider.Request) (string, error)
	// label, when set, is what Complete reports, to test a misreporting one.
	label string

	mu   sync.Mutex
	reqs []provider.Request
}

func (f *fakeProv) Spec() domain.ProviderSpec { return f.spec }
func (f *fakeProv) Up(context.Context) error  { return nil }
func (f *fakeProv) requests() []provider.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Request{}, f.reqs...)
}

func (f *fakeProv) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	text, err := f.respond(req)
	label := f.label
	if label == "" {
		label = f.spec.Label()
	}
	return provider.Response{Text: text, Label: label}, err
}

func newFake(id, model string, max domain.Sensitivity) *fakeProv {
	return &fakeProv{spec: domain.ProviderSpec{ID: id, Model: model, MaxSensitivity: max}}
}

// writes makes a writer that returns these drafts.
func writes(ds ...draft) func(provider.Request) (string, error) {
	return func(provider.Request) (string, error) {
		b, err := json.Marshal(map[string]any{"items": ds})
		return string(b), err
	}
}

// verifies makes a checker that marks every claim with the given verdict.
func verifies(status domain.ClaimStatus, support string, citation int) func(provider.Request) (string, error) {
	return func(provider.Request) (string, error) {
		var vs []verdict
		for i := range 10 {
			vs = append(vs, verdict{Index: i, Status: string(status), Support: support, Citation: citation, Note: "fake"})
		}
		b, err := json.Marshal(map[string]any{"claims": vs})
		return string(b), err
	}
}

type env struct {
	t       *testing.T
	ctx     context.Context
	est     *estate.Estate
	st      *store.Store
	syncer  *source.Syncer
	q       *queue.Queue
	svc     *Service
	writer  *fakeProv
	checker *fakeProv
	repo    string
}

type envOpt func(*estate.Estate, map[string]provider.Provider)

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	return newEnvWith(t, map[string]string{"svc/main.go": mainGo, "config.yml": configYML}, nil, opts...)
}

func newEnvWith(t *testing.T, files map[string]string, fetch *Fetcher, opts ...envOpt) *env {
	t.Helper()
	ctx := context.Background()
	repo := makeRepo(t, files)
	root := t.TempDir()
	est := &estate.Estate{
		ID: "test", Store: filepath.Join(root, "t.db"),
		Sources:    []domain.SourceSpec{{ID: "svc", Kind: "git", Path: repo, Pin: "HEAD", Service: "Svc", Sensitivity: domain.Internal}},
		Routing:    domain.Routing{Writer: []string{"w"}, Checker: []string{"c"}},
		Generation: domain.GenerationSettings{FactsPerRun: 2, CardsPerRun: 2},
	}
	w := newFake("w", "writer-model", domain.Private)
	c := newFake("c", "checker-model", domain.Private)
	w.respond = writes()
	c.respond = verifies(domain.Verified, basisExcerpt, -1)
	provs := map[string]provider.Provider{"w": w, "c": c}
	for _, o := range opts {
		o(est, provs)
	}
	st, err := store.Open(ctx, est.Store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	syncer := source.NewSyncer(st, est, log)
	red := redact.New(est.Redaction)
	syncer.SetContentFilter(Redacted(red))
	if res, err := syncer.Sync(ctx); err != nil || res[0].Err != nil {
		t.Fatalf("sync: %v %v", err, res)
	}
	q := queue.New(st, queue.Options{Idle: 5 * time.Millisecond, BackoffStart: time.Hour, RetryDelay: time.Millisecond,
		MaxAttempts: 1, Logger: log})
	if fetch == nil {
		fetch = &Fetcher{}
	}
	svc := New(Options{Estate: est, Store: st, Syncer: syncer, Redactor: red,
		Router: provider.NewRouter(provs, est.Routing), Queue: q, Logger: log, Fetcher: fetch})
	return &env{t: t, ctx: ctx, est: est, st: st, syncer: syncer, q: q, svc: svc, writer: w, checker: c, repo: repo}
}

// run works the queue until the jobs, and every check job they start, are
// done, failed or waiting, and returns them all.
func (e *env) run(jobs ...*domain.Job) []domain.Job {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { _ = e.q.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	var order []string
	for _, j := range jobs {
		order = append(order, j.ID)
	}
	seen := map[string]bool{}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var out []domain.Job
		settled := true
		for i := 0; i < len(order); i++ {
			j, err := e.st.GetJob(e.ctx, order[i])
			if err != nil {
				e.t.Fatal(err)
			}
			switch j.State {
			case domain.JobDone, domain.JobFailed, domain.JobWaiting:
			default:
				settled = false
			}
			if j.Kind == domain.JobGenerate && j.State == domain.JobDone {
				var res GenerateResult
				_ = json.Unmarshal(j.Result, &res)
				for _, id := range res.CheckJobs {
					if !seen[id] {
						seen[id] = true
						order = append(order, id)
						settled = false
					}
				}
			}
			out = append(out, *j)
		}
		if settled {
			return out
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("jobs did not settle")
	return nil
}

// propose enqueues a named-file job for main.go and runs it.
func (e *env) proposeFile(path string) []domain.Job {
	e.t.Helper()
	jobs, err := e.svc.Propose(e.ctx, ProposeRequest{SourceID: "svc", Path: path})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.run(jobs...)
}

// items returns every item, newest first.
func (e *env) items() []domain.Item {
	e.t.Helper()
	items, _, err := e.st.ListItems(e.ctx, store.ItemFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

func (e *env) onlyItem() domain.Item {
	e.t.Helper()
	items := e.items()
	if len(items) != 1 {
		e.t.Fatalf("want 1 item, have %d: %+v", len(items), items)
	}
	return items[0]
}

func checkOf(it domain.Item, id string) domain.Check {
	for _, c := range it.Checks {
		if c.ID == id {
			return c
		}
	}
	return domain.Check{}
}

// good is a card draft that passes every deterministic check on main.go.
func good() draft {
	return draft{
		Type: "card", Kind: "explain_why", Domain: "Release & ops", Concept: "Retry budget",
		Prompt: "Why does the upstream client stop after three attempts?",
		Answer: "Three attempts ride out an upstream deploy; more would hold the worker past its lease.",
		Quote:  "Three attempts is enough to ride out a\n// deploy of the upstream, and more would hold the worker past its lease.",
		Claims: []draftClaim{{Text: "Three attempts ride out an upstream deploy.", Basis: basisExcerpt, Citation: -1}},
	}
}

func goodFact() draft {
	d := good()
	d.Type, d.Kind = "fact", "none"
	d.Prompt = "The svc upstream client gives up after exactly 3 attempts."
	d.Answer = "More retries would hold the worker past its lease."
	return d
}

func allow(netip.Addr) bool { return true }

func contains(s, sub string) bool { return strings.Contains(s, sub) }
