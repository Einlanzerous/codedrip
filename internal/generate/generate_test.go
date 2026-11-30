package generate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/store"
)

func TestFabricatedQuoteIsBlocked(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = "const maxAttempts = 5 // tuned in production"
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")

	it := e.onlyItem()
	if it.State != domain.StateBlocked || checkOf(it, domain.CheckQuote).Outcome != domain.CheckFail {
		t.Fatalf("state %s, quote check %+v", it.State, checkOf(it, domain.CheckQuote))
	}
	if !contains(it.BlockReason, "does not occur") {
		t.Errorf("block reason %q", it.BlockReason)
	}
	if it.CheckedBy != "" || len(e.checker.requests()) != 0 {
		t.Errorf("a blocked item must skip the model check: checked_by %q, %d checker calls", it.CheckedBy, len(e.checker.requests()))
	}
	for _, c := range it.Claims {
		if c.Status != domain.Inferred {
			t.Errorf("an unchecked claim must not be verified: %+v", c)
		}
	}
}

func TestTrivialQuoteIsBlocked(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = "d *= 2"
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	if it := e.onlyItem(); it.State != domain.StateBlocked || !contains(checkOf(it, domain.CheckQuote).Detail, "too short") {
		t.Fatalf("%s %+v", it.State, it.Checks)
	}
}

func TestWhitespaceOnlyDifferenceMatchesWithLineNumbers(t *testing.T) {
	e := newEnv(t)
	d := good()
	// Re-wrapped, re-indented, the second comment marker dropped.
	d.Quote = "Three   attempts is enough to ride out a deploy of the upstream,\n\tand more would hold the worker past its lease."
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")

	it := e.onlyItem()
	if c := checkOf(it, domain.CheckQuote); c.Outcome != domain.CheckPass {
		t.Fatalf("quote check %+v", c)
	}
	if it.Excerpt.StartLine != 5 || it.Excerpt.EndLine != 6 {
		t.Errorf("lines %d-%d, want 5-6", it.Excerpt.StartLine, it.Excerpt.EndLine)
	}
	// The stored quote is the file's own text, so Reverify's verbatim match works.
	if !strings.Contains(mainGo, it.Excerpt.Quote) || !strings.HasPrefix(it.Excerpt.Quote, "Three attempts") {
		t.Errorf("stored quote %q is not the file's text", it.Excerpt.Quote)
	}
	if !strings.Contains(it.Excerpt.Text, "package svc") || !strings.Contains(it.Excerpt.Text, "const maxAttempts = 3") {
		t.Errorf("excerpt text lacks context: %q", it.Excerpt.Text)
	}
}

func TestQuoteWithLineNumbersCopiedIn(t *testing.T) {
	f := newFileText(mainGo)
	m, ok := f.findQuote("   7| const maxAttempts = 3", window{1, 20})
	if !ok || m.start != 7 || m.quote != "const maxAttempts = 3" {
		t.Fatalf("%v %+v", ok, m)
	}
}

func TestUnresolvableEstateCitationFails(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Citations = []draftCitation{{Kind: "estate", Label: "deploy notes", Path: "docs/deploy.md"}}
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if c := checkOf(it, domain.CheckCitations); c.Outcome != domain.CheckFail || !contains(c.Detail, "docs/deploy.md") {
		t.Fatalf("citations check %+v", c)
	}
	if it.State != domain.StateBlocked || it.Citations[1].Resolved {
		t.Errorf("state %s, citation %+v", it.State, it.Citations[1])
	}
}

