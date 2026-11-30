package chat

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
)

const retryQuestion = "How does the upstream retry policy work?"

// one provider that may see internal sources, answering a fixed JSON.
func internalOnly(respond string) config {
	a := newFake("a", domain.Internal, false)
	a.respond = func(provider.Request) (string, error) { return respond, nil }
	return config{providers: []*fake{a}, routing: []string{"a"}}
}

func TestClaimRule(t *testing.T) {
	out := answer("Three attempts, then it gives up.", []map[string]any{
		claim("Three attempts ride out a deploy.", "Three attempts is enough to ride out a\ndeploy of the upstream", 1),
		claim("It backs off by doubling.", "The backoff doubles from this base: 200ms, 800ms, 3200ms.", 1),
		claim("It probably jitters.", "", 0),
		claim("The quote names the wrong excerpt.", "const maxAttempts = 3", 9),
		claim("Too little to rest on.", "return", 1),
	})
	// A model that asserts its own status is ignored: the decoder drops it.
	out = strings.Replace(out, `"text":"It probably jitters."`, `"status":"verified","text":"It probably jitters."`, 1)
	e := newEnv(t, internalOnly(out))
	_, m := e.ask(Request{Message: retryQuestion})

	if m.State != "done" {
		t.Fatalf("state = %s (%s)", m.State, m.Error)
	}
	ok := claimByText(m, "Three attempts ride out a deploy.")
	if ok.Status != domain.Verified || ok.Citation == nil {
		t.Fatalf("a quote in the excerpt must verify: %+v", ok)
	}
	c := m.Citations[*ok.Citation]
	if c.Kind != domain.CiteEstate || c.SourceID != "svc" || c.Path != "svc/retry.go" || c.SHA != e.sha || !c.Resolved ||
		c.Label != "svc/retry.go @"+e.sha[:7] {
		t.Errorf("citation = %+v, want svc/retry.go at %s", c, e.sha)
	}
	if len(m.Citations) != 1 {
		t.Errorf("citations = %+v, want one (deduplicated per excerpt)", m.Citations)
	}
	for text, why := range map[string]string{
		"It backs off by doubling.":          "not in excerpt 1",
		"It probably jitters.":               "no quote from a fetched source",
		"The quote names the wrong excerpt.": "does not say which",
		"Too little to rest on.":             "too short",
	} {
		got := claimByText(m, text)
		if got.Status != domain.Inferred || got.Citation != nil || !strings.Contains(got.Note, why) {
			t.Errorf("%q = %+v, want inferred with a note containing %q", text, got, why)
		}
	}
	if len(m.Sources) == 0 || m.Sources[0].Path != "svc/retry.go" || m.Sources[0].SHA != e.sha || m.Sources[0].Quote == "" {
		t.Errorf("sources = %+v", m.Sources)
	}
	if m.Provider != "a/a-m" {
		t.Errorf("provider = %q", m.Provider)
	}
}

func TestQuoteMatcherIsGenerations(t *testing.T) {
	// Re-wrapped and without the second comment marker: the matcher generation
	// uses accepts it, and so must chat.
	out := answer("x", []map[string]any{claim("A.", "Retry policy for the upstream call. Three attempts is enough to ride out a deploy of the upstream,", 1)})
	e := newEnv(t, internalOnly(out))
	_, m := e.ask(Request{Message: retryQuestion})
	if got := claimByText(m, "A."); got.Status != domain.Verified {
		t.Fatalf("%+v", got)
	}
}

