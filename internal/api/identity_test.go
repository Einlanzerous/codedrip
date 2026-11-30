package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Einlanzerous/construct-server/pkg/cfaccess"

	"github.com/Einlanzerous/codedrip/internal/chat"
	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/review"
)

const (
	testAudience = "codedrip-test-aud"
	ownerEmail   = "owner@example.com"
	aliceEmail   = "alice@example.com"
)

// fakeVerifier stands in for cfaccess.Verifier; no test reaches Cloudflare.
// "person:<email>" is a valid person, "service:<name>" a valid service token,
// "expired" and anything else are refused the way cfaccess refuses them.
type fakeVerifier struct{ calls int }

func (f *fakeVerifier) VerifyAudience(_ context.Context, token string, auds ...string) (*cfaccess.Claims, error) {
	f.calls++
	if len(auds) != 1 || auds[0] != testAudience {
		return nil, cfaccess.ErrAudience
	}
	switch {
	case strings.HasPrefix(token, "person:"):
		return &cfaccess.Claims{Email: strings.TrimPrefix(token, "person:"), Kind: cfaccess.PrincipalPerson}, nil
	case strings.HasPrefix(token, "service:"):
		return &cfaccess.Claims{CommonName: strings.TrimPrefix(token, "service:"), Kind: cfaccess.PrincipalService}, nil
	case token == "expired":
		return nil, cfaccess.ErrExpired
	case token == "other-aud":
		return nil, cfaccess.ErrAudience
	}
	return nil, cfaccess.ErrSignature
}

type userEnv struct {
	*itemsEnv
	verifier *fakeVerifier
	logs     *bytes.Buffer
	card     domain.Item
}

// newUserEnv is the whole API over a synced estate with one approved card.
// withAccess adds an access section naming ownerEmail as an owner.
func newUserEnv(t *testing.T, withAccess bool) *userEnv {
	t.Helper()
	e := newItemsEnv(t)
	a := e.a
	a.Review = review.New(review.Config{Store: a.Store, Queue: a.Queue, Router: a.Router, Redactor: a.Redactor,
		Settings: domain.ReviewSettings{TargetRecall: 0.9, MaxNewPerDay: 8}, Loc: time.UTC})
	a.Chat = chat.New(chat.Options{Estate: a.Estate, Store: a.Store, Redactor: a.Redactor, Router: a.Router,
		Queue: a.Queue, Generate: a.Generate, Logger: a.Logger})
	a.Estate.Raw = "estate: home\naccess:\n  owners: [owner@example.com]\n"
	if withAccess {
		a.Estate.Access = &domain.AccessSettings{TeamDomain: "codedrip-test.cloudflareaccess.com",
			Audience: testAudience, Owners: []string{ownerEmail}}
	}
	logs := &bytes.Buffer{}
	a.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	v := &fakeVerifier{}
	e.h = New(Deps{Version: "dev", Web: fstest.MapFS{}, App: a, Verifier: v})

	now := time.Now().UTC().Add(-time.Hour)
	card := domain.Item{Type: domain.TypeCard, Kind: domain.KindRecall, State: domain.StateApproved,
		Service: "Svc", Domain: "Data", Concept: "Retry budget", Prompt: "How many attempts?", Answer: "Three.",
		Excerpt:   domain.Excerpt{SourceID: "svc", Path: "main.go", SHA: strings.Repeat("a", 40), BlobSHA: "b", Text: "x", Quote: "x"},
		WrittenBy: "w/wm", CheckedBy: "c/cm", CreatedAt: now, ApprovedAt: &now}
	if err := a.Store.CreateItem(context.Background(), &card); err != nil {
		t.Fatal(err)
	}
	return &userEnv{itemsEnv: e, verifier: v, logs: logs, card: card}
}

// as sends a request carrying the given assertion; "" sends none.
func (e *userEnv) as(assertion, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if assertion != "" {
		r.Header.Set(AssertionHeader, assertion)
	}
	e.h.ServeHTTP(rec, r)
	return rec
}

func meOf(t *testing.T, rec *httptest.ResponseRecorder) User {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("/me %d %s", rec.Code, rec.Body)
	}
	var u User
	if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestNoAssertionIsTheLocalOwner(t *testing.T) {
	for _, withAccess := range []bool{false, true} {
		e := newUserEnv(t, withAccess)
		want := User{ID: domain.LocalUserID, Owner: true, Via: ViaLocal}
		if got := meOf(t, e.as("", "GET", "/api/v1/me", "")); got != want {
			t.Errorf("access %v: me = %+v, want %+v", withAccess, got, want)
		}
		if rec := e.as("", "GET", "/api/v1/triage", ""); rec.Code != http.StatusOK {
			t.Errorf("access %v: the local owner is refused triage: %d", withAccess, rec.Code)
		}
		if e.verifier.calls != 0 {
			t.Errorf("access %v: no assertion must not reach the verifier", withAccess)
		}
	}
}

