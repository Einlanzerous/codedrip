package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Einlanzerous/codedrip/internal/app"
	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

type scripted struct {
	spec domain.ProviderSpec
	text string
}

func (s *scripted) Spec() domain.ProviderSpec { return s.spec }
func (s *scripted) Up(context.Context) error  { return nil }
func (s *scripted) Complete(context.Context, provider.Request) (provider.Response, error) {
	return provider.Response{Text: s.text, Label: s.spec.Label()}, nil
}

const itemsFile = `package svc

// Retry policy for the upstream call. Three attempts is enough to ride out a
// deploy of the upstream, and more would hold the worker past its lease.
const maxAttempts = 3

func Attempts() int { return maxAttempts }

// Attempts is exported for the health page.
// end of file
`

type itemsEnv struct {
	h      http.Handler
	a      *app.App
	writer *scripted
	stop   func()
}

func newItemsEnv(t *testing.T) *itemsEnv {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(itemsFile), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "init")

	root := t.TempDir()
	ctx := context.Background()
	est := &estate.Estate{
		ID: "home", Title: "Home", Store: filepath.Join(root, "t.db"), Path: "/e.yaml",
		Providers: map[string]domain.ProviderSpec{
			"w": {ID: "w", Kind: domain.ProviderOllama, Model: "wm", MaxSensitivity: domain.Private},
			"c": {ID: "c", Kind: domain.ProviderOllama, Model: "cm", MaxSensitivity: domain.Private},
		},
		Routing: domain.Routing{Writer: []string{"w"}, Checker: []string{"c"}},
		Sources: []domain.SourceSpec{{ID: "svc", Kind: "git", Path: repo, Pin: "HEAD", Service: "Svc", Sensitivity: domain.Internal}},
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
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	w := &scripted{spec: est.Providers["w"]}
	c := &scripted{spec: est.Providers["c"],
		text: `{"claims":[{"index":0,"status":"verified","support":"excerpt","citation":-1,"note":"line 4"}]}`}
	router := provider.NewRouter(map[string]provider.Provider{"w": w, "c": c}, est.Routing)
	q := queue.New(st, queue.Options{Idle: 5 * time.Millisecond, MaxAttempts: 1, RetryDelay: time.Millisecond, Logger: log})
	gen := generate.New(generate.Options{Estate: est, Store: st, Syncer: syncer, Redactor: red, Router: router, Queue: q, Logger: log})
	a := &app.App{Logger: log, Estate: est, Store: st, Syncer: syncer, Redactor: red, Router: router, Queue: q, Generate: gen}
	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { _ = q.Run(qctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return &itemsEnv{h: New(Deps{Version: "dev", Web: fstest.MapFS{}, App: a}), a: a, writer: w, stop: stop}
}

func (e *itemsEnv) req(method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	e.h.ServeHTTP(rec, r)
	return rec
}

func draftJSON(typ, quote, answer string) string {
	b, _ := json.Marshal(map[string]any{"items": []map[string]any{{
		"type": typ, "kind": "explain_why", "domain": "Release & ops", "concept": "Retry budget",
		"prompt": "Why does the client stop after three attempts?", "answer": answer, "quote": quote,
		"claims":    []map[string]any{{"text": "Three attempts ride out a deploy.", "basis": "excerpt", "citation": -1}},
		"citations": []any{},
	}}})
	return string(b)
}

const goodQuote = "Three attempts is enough to ride out a\n// deploy of the upstream"

// land proposes main.go and waits until the item it makes exists.
func (e *itemsEnv) land(t *testing.T, writerText string) domain.Item {
	t.Helper()
	e.writer.text = writerText
	rec := e.req("POST", "/api/v1/propose", `{"source_id":"svc","path":"main.go"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("propose %d %s", rec.Code, rec.Body)
	}
	before, _, _ := e.a.Store.ListItems(context.Background(), store.ItemFilter{})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		items, _, _ := e.a.Store.ListItems(context.Background(), store.ItemFilter{})
		if len(items) > len(before) {
			return items[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no item landed")
	return domain.Item{}
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != code || body.Error.Message == "" {
		t.Fatalf("envelope %s (want code %s)", rec.Body, code)
	}
}

func TestItemRoutes(t *testing.T) {
	e := newItemsEnv(t)
	card := e.land(t, draftJSON("card", goodQuote, "Three tries ride out a deploy."))

	rec := e.req("GET", "/api/v1/items/"+card.ID, "")
	if rec.Code != 200 || decode(t, rec)["state"] != "proposed" {
		t.Fatalf("get %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("GET", "/api/v1/items/nope", ""), 404, "not_found")

	rec = e.req("PATCH", "/api/v1/items/"+card.ID, `{"concept":"Retry limits"}`)
	if rec.Code != 200 || decode(t, rec)["concept"] != "Retry limits" {
		t.Fatalf("patch %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("PATCH", "/api/v1/items/"+card.ID, `{"colour":"red"}`), 400, "bad_request")
	wantError(t, e.req("PATCH", "/api/v1/items/"+card.ID, `{"kind":"riddle"}`), 400, "bad_request")
	wantError(t, e.req("PATCH", "/api/v1/items/nope", `{}`), 404, "not_found")

	rec = e.req("POST", "/api/v1/items/"+card.ID+"/approve", "")
	m := decode(t, rec)
	if rec.Code != 200 || m["state"] != "approved" || m["approved_at"] == nil {
		t.Fatalf("approve %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("POST", "/api/v1/items/nope/approve", ""), 404, "not_found")

	rec = e.req("POST", "/api/v1/items/"+card.ID+"/regenerate", "")
	if rec.Code != 202 || decode(t, rec)["job"] == nil {
		t.Fatalf("regenerate %d %s", rec.Code, rec.Body)
	}

	rec = e.req("POST", "/api/v1/items/"+card.ID+"/reject", "")
	if rec.Code != 200 || decode(t, rec)["state"] != "rejected" {
		t.Fatalf("reject %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("POST", "/api/v1/items/"+card.ID+"/approve", ""), 409, "conflict")
	wantError(t, e.req("POST", "/api/v1/items/"+card.ID+"/regenerate", ""), 409, "conflict")
	wantError(t, e.req("POST", "/api/v1/items/nope/reject", ""), 404, "not_found")
}

func TestApproveBlockedIs409Blocked(t *testing.T) {
	e := newItemsEnv(t)
	blocked := e.land(t, draftJSON("card", "this sentence was never in the file", "x y"))
	if blocked.State != domain.StateBlocked {
		t.Fatal(blocked.State)
	}
	wantError(t, e.req("POST", "/api/v1/items/"+blocked.ID+"/approve", ""), 409, "blocked")

	rec := e.req("GET", "/api/v1/triage", "")
	m := decode(t, rec)
	if rec.Code != 200 || m["total"].(float64) != 1 || m["counts"].(map[string]any)["proposed"].(float64) != 1 {
		t.Fatalf("triage %s", rec.Body)
	}
	if rec := e.req("GET", "/api/v1/triage?queue=stale&type=card", ""); rec.Code != 200 || decode(t, rec)["total"].(float64) != 0 {
		t.Fatalf("stale %s", rec.Body)
	}
	wantError(t, e.req("GET", "/api/v1/triage?queue=later", ""), 400, "bad_request")
	wantError(t, e.req("GET", "/api/v1/triage?limit=-1", ""), 400, "bad_request")
}

func TestFactRoutes(t *testing.T) {
	e := newItemsEnv(t)
	fact := e.land(t, draftJSON("fact", goodQuote, "More retries would outlast the lease."))
	if fact.State != domain.StateApproved {
		t.Fatalf("a verified fact auto-approves: %s %+v", fact.State, fact.Checks)
	}
	rec := e.req("GET", "/api/v1/facts?service=Svc", "")
	m := decode(t, rec)
	items := m["items"].([]any)
	if rec.Code != 200 || m["total"].(float64) != 1 || items[0].(map[string]any)["learned"] != false {
		t.Fatalf("facts %s", rec.Body)
	}
	if rec := e.req("GET", "/api/v1/facts?service=Nope", ""); decode(t, rec)["total"].(float64) != 0 {
		t.Fatalf("filter %s", rec.Body)
	}
	wantError(t, e.req("GET", "/api/v1/facts?offset=x", ""), 400, "bad_request")

	e.writer.text = draftJSON("card", goodQuote, "Three tries ride out a deploy.")
	rec = e.req("POST", "/api/v1/facts/"+fact.ID+"/learn", "")
	if rec.Code != 202 {
		t.Fatalf("learn %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("POST", "/api/v1/facts/"+fact.ID+"/learn", ""), 409, "conflict")
	wantError(t, e.req("POST", "/api/v1/facts/nope/learn", ""), 404, "not_found")
}

func TestProposeAndJobRoutes(t *testing.T) {
	e := newItemsEnv(t)
	e.stop() // keep the jobs where they are
	rec := e.req("POST", "/api/v1/propose", `{"topic":"how does the retry policy work"}`)
	if rec.Code != 202 {
		t.Fatalf("propose %d %s", rec.Code, rec.Body)
	}
	jobs := decode(t, rec)["jobs"].([]any)
	id := jobs[0].(map[string]any)["id"].(string)
	if rec := e.req("POST", "/api/v1/propose", ``); rec.Code != 202 {
		t.Fatalf("curriculum %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("POST", "/api/v1/propose", `{"topic":"x","source_id":"svc","path":"main.go"}`), 400, "bad_request")
	wantError(t, e.req("POST", "/api/v1/propose", `not json`), 400, "bad_request")
	wantError(t, e.req("POST", "/api/v1/propose", `{"source_id":"svc","path":"nope.go"}`), 404, "not_found")

	rec = e.req("GET", "/api/v1/jobs/"+id, "")
	if rec.Code != 200 || decode(t, rec)["state"] != "queued" {
		t.Fatalf("job %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.req("GET", "/api/v1/jobs/nope", ""), 404, "not_found")
	rec = e.req("GET", "/api/v1/jobs?state=queued&limit=1", "")
	if m := decode(t, rec); rec.Code != 200 || m["total"].(float64) != 1 || len(m["items"].([]any)) != 1 {
		t.Fatalf("jobs %s", rec.Body)
	}
	wantError(t, e.req("GET", "/api/v1/jobs?state=sleeping", ""), 400, "bad_request")
}