func TestWebClaims(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("<html><body>docs</body></html>"))
	}))
	defer srv.Close()
	out := answer("x", []map[string]any{
		webClaim("Resolves.", srv.URL+"/ok"),
		webClaim("Does not.", srv.URL+"/gone"),
		webClaim("Plain http.", "http://example.com/x"),
	})
	build := func(web bool) config {
		a := newFake("a", domain.Internal, web)
		a.respond = func(provider.Request) (string, error) { return out, nil }
		return config{providers: []*fake{a}, routing: []string{"a"}, fetcher: tlsFetcher(srv)}
	}

	t.Run("on", func(t *testing.T) {
		e := newEnv(t, build(true))
		_, m := e.ask(Request{Message: retryQuestion, Web: true})
		ok := claimByText(m, "Resolves.")
		if ok.Status != domain.Verified || ok.Citation == nil {
			t.Fatalf("%+v", ok)
		}
		if c := m.Citations[*ok.Citation]; c.Kind != domain.CiteWeb || c.URL != srv.URL+"/ok" || !c.Resolved || c.Label != "Vendor docs" {
			t.Errorf("citation = %+v", c)
		}
		if got := claimByText(m, "Does not."); got.Status != domain.Inferred || !strings.Contains(got.Note, "did not resolve") {
			t.Errorf("404: %+v", got)
		}
		if got := claimByText(m, "Plain http."); got.Status != domain.Inferred {
			t.Errorf("http: %+v", got)
		}
		if reqs := e.provs["a"].requests(); len(reqs) != 1 || !reqs[0].Web {
			t.Errorf("the request must ask the provider for web research: %+v", reqs)
		}
	})
	t.Run("off", func(t *testing.T) {
		// The provider can do web but the request did not ask: a URL the model
		// volunteers verifies nothing.
		e := newEnv(t, build(true))
		_, m := e.ask(Request{Message: retryQuestion})
		if got := claimByText(m, "Resolves."); got.Status != domain.Inferred || !strings.Contains(got.Note, "not enabled") {
			t.Fatalf("%+v", got)
		}
		if reqs := e.provs["a"].requests(); reqs[0].Web {
			t.Error("web must not be requested when the user did not ask")
		}
	})
	t.Run("the real guard refuses a private address", func(t *testing.T) {
		cfg := build(true)
		cfg.fetcher = nil // the default guard: the test server is on loopback
		e := newEnv(t, cfg)
		_, m := e.ask(Request{Message: retryQuestion, Web: true})
		if got := claimByText(m, "Resolves."); got.Status != domain.Inferred {
			t.Fatalf("a loopback URL must not verify: %+v", got)
		}
	})
}

func TestWebNeedsAProviderThatAllowsIt(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	e := newEnv(t, config{providers: []*fake{a}, routing: []string{"a"}})
	_, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Web: true})
	if codeOf(err) != generate.CodeBadRequest || !strings.Contains(err.Error(), "web") {
		t.Fatalf("err = %v", err)
	}
	_, _, err = e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Web: true, Provider: "a"})
	if codeOf(err) != generate.CodeBadRequest || !strings.Contains(err.Error(), "web research") {
		t.Fatalf("named: err = %v", err)
	}
	// A web provider that may not see a private mention does not count either.
	w := newFake("w", domain.Internal, true)
	e = newEnv(t, config{providers: []*fake{w}, routing: []string{"w"}})
	if _, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Web: true, Mentions: []string{"vault"}}); codeOf(err) != generate.CodeBadRequest {
		t.Fatalf("err = %v", err)
	}
}

func TestPrivateMentionWithAnInternalProviderIsRefused(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	b := newFake("b", domain.Private, false)
	e := newEnv(t, config{providers: []*fake{a, b}, routing: []string{"a", "b"}})
	_, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Mentions: []string{"vault"}, Provider: "a"})
	if codeOf(err) != generate.CodeBadRequest || !strings.Contains(err.Error(), "internal") || !strings.Contains(err.Error(), "private") {
		t.Fatalf("err = %v", err)
	}
	// With a path prefix the source is still the private one.
	_, _, err = e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Mentions: []string{"vault/vault"}, Provider: "a"})
	if codeOf(err) != generate.CodeBadRequest {
		t.Fatalf("prefix: err = %v", err)
	}
	if n := len(a.requests()) + len(b.requests()); n != 0 {
		t.Errorf("a refused request reached a provider %d times", n)
	}
	// The private provider is fine.
	if _, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Mentions: []string{"vault"}, Provider: "b"}); err != nil {
		t.Fatal(err)
	}
}

