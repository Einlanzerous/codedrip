package generate

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/store"
)

func code(err error) string {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	return ""
}

func TestEditRerunsTheChecks(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	e.proposeFile("svc/main.go")
	it := e.onlyItem()

	long := strings.Repeat("word ", 95)
	edited, err := e.svc.Edit(e.ctx, it.ID, Patch{Answer: &long})
	if err != nil {
		t.Fatal(err)
	}
	if edited.State != domain.StateBlocked || checkOf(edited, domain.CheckOneIdea).Outcome != domain.CheckFail {
		t.Fatalf("an edit that fails must block: %s %+v", edited.State, edited.Checks)
	}
	// Fixing it again returns it to proposed: it was model-checked already.
	short := "Three tries ride out a deploy."
	edited, err = e.svc.Edit(e.ctx, it.ID, Patch{Answer: &short})
	if err != nil || edited.State != domain.StateProposed || edited.BlockReason != "" {
		t.Fatalf("%v %s %q", err, edited.State, edited.BlockReason)
	}

	bad := "Plumbing"
	if _, err := e.svc.Edit(e.ctx, it.ID, Patch{Domain: &bad}); code(err) != CodeBadRequest {
		t.Errorf("bad domain: %v", err)
	}
}

func TestEditUnblockingANeverCheckedItemSendsItToTheChecker(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Answer = strings.Repeat("word ", 95)
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	if it.State != domain.StateBlocked {
		t.Fatal(it.State)
	}
	short := "Three tries ride out a deploy."
	edited, err := e.svc.Edit(e.ctx, it.ID, Patch{Answer: &short})
	if err != nil || edited.State != domain.StateBlocked {
		t.Fatalf("it stays blocked until checked: %v %s", err, edited.State)
	}
	if _, err := e.svc.Approve(e.ctx, it.ID); code(err) != CodeBlocked {
		t.Fatalf("approve before the check: %v", err)
	}
	jobs, err := e.st.ListJobs(e.ctx, []domain.JobState{domain.JobQueued}, 0)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != domain.JobCheck {
		t.Fatalf("%v %+v", err, jobs)
	}
	e.run(&jobs[0])
	got := e.onlyItem()
	if got.ID != it.ID || got.State != domain.StateProposed || got.CheckedBy != "c/checker-model" {
		t.Fatalf("%s %s %q", got.ID, got.State, got.CheckedBy)
	}
}

