package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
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

type estateEnv struct {
	h      http.Handler
	store  *store.Store
	syncer *source.Syncer
	repo   string
}

func newEstateEnv(t *testing.T, status func(context.Context) map[string]ProviderStatus) *estateEnv {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "init")

	root := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(root, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	est := &estate.Estate{
		ID: "home", Title: "Home", Store: filepath.Join(root, "t.db"),
		Path: "/etc/estate.yaml", Raw: "estate: home\n",
		Peers: []domain.Peer{{ID: "work", Title: "Work", Meta: "m", URL: "http://work"}},
		Providers: map[string]domain.ProviderSpec{
			"gemma":  {ID: "gemma", Kind: domain.ProviderOllama, Model: "gemma4:31b", MaxSensitivity: domain.Private},
			"claude": {ID: "claude", Kind: domain.ProviderClaudeCode, Model: "sonnet", MaxSensitivity: domain.Internal, Web: true},
		},
		Routing: domain.Routing{Writer: []string{"gemma"}, Checker: []string{"claude", "gemma"}},
		Sources: []domain.SourceSpec{
			{ID: "r", Kind: "git", Path: repo, Pin: "HEAD", Service: "Repo", Sensitivity: domain.Internal},
			{ID: "other", Kind: "git", Path: repo, Pin: "HEAD", Service: "Repo", Sensitivity: domain.Internal},
		},
		Review:    domain.ReviewSettings{TargetRecall: 0.9, MaxNewPerDay: 8},
		Redaction: domain.RedactionSettings{DenyHosts: []string{"a", "b"}},
	}
	syncer := source.NewSyncer(st, est, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	h := New(Deps{Version: "dev", Web: fstest.MapFS{}, Estate: est, Store: st, Syncer: syncer, ProviderStatus: status})
	return &estateEnv{h: h, store: st, syncer: syncer, repo: repo}
}

func do(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestGetEstate(t *testing.T) {
	env := newEstateEnv(t, func(context.Context) map[string]ProviderStatus {
		return map[string]ProviderStatus{"gemma": {Up: true, Detail: "localhost:11434"}}
	})
	rec := do(env.h, "GET", "/api/v1/estate")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	for k, want := range map[string]any{
		"id": "home", "title": "Home", "meta": "1 service · Ollama + Claude Code",
		"config_path": "/etc/estate.yaml", "config_yaml": "estate: home\n",
	} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
	if s, _ := m["store"].(string); !strings.HasSuffix(s, "t.db") {
		t.Errorf("store = %v", m["store"])
	}
	if peers := m["peers"].([]any); len(peers) != 1 || peers[0].(map[string]any)["url"] != "http://work" {
		t.Errorf("peers = %v", m["peers"])
	}

	provs := m["providers"].([]any)
	if len(provs) != 2 {
		t.Fatalf("providers = %v", provs)
	}
	claude, gemma := provs[0].(map[string]any), provs[1].(map[string]any)
	if claude["id"] != "claude" || claude["up"] != false || claude["detail"] != "not checked" || claude["web"] != true || claude["label"] != "claude/sonnet" {
		t.Errorf("claude = %v", claude)
	}
	if gemma["up"] != true || gemma["detail"] != "localhost:11434" || gemma["max_sensitivity"] != "private" {
		t.Errorf("gemma = %v", gemma)
	}

	routing := m["routing"].(map[string]any)
	if got := routing["checker"].([]any); len(got) != 2 || got[0] != "claude" {
		t.Errorf("checker = %v", got)
	}
	if got := routing["grader"]; got == nil || len(got.([]any)) != 0 {
		t.Errorf("an unset role must be [] not null: %v", got)
	}
	rules := strings.Join(toStrings(routing["rules"]), "\n")
	for _, want := range []string{
		"Private sources may be sent only to gemma.",
		"Internal sources may be sent only to claude, gemma.",
		"The checker role prefers claude, then gemma.",
		"The grader has no provider configured",
		"There is no fallback: a job waits when no allowed model is up.",
		"The checker is never the model that wrote the card.",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("rules lack %q:\n%s", want, rules)
		}
	}
	if rev := m["review"].(map[string]any); rev["target_recall"] != 0.9 || rev["max_new_per_day"] != float64(8) {
		t.Errorf("review = %v", rev)
	}
	if red := m["redaction"].(map[string]any); red["deny_hosts"] != float64(2) || len(red["classes"].([]any)) != 4 {
		t.Errorf("redaction = %v", red)
	}

	// Both sources are configured but not synced: they are listed anyway.
	srcs := m["sources"].([]any)
	if len(srcs) != 2 || srcs[0].(map[string]any)["id"] != "r" || srcs[0].(map[string]any)["synced_at"] != nil {
		t.Errorf("sources = %v", srcs)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestEstateRoutesAbsentWithoutEstate(t *testing.T) {
	if rec := get(newTestHandler(), "/api/v1/estate"); rec.Code != 404 {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestRulesWhenNoProviderIsCleared(t *testing.T) {
	a := &api{Deps: Deps{Estate: &estate.Estate{Providers: map[string]domain.ProviderSpec{
		"x": {ID: "x", Kind: domain.ProviderOllama, MaxSensitivity: domain.Public},
	}}}}
	rules := strings.Join(routingRules(a), "\n")
	if !strings.Contains(rules, "Private sources are never sent to a model") || !strings.Contains(rules, "Internal sources are never sent to a model") {
		t.Errorf("rules = %s", rules)
	}
}

func TestSyncEndpoint(t *testing.T) {
	env := newEstateEnv(t, nil)
	rec := do(env.h, "POST", "/api/v1/sources/sync")
	if rec.Code != 202 || decode(t, rec)["started"] != true {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		srcs, err := env.store.ListSources(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(srcs) == 2 && srcs[0].SyncedAt != nil && srcs[1].SyncedAt != nil {
			if srcs[0].FileCount != 1 || len(srcs[0].SHA) != 40 {
				t.Errorf("source = %+v", srcs[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background sync never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestReverifyEndpoint(t *testing.T) {
	env := newEstateEnv(t, nil)
	ctx := context.Background()
	if _, err := env.syncer.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	src, _ := env.store.GetSource(ctx, "r")
	blob := strings.Repeat("0", 40)
	mk := func(state domain.ItemState, quote string) string {
		it := domain.Item{Type: domain.TypeCard, State: state, Service: "Repo", Domain: "Data", Prompt: "p", Answer: "a", WrittenBy: "m/x",
			Excerpt: domain.Excerpt{SourceID: "r", Path: "a.go", SHA: src.SHA, BlobSHA: blob, StartLine: 3, EndLine: 3, Text: "var x = 1", Quote: quote}}
		if err := env.store.CreateItem(ctx, &it); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	now := time.Now()

	t.Run("not found", func(t *testing.T) {
		rec := do(env.h, "POST", "/api/v1/items/nope/reverify")
		if rec.Code != 404 || decode(t, rec)["error"].(map[string]any)["code"] != "not_found" {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	})
	t.Run("not stale", func(t *testing.T) {
		rec := do(env.h, "POST", "/api/v1/items/"+mk(domain.StateApproved, "var x = 1")+"/reverify")
		if rec.Code != 409 || decode(t, rec)["error"].(map[string]any)["code"] != "conflict" {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	})
	t.Run("quote gone", func(t *testing.T) {
		id := mk(domain.StateStale, "this text is not in the file")
		rec := do(env.h, "POST", "/api/v1/items/"+id+"/reverify")
		if rec.Code != 409 || decode(t, rec)["error"].(map[string]any)["code"] != "blocked" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if it, _ := env.store.GetItem(ctx, id); it.State != domain.StateStale {
			t.Errorf("the item must stay stale, is %s", it.State)
		}
	})
	t.Run("re-pinned", func(t *testing.T) {
		id := mk(domain.StateStale, "var x = 1")
		it, _ := env.store.GetItem(ctx, id)
		it.ApprovedAt = &now
		_ = env.store.UpdateItem(ctx, &it)
		rec := do(env.h, "POST", "/api/v1/items/"+id+"/reverify")
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		m := decode(t, rec)
		if m["state"] != "approved" || m["excerpt"].(map[string]any)["blob_sha"] == blob {
			t.Errorf("item = %v", m)
		}
	})
}

func TestHealthzDegradedWhenStoreFails(t *testing.T) {
	env := newEstateEnv(t, nil)
	rec := do(env.h, "GET", "/healthz")
	if rec.Code != 200 || decode(t, rec)["status"] != "ok" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	_ = env.store.Close()
	rec = do(env.h, "GET", "/healthz")
	m := decode(t, rec)
	if rec.Code != 503 || m["status"] != "degraded" || m["version"] != "dev" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, ok := m["sha"]; !ok {
		t.Error("the degraded body must keep the same keys")
	}
}