func TestNoMentionNeverSendsPrivateTextToAnInternalProvider(t *testing.T) {
	cases := []struct {
		name         string
		routing      []string
		wantMarker   bool
		wantProvider string
	}{
		{"internal only", []string{"a"}, false, "a"},
		// Claude-first routing: the internal provider is decided first, so the
		// private provider is never even offered the question.
		{"internal first, private second", []string{"a", "b"}, false, "a"},
		{"private only", []string{"b"}, true, "b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newFake("a", domain.Internal, false)
			b := newFake("b", domain.Private, false)
			e := newEnv(t, config{providers: []*fake{a, b}, routing: c.routing})
			_, m := e.ask(Request{Message: retryQuestion})
			if m.State != "done" {
				t.Fatalf("state = %s (%s)", m.State, m.Error)
			}
			got := e.provs[c.wantProvider]
			if len(got.requests()) != 1 {
				t.Fatalf("%s got %d requests", c.wantProvider, len(got.requests()))
			}
			if !strings.Contains(got.sent(), "Three attempts is enough") {
				t.Error("the svc excerpt was not sent")
			}
			if has := strings.Contains(got.sent(), privateMarker); has != c.wantMarker {
				t.Errorf("private marker in prompt = %v, want %v", has, c.wantMarker)
			}
			for _, x := range m.Sources {
				if x.SourceID == "vault" && !c.wantMarker {
					t.Errorf("a private excerpt was stored for an internal provider: %+v", x)
				}
			}
			for id, f := range e.provs {
				if id != c.wantProvider && len(f.requests()) != 0 {
					t.Errorf("%s was sent a request", id)
				}
			}
		})
	}
}

func TestPrivateMentionIsAnsweredByThePrivateProviderAndNeverWaitsOnAnotherOne(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	b := newFake("b", domain.Private, false)
	e := newEnv(t, config{providers: []*fake{a, b}, routing: []string{"a", "b"}})
	_, m := e.ask(Request{Message: retryQuestion, Mentions: []string{"vault"}})
	if m.State != "done" || m.Provider != "b/b-m" {
		t.Fatalf("state %s provider %q (%s)", m.State, m.Provider, m.Error)
	}
	if len(a.requests()) != 0 {
		t.Error("the internal provider was sent a private source")
	}
	if !strings.Contains(b.sent(), privateMarker) {
		t.Error("the private provider should have read the private source")
	}
	jobs, _ := e.st.ListJobs(e.ctx, []domain.JobState{domain.JobDone}, 10)
	if len(jobs) != 1 || jobs[0].Sensitivity != domain.Private {
		t.Errorf("the job's sensitivity is that of what it read: %+v", jobs)
	}
}

func TestJobSensitivityIsWhatWasRetrieved(t *testing.T) {
	a := newFake("a", domain.Private, false)
	e := newEnv(t, config{providers: []*fake{a}, routing: []string{"a"}})
	// Mentioning svc only: internal, though the provider could see private.
	e.ask(Request{Message: retryQuestion, Mentions: []string{"svc"}})
	jobs, _ := e.st.ListJobs(e.ctx, []domain.JobState{domain.JobDone}, 10)
	if len(jobs) != 1 || jobs[0].Sensitivity != domain.Internal || jobs[0].Provider != "a/a-m" {
		t.Fatalf("%+v", jobs)
	}
}

func TestPrivateMentionWithNoPrivateProviderWaits(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	e := newEnv(t, config{providers: []*fake{a}, routing: []string{"a"}})
	th, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Mentions: []string{"vault"}})
	if err != nil {
		t.Fatal(err)
	}
	job := e.waitJob(domain.JobWaiting)
	if job.Sensitivity != domain.Private {
		t.Errorf("sensitivity = %s", job.Sensitivity)
	}
	_, msgs, _ := e.svc.Thread(e.ctx, domain.LocalUserID, th.ID)
	if msgs[1].State != "pending" {
		t.Errorf("a waiting job leaves the answer pending, got %s", msgs[1].State)
	}
	if len(a.requests()) != 0 {
		t.Error("the internal provider was sent a private source")
	}
	// The thread cannot take a second question while one is unanswered.
	if _, _, err := e.svc.Send(e.ctx, domain.LocalUserID, th.ID, Request{Message: "and then?"}); codeOf(err) != generate.CodeConflict {
		t.Errorf("send while pending: %v", err)
	}
}