func TestRejectAndRegenerate(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(good())
	e.proposeFile("svc/main.go")
	old := e.onlyItem()

	d := good()
	d.Prompt = "What does maxAttempts protect against when the upstream redeploys?"
	e.writer.respond = writes(d)
	job, err := e.svc.Regenerate(e.ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.run(job)
	if user := e.writer.requests()[1].Prompt.User(); !strings.Contains(user, "set aside") {
		t.Errorf("the writer should hear about the old item")
	}
	items := e.items()
	if len(items) != 2 || items[0].State != domain.StateProposed || items[1].State != domain.StateRejected {
		t.Fatalf("after regenerate: %s %s", items[0].State, items[1].State)
	}
	if _, err := e.svc.Regenerate(e.ctx, old.ID); code(err) != CodeConflict {
		t.Errorf("regenerating a rejected item: %v", err)
	}
	rej, err := e.svc.Reject(e.ctx, items[0].ID)
	if err != nil || rej.State != domain.StateRejected {
		t.Fatalf("%v %s", err, rej.State)
	}
	if _, err := e.svc.Approve(e.ctx, rej.ID); code(err) != CodeConflict {
		t.Errorf("approving a rejected item: %v", err)
	}
	if _, err := e.svc.Get(e.ctx, "nope"); code(err) != CodeNotFound {
		t.Errorf("missing: %v", err)
	}
}

func TestLearnAFact(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(goodFact())
	e.proposeFile("svc/main.go")
	fact := e.onlyItem()
	if fact.State != domain.StateApproved {
		t.Fatal(fact.State)
	}
	const me, alice, bob = domain.LocalUserID, "alice@example.com", "bob@example.com"
	facts, total, err := e.svc.Facts(e.ctx, me, "", 50, 0)
	if err != nil || total != 1 || facts[0].Learned {
		t.Fatalf("%v %d %+v", err, total, facts)
	}

	e.writer.respond = writes(good())
	job, err := e.svc.Learn(e.ctx, me, fact.ID)
	if err != nil || job == nil {
		t.Fatal(job, err)
	}
	// A second click while the first is queued is refused too.
	if _, err := e.svc.Learn(e.ctx, me, fact.ID); code(err) != CodeConflict {
		t.Fatalf("second learn while queued: %v", err)
	}
	// Another user asking while the proposal is queued records their learn
	// and starts no second proposal.
	if j, err := e.svc.Learn(e.ctx, alice, fact.ID); err != nil || j != nil {
		t.Fatalf("alice's learn while queued: %v, %v", j, err)
	}
	e.run(job)
	if user := e.writer.requests()[1].Prompt.User(); !strings.Contains(user, fact.Prompt) {
		t.Error("the writer should be given the fact")
	}
	card := e.items()[0]
	if card.Type != domain.TypeCard || card.FactID != fact.ID || card.State != domain.StateProposed {
		t.Fatalf("%s %q %s", card.Type, card.FactID, card.State)
	}
	if _, err := e.svc.Learn(e.ctx, me, fact.ID); code(err) != CodeConflict {
		t.Errorf("learning twice: %v", err)
	}
	if _, err := e.svc.Learn(e.ctx, alice, fact.ID); code(err) != CodeConflict {
		t.Errorf("alice learning twice: %v", err)
	}
	// Once the card exists, a third user's learn is recorded with no job.
	if j, err := e.svc.Learn(e.ctx, bob, fact.ID); err != nil || j != nil {
		t.Errorf("bob's learn after the card: %v, %v", j, err)
	}
	if n := len(e.items()); n != 2 { // the fact and its one card
		t.Errorf("%d items, want the fact and one card", n)
	}
	facts, _, _ = e.svc.Facts(e.ctx, me, "", 50, 0)
	if !facts[0].Learned {
		t.Error("learned flag")
	}
	if facts, _, _ = e.svc.Facts(e.ctx, "carol@example.com", "", 50, 0); facts[0].Learned {
		t.Error("learned is per user")
	}
	if _, err := e.svc.Learn(e.ctx, me, card.ID); code(err) != CodeBadRequest {
		t.Errorf("learning a card: %v", err)
	}
}

func TestFactsOrderIsStableWithinADayAndRotates(t *testing.T) {
	e := newEnv(t)
	for i := range 12 {
		it := domain.Item{Type: domain.TypeFact, State: domain.StateApproved, Service: "Svc", Domain: "Data",
			Prompt: fmt.Sprintf("fact %d", i), Answer: "a", WrittenBy: "w", CheckedBy: "c",
			Excerpt: domain.Excerpt{SourceID: "svc", Path: "svc/main.go", SHA: "x", BlobSHA: "y"}}
		if err := e.st.CreateItem(e.ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	order := func(day time.Time) string {
		e.svc.now = func() time.Time { return day }
		facts, total, err := e.svc.Facts(e.ctx, domain.LocalUserID, "Svc", 5, 2)
		if err != nil || total != 12 || len(facts) != 5 {
			t.Fatalf("%v %d %d", err, total, len(facts))
		}
		var ids []string
		for _, f := range facts {
			ids = append(ids, f.ID)
		}
		return strings.Join(ids, ",")
	}
	d1 := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	if order(d1) != order(d1.Add(10*time.Hour)) {
		t.Error("order changed within a day")
	}
	if order(d1) == order(d1.AddDate(0, 0, 1)) {
		t.Error("order did not rotate the next day")
	}
	if facts, total, _ := e.svc.Facts(e.ctx, domain.LocalUserID, "Other", 5, 0); total != 0 || len(facts) != 0 {
		t.Error("service filter")
	}
}

func TestTriage(t *testing.T) {
	e := newEnv(t)
	bad := good()
	bad.Quote = "not in the file anywhere at all"
	e.writer.respond = writes(goodFact(), bad)
	jobs, _ := e.svc.Propose(e.ctx, ProposeRequest{SourceID: "svc", Path: "svc/main.go"})
	e.run(jobs...)
	p, err := e.svc.Triage(e.ctx, "", "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The fact auto-approved; the blocked card is in the proposed queue.
	if p.Counts.Proposed != 1 || p.Total != 1 || p.Items[0].State != domain.StateBlocked {
		t.Fatalf("%+v", p)
	}
	if p, _ := e.svc.Triage(e.ctx, QueueProposed, domain.TypeFact, 50, 0); p.Total != 0 || p.Counts.Proposed != 0 {
		t.Errorf("fact filter %+v", p)
	}
	if _, err := e.svc.Triage(e.ctx, "nope", "", 50, 0); code(err) != CodeBadRequest {
		t.Errorf("bad queue %v", err)
	}
	if _, err := e.svc.Triage(e.ctx, "", "deck", 50, 0); code(err) != CodeBadRequest {
		t.Errorf("bad type %v", err)
	}
}

func TestProposeValidates(t *testing.T) {
	e := newEnv(t)
	for _, r := range []ProposeRequest{
		{Topic: "x", SourceID: "svc", Path: "a"},
		{SourceID: "svc"},
		{SourceID: "nope", Path: "a"},
		{N: maxPropose + 1},
	} {
		if _, err := e.svc.Propose(e.ctx, r); code(err) != CodeBadRequest {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if _, err := e.svc.Propose(e.ctx, ProposeRequest{SourceID: "svc", Path: "missing.go"}); code(err) != CodeNotFound {
		t.Errorf("missing file: %v", err)
	}
}

func TestWriterOutputParsing(t *testing.T) {
	ds, err := parseDrafts("```json\n{\"items\":[{\"type\":\"fact\"},{\"type\":\"fact\"},{\"type\":\"card\"},{\"type\":\"poem\"}]}\n```", 1, 1)
	if err != nil || len(ds) != 2 || ds[0].Type != "fact" || ds[1].Type != "card" {
		t.Fatalf("%v %+v", err, ds)
	}
	if _, err := parseDrafts("sure! here are some cards", 1, 1); err == nil {
		t.Error("prose must fail")
	}
	if coerceDomain("security") != "Security" || coerceDomain("Plumbing") != "Architecture" {
		t.Error("domain coercion")
	}
	if coerceKind("riddle") != domain.KindRecall {
		t.Error("kind coercion")
	}
}

// curriculumEnv has two sources: a large one with many files, and a small one.
func curriculumEnv(t *testing.T) *env {
	big := map[string]string{}
	for i := range 6 {
		big[fmt.Sprintf("pkg/f%d.go", i)] = mainGo
	}
	small := makeRepo(t, map[string]string{"cmd/main.go": mainGo, "tiny.go": "package tiny\n\n// x\nvar X = 1\n" + strings.Repeat(" ", 200)})
	return newEnvWith(t, big, nil, func(est *estate.Estate, _ map[string]provider.Provider) {
		est.Sources = append(est.Sources, domain.SourceSpec{ID: "small", Kind: "git", Path: small, Pin: "HEAD",
			Service: "Small", Sensitivity: domain.Internal})
	})
}

func TestCurriculumSpreadsAcrossSources(t *testing.T) {
	e := curriculumEnv(t)
	picks, err := e.svc.curriculum(e.ctx, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	bySource := map[string]int{}
	for _, p := range picks {
		bySource[p.sourceID]++
		if p.path == "tiny.go" {
			t.Error("a file under 10 lines must be skipped")
		}
	}
	if len(picks) != 3 || bySource["small"] != 1 || bySource["svc"] != 2 {
		t.Fatalf("picks %+v", picks)
	}
}

func TestCurriculumPrefersAIRecentUncoveredFiles(t *testing.T) {
	e := curriculumEnv(t)
	now := time.Now().UTC()
	old, recent := now.AddDate(0, -3, 0), now.AddDate(0, 0, -2)
	files, err := e.st.ListFiles(e.ctx, "svc")
	if err != nil {
		t.Fatal(err)
	}
	set := func(path string, ai, commits int, at time.Time) {
		for i := range files {
			if files[i].Path == path {
				files[i].AICommits, files[i].Commits, files[i].LastCommitAt = ai, commits, &at
			}
		}
	}
	for _, f := range files {
		set(f.Path, 0, 4, old)
	}
	set("pkg/f1.go", 4, 4, old)    // AI-heavy:            1.2
	set("pkg/f2.go", 0, 4, recent) // recently changed:    0.6
	set("pkg/f3.go", 4, 4, recent) // both, but covered:   3.6 / 3 = 1.2
	set("pkg/f4.go", 4, 4, recent) // both, uncovered:     3.6
	if err := e.st.ReplaceFiles(e.ctx, "svc", files); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		it := domain.Item{Type: domain.TypeCard, State: domain.StateApproved, Service: "Svc", Domain: "Data",
			Prompt: "p", Answer: "a", WrittenBy: "w", CheckedBy: "c",
			Excerpt: domain.Excerpt{SourceID: "svc", Path: "pkg/f3.go", SHA: "x", BlobSHA: "y"}}
		if err := e.st.CreateItem(e.ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	picks, err := e.svc.curriculum(e.ctx, 8, map[store.FileKey]bool{{SourceID: "svc", Path: "pkg/f5.go"}: true})
	if err != nil {
		t.Fatal(err)
	}
	var svc []string
	for _, p := range picks {
		if p.sourceID == "svc" {
			svc = append(svc, p.path)
		}
	}
	got := strings.Join(svc, " ")
	if !strings.HasPrefix(got, "pkg/f4.go ") || strings.Contains(got, "pkg/f5.go") {
		t.Fatalf("order %s", got)
	}
	if strings.Index(got, "f2.go") < strings.Index(got, "f1.go") {
		t.Errorf("AI share should outweigh a recent hand-written change: %s", got)
	}
	if !strings.Contains(picks[0].origin, "100% AI-authored file, changed this week, nothing written about it yet") {
		t.Errorf("origin %q", picks[0].origin)
	}
}

func TestDailyRunSkipsWhileEarlierJobsAreOpen(t *testing.T) {
	e := curriculumEnv(t)
	jobs, skipped, err := e.svc.DailyRun(e.ctx)
	if err != nil || skipped != "" || len(jobs) != 1 {
		t.Fatalf("%v %q %d", err, skipped, len(jobs))
	}
	var p genPayload
	_ = json.Unmarshal(jobs[0].Payload, &p)
	if p.Facts != 2 || p.Cards != 2 {
		t.Errorf("2 facts and 2 cards in one job: %+v", p)
	}
	jobs, skipped, err = e.svc.DailyRun(e.ctx)
	if err != nil || len(jobs) != 0 || !strings.Contains(skipped, "still open") {
		t.Fatalf("%v %q %d", err, skipped, len(jobs))
	}
}

func TestShare(t *testing.T) {
	var got []int
	for i := range 5 {
		got = append(got, share(6, 5, i))
	}
	if fmt.Sprint(got) != "[2 1 1 1 1]" {
		t.Fatal(got)
	}
}

func TestNextDaily(t *testing.T) {
	now := time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)
	if n, ok := nextDaily("06:00", now); !ok || !n.Equal(time.Date(2026, 11, 30, 6, 0, 0, 0, time.Local)) {
		t.Errorf("past today: %v", n)
	}
	if n, ok := nextDaily("08:30", now); !ok || !n.Equal(time.Date(2026, 11, 29, 8, 30, 0, 0, time.Local)) {
		t.Errorf("later today: %v", n)
	}
	for _, bad := range []string{"", "25:00", "noon"} {
		if _, ok := nextDaily(bad, now); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRelevantTextKeepsTheMatchingChunk(t *testing.T) {
	text := strings.Repeat("navigation menu item ", 2000) + "Access policies evaluate groups before rules. " + strings.Repeat("footer link ", 2000)
	out := relevantText(text, "Access policies groups rules", 3000)
	if len(out) > 3100 || !strings.Contains(out, "Access policies evaluate groups") {
		t.Fatalf("%d %q", len(out), out[:100])
	}
}
