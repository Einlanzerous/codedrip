// Package review schedules cards with FSRS, builds the review session, records
// each user's ratings and derives the learning statistics. The cards are shared;
// schedules, reviews and learned facts are per user, so every method that reads
// progress takes the user id.
//
// CLAUDE.md invariant 2 shapes it: FSRS alone computes a schedule, and the only
// rating that is ever recorded is the one the user picked. A model may suggest
// a rating (grade.go) but its output is stored on the job and nowhere else.
package review

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	fsrs "github.com/open-spaced-repetition/go-fsrs/v3"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/store"
)

var (
	// ErrNotReviewable means the item is not an approved card, so it can be
	// neither rated, flagged nor graded. The API answers 409.
	ErrNotReviewable = errors.New("review: only an approved card can be reviewed")
	// ErrBadRating means a rating is not one of again, hard, good, easy.
	ErrBadRating = errors.New("review: rating must be again, hard, good or easy")
)

// Config wires a Service.
type Config struct {
	Store    *store.Store
	Queue    *queue.Queue
	Router   *provider.Router
	Redactor *redact.Redactor
	Settings domain.ReviewSettings
	// Loc decides what "today" means for the daily new-card limit. Nil is the
	// machine's local zone.
	Loc *time.Location
	// Now is the clock the HTTP handlers read. Every method that depends on
	// time also takes it as an argument, so tests never use this.
	Now func() time.Time
}

// Service is the review engine.
type Service struct {
	st       *store.Store
	queue    *queue.Queue
	router   *provider.Router
	redactor *redact.Redactor
	settings domain.ReviewSettings
	loc      *time.Location
	params   fsrs.Parameters
	// Now is the clock for callers that have none of their own.
	Now func() time.Time
}