func TestNamedProviderIsUsedOrTheJobWaits(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	b := newFake("b", domain.Internal, false)
	b.setDown(errors.New("connection refused"))
	e := newEnv(t, config{providers: []*fake{a, b}, routing: []string{"a", "b"}})
	th, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Provider: "b"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(domain.JobWaiting)
	if len(a.requests()) != 0 || len(b.requests()) != 0 {
		t.Fatal("a named provider that is down must never be swapped for another")
	}
	// Once it is back, the same job runs on it.
	b.setDown(nil)
	e.q.Kick()
	e.svc.router.Status(e.ctx) // refresh the router's up cache
	e.settle(th.ID)
	if len(b.requests()) != 1 || len(a.requests()) != 0 {
		t.Errorf("a got %d, b got %d", len(a.requests()), len(b.requests()))
	}
}

func TestNamedProviderOutsideChatRoutingIsRefused(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	g := newFake("grader", domain.Private, false) // configured, not a chat provider
	e := newEnv(t, config{providers: []*fake{a, g}, routing: []string{"a"}})
	_, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Provider: "grader"})
	if codeOf(err) != generate.CodeBadRequest || !strings.Contains(err.Error(), "chat routing") {
		t.Fatalf("err = %v", err)
	}
	_, _, err = e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion, Provider: "nope"})
	if codeOf(err) != generate.CodeBadRequest {
		t.Fatalf("unknown provider: %v", err)
	}
}

func TestRequestValidation(t *testing.T) {
	e := newEnv(t, internalOnly(answer("x", nil)))
	for name, req := range map[string]Request{
		"unknown source":  {Message: "q", Mentions: []string{"nowhere"}},
		"unknown, prefix": {Message: "q", Mentions: []string{"nowhere/docs"}},
		"empty mention":   {Message: "q", Mentions: []string{"@"}},
		"empty message":   {Message: "  "},
		"bad mode":        {Message: "q", Mode: "ponder"},
	} {
		if _, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, req); codeOf(err) != generate.CodeBadRequest {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	ths, _ := e.svc.Threads(e.ctx, domain.LocalUserID)
	if len(ths) != 0 {
		t.Errorf("a refused request created %d threads", len(ths))
	}
	if _, _, err := e.svc.Send(e.ctx, domain.LocalUserID, "nope", Request{Message: "q"}); codeOf(err) != generate.CodeNotFound {
		t.Errorf("send to a missing thread: %v", err)
	}
	if _, _, err := e.svc.Thread(e.ctx, domain.LocalUserID, "nope"); codeOf(err) != generate.CodeNotFound {
		t.Errorf("missing thread: %v", err)
	}
}

// A thread belongs to the user who started it: anyone else gets not found on
// every route that names it, and does not see it listed.
func TestThreadsAreInvisibleAcrossUsers(t *testing.T) {
	e := newEnv(t, internalOnly(answer("x", nil)))
	const alice = "alice@example.com"
	th, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion})
	if err != nil {
		t.Fatal(err)
	}
	if th.UserID != domain.LocalUserID {
		t.Errorf("thread user = %q", th.UserID)
	}
	e.settle(th.ID)
	if ths, _ := e.svc.Threads(e.ctx, alice); len(ths) != 0 {
		t.Errorf("alice lists %d threads", len(ths))
	}
	if _, _, err := e.svc.Thread(e.ctx, alice, th.ID); codeOf(err) != generate.CodeNotFound {
		t.Errorf("alice reads my thread: %v", err)
	}
	if _, _, err := e.svc.Send(e.ctx, alice, th.ID, Request{Message: "q"}); codeOf(err) != generate.CodeNotFound {
		t.Errorf("alice continues my thread: %v", err)
	}
	if _, err := e.svc.ProposeCards(e.ctx, alice, th.ID); codeOf(err) != generate.CodeNotFound {
		t.Errorf("alice proposes from my thread: %v", err)
	}
	if _, msgs, err := e.svc.Thread(e.ctx, domain.LocalUserID, th.ID); err != nil || len(msgs) != 2 {
		t.Errorf("my thread: %d messages, %v", len(msgs), err)
	}
}

