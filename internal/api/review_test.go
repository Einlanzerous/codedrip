package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/review"
	"github.com/Einlanzerous/codedrip/internal/store"
)

var reviewNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type reviewEnv struct {
	h  http.Handler
	st *store.Store
}

func newReviewEnv(t *testing.T) *reviewEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	src := domain.Source{ID: "int", Kind: "git", Service: "Svc", Sensitivity: domain.Internal}
	if err := st.UpsertSource(ctx, &src); err != nil {
		t.Fatal(err)
	}
	svc := review.New(review.Config{
		Store: st, Queue: queue.New(st, queue.Options{}), Redactor: redact.New(domain.RedactionSettings{}),
		Settings: domain.ReviewSettings{TargetRecall: 0.9, MaxNewPerDay: 8}, Loc: time.UTC,
		Now: func() time.Time { return reviewNow },
	})
	return &reviewEnv{h: New(Deps{Version: "dev", Web: fstest.MapFS{}, Store: st, Review: svc}), st: st}
}

func (e *reviewEnv) item(t *testing.T, id string, typ domain.ItemType, state domain.ItemState, concept string) {
	t.Helper()
	it := domain.Item{
		ID: id, Type: typ, State: state, Service: "Svc", Domain: "Data", Concept: concept,
		Prompt: "Which port?", Answer: "8080",
		Excerpt:   domain.Excerpt{SourceID: "int", Path: "a.go", SHA: "s", BlobSHA: "b"},
		WrittenBy: "g/m", CreatedAt: reviewNow, ApprovedAt: &reviewNow,
	}
	if err := e.st.CreateItem(context.Background(), &it); err != nil {
		t.Fatal(err)
	}
}

func post(h http.Handler, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
	return rec
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var env errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != code || env.Error.Message == "" {
		t.Fatalf("error body = %s (want code %q)", rec.Body, code)
	}
}

func TestReviewQueueRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "")
	e.item(t, "b", domain.TypeCard, domain.StateStale, "")
	e.item(t, "f", domain.TypeFact, domain.StateApproved, "")
	rec := do(e.h, "GET", "/api/v1/review/queue")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	items := m["items"].([]any)
	if m["total"] != float64(1) || len(items) != 1 {
		t.Fatalf("queue = %v", m)
	}
	c := items[0].(map[string]any)
	if c["new"] != true || c["schedule"] != nil || c["item"].(map[string]any)["id"] != "a" {
		t.Errorf("card = %v", c)
	}
	iv := c["intervals"].(map[string]any)
	if iv["again"] != "1 min" || iv["good"] != "10 min" {
		t.Errorf("intervals = %v", iv)
	}
	h := c["history"].(map[string]any)
	if h["reviews"] != float64(0) || h["last_rating"] != nil {
		t.Errorf("history = %v", h)
	}
}

func TestReviewRateRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "")
	rec := post(e.h, "/api/v1/review/a/rate", `{"rating":"good","answer":"8080","suggested":"hard"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	sch, rev := m["schedule"].(map[string]any), m["review"].(map[string]any)
	if sch["card_id"] != "a" || sch["fsrs_state"] != float64(1) || sch["reps"] != float64(1) {
		t.Errorf("schedule = %v", sch)
	}
	if rev["rating"] != "good" || rev["suggested"] != "hard" || rev["answer"] != "8080" {
		t.Errorf("review = %v", rev)
	}
	// The card is learning now: it leaves the queue until it is due again.
	if m := decode(t, do(e.h, "GET", "/api/v1/review/queue")); m["total"] != float64(0) {
		t.Errorf("queue after rating = %v", m)
	}
}

func TestReviewRateErrors(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "")
	e.item(t, "stale", domain.TypeCard, domain.StateStale, "")
	e.item(t, "flagged", domain.TypeCard, domain.StateFlagged, "")
	wantError(t, post(e.h, "/api/v1/review/stale/rate", `{"rating":"good"}`), 409, "conflict")
	wantError(t, post(e.h, "/api/v1/review/flagged/rate", `{"rating":"good"}`), 409, "conflict")
	wantError(t, post(e.h, "/api/v1/review/nope/rate", `{"rating":"good"}`), 404, "not_found")
	wantError(t, post(e.h, "/api/v1/review/a/rate", `{"rating":"meh"}`), 400, "bad_request")
	wantError(t, post(e.h, "/api/v1/review/a/rate", `{}`), 400, "bad_request")
	wantError(t, post(e.h, "/api/v1/review/a/rate", `{"rating":"good","suggested":"meh"}`), 400, "bad_request")
	wantError(t, post(e.h, "/api/v1/review/a/rate", `not json`), 400, "bad_request")
	if rs, _ := e.st.ListAllReviews(context.Background()); len(rs) != 0 {
		t.Errorf("a refused rating was recorded: %+v", rs)
	}
}

func TestReviewSuggestRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "")
	e.item(t, "stale", domain.TypeCard, domain.StateStale, "")
	rec := post(e.h, "/api/v1/review/a/suggest", `{"answer":"8080"}`)
	if rec.Code != 202 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	job := decode(t, rec)["job"].(map[string]any)
	if job["kind"] != "grade" || job["state"] != "queued" || job["sensitivity"] != "internal" {
		t.Errorf("job = %v", job)
	}
	wantError(t, post(e.h, "/api/v1/review/stale/suggest", `{"answer":"x"}`), 409, "conflict")
	wantError(t, post(e.h, "/api/v1/review/nope/suggest", `{"answer":"x"}`), 404, "not_found")
	if s, _ := e.st.ListSchedules(context.Background()); len(s) != 0 {
		t.Error("suggesting created a schedule")
	}
}

func TestFlagRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "")
	e.item(t, "p", domain.TypeCard, domain.StateProposed, "")
	rec := post(e.h, "/api/v1/items/a/flag", `{"reason":"the port is wrong"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	if m["state"] != "flagged" || m["flag_reason"] != "the port is wrong" {
		t.Errorf("item = %v", m)
	}
	wantError(t, post(e.h, "/api/v1/items/a/flag", `{"reason":"again"}`), 409, "conflict")
	wantError(t, post(e.h, "/api/v1/items/p/flag", `{"reason":"x"}`), 409, "conflict")
	wantError(t, post(e.h, "/api/v1/items/nope/flag", `{"reason":"x"}`), 404, "not_found")
	if m := decode(t, do(e.h, "GET", "/api/v1/review/queue")); m["total"] != float64(0) {
		t.Errorf("a flagged card is still in the queue: %v", m)
	}
}

func TestStatsRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "Ports")
	e.item(t, "b", domain.TypeCard, domain.StateStale, "Stale one")
	post(e.h, "/api/v1/review/a/rate", `{"rating":"good"}`)
	rec := do(e.h, "GET", "/api/v1/stats")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	if m["recall_30d"] != nil || m["target_recall"] != 0.9 || m["concepts"] != float64(1) || m["services"] != float64(1) || m["stale"] != float64(1) {
		t.Errorf("stats = %v", m)
	}
	if d := m["due"].(map[string]any); d["total"] != float64(0) {
		t.Errorf("due = %v", d)
	}
	if len(m["domains"].([]any)) != 5 {
		t.Errorf("domains = %v", m["domains"])
	}
	grid := m["grid"].([]any)
	row := grid[0].(map[string]any)
	cells := row["cells"].([]any)
	if row["service"] != "Svc" || len(cells) != 5 || cells[3] == nil || cells[0] != nil {
		t.Errorf("grid = %v", grid)
	}
	for _, k := range []string{"drift", "authorship", "gaps"} {
		if arr, ok := m[k].([]any); !ok || len(arr) > 1 {
			t.Errorf("%s = %v", k, m[k])
		}
	}
}

func TestTodayRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "f1", domain.TypeFact, domain.StateApproved, "")
	e.item(t, "c1", domain.TypeCard, domain.StateApproved, "")
	e.item(t, "c2", domain.TypeCard, domain.StateProposed, "")
	rec := do(e.h, "GET", "/api/v1/today")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	if m["date"] != "2026-11-29" || m["fact_count"] != float64(1) || m["recall_30d"] != nil {
		t.Errorf("today = %v", m)
	}
	due := m["due"].(map[string]any)
	if due["total"] != float64(1) || due["new"] != float64(1) || due["minutes"] != float64(1) || len(due["focus"].([]any)) != 1 {
		t.Errorf("due = %v", due)
	}
	if tri := m["triage"].(map[string]any); tri["proposed"] != float64(1) || tri["stale"] != float64(0) || tri["flagged"] != float64(0) {
		t.Errorf("triage = %v", tri)
	}
	svcs := m["services"].([]any)[0].(map[string]any)
	if svcs["name"] != "Svc" || svcs["count"] != float64(1) {
		t.Errorf("services = %v", m["services"])
	}
	for _, k := range []string{"recent", "fading"} {
		if arr, ok := m[k].([]any); !ok || len(arr) != 0 {
			t.Errorf("%s = %v", k, m[k])
		}
	}
}

func TestConceptsRoute(t *testing.T) {
	e := newReviewEnv(t)
	e.item(t, "a", domain.TypeCard, domain.StateApproved, "Ports")
	e.item(t, "b", domain.TypeCard, domain.StateApproved, "Ports")
	e.item(t, "c", domain.TypeCard, domain.StateApproved, "")
	post(e.h, "/api/v1/review/a/rate", `{"rating":"easy"}`)
	m := decode(t, do(e.h, "GET", "/api/v1/concepts"))
	items := m["items"].([]any)
	if m["total"] != float64(1) || len(items) != 1 {
		t.Fatalf("concepts = %v", m)
	}
	c := items[0].(map[string]any)
	if c["concept"] != "Ports" || c["service"] != "Svc" || c["domain"] != "Data" || c["cards"] != float64(2) || c["recall"] == nil {
		t.Errorf("concept = %v", c)
	}
}

func TestReviewRoutesAbsentWithoutAService(t *testing.T) {
	h := New(Deps{Version: "dev", Web: fstest.MapFS{}})
	if rec := do(h, "GET", "/api/v1/stats"); rec.Code != 404 {
		t.Errorf("status %d", rec.Code)
	}
}