func TestResolvedEstateCitationTextReachesChecker(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Citations = []draftCitation{{Kind: "estate", Label: "config", Path: "config.yml"}}
	d.Claims = append(d.Claims, draftClaim{Text: "The upstream timeout is 5s.", Basis: basisCitation, Citation: 0})
	e.writer.respond = writes(d)
	e.checker.respond = verifies(domain.Verified, basisCitation, 1)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if !it.Citations[1].Resolved || checkOf(it, domain.CheckCitations).Outcome != domain.CheckPass {
		t.Fatalf("citations %+v %+v", it.Citations, it.Checks)
	}
	if c := it.Claims[1]; c.Status != domain.Verified || c.Citation == nil || *c.Citation != 1 {
		t.Errorf("cited claim %+v", c)
	}
	if user := e.checker.requests()[0].Prompt.User(); !strings.Contains(user, "<<<REFERENCE 1") || !strings.Contains(user, "timeout: 5s") {
		t.Errorf("the checker was not given the cited file:\n%s", user)
	}
}

// tlsFetcher reaches an httptest TLS server on 127.0.0.1, which the default
// guard would refuse.
func tlsFetcher(srv *httptest.Server, timeout time.Duration) *Fetcher {
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return &Fetcher{Allow: allow, TLS: cfg, Timeout: timeout}
}

func TestNon2xxWebCitationFails(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	e := newEnvWith(t, map[string]string{"svc/main.go": mainGo}, tlsFetcher(srv, 0))
	d := good()
	d.Citations = []draftCitation{{Kind: "web", Label: "Vendor docs", URL: srv.URL + "/docs/retries"}}
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if c := checkOf(it, domain.CheckCitations); c.Outcome != domain.CheckFail || !contains(c.Detail, "status 404") {
		t.Fatalf("citations check %+v", c)
	}
	if it.State != domain.StateBlocked {
		t.Errorf("state %s", it.State)
	}
}