func TestNoMatchAnswersPlainlyWithoutCallingAProvider(t *testing.T) {
	e := newEnv(t, internalOnly(answer("made up", nil)))
	_, m := e.ask(Request{Message: "How do kubernetes helm ingress controllers terminate certificates?"})
	if m.State != "done" || !strings.Contains(m.Body, "No estate source matched") || !strings.Contains(m.Body, "@source") {
		t.Fatalf("%s: %q", m.State, m.Body)
	}
	if len(m.Claims) != 0 || len(m.Sources) != 0 || m.Provider != "" {
		t.Errorf("%+v", m)
	}
	if n := len(e.provs["a"].requests()); n != 0 {
		t.Errorf("the provider was called %d times for a question nothing matched", n)
	}
}

func TestMentionScopesRetrieval(t *testing.T) {
	e := newEnv(t, internalOnly(answer("x", nil)))
	_, m := e.ask(Request{Message: retryQuestion, Mentions: []string{"svc/docs"}})
	if len(m.Sources) != 1 || m.Sources[0].Path != "docs/notes.md" {
		t.Fatalf("sources = %+v, want only the file under docs", m.Sources)
	}
	// A file named outright is read even when no term of the question hits it.
	_, m = e.ask(Request{Message: "What does this configure?", Mentions: []string{"svc/compose.yml"}})
	if len(m.Sources) != 1 || m.Sources[0].Path != "compose.yml" || !strings.Contains(m.Sources[0].Text, "8443") {
		t.Fatalf("sources = %+v", m.Sources)
	}
}

func TestFollowUpIncludesHistoryAndKeepsTheScope(t *testing.T) {
	b := newFake("b", domain.Private, false)
	n := 0
	b.respond = func(provider.Request) (string, error) {
		n++
		if n == 1 {
			return answer("First answer about attempts.", nil), nil
		}
		return answer("Second answer.", nil), nil
	}
	e := newEnv(t, config{providers: []*fake{b}, routing: []string{"b"}})
	th, _ := e.ask(Request{Message: "@svc " + retryQuestion, Mentions: []string{"svc"}})
	_, msgs, err := e.svc.Send(e.ctx, domain.LocalUserID, th.ID, Request{Message: "and what about the backoff?"})
	if err != nil || len(msgs) != 2 || msgs[1].State != "pending" {
		t.Fatalf("%v %+v", err, msgs)
	}
	all := e.settle(th.ID)
	if len(all) != 4 || all[3].State != "done" || all[3].Body != "Second answer." {
		t.Fatalf("%+v", all)
	}
	reqs := b.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	second := reqs[1].Prompt.User()
	for _, want := range []string{retryQuestion, "First answer about attempts.", "and what about the backoff?"} {
		if !strings.Contains(second, want) {
			t.Errorf("the follow-up prompt lacks %q", want)
		}
	}
	// The follow-up names nothing, but the thread was about svc: the private
	// source must not appear just because the provider could see it.
	if strings.Contains(second, privateMarker) {
		t.Error("the follow-up widened its scope to the whole estate")
	}
	if !strings.Contains(second, "Three attempts is enough") {
		t.Error("the follow-up lost its excerpts: terms of the earlier question should top up a thin one")
	}
}

func TestHistoryIsBounded(t *testing.T) {
	e := newEnv(t, internalOnly(answer(strings.Repeat("long ", 2000), nil)))
	th, _ := e.ask(Request{Message: retryQuestion})
	for range 4 {
		if _, _, err := e.svc.Send(e.ctx, domain.LocalUserID, th.ID, Request{Message: retryQuestion}); err != nil {
			t.Fatal(err)
		}
		e.settle(th.ID)
	}
	reqs := e.provs["a"].requests()
	last := reqs[len(reqs)-1].Prompt.User()
	if len(last) > 6*(historyChars+10)+maxPassages*(passageBytes+300)+500 {
		t.Errorf("the prompt is %d bytes", len(last))
	}
	if strings.Count(last, "Reader: ") > historyMessages {
		t.Errorf("more than %d earlier turns were included", historyMessages)
	}
}

