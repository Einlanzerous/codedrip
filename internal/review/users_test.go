package review

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// Two users rate the same shared card differently: each keeps an independent
// schedule, due date, review log, stats and today numbers.
func TestTwoUsersHaveIndependentProgress(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	c := e.card("Svc", "Data", "k", t0.Add(-time.Hour))

	mine, _, err := e.svc.Rate(ctx, me, c.ID, domain.Easy, "", "", t0)
	if err != nil {
		t.Fatal(err)
	}
	// alice still sees the card as new, with new-card intervals.
	q, err := e.svc.Queue(ctx, alice, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || !q[0].New || q[0].Schedule != nil || q[0].History.Reviews != 0 {
		t.Fatalf("alice's queue = %+v", q)
	}
	theirs, _, err := e.svc.Rate(ctx, alice, c.ID, domain.Again, "", "", t0)
	if err != nil {
		t.Fatal(err)
	}
	if mine.UserID != me || theirs.UserID != alice || mine.Due.Equal(theirs.Due) || mine.FSRSState == theirs.FSRSState {
		t.Fatalf("schedules not independent: mine %+v, theirs %+v", mine, theirs)
	}
	if got, _ := e.st.GetSchedule(ctx, me, c.ID); !reflect.DeepEqual(got, mine) {
		t.Errorf("alice's rating moved mine: %+v", got)
	}
	if rs, _ := e.st.ListReviews(ctx, me, c.ID); len(rs) != 1 || rs[0].Rating != domain.Easy {
		t.Errorf("my log = %+v", rs)
	}
	if rs, _ := e.st.ListReviews(ctx, alice, c.ID); len(rs) != 1 || rs[0].Rating != domain.Again {
		t.Errorf("alice's log = %+v", rs)
	}

	// Ten minutes on, alice's again-rated card is due again; mine (easy, days
	// away) is not.
	later := t0.Add(10 * time.Minute)
	if q, _ := e.svc.Queue(ctx, me, later); len(q) != 0 {
		t.Errorf("my queue = %v", ids(q))
	}
	if q, _ := e.svc.Queue(ctx, alice, later); len(q) != 1 || q[0].New || q[0].History.LastRating == nil || *q[0].History.LastRating != domain.Again {
		t.Errorf("alice's queue = %+v", q)
	}
	ms, _ := e.svc.Stats(ctx, me, later)
	as, _ := e.svc.Stats(ctx, alice, later)
	if ms.Due.Total != 0 || as.Due.Review != 1 {
		t.Errorf("stats due: mine %+v, alice %+v", ms.Due, as.Due)
	}
	if *ms.Grid[0].Cells[3] == *as.Grid[0].Cells[3] {
		t.Errorf("grid recall should differ: %v", *ms.Grid[0].Cells[3])
	}
	mt, _ := e.svc.Today(ctx, me, later)
	at, _ := e.svc.Today(ctx, alice, later)
	if mt.Due.Total != 0 || at.Due.Total != 1 {
		t.Errorf("today due: mine %+v, alice %+v", mt.Due, at.Due)
	}
	// A third learner has touched nothing.
	if q, _ := e.svc.Queue(ctx, "bob@example.com", later); len(q) != 1 || !q[0].New {
		t.Errorf("bob's queue = %+v", q)
	}
}

// max_new_per_day is a per-user budget: my new cards today do not use up
// alice's.
func TestDailyNewLimitIsPerUser(t *testing.T) {
	e := newEnv(t, 2, time.UTC)
	for i := range 4 {
		e.card("Svc", "Data", "k", t0.Add(time.Duration(i-10)*time.Minute))
	}
	for _, c := range e.queue(t0) {
		e.rate(c.Item.ID, domain.Good, t0)
	}
	if q := e.queue(t0.Add(time.Minute)); len(q) != 0 {
		t.Fatalf("my budget is spent, queue = %v", ids(q))
	}
	q, _ := e.svc.Queue(context.Background(), alice, t0.Add(time.Minute))
	if len(q) != 2 || !q[0].New {
		t.Errorf("alice's queue = %v, want her own two new cards", ids(q))
	}
}

// A user's learned facts lead that user's new cards; other users see the same
// cards oldest-approved first.
func TestLearnedCardsComeFirstForTheLearner(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	old := e.card("Svc", "Data", "k", t0.Add(-3*time.Hour))
	mid := e.card("Svc", "Data", "k", t0.Add(-2*time.Hour))
	learnedCard := e.card("Svc", "Data", "k", t0.Add(-time.Hour))
	learnedCard.FactID = "fact-1"
	fact := domain.Item{ID: "fact-1", Type: domain.TypeFact, State: domain.StateApproved, Service: "Svc", Domain: "Data",
		Prompt: "p", Answer: "a", WrittenBy: "g/m", CreatedAt: t0,
		Excerpt: domain.Excerpt{SourceID: "int", Path: "a.go", SHA: "s", BlobSHA: "b", Text: "x", Quote: "x"}}
	if err := e.st.CreateItem(ctx, &fact); err != nil {
		t.Fatal(err)
	}
	if err := e.st.UpdateItem(ctx, &learnedCard); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddLearn(ctx, alice, "fact-1", t0); err != nil {
		t.Fatal(err)
	}
	q, _ := e.svc.Queue(ctx, alice, t0)
	if got, want := ids(q), []string{learnedCard.ID, old.ID, mid.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("alice's order = %v, want %v", got, want)
	}
	if got, want := ids(e.queue(t0)), []string{old.ID, mid.ID, learnedCard.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("my order = %v, want %v", got, want)
	}
}
