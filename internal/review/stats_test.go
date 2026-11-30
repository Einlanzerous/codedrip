package review

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// schedule gives a card a Review-state schedule whose last review was
// elapsedDays ago, with stability stab. Retrievability is then
// (1 + (0.9^-2 - 1) * elapsed/stab)^-0.5, which is exactly 0.9 when elapsed is
// stab and 1 when it is 0.
func (e *env) schedule(id string, stab, elapsedDays float64) {
	e.t.Helper()
	last := t0.Add(-time.Duration(elapsedDays * 24 * float64(time.Hour)))
	sch := domain.Schedule{UserID: me, CardID: id, Due: t0.Add(24 * time.Hour), Stability: stab, Difficulty: 5, FSRSState: 2, Reps: 2, ScheduledDays: 5, LastReview: &last}
	if err := e.st.PutSchedule(context.Background(), &sch); err != nil {
		e.t.Fatal(err)
	}
}

func near(t *testing.T, label string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", label, deref(got), want)
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestGridMathsAndGaps(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	// "alpha" sorts before "Beta" case-insensitively.
	a1 := e.card("alpha", "Security", "c1", t0)
	a2 := e.card("alpha", "Security", "c2", t0)
	e.schedule(a1.ID, 10, 10)         // R = 0.9
	e.schedule(a2.ID, 10, 0)          // R = 1
	e.card("alpha", "Data", "c3", t0) // only a never-reviewed card
	b1 := e.card("Beta", "Networking", "c4", t0)
	b2 := e.card("Beta", "Networking", "c5", t0) // mixed: one reviewed, one new
	e.schedule(b1.ID, 10, 10)
	_ = b2
	// Held out of the grid: stale and flagged cards, with schedules.
	for _, st := range []domain.ItemState{domain.StateStale, domain.StateFlagged} {
		c := e.cardIn(st, "alpha", "Security", "held", t0)
		e.schedule(c.ID, 10, 100)
	}
	// A service whose only cards are not approved has no row.
	e.cardIn(domain.StateProposed, "ghost", "Security", "g", t0)

	s, err := e.svc.Stats(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Grid) != 2 || s.Grid[0].Service != "alpha" || s.Grid[1].Service != "Beta" {
		t.Fatalf("grid rows = %+v", s.Grid)
	}
	if !reflect.DeepEqual(s.Domains, domain.Domains) {
		t.Errorf("domains = %v", s.Domains)
	}
	// Domains: Security, Architecture, Networking, Data, Release & ops.
	alpha, beta := s.Grid[0].Cells, s.Grid[1].Cells
	near(t, "alpha/Security", alpha[0], 0.95)
	if alpha[1] != nil || alpha[2] != nil || alpha[3] != nil || alpha[4] != nil {
		t.Errorf("alpha gaps and new-only cells must be null: %v", alpha)
	}
	near(t, "Beta/Networking (mixed averages the reviewed card only)", beta[2], 0.9)
	if beta[0] != nil || beta[3] != nil {
		t.Errorf("beta gaps: %v", beta)
	}
	if s.Services != 2 || s.Concepts != 5 {
		t.Errorf("services %d, concepts %d", s.Services, s.Concepts)
	}
	if s.Stale != 1 {
		t.Errorf("stale = %d", s.Stale)
	}
	if s.Gaps == nil || len(s.Gaps) != 0 || s.TargetRecall != 0.9 {
		t.Errorf("gaps %v, target %v", s.Gaps, s.TargetRecall)
	}
}

func TestRecall30d(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	x := e.card("S", "Data", "x", t0)
	y := e.card("S", "Data", "y", t0)
	rev := func(id string, r domain.Rating, daysAgo float64) {
		at := t0.Add(-time.Duration(daysAgo * 24 * float64(time.Hour)))
		if err := e.st.AddReview(ctx, &domain.Review{UserID: me, CardID: id, Rating: r, ReviewedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	recall := func() *float64 {
		s, err := e.svc.Stats(ctx, me, t0)
		if err != nil {
			t.Fatal(err)
		}
		td, err := e.svc.Today(ctx, me, t0)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(s.Recall30d, td.Recall30d) {
			t.Errorf("stats and today disagree: %v vs %v", deref(s.Recall30d), deref(td.Recall30d))
		}
		return s.Recall30d
	}

	if recall() != nil {
		t.Error("no reviews at all must be null")
	}
	// First reviews only (one of them an again): nothing to measure yet.
	rev(x.ID, domain.Again, 40)
	rev(y.ID, domain.Again, 5)
	if recall() != nil {
		t.Error("first reviews are excluded, so this is still null")
	}
	rev(x.ID, domain.Again, 20) // in window, a lapse
	rev(x.ID, domain.Good, 10)
	rev(y.ID, domain.Hard, 3)
	rev(x.ID, domain.Easy, 31) // outside the window
	// Window reviews: x again, x good, y hard (y's first, an again, is left out).
	near(t, "recall_30d", recall(), 2.0/3.0)
}

func TestTodayCountsAndFocus(t *testing.T) {
	e := newEnv(t, 5, time.UTC)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		c := e.card("Xsvc", "Data", "", t0)
		e.schedule(c.ID, 5, 20) // due, since schedule() sets due in the future below
		s, _ := e.st.GetSchedule(ctx, me, c.ID)
		s.Due = t0.Add(-time.Hour)
		_ = e.st.PutSchedule(ctx, &s)
	}
	for i := 0; i < 2; i++ {
		c := e.card("Ysvc", "Data", "", t0)
		e.schedule(c.ID, 5, 20)
		s, _ := e.st.GetSchedule(ctx, me, c.ID)
		s.Due = t0.Add(-time.Hour)
		_ = e.st.PutSchedule(ctx, &s)
	}
	for i := 0; i < 7; i++ { // 7 new, but only 5 fit today
		e.card("Zsvc", "Data", "", t0.Add(time.Duration(i)*time.Minute))
	}
	// A card scheduled for later is not due.
	later := e.card("Xsvc", "Data", "", t0)
	e.schedule(later.ID, 5, 1)
	// Triage: proposed + blocked (cards and facts), stale and flagged.
	e.cardIn(domain.StateProposed, "S", "Data", "", t0)
	e.cardIn(domain.StateBlocked, "S", "Data", "", t0)
	e.cardIn(domain.StateStale, "S", "Data", "", t0)
	e.cardIn(domain.StateStale, "S", "Data", "", t0)
	e.cardIn(domain.StateFlagged, "S", "Data", "", t0)
	fact := func(st domain.ItemState, svc string) {
		e.n++
		it := domain.Item{ID: fmt.Sprintf("f%03d", e.n), Type: domain.TypeFact, State: st, Service: svc, Domain: "Data", Prompt: "p", Answer: "a",
			Excerpt: domain.Excerpt{SourceID: "int", Path: "a", SHA: "s", BlobSHA: "b"}, WrittenBy: "g/m", CreatedAt: t0}
		if err := e.st.CreateItem(ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	fact(domain.StateApproved, "Argosy")
	fact(domain.StateApproved, "Argosy")
	fact(domain.StateApproved, "Lyceum")
	fact(domain.StateProposed, "Argosy")
	fact(domain.StateStale, "Argosy")
	for i := 0; i < 8; i++ {
		if err := e.st.AddEvent(ctx, &store.Event{Kind: "drift", Service: "Argosy", Text: fmt.Sprintf("e%d", i), At: t0.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}

	td, err := e.svc.Today(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	if td.Date != "2026-11-29" || td.FactCount != 3 {
		t.Errorf("date %q, facts %d", td.Date, td.FactCount)
	}
	if !reflect.DeepEqual(td.Services, []store.ServiceCount{{Service: "Argosy", Count: 2}, {Service: "Lyceum", Count: 1}}) {
		t.Errorf("services = %+v", td.Services)
	}
	d := td.Due
	if d.Total != 10 || d.Review != 5 || d.New != 5 || d.Stale != 2 || d.Minutes != 8 {
		t.Errorf("due = %+v", d)
	}
	// Zsvc has 5 due (new) cards, Xsvc 3, Ysvc 2.
	if !reflect.DeepEqual(d.Focus, []string{"Zsvc", "Xsvc"}) {
		t.Errorf("focus = %v", d.Focus)
	}
	if td.Triage != (TriageCounts{Proposed: 3, Stale: 3, Flagged: 1}) {
		t.Errorf("triage = %+v", td.Triage)
	}
	if len(td.Recent) != 6 || td.Recent[0].Text != "e7" || td.Recent[5].Text != "e2" {
		t.Errorf("recent = %+v", td.Recent)
	}
	if td.Recall30d != nil {
		t.Error("no reviews, recall must be null")
	}
}

func TestTodayEmptyEstateHasNoNulls(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	td, err := e.svc.Today(context.Background(), me, t0)
	if err != nil {
		t.Fatal(err)
	}
	if td.Services == nil || td.Recent == nil || td.Fading == nil || td.Due.Focus == nil {
		t.Errorf("lists must be [] not null: %+v", td)
	}
	if td.Due.Total != 0 || td.Due.Minutes != 0 {
		t.Errorf("due = %+v", td.Due)
	}
}

func TestMinutesRoundUp(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	e.card("S", "Data", "", t0)
	td, _ := e.svc.Today(context.Background(), me, t0)
	if td.Due.Total != 1 || td.Due.Minutes != 1 {
		t.Errorf("one card at 45 s is a minute: %+v", td.Due)
	}
}

func TestFadingAndConcepts(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	type spec struct {
		service, concept string
		elapsed          float64 // days since the last review at stability 10
	}
	for _, s := range []spec{
		{"A", "one", 0},    // R 1
		{"A", "two", 10},   // 0.9
		{"A", "three", 40}, // low
		{"B", "three", 30}, // low, two services
		{"B", "four", 20},  // lower than two
		{"A", "five", 5},
	} {
		c := e.card(s.service, "Data", s.concept, t0)
		e.schedule(c.ID, 10, s.elapsed)
	}
	e.card("A", "Data", "unreviewed", t0) // no schedule: not fading
	e.card("A", "Data", "", t0)           // no concept: not a concept

	td, err := e.svc.Today(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(td.Fading) != 3 {
		t.Fatalf("fading = %+v", td.Fading)
	}
	if td.Fading[0].Concept != "three" || !reflect.DeepEqual(td.Fading[0].Services, []string{"A", "B"}) {
		t.Errorf("lowest = %+v", td.Fading[0])
	}
	if td.Fading[1].Concept != "four" || td.Fading[2].Concept != "two" {
		t.Errorf("order = %+v", td.Fading)
	}
	for i := 1; i < 3; i++ {
		if td.Fading[i].Recall < td.Fading[i-1].Recall {
			t.Errorf("not ascending: %+v", td.Fading)
		}
	}

	cs, err := e.svc.Concepts(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cs {
		names = append(names, c.Concept+"/"+c.Service)
	}
	want := []string{"five/A", "four/B", "one/A", "three/A", "three/B", "two/A", "unreviewed/A"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("concepts = %v", names)
	}
	if cs[6].Recall != nil || cs[6].Cards != 1 {
		t.Errorf("an unreviewed concept has null recall: %+v", cs[6])
	}
	near(t, "two recall", cs[5].Recall, 0.9)
}

func TestDriftFromEvents(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	// Two stale cards on compose.yml (one concept shared), one stale card on
	// another file whose event is older and duplicated, and an event whose
	// cards were already re-verified.
	mk := func(path, concept string, state domain.ItemState) {
		c := e.cardIn(state, "Svc", "Data", concept, t0)
		c.Excerpt.Path = path
		if err := e.st.UpdateItem(ctx, &c); err != nil {
			t.Fatal(err)
		}
	}
	mk("compose.yml", "Traefik entrypoints", domain.StateStale)
	mk("compose.yml", "Traefik entrypoints", domain.StateStale)
	mk("compose.yml", "Healthchecks", domain.StateStale)
	mk("compose.yml", "Approved again", domain.StateApproved)
	mk("other.yml", "Other", domain.StateStale)
	mk("fixed.yml", "Fixed", domain.StateApproved)
	ev := func(path, oldSHA, newSHA string, ago time.Duration, kind string) {
		if err := e.st.AddEvent(ctx, &store.Event{Kind: kind, Service: "Svc", SourceID: "int", Path: path, OldSHA: oldSHA, NewSHA: newSHA, Text: "t", At: t0.Add(-ago)}); err != nil {
			t.Fatal(err)
		}
	}
	ev("other.yml", "a1", "a2", 5*24*time.Hour, "drift") // superseded by the newer one below
	ev("other.yml", "a2", "a3", 2*24*time.Hour, "drift")
	ev("compose.yml", "c1", "c2", time.Hour, "drift")
	ev("fixed.yml", "f1", "f2", time.Hour, "drift")
	ev("compose.yml", "x", "y", time.Hour, "note")              // not a drift event
	ev("compose.yml", "old", "older", 40*24*time.Hour, "drift") // outside the window

	s, err := e.svc.Stats(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	want := []Drift{
		{SourceID: "int", Path: "compose.yml", OldSHA: "c1", NewSHA: "c2", Cards: 3, Concepts: []string{"Healthchecks", "Traefik entrypoints"}, At: t0.Add(-time.Hour)},
		{SourceID: "int", Path: "other.yml", OldSHA: "a2", NewSHA: "a3", Cards: 1, Concepts: []string{"Other"}, At: t0.Add(-48 * time.Hour)},
	}
	if !reflect.DeepEqual(s.Drift, want) {
		t.Errorf("drift =\n%+v\nwant\n%+v", s.Drift, want)
	}
}

func TestAuthorshipSortedByShare(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	for _, s := range []domain.Source{
		{ID: "low", Kind: "git", Service: "L", Sensitivity: domain.Internal, AICommits: 1, TotalCommits: 10},
		{ID: "high", Kind: "git", Service: "H", Sensitivity: domain.Internal, AICommits: 9, TotalCommits: 10},
		{ID: "none", Kind: "git", Service: "N", Sensitivity: domain.Internal},
	} {
		s := s
		if err := e.st.UpsertSource(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	s, err := e.svc.Stats(ctx, me, t0)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, a := range s.Authorship {
		order = append(order, a.SourceID)
	}
	if !reflect.DeepEqual(order, []string{"high", "low", "int", "none", "priv"}) {
		t.Errorf("order = %v", order)
	}
	if a := s.Authorship[0]; a.Service != "H" || a.AICommits != 9 || a.TotalCommits != 10 {
		t.Errorf("first = %+v", a)
	}
}

func TestStatsDueMatchesQueue(t *testing.T) {
	e := newEnv(t, 3, time.UTC)
	for i := 0; i < 6; i++ {
		e.card("S", "Data", "", t0.Add(time.Duration(i)*time.Minute))
	}
	s, err := e.svc.Stats(context.Background(), me, t0)
	if err != nil {
		t.Fatal(err)
	}
	if s.Due != (DueCounts{Total: 3, Review: 0, New: 3}) || len(e.queue(t0)) != 3 {
		t.Errorf("due = %+v", s.Due)
	}
}