// New builds the Service and registers the grade handler on the queue.
func New(c Config) *Service {
	params := fsrs.DefaultParam()
	if t := c.Settings.TargetRecall; t > 0 && t < 1 {
		params.RequestRetention = t
	}
	s := &Service{
		st: c.Store, queue: c.Queue, router: c.Router, redactor: c.Redactor,
		settings: c.Settings, loc: c.Loc, params: params, Now: c.Now,
	}
	if s.loc == nil {
		s.loc = time.Local
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if c.Queue != nil {
		c.Queue.Handle(domain.JobGrade, s.handleGrade)
	}
	return s
}

// scheduler returns a fresh FSRS value. The library writes a seed into its
// parameters while scheduling, so one shared value would race across requests.
func (s *Service) scheduler() *fsrs.FSRS { return fsrs.NewFSRS(s.params) }

func toRating(r domain.Rating) (fsrs.Rating, error) {
	switch r {
	case domain.Again:
		return fsrs.Again, nil
	case domain.Hard:
		return fsrs.Hard, nil
	case domain.Good:
		return fsrs.Good, nil
	case domain.Easy:
		return fsrs.Easy, nil
	}
	return 0, ErrBadRating
}

// ValidRating reports whether r is one of the four ratings.
func ValidRating(r domain.Rating) bool {
	_, err := toRating(r)
	return err == nil
}

// toCard maps a stored schedule to the library's card. A nil LastReview is the
// zero time, which is what the library uses for "never".
func toCard(sch domain.Schedule) fsrs.Card {
	c := fsrs.Card{
		Due:           sch.Due,
		Stability:     sch.Stability,
		Difficulty:    sch.Difficulty,
		ElapsedDays:   uint64(max(sch.ElapsedDays, 0)),
		ScheduledDays: uint64(max(sch.ScheduledDays, 0)),
		Reps:          uint64(max(sch.Reps, 0)),
		Lapses:        uint64(max(sch.Lapses, 0)),
		State:         fsrs.State(sch.FSRSState),
	}
	if sch.LastReview != nil {
		c.LastReview = *sch.LastReview
	}
	return c
}

// fromCard is the inverse of toCard. fsrs_state keeps the library's enum
// (0 New, 1 Learning, 2 Review, 3 Relearning).
func fromCard(userID, cardID string, c fsrs.Card) domain.Schedule {
	sch := domain.Schedule{
		UserID:        userID,
		CardID:        cardID,
		Due:           c.Due.UTC(),
		Stability:     c.Stability,
		Difficulty:    c.Difficulty,
		ElapsedDays:   int(c.ElapsedDays),
		ScheduledDays: int(c.ScheduledDays),
		Reps:          int(c.Reps),
		Lapses:        int(c.Lapses),
		FSRSState:     int(c.State),
	}
	if !c.LastReview.IsZero() {
		t := c.LastReview.UTC()
		sch.LastReview = &t
	}
	return sch
}

// Retrievability is the chance the card is recalled at now, from the library's
// own forgetting curve. Time before the last review counts as no elapsed time,
// which the curve would otherwise turn into NaN.
func (s *Service) Retrievability(sch domain.Schedule, now time.Time) float64 {
	c := toCard(sch)
	if c.State == fsrs.New || c.Stability <= 0 {
		return 0
	}
	if now.Before(c.LastReview) {
		now = c.LastReview
	}
	return s.scheduler().GetRetrievability(c, now)
}

// Intervals are the button labels: what each rating would schedule from now.
type Intervals struct {
	Again string `json:"again"`
	Hard  string `json:"hard"`
	Good  string `json:"good"`
	Easy  string `json:"easy"`
}

// History summarises a card's past for the review screen.
type History struct {
	Reviews    int            `json:"reviews"`
	LastRating *domain.Rating `json:"last_rating"`
	// LastIntervalDays is the interval the card's latest review scheduled.
	LastIntervalDays int `json:"last_interval_days"`
}

// ReviewCard is one entry of the session.
type ReviewCard struct {
	Item domain.Item `json:"item"`
	// Schedule is nil for a new card.
	Schedule  *domain.Schedule `json:"schedule"`
	New       bool             `json:"new"`
	Intervals Intervals        `json:"intervals"`
	History   History          `json:"history"`
}

func intervalsOf(rec fsrs.RecordLog, now time.Time) Intervals {
	f := func(r fsrs.Rating) string { return FormatInterval(rec[r].Card.Due.Sub(now)) }
	return Intervals{Again: f(fsrs.Again), Hard: f(fsrs.Hard), Good: f(fsrs.Good), Easy: f(fsrs.Easy)}
}

// snapshot is everything the queue and the statistics derive from, read once.
type snapshot struct {
	now     time.Time
	cards   []domain.Item // approved cards, newest first
	sched   map[string]domain.Schedule
	reviews []domain.Review // oldest first
	byCard  map[string][]domain.Review
	// first is each card's first review: the one that makes it "not new" and
	// that recall statistics leave out.
	first map[string]domain.Review
	// learned is the facts this user asked to learn; their cards lead the
	// user's new cards.
	learned map[string]bool
}

func (s *Service) load(ctx context.Context, userID string, now time.Time) (*snapshot, error) {
	cards, _, err := s.st.ListItems(ctx, store.ItemFilter{
		Types: []domain.ItemType{domain.TypeCard}, States: []domain.ItemState{domain.StateApproved},
	})
	if err != nil {
		return nil, err
	}
	schedules, err := s.st.ListSchedules(ctx, userID)
	if err != nil {
		return nil, err
	}
	reviews, err := s.st.ListAllReviews(ctx, userID)
	if err != nil {
		return nil, err
	}
	learned, err := s.st.LearnedBy(ctx, userID)
	if err != nil {
		return nil, err
	}
	sn := &snapshot{
		now: now.UTC(), cards: cards, reviews: reviews, learned: learned,
		sched:  make(map[string]domain.Schedule, len(schedules)),
		byCard: map[string][]domain.Review{}, first: map[string]domain.Review{},
	}
	for _, sch := range schedules {
		sn.sched[sch.CardID] = sch
	}
	for _, r := range reviews {
		sn.byCard[r.CardID] = append(sn.byCard[r.CardID], r)
		if _, ok := sn.first[r.CardID]; !ok {
			sn.first[r.CardID] = r
		}
	}
	return sn, nil
}

type dueEntry struct {
	item  domain.Item
	sched domain.Schedule
}

// session is the ordered queue: due reviews, then the day's new cards.
type session struct {
	due []dueEntry
	new []domain.Item
}

func (s *Service) dayStart(now time.Time) time.Time {
	y, m, d := now.In(s.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, s.loc)
}

// plan orders the session. Only approved cards are in the snapshot, so a stale
// or flagged card with a schedule row never appears.
func (s *Service) plan(sn *snapshot) session {
	var ses session
	var fresh []domain.Item
	for _, it := range sn.cards {
		if sch, ok := sn.sched[it.ID]; ok {
			if !sch.Due.After(sn.now) {
				ses.due = append(ses.due, dueEntry{it, sch})
			}
			continue
		}
		fresh = append(fresh, it)
	}
	sort.SliceStable(ses.due, func(i, k int) bool {
		a, b := ses.due[i], ses.due[k]
		if !a.sched.Due.Equal(b.sched.Due) {
			return a.sched.Due.Before(b.sched.Due)
		}
		return a.item.ID < b.item.ID
	})
	approvedAt := func(it domain.Item) time.Time {
		if it.ApprovedAt != nil {
			return *it.ApprovedAt
		}
		return it.CreatedAt
	}
	// The deck is shared, so a card someone else asked for is new to this
	// user too; the ones this user asked for come first.
	sort.SliceStable(fresh, func(i, k int) bool {
		li, lk := fresh[i].FactID != "" && sn.learned[fresh[i].FactID], fresh[k].FactID != "" && sn.learned[fresh[k].FactID]
		if li != lk {
			return li
		}
		a, b := approvedAt(fresh[i]), approvedAt(fresh[k])
		if !a.Equal(b) {
			return a.Before(b)
		}
		return fresh[i].ID < fresh[k].ID
	})

	start := s.dayStart(sn.now)
	today := 0
	for _, r := range sn.first {
		if !r.ReviewedAt.Before(start) && !r.ReviewedAt.After(sn.now) {
			today++
		}
	}
	budget := max(s.settings.MaxNewPerDay-today, 0)
	ses.new = fresh[:min(budget, len(fresh))]
	return ses
}

func (sn *snapshot) history(cardID string, sch *domain.Schedule) History {
	rs := sn.byCard[cardID]
	h := History{Reviews: len(rs)}
	if len(rs) > 0 {
		last := rs[len(rs)-1].Rating
		h.LastRating = &last
	}
	if sch != nil {
		h.LastIntervalDays = sch.ScheduledDays
	}
	return h
}

// Queue is one user's review session at now: that user's cards due at or
// before now, oldest due first, then new cards (the facts the user learned
// first, then oldest-approved first), up to max_new_per_day minus the cards the
// user first reviewed today (in the configured zone).
func (s *Service) Queue(ctx context.Context, userID string, now time.Time) ([]ReviewCard, error) {
	now = now.UTC()
	sn, err := s.load(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	ses := s.plan(sn)
	out := make([]ReviewCard, 0, len(ses.due)+len(ses.new))
	for _, e := range ses.due {
		sch := e.sched
		out = append(out, ReviewCard{
			Item: e.item, Schedule: &sch,
			Intervals: intervalsOf(s.scheduler().Repeat(toCard(sch), now), now),
			History:   sn.history(e.item.ID, &sch),
		})
	}
	for _, it := range ses.new {
		out = append(out, ReviewCard{
			Item: it, New: true,
			Intervals: intervalsOf(s.scheduler().Repeat(fsrs.NewCard(), now), now),
			History:   sn.history(it.ID, nil),
		})
	}
	return out, nil
}

// approvedCard loads an item and refuses anything but an approved card.
func (s *Service) approvedCard(ctx context.Context, id string) (domain.Item, error) {
	it, err := s.st.GetItem(ctx, id)
	if err != nil {
		return it, err
	}
	if it.Type != domain.TypeCard || it.State != domain.StateApproved {
		return it, ErrNotReviewable
	}
	return it, nil
}

// Rate records a user's rating and reschedules that user's copy of the card
// with FSRS at now; nobody else's schedule moves. The schedule is recomputed
// here and not taken from an earlier preview, but the library is deterministic
// (no fuzz), so the two agree for the same now. suggested is stored as a
// record and has no effect on the schedule.
func (s *Service) Rate(ctx context.Context, userID, cardID string, rating domain.Rating, answer string, suggested domain.Rating, now time.Time) (domain.Schedule, domain.Review, error) {
	fr, err := toRating(rating)
	if err != nil {
		return domain.Schedule{}, domain.Review{}, err
	}
	if suggested != "" && !ValidRating(suggested) {
		return domain.Schedule{}, domain.Review{}, fmt.Errorf("suggested: %w", ErrBadRating)
	}
	if _, err := s.approvedCard(ctx, cardID); err != nil {
		return domain.Schedule{}, domain.Review{}, err
	}
	now = now.UTC()
	card := fsrs.NewCard()
	switch cur, err := s.st.GetSchedule(ctx, userID, cardID); {
	case err == nil:
		card = toCard(cur)
	case !errors.Is(err, store.ErrNotFound):
		return domain.Schedule{}, domain.Review{}, err
	}
	next := fromCard(userID, cardID, s.scheduler().Next(card, now, fr).Card)
	rev := domain.Review{UserID: userID, CardID: cardID, Rating: rating, Suggested: suggested, Answer: answer, ReviewedAt: now}
	if err := s.st.RecordReview(ctx, &next, &rev); err != nil {
		return domain.Schedule{}, domain.Review{}, err
	}
	return next, rev, nil
}

// Flag takes an approved item out of the deck as wrong; it then shows under
// Triage, Flagged. An empty reason is recorded as a generic one.
func (s *Service) Flag(ctx context.Context, id, reason string) (domain.Item, error) {
	it, err := s.st.GetItem(ctx, id)
	if err != nil {
		return it, err
	}
	if it.State != domain.StateApproved {
		return it, ErrNotReviewable
	}
	if reason == "" {
		reason = "flagged as wrong"
	}
	if err := s.st.SetItemState(ctx, id, domain.StateFlagged, reason); err != nil {
		return it, err
	}
	return s.st.GetItem(ctx, id)
}

// FormatInterval renders a scheduled interval for a rating button: whole
// minutes under an hour, whole hours under a day, whole days under 30, then
// months and years to one decimal with a trailing ".0" dropped ("10 min",
// "4 days", "1.2 months", "2 months").
func FormatInterval(d time.Duration) string {
	if mins := int(math.Round(d.Minutes())); mins < 60 {
		return fmt.Sprintf("%d min", max(mins, 1))
	}
	if hours := int(math.Round(d.Hours())); hours < 24 {
		return unit(float64(hours), "hour")
	}
	days := math.Round(d.Hours() / 24)
	switch {
	case days < 30:
		return unit(days, "day")
	case days < 365:
		return unit(math.Round(days/30.4375*10)/10, "month")
	}
	return unit(math.Round(days/365.25*10)/10, "year")
}

// unit formats v with at most one decimal and pluralises everything but "1".
func unit(v float64, name string) string {
	s := strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
	if s != "1" {
		name += "s"
	}
	return s + " " + name
}
