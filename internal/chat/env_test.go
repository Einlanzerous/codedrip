package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// privateMarker appears only in the private source. Any prompt holding it has
// leaked that source.
const privateMarker = "ZEBRA-PRIVATE-MARKER"

const (
	retryGo = `package svc

import "time"

// Retry policy for the upstream call. Three attempts is enough to ride out a
// deploy of the upstream, and more would hold the worker past its lease.
const maxAttempts = 3

// The backoff doubles from this base: 200ms, 400ms, 800ms.
const backoffBase = 200 * time.Millisecond

// Wait returns the pause before attempt n.
func Wait(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n; i++ {
		d *= 2
	}
	return d
}
`
	composeYML = `services:
  gateway:
    image: example/gateway:1
    ports:
      - "8443:8443"
`
	notesMD = "# Notes\n\nThe docs describe the upstream retry policy and its backoff in prose.\n"
	vaultMD = "# Vault\n\nThe vault upstream retry policy rotates keys with " + privateMarker + " every night.\nBackoff for vault retry is fixed.\n"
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

// fake is a provider a test scripts. It keeps every request it is sent so a
// test can read exactly what would have left the process.
type fake struct {
	spec    domain.ProviderSpec
	respond func(req provider.Request) (string, error)

	mu   sync.Mutex
	down error
	reqs []provider.Request
}

func (f *fake) Spec() domain.ProviderSpec { return f.spec }
func (f *fake) Up(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.down
}
func (f *fake) setDown(err error) { f.mu.Lock(); f.down = err; f.mu.Unlock() }
func (f *fake) requests() []provider.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Request{}, f.reqs...)
}

// sent is everything the provider was sent, system and user text alike.
func (f *fake) sent() string {
	var b strings.Builder
	for _, r := range f.requests() {
		b.WriteString(r.Prompt.System() + "\n" + r.Prompt.User() + "\n")
	}
	return b.String()
}

func (f *fake) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	text, err := f.respond(req)
	return provider.Response{Text: text, Label: f.spec.Label()}, err
}

func newFake(id string, max domain.Sensitivity, web bool) *fake {
	f := &fake{spec: domain.ProviderSpec{ID: id, Model: id + "-m", MaxSensitivity: max, Web: web}}
	f.respond = func(provider.Request) (string, error) { return answer("An answer.", nil), nil }
	return f
}

// answer is the model's JSON for a body and claims.
func answer(body string, claims []map[string]any) string {
	if claims == nil {
		claims = []map[string]any{}
	}
	b, _ := json.Marshal(map[string]any{"body": body, "claims": claims})
	return string(b)
}

func claim(text, quote string, excerpt int) map[string]any {
	return map[string]any{"text": text, "quote": quote, "excerpt": excerpt, "web_url": "", "web_label": ""}
}

func webClaim(text, url string) map[string]any {
	return map[string]any{"text": text, "quote": "", "excerpt": 0, "web_url": url, "web_label": "Vendor docs"}
}

type config struct {
	// providers in a stable order; routing is the chat list.
	providers []*fake
	routing   []string
	fetcher   *generate.Fetcher
}

type env struct {
	t     *testing.T
	ctx   context.Context
	est   *estate.Estate
	st    *store.Store
	q     *queue.Queue
	svc   *Service
	gen   *generate.Service
	provs map[string]*fake
	sha   string // svc's synced commit
}

func newEnv(t *testing.T, cfg config) *env {
	t.Helper()
	ctx := context.Background()
	svcRepo := makeRepo(t, map[string]string{"svc/retry.go": retryGo, "compose.yml": composeYML, "docs/notes.md": notesMD})
	vaultRepo := makeRepo(t, map[string]string{"vault/keys.md": vaultMD})
	root := t.TempDir()
	est := &estate.Estate{
		ID: "test", Store: filepath.Join(root, "t.db"),
		Providers: map[string]domain.ProviderSpec{},
		Routing:   domain.Routing{Chat: cfg.routing, Writer: []string{"w"}},
		Sources: []domain.SourceSpec{
			{ID: "svc", Kind: "git", Path: svcRepo, Pin: "HEAD", Service: "Svc", Sensitivity: domain.Internal},
			{ID: "vault", Kind: "git", Path: vaultRepo, Pin: "HEAD", Service: "Vault", Sensitivity: domain.Private},
		},
	}
	provs := map[string]provider.Provider{}
	byID := map[string]*fake{}
	for _, f := range cfg.providers {
		est.Providers[f.spec.ID] = f.spec
		provs[f.spec.ID] = f
		byID[f.spec.ID] = f
	}
	st, err := store.Open(ctx, est.Store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	syncer := source.NewSyncer(st, est, log)
	red := redact.New(est.Redaction)
	syncer.SetContentFilter(generate.Redacted(red))
	if res, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("sync: %v %v", err, res)
	}
	src, err := st.GetSource(ctx, "svc")
	if err != nil {
		t.Fatal(err)
	}
	router := provider.NewRouter(provs, est.Routing)
	q := queue.New(st, queue.Options{Idle: 5 * time.Millisecond, BackoffStart: 30 * time.Millisecond, BackoffMax: 100 * time.Millisecond, RetryDelay: time.Millisecond,
		MaxAttempts: 1, Logger: log})
	gen := generate.New(generate.Options{Estate: est, Store: st, Syncer: syncer, Redactor: red, Router: router, Queue: q, Logger: log})
	svc := New(Options{Estate: est, Store: st, Redactor: red, Router: router, Queue: q, Generate: gen, Logger: log, Fetcher: cfg.fetcher})

	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { _ = q.Run(qctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{t: t, ctx: ctx, est: est, st: st, q: q, svc: svc, gen: gen, provs: byID, sha: src.SHA}
}

// settle waits until the thread has no pending message, or fails.
func (e *env) settle(threadID string) []domain.Message {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		_, msgs, err := e.svc.Thread(e.ctx, domain.LocalUserID, threadID)
		if err != nil {
			e.t.Fatal(err)
		}
		pending := false
		for _, m := range msgs {
			pending = pending || m.State == "pending"
		}
		if !pending {
			return msgs
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("answer stayed pending")
	return nil
}

// waitJob waits for a chat job in the given state and returns it.
func (e *env) waitJob(state domain.JobState) domain.Job {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		jobs, err := e.st.ListJobs(e.ctx, []domain.JobState{state}, 50)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, j := range jobs {
			if j.Kind == domain.JobChat {
				return j
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatalf("no chat job reached %s", state)
	return domain.Job{}
}

// ask creates a thread and waits for its answer.
func (e *env) ask(req Request) (domain.Thread, domain.Message) {
	e.t.Helper()
	th, msgs, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, req)
	if err != nil {
		e.t.Fatal(err)
	}
	all := e.settle(th.ID)
	_ = msgs
	return th, all[len(all)-1]
}

func claimByText(m domain.Message, text string) domain.Claim {
	for _, c := range m.Claims {
		if c.Text == text {
			return c
		}
	}
	return domain.Claim{}
}

func codeOf(err error) string {
	var ge *generate.Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	return ""
}

// tlsFetcher reaches an httptest TLS server on 127.0.0.1, which the real
// guard would refuse.
func tlsFetcher(srv *httptest.Server) *generate.Fetcher {
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return &generate.Fetcher{Allow: func(netip.Addr) bool { return true }, TLS: cfg}
}
