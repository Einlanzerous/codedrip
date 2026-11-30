package review

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/store"
)

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// me is the local owner; alice is a second learner on the same deck.
const (
	me    = domain.LocalUserID
	alice = "alice@example.com"
)

// fakeProvider stands in for a model. down makes Up fail.
type fakeProvider struct {
	spec  domain.ProviderSpec
	down  bool
	reply string
	err   error
	reqs  []provider.Request
}

func (f *fakeProvider) Spec() domain.ProviderSpec { return f.spec }
func (f *fakeProvider) Up(context.Context) error {
	if f.down {
		return errors.New("down")
	}
	return nil
}
func (f *fakeProvider) Complete(_ context.Context, r provider.Request) (provider.Response, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return provider.Response{}, f.err
	}
	return provider.Response{Text: f.reply, Label: f.spec.Label()}, nil
}

type env struct {
	t    *testing.T
	svc  *Service
	st   *store.Store
	q    *queue.Queue
	prov *fakeProvider
	n    int
}

func newEnv(t *testing.T, maxNew int, loc *time.Location) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, s := range []domain.Source{
		{ID: "int", Kind: "git", Service: "Svc", Sensitivity: domain.Internal},
		{ID: "priv", Kind: "git", Service: "Svc", Sensitivity: domain.Private},
	} {
		s := s
		if err := st.UpsertSource(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	prov := &fakeProvider{spec: domain.ProviderSpec{ID: "g", Model: "m", MaxSensitivity: domain.Private},
		reply: `{"rating":"good","why":"It names the right port."}`}
	router := provider.NewRouter(map[string]provider.Provider{"g": prov}, domain.Routing{Grader: []string{"g"}})
	q := queue.New(st, queue.Options{
		Idle: 5 * time.Millisecond, BackoffStart: 10 * time.Millisecond, BackoffMax: 10 * time.Millisecond,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	svc := New(Config{
		Store: st, Queue: q, Router: router, Redactor: redact.New(domain.RedactionSettings{}),
		Settings: domain.ReviewSettings{TargetRecall: 0.9, MaxNewPerDay: maxNew}, Loc: loc,
		Now: func() time.Time { return t0 },
	})
	return &env{t: t, svc: svc, st: st, q: q, prov: prov}
}

// card inserts a card in the given state, approved at approvedAt.
func (e *env) cardIn(state domain.ItemState, service, dom, concept string, approvedAt time.Time) domain.Item {
	e.t.Helper()
	e.n++
	it := domain.Item{
		ID: fmt.Sprintf("c%03d", e.n), Type: domain.TypeCard, State: state,
		Service: service, Domain: dom, Concept: concept,
		Prompt: "Which port does it listen on?", Answer: "8080",
		Excerpt:   domain.Excerpt{SourceID: "int", Path: "a.go", SHA: "s", BlobSHA: "b", Text: "x", Quote: "x"},
		WrittenBy: "g/m", CreatedAt: approvedAt,
	}
	if state == domain.StateApproved {
		it.ApprovedAt = &approvedAt
	}
	if err := e.st.CreateItem(context.Background(), &it); err != nil {
		e.t.Fatal(err)
	}
	return it
}

func (e *env) card(service, dom, concept string, approvedAt time.Time) domain.Item {
	return e.cardIn(domain.StateApproved, service, dom, concept, approvedAt)
}

func (e *env) rate(id string, r domain.Rating, now time.Time) domain.Schedule {
	e.t.Helper()
	sch, _, err := e.svc.Rate(context.Background(), me, id, r, "", "", now)
	if err != nil {
		e.t.Fatal(err)
	}
	return sch
}

func (e *env) queue(now time.Time) []ReviewCard {
	e.t.Helper()
	out, err := e.svc.Queue(context.Background(), me, now)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func ids(q []ReviewCard) []string {
	out := []string{}
	for _, c := range q {
		out = append(out, c.Item.ID)
	}
	return out
}

func TestFirstRatingOfANewCard(t *testing.T) {
	// The library's first-rating steps with short-term learning on: again 1 min,
	// hard 5 min, good 10 min (all Learning), easy graduates straight to Review.
	cases := []struct {
		rating domain.Rating
		state  int
		in     time.Duration
	}{
		{domain.Again, 1, time.Minute},
		{domain.Hard, 1, 5 * time.Minute},
		{domain.Good, 1, 10 * time.Minute},
		{domain.Easy, 2, 0}, // days, checked below
	}
	for _, tc := range cases {
		t.Run(string(tc.rating), func(t *testing.T) {
			e := newEnv(t, 8, time.UTC)
			c := e.card("Svc", "Data", "k", t0)
			ctx := context.Background()
			if _, err := e.st.GetSchedule(ctx, me, c.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("approval must not create a schedule: %v", err)
			}
			sch, rev, err := e.svc.Rate(ctx, me, c.ID, tc.rating, "typed", domain.Hard, t0)
			if err != nil {
				t.Fatal(err)
			}
			if sch.FSRSState != tc.state || sch.Reps != 1 || sch.Lapses != 0 {
				t.Errorf("schedule = %+v", sch)
			}
			if tc.rating == domain.Easy {
				if sch.ScheduledDays < 1 || !sch.Due.Equal(t0.Add(time.Duration(sch.ScheduledDays)*24*time.Hour)) {
					t.Errorf("easy should schedule whole days: %+v", sch)
				}
			} else if !sch.Due.Equal(t0.Add(tc.in)) {
				t.Errorf("due = %v, want %v", sch.Due, t0.Add(tc.in))
			}
			if sch.Stability <= 0 || sch.Difficulty <= 0 || sch.LastReview == nil || !sch.LastReview.Equal(t0) {
				t.Errorf("memory state missing: %+v", sch)
			}
			// The review is the owner's pick; the suggestion is only a record.
			if rev.Rating != tc.rating || rev.Suggested != domain.Hard || rev.Answer != "typed" {
				t.Errorf("review = %+v", rev)
			}
			stored, err := e.st.GetSchedule(ctx, me, c.ID)
			if err != nil || !reflect.DeepEqual(stored, sch) {
				t.Errorf("stored schedule differs: %+v vs %+v (%v)", stored, sch, err)
			}
			if rs, _ := e.st.ListReviews(ctx, me, c.ID); len(rs) != 1 || rs[0].Rating != tc.rating {
				t.Errorf("reviews = %+v", rs)
			}
		})
	}
}

func TestReviewsMoveACardThroughLearningIntoReview(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	c := e.card("Svc", "Data", "k", t0)

	s1 := e.rate(c.ID, domain.Good, t0)
	if s1.FSRSState != 1 {
		t.Fatalf("after one good: %+v", s1)
	}
	s2 := e.rate(c.ID, domain.Good, s1.Due)
	if s2.FSRSState != 2 || s2.ScheduledDays < 1 {
		t.Fatalf("a second good should graduate the card: %+v", s2)
	}
	prev := s2.ScheduledDays
	at := s2.Due
	for i := 0; i < 3; i++ {
		s := e.rate(c.ID, domain.Good, at)
		if s.FSRSState != 2 || s.ScheduledDays <= prev {
			t.Fatalf("interval did not grow: %d after %d (%+v)", s.ScheduledDays, prev, s)
		}
		prev, at = s.ScheduledDays, s.Due
	}
}

func TestLapse(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	c := e.card("Svc", "Data", "k", t0)
	s := e.rate(c.ID, domain.Easy, t0)
	if s.FSRSState != 2 {
		t.Fatal("setup")
	}
	before := s.Stability
	lapsed := e.rate(c.ID, domain.Again, s.Due)
	if lapsed.FSRSState != 3 || lapsed.Lapses != 1 || !lapsed.Due.Equal(s.Due.Add(5*time.Minute)) {
		t.Errorf("lapse = %+v", lapsed)
	}
	if lapsed.Stability >= before {
		t.Errorf("stability should fall on a lapse: %v -> %v", before, lapsed.Stability)
	}
}

func TestPreviewEqualsRecorded(t *testing.T) {
	e := newEnv(t, 20, time.UTC)
	ratings := []domain.Rating{domain.Again, domain.Hard, domain.Good, domain.Easy}
	type pair struct {
		id string
		r  domain.Rating
	}
	var all []pair
	for _, r := range ratings { // four new cards
		all = append(all, pair{e.card("Svc", "Data", "k", t0).ID, r})
	}
	for _, r := range ratings { // four cards already in Review, due now
		c := e.card("Svc", "Data", "k", t0)
		first := e.rate(c.ID, domain.Easy, t0.Add(-40*24*time.Hour))
		if first.Due.After(t0) {
			t.Fatalf("setup: %v", first.Due)
		}
		all = append(all, pair{c.ID, r})
	}
	byID := map[string]ReviewCard{}
	for _, c := range e.queue(t0) {
		byID[c.Item.ID] = c
	}
	for _, p := range all {
		card, ok := byID[p.id]
		if !ok {
			t.Fatalf("%s not in the queue", p.id)
		}
		want := map[domain.Rating]string{
			domain.Again: card.Intervals.Again, domain.Hard: card.Intervals.Hard,
			domain.Good: card.Intervals.Good, domain.Easy: card.Intervals.Easy,
		}[p.r]
		sch := e.rate(p.id, p.r, t0)
		if got := FormatInterval(sch.Due.Sub(t0)); got != want {
			t.Errorf("%s %s: previewed %q, recorded %q", p.id, p.r, want, got)
		}
	}
}

func TestDailyNewLimitAcrossALocalDayBoundary(t *testing.T) {
	loc := time.FixedZone("test", -5*3600)
	e := newEnv(t, 2, loc)
	for i := 0; i < 5; i++ {
		e.card("Svc", "Data", "k", t0.Add(time.Duration(i)*time.Minute))
	}
	day1 := time.Date(2026, 11, 29, 23, 30, 0, 0, loc)
	q := e.queue(day1)
	if len(q) != 2 || !q[0].New || q[0].Item.ID != "c001" || q[1].Item.ID != "c002" {
		t.Fatalf("oldest-approved first, capped at 2: %v", ids(q))
	}
	e.rate("c001", domain.Again, day1)
	e.rate("c002", domain.Again, day1)

	// The same local day: the allowance is spent, and the two cards just rated
	// are only due again after a minute.
	if q := e.queue(day1.Add(5 * time.Minute)); len(q) != 2 || q[0].New || q[1].New {
		t.Fatalf("no new card after the limit: %v", ids(q))
	}
	// Half an hour on it is the next local day: two more new cards, after the
	// two due ones.
	day2 := day1.Add(time.Hour)
	q = e.queue(day2)
	if got := ids(q); !reflect.DeepEqual(got, []string{"c001", "c002", "c003", "c004"}) || !q[2].New || !q[3].New {
		t.Fatalf("next day: %v", got)
	}
}

func TestOnlyApprovedCardsAreQueued(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	keep := e.card("Svc", "Data", "k", t0)
	newCard := e.card("Svc", "Data", "k2", t0.Add(time.Minute))
	states := []domain.ItemState{domain.StateStale, domain.StateFlagged, domain.StateProposed, domain.StateBlocked, domain.StateRejected}
	var others []string
	for _, st := range states {
		c := e.cardIn(st, "Svc", "Data", "x", t0)
		// A schedule row that is due must not bring the card back.
		if err := e.st.PutSchedule(ctx, &domain.Schedule{UserID: me, CardID: c.ID, Due: t0.Add(-time.Hour), Stability: 3, Difficulty: 5, FSRSState: 2, LastReview: &t0}); err != nil {
			t.Fatal(err)
		}
		others = append(others, c.ID)
	}
	// An approved card that goes stale after being scheduled drops out too.
	late := e.card("Svc", "Data", "k3", t0)
	e.rate(late.ID, domain.Easy, t0.Add(-60*24*time.Hour))
	if got := ids(e.queue(t0)); len(got) != 3 {
		t.Fatalf("setup: %v", got)
	}
	if err := e.st.SetItemState(ctx, late.ID, domain.StateStale, "moved"); err != nil {
		t.Fatal(err)
	}
	if got := ids(e.queue(t0)); !reflect.DeepEqual(got, []string{keep.ID, newCard.ID}) {
		t.Errorf("queue = %v (held out: %v)", got, others)
	}
}

func TestQueueOrderAndHistory(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	older := e.card("Svc", "Data", "a", t0)
	newer := e.card("Svc", "Data", "b", t0)
	e.card("Svc", "Data", "c", t0.Add(time.Hour)) // new, approved later
	// older is due 2 days ago, newer 1 day ago: older is first.
	sa := e.rate(older.ID, domain.Easy, t0.Add(-40*24*time.Hour))
	sb := e.rate(newer.ID, domain.Easy, t0.Add(-35*24*time.Hour))
	if !sa.Due.Before(sb.Due) {
		t.Fatal("setup")
	}
	q := e.queue(t0)
	if got := ids(q); !reflect.DeepEqual(got, []string{older.ID, newer.ID, "c003"}) {
		t.Fatalf("order = %v", got)
	}
	h := q[0].History
	if h.Reviews != 1 || h.LastRating == nil || *h.LastRating != domain.Easy || h.LastIntervalDays != sa.ScheduledDays {
		t.Errorf("history = %+v", h)
	}
	if q[0].New || q[0].Schedule == nil || !q[2].New || q[2].Schedule != nil || q[2].History.Reviews != 0 || q[2].History.LastRating != nil {
		t.Errorf("new/schedule flags wrong: %+v %+v", q[0], q[2])
	}
	if q[2].Intervals != (Intervals{Again: "1 min", Hard: "5 min", Good: "10 min", Easy: q[2].Intervals.Easy}) {
		t.Errorf("new-card intervals = %+v", q[2].Intervals)
	}
}

func TestRateRefusals(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	for _, st := range []domain.ItemState{domain.StateStale, domain.StateFlagged, domain.StateProposed, domain.StateBlocked, domain.StateRejected} {
		c := e.cardIn(st, "Svc", "Data", "x", t0)
		if _, _, err := e.svc.Rate(ctx, me, c.ID, domain.Good, "", "", t0); !errors.Is(err, ErrNotReviewable) {
			t.Errorf("%s: err = %v", st, err)
		}
	}
	if _, _, err := e.svc.Rate(ctx, me, "nope", domain.Good, "", "", t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown card: %v", err)
	}
	c := e.card("Svc", "Data", "x", t0)
	if _, _, err := e.svc.Rate(ctx, me, c.ID, "meh", "", "", t0); !errors.Is(err, ErrBadRating) {
		t.Errorf("bad rating: %v", err)
	}
	if _, _, err := e.svc.Rate(ctx, me, c.ID, domain.Good, "", "meh", t0); !errors.Is(err, ErrBadRating) {
		t.Errorf("bad suggestion: %v", err)
	}
	if rs, _ := e.st.ListAllReviews(ctx, me); len(rs) != 0 {
		t.Errorf("a refused rating wrote a review: %+v", rs)
	}
}

func TestFlag(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	c := e.card("Svc", "Data", "x", t0)
	it, err := e.svc.Flag(ctx, c.ID, "the port is wrong")
	if err != nil || it.State != domain.StateFlagged || it.FlagReason != "the port is wrong" {
		t.Fatalf("flag = %+v, %v", it, err)
	}
	if _, err := e.svc.Flag(ctx, c.ID, "again"); !errors.Is(err, ErrNotReviewable) {
		t.Errorf("flagging twice: %v", err)
	}
	p := e.cardIn(domain.StateProposed, "Svc", "Data", "x", t0)
	if _, err := e.svc.Flag(ctx, p.ID, "x"); !errors.Is(err, ErrNotReviewable) {
		t.Errorf("a proposed item cannot be flagged: %v", err)
	}
	if _, err := e.svc.Flag(ctx, "nope", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestScheduleRoundTripIsLossless(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	ctx := context.Background()
	c := e.card("Svc", "Data", "x", t0)
	at := t0.Add(123456789 * time.Nanosecond) // sub-second precision must survive
	for _, r := range []domain.Rating{domain.Good, domain.Good, domain.Good, domain.Again, domain.Hard, domain.Easy} {
		sch := e.rate(c.ID, r, at)
		got, err := e.st.GetSchedule(ctx, me, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, sch) {
			t.Fatalf("store round trip:\n got %+v\nwant %+v", got, sch)
		}
		if back := fromCard(me, c.ID, toCard(got)); !reflect.DeepEqual(back, got) {
			t.Fatalf("card mapping:\n got %+v\nwant %+v", back, got)
		}
		at = sch.Due
	}
	// A schedule that has never been reviewed has a nil LastReview, not year 1.
	z := domain.Schedule{UserID: me, CardID: c.ID, Due: t0, FSRSState: 0}
	if back := fromCard(me, c.ID, toCard(z)); back.LastReview != nil {
		t.Errorf("nil LastReview came back as %v", back.LastReview)
	}
}

func TestRetrievabilityUsesTheForgettingCurve(t *testing.T) {
	e := newEnv(t, 8, time.UTC)
	sch := domain.Schedule{UserID: me, CardID: "x", Due: t0, Stability: 10, Difficulty: 5, FSRSState: 2, LastReview: &t0}
	// FSRS defines stability as the time for retrievability to fall to 90%.
	if got := e.svc.Retrievability(sch, t0.Add(10*24*time.Hour)); math.Abs(got-0.9) > 1e-9 {
		t.Errorf("R(S) = %v, want 0.9", got)
	}
	if got := e.svc.Retrievability(sch, t0); math.Abs(got-1) > 1e-9 {
		t.Errorf("R(0) = %v, want 1", got)
	}
	if got := e.svc.Retrievability(sch, t0.Add(-time.Hour)); got != 1 {
		t.Errorf("a clock before the last review must not give NaN: %v", got)
	}
}

func TestFormatInterval(t *testing.T) {
	min, hr, day := time.Minute, time.Hour, 24*time.Hour
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "1 min"},
		{30 * time.Second, "1 min"},
		{time.Minute, "1 min"},
		{10 * min, "10 min"},
		{59 * min, "59 min"},
		{59*min + 40*time.Second, "1 hour"},
		{90 * min, "2 hours"},
		{5 * hr, "5 hours"},
		{day, "1 day"},
		{4 * day, "4 days"},
		{16 * day, "16 days"},
		{29 * day, "29 days"},
		{30 * day, "1 month"},
		{37 * day, "1.2 months"},
		{61 * day, "2 months"},
		{90 * day, "3 months"},
		{200 * day, "6.6 months"},
		{365 * day, "1 year"},
		{500 * day, "1.4 years"},
		{36500 * day, "99.9 years"},
	}
	for _, tc := range cases {
		if got := FormatInterval(tc.d); got != tc.want {
			t.Errorf("FormatInterval(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}
