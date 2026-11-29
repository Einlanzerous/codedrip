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
	"github.com/Einlanzerous/codedrip/internal/chat"
	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

const chatQuote = "Three attempts is enough to ride out a\n// deploy of the upstream"

func chatAnswer(claimQuote string) string {
	b, _ := json.Marshal(map[string]any{"body": "It gives up after three attempts.", "claims": []map[string]any{
		{"text": "Three attempts ride out a deploy.", "quote": claimQuote, "excerpt": 1, "web_url": "", "web_label": ""}}})
	return string(b)
}

type chatEnv struct {
	h http.Handler
	a *app.App
}

func newChatEnv(t *testing.T, reply string) *chatEnv {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(itemsFile), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "init")

	ctx := context.Background()
	est := &estate.Estate{
		ID: "home", Title: "Home", Store: filepath.Join(t.TempDir(), "t.db"), Path: "/e.yaml",
		Providers: map[string]domain.ProviderSpec{
			"a": {ID: "a", Kind: domain.ProviderOllama, Model: "am", MaxSensitivity: domain.Internal},
			"p": {ID: "p", Kind: domain.ProviderOllama, Model: "pm", MaxSensitivity: domain.Private},
		},
		Routing: domain.Routing{Chat: []string{"a"}},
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
	provs := map[string]provider.Provider{
		"a": &scripted{spec: est.Providers["a"], text: reply},
		"p": &scripted{spec: est.Providers["p"], text: reply},
	}
	router := provider.NewRouter(provs, est.Routing)
	q := queue.New(st, queue.Options{Idle: 5 * time.Millisecond, MaxAttempts: 1, RetryDelay: time.Millisecond, Logger: log})
	gen := generate.New(generate.Options{Estate: est, Store: st, Syncer: syncer, Redactor: red, Router: router, Queue: q, Logger: log})
	a := &app.App{Logger: log, Estate: est, Store: st, Syncer: syncer, Redactor: red, Router: router, Queue: q, Generate: gen,
		Chat: chat.New(chat.Options{Estate: est, Store: st, Redactor: red, Router: router, Queue: q, Generate: gen, Logger: log})}
	qctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { _ = q.Run(qctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &chatEnv{h: New(Deps{Version: "dev", Web: fstest.MapFS{}, App: a}), a: a}
}

func (e *chatEnv) do(method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

type threadResp struct {
	Thread   domain.Thread    `json:"thread"`
	Messages []domain.Message `json:"messages"`
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	return v
}

// answered polls a thread until none of its messages is pending.
func (e *chatEnv) answered(t *testing.T, id string) threadResp {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rec := e.do("GET", "/api/v1/threads/"+id, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("get thread: %d %s", rec.Code, rec.Body)
		}
		v := decodeAs[threadResp](t, rec)
		pending := false
		for _, m := range v.Messages {
			pending = pending || m.State == "pending"
		}
		if !pending {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("still pending")
	return threadResp{}
}

func TestChatRoundTrip(t *testing.T) {
	e := newChatEnv(t, chatAnswer(chatQuote))

	rec := e.do("POST", "/api/v1/threads", `{"mode":"revisit","message":"How does the upstream retry attempts policy work?","mentions":["svc"],"web":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	created := decodeAs[threadResp](t, rec)
	if created.Thread.Mode != domain.ModeRevisit || created.Thread.Title != "How does the upstream retry attempts policy work?" {
		t.Errorf("thread = %+v", created.Thread)
	}
	if len(created.Messages) != 2 || created.Messages[0].Role != "user" || created.Messages[1].Role != "assistant" || created.Messages[1].State != "pending" {
		t.Fatalf("messages = %+v", created.Messages)
	}
	// Arrays, never null: the UI iterates them.
	if !strings.Contains(rec.Body.String(), `"claims":[]`) || !strings.Contains(rec.Body.String(), `"sources":[]`) {
		t.Errorf("empty arrays must serialise as []: %s", rec.Body)
	}

	v := e.answered(t, created.Thread.ID)
	got := v.Messages[1]
	if got.State != "done" || len(got.Claims) != 1 || got.Claims[0].Status != domain.Verified || len(got.Citations) != 1 || got.Provider != "a/am" {
		t.Fatalf("answer = %+v", got)
	}

	list := decodeAs[struct {
		Items []domain.Thread `json:"items"`
		Total int             `json:"total"`
	}](t, e.do("GET", "/api/v1/threads", ""))
	if list.Total != 1 || list.Items[0].ID != created.Thread.ID {
		t.Errorf("list = %+v", list)
	}

	// A follow-up returns {"messages": [user, assistant]}.
	rec = e.do("POST", "/api/v1/threads/"+created.Thread.ID+"/messages", `{"message":"and the attempts?","mentions":["svc"],"web":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	sent := decodeAs[struct {
		Messages []domain.Message `json:"messages"`
	}](t, rec)
	if len(sent.Messages) != 2 || sent.Messages[0].Body != "and the attempts?" || sent.Messages[1].State != "pending" {
		t.Fatalf("send = %+v", sent)
	}
	if v := e.answered(t, created.Thread.ID); len(v.Messages) != 4 {
		t.Errorf("thread has %d messages", len(v.Messages))
	}

	// Cards from the verified answer: 202 with jobs.
	rec = e.do("POST", "/api/v1/threads/"+created.Thread.ID+"/cards", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cards: %d %s", rec.Code, rec.Body)
	}
	jobs := decodeAs[struct {
		Jobs []domain.Job `json:"jobs"`
	}](t, rec)
	if len(jobs.Jobs) != 1 || jobs.Jobs[0].Kind != domain.JobGenerate {
		t.Errorf("jobs = %+v", jobs)
	}
}

func TestChatErrors(t *testing.T) {
	e := newChatEnv(t, chatAnswer("not in the file at all"))
	for name, c := range map[string]struct {
		method, path, body string
		status             int
		code               string
	}{
		"unknown mention":   {"POST", "/api/v1/threads", `{"message":"q","mentions":["nowhere"]}`, 400, "bad_request"},
		"empty message":     {"POST", "/api/v1/threads", `{"message":""}`, 400, "bad_request"},
		"bad json":          {"POST", "/api/v1/threads", `{"message":`, 400, "bad_request"},
		"unknown field":     {"POST", "/api/v1/threads", `{"message":"q","stray":1}`, 400, "bad_request"},
		"unrouted model":    {"POST", "/api/v1/threads", `{"message":"q","provider":"p"}`, 400, "bad_request"},
		"web unavailable":   {"POST", "/api/v1/threads", `{"message":"q","web":true}`, 400, "bad_request"},
		"missing thread":    {"GET", "/api/v1/threads/nope", "", 404, "not_found"},
		"send to missing":   {"POST", "/api/v1/threads/nope/messages", `{"message":"q"}`, 404, "not_found"},
		"cards for missing": {"POST", "/api/v1/threads/nope/cards", "", 404, "not_found"},
	} {
		t.Run(name, func(t *testing.T) { wantError(t, e.do(c.method, c.path, c.body), c.status, c.code) })
	}

	// No verified claim: the quote above is not in the file.
	rec := e.do("POST", "/api/v1/threads", `{"message":"How does the upstream retry attempts policy work?"}`)
	v := e.answered(t, decodeAs[threadResp](t, rec).Thread.ID)
	if v.Messages[1].Claims[0].Status != domain.Inferred {
		t.Fatalf("%+v", v.Messages[1].Claims)
	}
	wantError(t, e.do("POST", "/api/v1/threads/"+v.Thread.ID+"/cards", ""), http.StatusConflict, "conflict")

	// A new question while one is pending is a conflict; the no-match answer
	// settles immediately so use the wait for it to be pending first.
	if got := e.do("POST", "/api/v1/threads/"+v.Thread.ID+"/messages", `{"message":"retry attempts again","web":true}`); got.Code != 400 {
		t.Errorf("web with no web provider: %d", got.Code)
	}
}

func TestChatRoutesAreAbsentWithoutAnApp(t *testing.T) {
	rec := get(newTestHandler(), "/api/v1/threads")
	wantError(t, rec, http.StatusNotFound, "not_found")
}

type downProv struct{ scripted }

func (d *downProv) Up(context.Context) error { return http.ErrServerClosed }

func TestChatSendWhilePendingIsConflict(t *testing.T) {
	e := newChatEnv(t, chatAnswer(chatQuote))
	// With the only chat provider down the job waits and the answer stays pending.
	provs := map[string]provider.Provider{"a": &downProv{scripted{spec: e.a.Estate.Providers["a"]}}}
	router := provider.NewRouter(provs, e.a.Estate.Routing)
	e.a.Chat = chat.New(chat.Options{Estate: e.a.Estate, Store: e.a.Store, Redactor: e.a.Redactor, Router: router,
		Queue: e.a.Queue, Generate: e.a.Generate})
	e.h = New(Deps{Version: "dev", Web: fstest.MapFS{}, App: e.a})
	rec := e.do("POST", "/api/v1/threads", `{"message":"How does the upstream retry attempts policy work?"}`)
	id := decodeAs[threadResp](t, rec).Thread.ID
	wantError(t, e.do("POST", "/api/v1/threads/"+id+"/messages", `{"message":"again"}`), http.StatusConflict, "conflict")
}