func TestAssertionWithoutAccessSectionIsIgnored(t *testing.T) {
	e := newUserEnv(t, false)
	for range 2 {
		if got := meOf(t, e.as("person:"+aliceEmail, "GET", "/api/v1/me", "")); got.ID != domain.LocalUserID || !got.Owner || got.Via != ViaLocal {
			t.Errorf("me = %+v", got)
		}
	}
	if e.verifier.calls != 0 {
		t.Error("with no access section there is nothing to verify against")
	}
	if n := strings.Count(e.logs.String(), "no access section"); n != 1 {
		t.Errorf("warning logged %d times, want once:\n%s", n, e.logs)
	}
}

func TestOwnerThroughAccessIsTheLocalLearner(t *testing.T) {
	e := newUserEnv(t, true)
	got := meOf(t, e.as("person: Owner@Example.COM ", "GET", "/api/v1/me", ""))
	if want := (User{ID: domain.LocalUserID, Email: ownerEmail, Owner: true, Via: ViaAccess}); got != want {
		t.Fatalf("me = %+v, want %+v", got, want)
	}
	// A rating on the LAN path is the history the owner sees through Access.
	if rec := e.as("", "POST", "/api/v1/review/"+e.card.ID+"/rate", `{"rating":"easy"}`); rec.Code != 200 {
		t.Fatalf("rate %d %s", rec.Code, rec.Body)
	}
	rec := e.as("person:"+ownerEmail, "GET", "/api/v1/stats", "")
	var st review.Stats
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || st.Grid[0].Cells[3] == nil {
		t.Errorf("the owner through Access does not see the local review: %d %s", rec.Code, rec.Body)
	}
}