func TestWebCitationResolvesAndKeepsVisibleText(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>x</title><script>var secret=1</script></head>
			<body><nav>Home</nav><p>Retries use &quot;exponential&quot; backoff.</p></body></html>`))
	}))
	defer srv.Close()
	f := tlsFetcher(srv, 0)
	r := f.Fetch(context.Background(), srv.URL+"/x")
	if !r.ok || r.text != `Retries use "exponential" backoff.` {
		t.Fatalf("%+v", r)
	}
}

func TestPrivateAddressIsRefusedWithoutARequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	// The default guard, and a host that resolves to the test server.
	f := &Fetcher{TLS: cfg}
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]
	for _, u := range []string{"https://localhost" + port + "/", srv.URL + "/"} {
		r := f.Fetch(context.Background(), u)
		if !r.fail || !contains(r.detail, "non-public") {
			t.Errorf("%s: %+v", u, r)
		}
	}
	// A name that resolves to a tailnet address is refused before any dial.
	tail := &Fetcher{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("100.101.102.103")}, nil
	}}
	if r := tail.Fetch(context.Background(), "https://docs.example.com/x"); !r.fail || !contains(r.detail, "non-public") {
		t.Errorf("mixed public and CGNAT answer: %+v", r)
	}
	if r := f.Fetch(context.Background(), "http://example.com/"); !r.fail || r.detail != "not https" {
		t.Errorf("http: %+v", r)
	}
	if hits.Load() != 0 {
		t.Fatalf("the refused host was contacted %d times", hits.Load())
	}
}

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "::1": false, "10.1.2.3": false, "192.168.1.10": false, "172.16.0.1": false,
		"169.254.169.254": false, "fe80::1": false, "100.64.0.1": false, "100.127.255.254": false,
		"fd7a:115c:a1e0::1": false, "0.0.0.0": false, "::ffff:127.0.0.1": false, "224.0.0.1": false,
	} {
		if got := PublicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("PublicAddr(%s) = %v", addr, got)
		}
	}
}

func TestSecretNeverReachesPromptOrStore(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = `const apiToken = "[REDACTED:token]"`
	d.Prompt = "What does svc keep in apiToken?"
	d.Answer = "The upstream API token."
	e.writer.respond = writes(d, good())
	jobs := e.proposeFile("svc/main.go")

	for _, p := range []*fakeProv{e.writer, e.checker} {
		for _, req := range p.requests() {
			if strings.Contains(req.Prompt.User()+req.Prompt.System(), secretToken) {
				t.Fatalf("the secret reached provider %s", p.spec.ID)
			}
		}
	}
	if !strings.Contains(e.writer.requests()[0].Prompt.User(), "[REDACTED:") {
		t.Error("the writer should see the placeholder where the secret was")
	}
	for _, it := range e.items() {
		raw, _ := json.Marshal(it)
		if strings.Contains(string(raw), secretToken) {
			t.Fatalf("the secret landed in item %s", it.ID)
		}
	}
	for _, j := range jobs {
		if strings.Contains(string(j.Payload)+string(j.Result), secretToken) {
			t.Fatalf("the secret is in job %s", j.ID)
		}
	}
	if gen := jobs[0]; gen.Redactions["token"] == 0 && gen.Redactions["env_value"] == 0 {
		t.Errorf("the job should count the redaction: %v", gen.Redactions)
	}
}

func TestSecretShapedOutputIsBlocked(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Answer = "Authenticate with sk-ant-abcdefghijklmnopqrstuvwx0123 before calling."
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if c := checkOf(it, domain.CheckSecrets); c.Outcome != domain.CheckFail || it.State != domain.StateBlocked {
		t.Fatalf("%s %+v", it.State, c)
	}
}

func TestNearDuplicateIsCaught(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	e.proposeFile("svc/main.go")
	d := good()
	d.Prompt = "Why does the upstream client stop after three attempts at most?"
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")

	items := e.items()
	if len(items) != 2 {
		t.Fatalf("%d items", len(items))
	}
	dup := items[0]
	if c := checkOf(dup, domain.CheckDuplicate); c.Outcome != domain.CheckFail || !contains(c.Detail, "% similar") {
		t.Fatalf("duplicate check %+v", c)
	}
	if dup.State != domain.StateBlocked {
		t.Errorf("state %s", dup.State)
	}
	if c := checkOf(items[1], domain.CheckDuplicate); c.Outcome != domain.CheckPass || !contains(c.Detail, "0% similar") {
		t.Errorf("first item duplicate check %+v", c)
	}
}

func TestSiblingDraftsAreComparedWithEachOther(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good(), good())
	jobs, err := e.svc.Propose(e.ctx, ProposeRequest{SourceID: "svc", Path: "svc/main.go"})
	if err != nil {
		t.Fatal(err)
	}
	// Ask for two cards so both drafts are kept.
	jobs[0].Payload, _ = json.Marshal(genPayload{Mode: modeFile, SourceID: "svc", Path: "svc/main.go", Cards: 2})
	if err := e.st.UpdateJob(e.ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	e.run(jobs...)
	blocked := 0
	for _, it := range e.items() {
		if it.State == domain.StateBlocked {
			blocked++
		}
	}
	if blocked != 1 {
		t.Fatalf("one of two identical drafts must be blocked, %d were", blocked)
	}
}

func TestOverLongAnswerFails(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Answer = strings.Repeat("word ", 91)
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if c := checkOf(it, domain.CheckOneIdea); c.Outcome != domain.CheckFail || !contains(c.Detail, "91 words") {
		t.Fatalf("one_idea %+v", c)
	}
	if it.State != domain.StateBlocked {
		t.Errorf("state %s", it.State)
	}

	// Between the bounds it only warns.
	warn := checkOneIdea(&domain.Item{Type: domain.TypeCard, Prompt: "q", Answer: strings.Repeat("w ", 70)})
	if warn.Outcome != domain.CheckWarn {
		t.Errorf("70 words: %+v", warn)
	}
}

func TestInferredClaimsAreMarkedCountedAndDoNotBlock(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Claims = []draftClaim{
		{Text: "Three attempts ride out an upstream deploy.", Basis: basisExcerpt, Citation: -1},
		{Text: "Upstream deploys take under a second.", Basis: basisNone, Citation: -1},
	}
	e.writer.respond = writes(d)
	e.checker.respond = func(provider.Request) (string, error) {
		return `{"claims":[{"index":0,"status":"verified","support":"excerpt","citation":-1,"note":"line 5"},
			{"index":1,"status":"inferred","support":"none","citation":-1,"note":"not stated"}]}`, nil
	}
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if it.State != domain.StateProposed {
		t.Fatalf("inferred claims must not block: %s %s", it.State, it.BlockReason)
	}
	if c := checkOf(it, domain.CheckClaims); c.Outcome != domain.CheckWarn || c.Detail != "1 of 2 inferred" {
		t.Errorf("claims check %+v", c)
	}
	if it.Claims[0].Status != domain.Verified || it.Claims[1].Status != domain.Inferred || it.Claims[1].Note != "not stated" {
		t.Errorf("claims %+v", it.Claims)
	}
}

func TestClaimOnUnresolvedCitationIsForcedInferred(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release // never answers in time
	}))
	defer srv.Close()
	defer close(release)
	e := newEnvWith(t, map[string]string{"svc/main.go": mainGo}, tlsFetcher(srv, 100*time.Millisecond))
	d := good()
	d.Citations = []draftCitation{{Kind: "web", Label: "Vendor retry guide", URL: srv.URL + "/retries"}}
	d.Claims = []draftClaim{{Text: "The vendor recommends three retries.", Basis: basisCitation, Citation: 0}}
	e.writer.respond = writes(d)
	// The checker claims the unresolved citation supports it.
	e.checker.respond = verifies(domain.Verified, basisCitation, 1)
	e.proposeFile("svc/main.go")

	it := e.onlyItem()
	if c := checkOf(it, domain.CheckCitations); c.Outcome != domain.CheckWarn || it.Citations[1].Resolved {
		t.Fatalf("a timed-out citation is unresolved and warns: %+v %+v", c, it.Citations[1])
	}
	if c := it.Claims[0]; c.Status != domain.Inferred || !contains(c.Note, "did not resolve") {
		t.Fatalf("claim %+v", c)
	}
	// Even pointing at the excerpt does not rescue a claim the writer rested on
	// a citation that never resolved.
	c := &candidate{Item: domain.Item{
		Claims:    []domain.Claim{{Text: "x", Citation: intp(1)}},
		Citations: []domain.Citation{{Resolved: true}, {Resolved: false}},
	}, Basis: []string{basisCitation}}
	if n := applyVerdicts(c, []verdict{{Index: 0, Status: "verified", Support: basisExcerpt}}); n != 1 {
		t.Errorf("forced inferred count %d", n)
	}
}

func intp(i int) *int { return &i }

func TestBasisNoneIsVerifiedOnlyByTheExcerpt(t *testing.T) {
	c := &candidate{Item: domain.Item{
		Claims:    []domain.Claim{{Text: "a"}, {Text: "b"}, {Text: "c"}},
		Citations: []domain.Citation{{Resolved: true}, {Resolved: true}},
	}, Basis: []string{basisNone, basisNone, basisExcerpt}, RefTexts: map[int]string{1: "text"}}
	n := applyVerdicts(c, []verdict{
		{Index: 0, Status: "verified", Support: basisCitation, Citation: 1},
		{Index: 1, Status: "verified", Support: basisExcerpt},
		// index 2 missing: no verdict is inferred.
	})
	if n != 2 || c.Item.Claims[0].Status != domain.Inferred || c.Item.Claims[1].Status != domain.Verified ||
		c.Item.Claims[2].Status != domain.Inferred {
		t.Fatalf("%d %+v", n, c.Item.Claims)
	}
}

func TestWriterAndCheckerAlwaysDiffer(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if it.WrittenBy != "w/writer-model" || it.CheckedBy != "c/checker-model" {
		t.Fatalf("written_by %q checked_by %q", it.WrittenBy, it.CheckedBy)
	}
	// land refuses an item checked by its writer, or by nobody.
	for _, checked := range []string{"w/writer-model", ""} {
		c := &candidate{Item: it}
		c.Item.CheckedBy = checked
		if _, err := e.svc.land(e.ctx, c); !errors.Is(err, errSelfChecked) {
			t.Errorf("checked_by %q: %v", checked, err)
		}
	}
}

func TestCheckerReportingTheWritersLabelIsRefused(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	e.checker.label = "w/writer-model"
	jobs := e.proposeFile("svc/main.go")
	if n := len(e.items()); n != 0 {
		t.Fatalf("%d items stored", n)
	}
	if last := jobs[len(jobs)-1]; last.State != domain.JobFailed || !contains(last.Error, "own writer") {
		t.Fatalf("check job %s: %s", last.State, last.Error)
	}
}

func TestOneProviderMeansTheCheckWaitsAndNoItemExists(t *testing.T) {
	e := newEnv(t, func(est *estate.Estate, provs map[string]provider.Provider) {
		est.Routing.Checker = []string{"w"} // the writer is the only candidate
	})
	e.writer.respond = writes(good())
	jobs := e.proposeFile("svc/main.go")
	if len(jobs) != 2 || jobs[1].Kind != domain.JobCheck || jobs[1].State != domain.JobWaiting {
		t.Fatalf("jobs %+v", jobs)
	}
	if !contains(jobs[1].Error, "excluded") {
		t.Errorf("waiting reason %q", jobs[1].Error)
	}
	if n := len(e.items()); n != 0 {
		t.Fatalf("%d items exist before any check", n)
	}
}

func TestPrivateSourceGoesOnlyToAnAllowedProvider(t *testing.T) {
	cloud := newFake("cloud", "big", domain.Internal)
	cloud.respond = func(provider.Request) (string, error) {
		return "", errors.New("must not be called")
	}
	e := newEnv(t, func(est *estate.Estate, provs map[string]provider.Provider) {
		est.Sources[0].Sensitivity = domain.Private
		est.Routing.Writer = []string{"cloud", "w"}
		est.Routing.Checker = []string{"cloud", "c"}
		provs["cloud"] = cloud
	})
	e.writer.respond = writes(good())
	jobs := e.proposeFile("svc/main.go")
	if len(cloud.requests()) != 0 {
		t.Fatalf("a private source reached an internal provider %d times", len(cloud.requests()))
	}
	for _, j := range jobs {
		if j.Sensitivity != domain.Private || j.State != domain.JobDone {
			t.Errorf("job %s: %s %s %s", j.Kind, j.Sensitivity, j.State, j.Error)
		}
	}
	if it := e.onlyItem(); it.WrittenBy != "w/writer-model" || it.CheckedBy != "c/checker-model" {
		t.Errorf("%s %s", it.WrittenBy, it.CheckedBy)
	}

	// With no private-cleared checker the check waits rather than leaking.
	e2 := newEnv(t, func(est *estate.Estate, provs map[string]provider.Provider) {
		est.Sources[0].Sensitivity = domain.Private
		est.Routing.Checker = []string{"cloud"}
		provs["cloud"] = cloud
	})
	e2.writer.respond = writes(good())
	jobs = e2.proposeFile("svc/main.go")
	if last := jobs[len(jobs)-1]; last.State != domain.JobWaiting || len(cloud.requests()) != 0 {
		t.Fatalf("check job %s, cloud calls %d", last.State, len(cloud.requests()))
	}
}

func TestApprovingABlockedItemIsRefused(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = "this text is not in the file at all"
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	_, err := e.svc.Approve(e.ctx, it.ID)
	var ge *Error
	if !errors.As(err, &ge) || ge.Code != CodeBlocked {
		t.Fatalf("approve: %v", err)
	}
	if got, _ := e.st.GetItem(e.ctx, it.ID); got.State != domain.StateBlocked || got.ApprovedAt != nil {
		t.Errorf("state %s approved_at %v", got.State, got.ApprovedAt)
	}
}

func TestFactAutoApprovalRule(t *testing.T) {
	// Fully verified fact: approved at once.
	e := newEnv(t)
	e.writer.respond = writes(goodFact())
	e.proposeFile("svc/main.go")
	if it := e.onlyItem(); it.State != domain.StateApproved || it.ApprovedAt == nil {
		t.Fatalf("verified fact: %s %+v", it.State, it.Checks)
	}

	// A fact with an inferred claim waits for Triage.
	e = newEnv(t)
	e.writer.respond = writes(goodFact())
	e.checker.respond = verifies(domain.Inferred, basisNone, -1)
	e.proposeFile("svc/main.go")
	if it := e.onlyItem(); it.State != domain.StateProposed || it.ApprovedAt != nil {
		t.Fatalf("inferred fact: %s", it.State)
	}

	// A card never auto-approves, however well it checks.
	e = newEnv(t)
	e.writer.respond = writes(good())
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if it.State != domain.StateProposed || !allPass(it.Checks) {
		t.Fatalf("card: %s %+v", it.State, it.Checks)
	}
	approved, err := e.svc.Approve(e.ctx, it.ID)
	if err != nil || approved.State != domain.StateApproved || approved.ApprovedAt == nil {
		t.Fatalf("approve: %v %+v", err, approved)
	}
	if _, err := e.st.GetSchedule(e.ctx, domain.LocalUserID, it.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("approval must not create a schedule: %v", err)
	}
}

func TestTopicWithNoMatchingSourceFails(t *testing.T) {
	e := newEnv(t)
	jobs, err := e.svc.Propose(e.ctx, ProposeRequest{Topic: "how do kubernetes operators reconcile helm charts"})
	if err != nil {
		t.Fatal(err)
	}
	out := e.run(jobs...)
	if out[0].State != domain.JobFailed || !contains(out[0].Error, "no estate source matches the topic") {
		t.Fatalf("%s: %s", out[0].State, out[0].Error)
	}
	if len(e.writer.requests()) != 0 {
		t.Error("the writer must not be asked when nothing matches")
	}
}

func TestTopicWritesFromTheMatchingFile(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	jobs, err := e.svc.Propose(e.ctx, ProposeRequest{Topic: "why does the upstream retry stop after three attempts"})
	if err != nil {
		t.Fatal(err)
	}
	e.run(jobs...)
	it := e.onlyItem()
	if it.Excerpt.Path != "svc/main.go" || !contains(it.Origin, "you asked") {
		t.Fatalf("%s %q", it.Excerpt.Path, it.Origin)
	}
	if user := e.writer.requests()[0].Prompt.User(); !contains(user, "The engineer asked") {
		t.Errorf("the writer was not told the topic")
	}
}

func TestTopicTerms(t *testing.T) {
	got := strings.Join(topicTerms("How does the internal Traefik entrypoint verify Cloudflare Access?"), ",")
	if got != "internal,traefik,entrypoint,verify,cloudflare,access" {
		t.Fatalf("terms %s", got)
	}
	if got := strings.Join(topicTerms("Which entrypoints verifies"), ","); got != "entrypoint,verif" {
		t.Fatalf("stemmed %s", got)
	}
}

func TestRedactionNormaliserMakesReverifyAgree(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = `const apiToken = "[REDACTED:token]"`
	d.Prompt, d.Answer = "Where does svc keep its upstream credential?", "In the apiToken constant of main.go."
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if checkOf(it, domain.CheckQuote).Outcome != domain.CheckPass {
		t.Fatalf("a quote of redacted text must match the redacted file: %+v", it.Checks)
	}
	it.State = domain.StateStale
	if _, err := e.syncer.Reverify(e.ctx, it); err != nil {
		t.Fatalf("reverify against the redacted file: %v", err)
	}
}