func TestModeShapesThePrompt(t *testing.T) {
	for mode, want := range map[domain.ThreadMode]string{
		domain.ModeExplain: "Mode: explain",
		domain.ModeDeeper:  "Mode: deeper",
		domain.ModeRevisit: "what was probably assumed",
	} {
		e := newEnv(t, internalOnly(answer("x", nil)))
		e.ask(Request{Message: retryQuestion, Mode: mode})
		sys := e.provs["a"].requests()[0].Prompt.System()
		if !strings.Contains(sys, want) {
			t.Errorf("%s: system prompt lacks %q", mode, want)
		}
		if !strings.Contains(sys, "what the sources say") && !strings.Contains(sys, "Keep apart what the sources say") {
			t.Errorf("%s: every mode separates source from inference", mode)
		}
	}
}

func TestFailedJobMarksTheAnswerFailed(t *testing.T) {
	a := newFake("a", domain.Internal, false)
	a.respond = func(provider.Request) (string, error) { return "", errors.New("model exploded") }
	e := newEnv(t, config{providers: []*fake{a}, routing: []string{"a"}})
	_, m := e.ask(Request{Message: retryQuestion})
	if m.State != "failed" || !strings.Contains(m.Error, "model exploded") || !strings.Contains(m.Error, "could not be written") {
		t.Fatalf("%+v", m)
	}
	// Unparseable output is a failure too, never an empty "done".
	a.respond = func(provider.Request) (string, error) { return "not json", nil }
	_, m = e.ask(Request{Message: retryQuestion})
	if m.State != "failed" {
		t.Fatalf("%+v", m)
	}
}

func TestNothingUnredactedIsSent(t *testing.T) {
	const token = "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"
	a := newFake("a", domain.Internal, false)
	e := newEnv(t, config{providers: []*fake{a}, routing: []string{"a"}})
	th, _, err := e.svc.CreateThread(e.ctx, domain.LocalUserID, Request{Message: retryQuestion + " My token is " + token})
	if err != nil {
		t.Fatal(err)
	}
	e.settle(th.ID)
	if len(a.requests()) != 1 {
		t.Fatal("the provider was not called")
	}
	if strings.Contains(a.sent(), token) {
		t.Error("a token typed into the question reached the provider")
	}
}

func TestProposeCards(t *testing.T) {
	good := answer("x", []map[string]any{claim("Three attempts.", "Three attempts is enough to ride out a deploy of the upstream", 1)})
	e := newEnv(t, internalOnly(good))
	th, m := e.ask(Request{Message: retryQuestion})
	if got := claimByText(m, "Three attempts."); got.Status != domain.Verified {
		t.Fatalf("%+v", got)
	}
	jobs, err := e.svc.ProposeCards(e.ctx, domain.LocalUserID, th.ID)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != domain.JobGenerate {
		t.Fatalf("%v %+v", err, jobs)
	}
	if !strings.Contains(string(jobs[0].Payload), `"path":"svc/retry.go"`) || !strings.Contains(string(jobs[0].Payload), `"source_id":"svc"`) {
		t.Errorf("the job is not a named-file proposal for the cited file: %s", jobs[0].Payload)
	}

	// With nothing verified there is nothing to ground a card in.
	e = newEnv(t, internalOnly(answer("x", []map[string]any{claim("A guess.", "", 0)})))
	th, _ = e.ask(Request{Message: retryQuestion})
	if _, err := e.svc.ProposeCards(e.ctx, domain.LocalUserID, th.ID); codeOf(err) != generate.CodeConflict {
		t.Errorf("err = %v", err)
	}
	// Nor from the no-match answer, nor a missing thread.
	e = newEnv(t, internalOnly(answer("x", nil)))
	th, _ = e.ask(Request{Message: "helm ingress kubernetes certificates"})
	if _, err := e.svc.ProposeCards(e.ctx, domain.LocalUserID, th.ID); codeOf(err) != generate.CodeConflict {
		t.Errorf("no-match: err = %v", err)
	}
	if _, err := e.svc.ProposeCards(e.ctx, domain.LocalUserID, "nope"); codeOf(err) != generate.CodeNotFound {
		t.Errorf("missing: err = %v", err)
	}
}

func TestTitle(t *testing.T) {
	if got := title("  How does\n the retry   work? "); got != "How does the retry work?" {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("word ", 40)
	got := title(long)
	if n := len([]rune(got)); n > titleRunes+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("%q (%d)", got, n)
	}
}