func TestTwoUsersOverHTTP(t *testing.T) {
	e := newUserEnv(t, true)
	alice := "person:" + aliceEmail
	if got := meOf(t, e.as(alice, "GET", "/api/v1/me", "")); got != (User{ID: aliceEmail, Email: aliceEmail, Via: ViaAccess}) {
		t.Fatalf("me = %+v", got)
	}
	if rec := e.as("", "POST", "/api/v1/review/"+e.card.ID+"/rate", `{"rating":"easy"}`); rec.Code != 200 {
		t.Fatalf("rate %d %s", rec.Code, rec.Body)
	}
	var q struct {
		Items []review.ReviewCard `json:"items"`
	}
	_ = json.Unmarshal(e.as(alice, "GET", "/api/v1/review/queue", "").Body.Bytes(), &q)
	if len(q.Items) != 1 || !q.Items[0].New {
		t.Fatalf("alice's queue = %+v", q.Items)
	}
	rec := e.as(alice, "POST", "/api/v1/review/"+e.card.ID+"/rate", `{"rating":"again"}`)
	var rated struct {
		Schedule domain.Schedule `json:"schedule"`
		Review   domain.Review   `json:"review"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rated)
	if rec.Code != 200 || rated.Schedule.UserID != aliceEmail || rated.Review.UserID != aliceEmail {
		t.Fatalf("alice's rate %d %s", rec.Code, rec.Body)
	}
	mine, _ := e.a.Store.ListSchedules(context.Background(), domain.LocalUserID)
	if len(mine) != 1 || mine[0].Due.Equal(rated.Schedule.Due) {
		t.Errorf("schedules not independent: mine %+v, alice %+v", mine, rated.Schedule)
	}
}

func TestBadAssertionIsRefusedNeverLocal(t *testing.T) {
	e := newUserEnv(t, true)
	for _, tok := range []string{"expired", "other-aud", "garbage", strings.Repeat("x", maxAssertionBytes+1)} {
		for _, target := range []string{"/api/v1/me", "/api/v1/triage", "/api/v1/review/queue", "/api/nope"} {
			wantError(t, e.as(tok, "GET", target, ""), http.StatusUnauthorized, "unauthorized")
		}
	}
	// Two assertions: something between the edge and here added one.
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.Header.Add(AssertionHeader, "person:"+ownerEmail)
	r.Header.Add(AssertionHeader, "person:"+aliceEmail)
	e.h.ServeHTTP(rec, r)
	wantError(t, rec, http.StatusUnauthorized, "unauthorized")
	// /healthz stays outside identity.
	if rec := e.as("garbage", "GET", "/healthz", ""); rec.Code != 200 {
		t.Errorf("healthz %d", rec.Code)
	}
}

func TestServiceTokenIsForbidden(t *testing.T) {
	e := newUserEnv(t, true)
	wantError(t, e.as("service:ci-bot", "GET", "/api/v1/me", ""), http.StatusForbidden, "forbidden")
	wantError(t, e.as("person:not-an-address", "GET", "/api/v1/me", ""), http.StatusForbidden, "forbidden")
	wantError(t, e.as("person:Kelly@example.com", "GET", "/api/v1/me", ""), http.StatusForbidden, "forbidden")
}

func TestNonOwnerIsRefusedOwnerRoutes(t *testing.T) {
	e := newUserEnv(t, true)
	alice := "person:" + aliceEmail
	th := e.as(alice, "POST", "/api/v1/threads", `{"message":"how do retries work"}`)
	if th.Code != http.StatusAccepted {
		t.Fatalf("alice may chat: %d %s", th.Code, th.Body)
	}
	var tv struct {
		Thread domain.Thread `json:"thread"`
	}
	_ = json.Unmarshal(th.Body.Bytes(), &tv)
	id := e.card.ID
	ownerOnly := []struct{ method, target, body string }{
		{"GET", "/api/v1/triage", ""},
		{"POST", "/api/v1/items/" + id + "/approve", ""},
		{"POST", "/api/v1/items/" + id + "/reject", ""},
		{"PATCH", "/api/v1/items/" + id, `{"concept":"x"}`},
		{"POST", "/api/v1/items/" + id + "/regenerate", ""},
		{"POST", "/api/v1/items/" + id + "/reverify", ""},
		{"POST", "/api/v1/items/" + id + "/flag", `{"reason":"x"}`},
		{"POST", "/api/v1/propose", `{}`},
		{"POST", "/api/v1/sources/sync", ""},
		{"POST", "/api/v1/threads/" + tv.Thread.ID + "/cards", ""},
		{"GET", "/api/v1/jobs", ""},
	}
	for _, r := range ownerOnly {
		t.Run(r.method+" "+r.target, func(t *testing.T) {
			wantError(t, e.as(alice, r.method, r.target, r.body), http.StatusForbidden, "forbidden")
		})
	}
	if it, _ := e.a.Store.GetItem(context.Background(), id); it.State != domain.StateApproved || it.Concept != "Retry budget" {
		t.Errorf("a refused route changed the card: %+v", it)
	}
	shared := []string{"/api/v1/me", "/api/v1/estate", "/api/v1/today", "/api/v1/stats", "/api/v1/concepts",
		"/api/v1/facts", "/api/v1/review/queue", "/api/v1/threads", "/api/v1/threads/" + tv.Thread.ID, "/api/v1/items/" + id}
	for _, target := range shared {
		if rec := e.as(alice, "GET", target, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d %s", target, rec.Code, rec.Body)
		}
	}
	// The owner's thread is a 404 to alice, and hers is a 404 to the owner.
	wantError(t, e.as("", "GET", "/api/v1/threads/"+tv.Thread.ID, ""), http.StatusNotFound, "not_found")
}

func TestNonOwnerSeesNoOwnerDetails(t *testing.T) {
	e := newUserEnv(t, true)
	est := decode(t, e.as("person:"+aliceEmail, "GET", "/api/v1/estate", ""))
	if _, ok := est["config_yaml"]; ok {
		t.Error("config_yaml shown to a non-owner")
	}
	if _, ok := est["config_path"]; ok {
		t.Error("config_path shown to a non-owner")
	}
	if own := decode(t, e.as("person:"+ownerEmail, "GET", "/api/v1/estate", "")); own["config_yaml"] == nil || own["config_path"] == nil {
		t.Errorf("the owner should see the config: %v", own)
	}
	ctx := context.Background()
	prop := e.card
	prop.ID, prop.State, prop.ApprovedAt = "", domain.StateProposed, nil
	if err := e.a.Store.CreateItem(ctx, &prop); err != nil {
		t.Fatal(err)
	}
	var td review.Today
	_ = json.Unmarshal(e.as("person:"+aliceEmail, "GET", "/api/v1/today", "").Body.Bytes(), &td)
	if td.Triage != (review.TriageCounts{}) {
		t.Errorf("a non-owner sees triage counts %+v", td.Triage)
	}
	_ = json.Unmarshal(e.as("", "GET", "/api/v1/today", "").Body.Bytes(), &td)
	if td.Triage.Proposed != 1 {
		t.Errorf("the owner's triage = %+v", td.Triage)
	}
}

func TestLearnPerUserOverHTTP(t *testing.T) {
	e := newUserEnv(t, true)
	ctx := context.Background()
	fact := e.card
	fact.ID, fact.Type, fact.Kind = "", domain.TypeFact, ""
	if err := e.a.Store.CreateItem(ctx, &fact); err != nil {
		t.Fatal(err)
	}
	e.stop() // keep the learn job queued, so the second user sees it open
	rec := e.as("", "POST", "/api/v1/facts/"+fact.ID+"/learn", "")
	if rec.Code != http.StatusAccepted || decode(t, rec)["job"] == nil {
		t.Fatalf("first learn %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.as("", "POST", "/api/v1/facts/"+fact.ID+"/learn", ""), http.StatusConflict, "conflict")
	rec = e.as("person:"+aliceEmail, "POST", "/api/v1/facts/"+fact.ID+"/learn", "")
	if rec.Code != http.StatusOK || decode(t, rec)["job"] != nil {
		t.Fatalf("alice's learn %d %s", rec.Code, rec.Body)
	}
	jobs, _ := e.a.Store.ListJobs(ctx, nil, 0)
	if len(jobs) != 1 {
		t.Errorf("%d jobs, want one proposal for two learners", len(jobs))
	}
	var facts struct {
		Items []struct {
			Learned bool `json:"learned"`
		} `json:"items"`
	}
	_ = json.Unmarshal(e.as("person:bob@example.com", "GET", "/api/v1/facts", "").Body.Bytes(), &facts)
	if len(facts.Items) != 1 || facts.Items[0].Learned {
		t.Errorf("bob's facts = %+v", facts.Items)
	}
}
