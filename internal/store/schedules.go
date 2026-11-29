package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const scheduleCols = `card_id, due, stability, difficulty, elapsed_days, scheduled_days,
	reps, lapses, fsrs_state, last_review`

func scanSchedule(sc scanner) (domain.Schedule, error) {
	var sch domain.Schedule
	var due string
	var last sql.NullString
	if err := sc.Scan(&sch.CardID, &due, &sch.Stability, &sch.Difficulty, &sch.ElapsedDays,
		&sch.ScheduledDays, &sch.Reps, &sch.Lapses, &sch.FSRSState, &last); err != nil {
		return sch, err
	}
	var err error
	if sch.Due, err = parseTime(due); err != nil {
		return sch, err
	}
	sch.LastReview, err = parseTimePtr(last)
	return sch, err
}

// PutSchedule inserts or replaces a card's schedule.
func (s *Store) PutSchedule(ctx context.Context, sch *domain.Schedule) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO schedules (`+scheduleCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(card_id) DO UPDATE SET
			due = excluded.due, stability = excluded.stability, difficulty = excluded.difficulty,
			elapsed_days = excluded.elapsed_days, scheduled_days = excluded.scheduled_days,
			reps = excluded.reps, lapses = excluded.lapses, fsrs_state = excluded.fsrs_state,
			last_review = excluded.last_review`,
		sch.CardID, fmtTime(sch.Due), sch.Stability, sch.Difficulty, sch.ElapsedDays,
		sch.ScheduledDays, sch.Reps, sch.Lapses, sch.FSRSState, fmtTimePtr(sch.LastReview))
	if err != nil {
		return fmt.Errorf("store: put schedule: %w", err)
	}
	return nil
}

// GetSchedule returns a card's schedule, or ErrNotFound for a new card.
func (s *Store) GetSchedule(ctx context.Context, cardID string) (domain.Schedule, error) {
	sch, err := scanSchedule(s.db.QueryRowContext(ctx,
		`SELECT `+scheduleCols+` FROM schedules WHERE card_id = ?`, cardID))
	if err != nil {
		return sch, notFound(err)
	}
	return sch, nil
}

func (s *Store) querySchedules(ctx context.Context, q string, args ...any) ([]domain.Schedule, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Schedule
	for rows.Next() {
		sch, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("store: schedules: %w", err)
		}
		out = append(out, sch)
	}
	return out, rows.Err()
}

// ListDue returns schedules due at or before the given time, oldest due first.
// It does not look at the card's state: the review package holds out stale and
// flagged cards.
func (s *Store) ListDue(ctx context.Context, before time.Time, limit int) ([]domain.Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleCols+` FROM schedules
		WHERE due <= ? ORDER BY due, card_id LIMIT ?`, fmtTime(before), limitOrAll(limit))
}

// ListSchedules returns every schedule.
func (s *Store) ListSchedules(ctx context.Context) ([]domain.Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleCols+` FROM schedules ORDER BY due, card_id`)
}

const reviewCols = `id, card_id, rating, suggested, answer, reviewed_at`

// AddReview records a rating, filling its id and time when empty.
func (s *Store) AddReview(ctx context.Context, r *domain.Review) error {
	r.ID = idOr(r.ID)
	r.ReviewedAt = nowIfZero(r.ReviewedAt)
	_, err := s.db.ExecContext(ctx, `INSERT INTO reviews (`+reviewCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ID, r.CardID, string(r.Rating), string(r.Suggested), r.Answer, fmtTime(r.ReviewedAt))
	if err != nil {
		return fmt.Errorf("store: add review: %w", err)
	}
	return nil
}

func (s *Store) queryReviews(ctx context.Context, q string, args ...any) ([]domain.Review, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: reviews: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Review
	for rows.Next() {
		var r domain.Review
		var rating, suggested, at string
		if err := rows.Scan(&r.ID, &r.CardID, &rating, &suggested, &r.Answer, &at); err != nil {
			return nil, fmt.Errorf("store: reviews: %w", err)
		}
		r.Rating, r.Suggested = domain.Rating(rating), domain.Rating(suggested)
		if r.ReviewedAt, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListReviews returns a card's reviews, oldest first.
func (s *Store) ListReviews(ctx context.Context, cardID string) ([]domain.Review, error) {
	return s.queryReviews(ctx, `SELECT `+reviewCols+` FROM reviews
		WHERE card_id = ? ORDER BY reviewed_at, id`, cardID)
}

// ReviewsSince returns every review at or after t, oldest first.
func (s *Store) ReviewsSince(ctx context.Context, t time.Time) ([]domain.Review, error) {
	return s.queryReviews(ctx, `SELECT `+reviewCols+` FROM reviews
		WHERE reviewed_at >= ? ORDER BY reviewed_at, id`, fmtTime(t))
}

// ListAllReviews returns every review, oldest first. The review package reads
// the whole log to derive first reviews, history and recall; a personal deck
// keeps it small enough that this beats a query per statistic.
func (s *Store) ListAllReviews(ctx context.Context) ([]domain.Review, error) {
	return s.queryReviews(ctx, `SELECT `+reviewCols+` FROM reviews ORDER BY reviewed_at, id`)
}

// RecordReview writes a card's new schedule and its review row in one
// transaction, so a crash cannot leave a rating without its reschedule.
func (s *Store) RecordReview(ctx context.Context, sch *domain.Schedule, r *domain.Review) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: record review: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	r.ID = idOr(r.ID)
	r.ReviewedAt = nowIfZero(r.ReviewedAt)
	if _, err := tx.ExecContext(ctx, `INSERT INTO schedules (`+scheduleCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(card_id) DO UPDATE SET
			due = excluded.due, stability = excluded.stability, difficulty = excluded.difficulty,
			elapsed_days = excluded.elapsed_days, scheduled_days = excluded.scheduled_days,
			reps = excluded.reps, lapses = excluded.lapses, fsrs_state = excluded.fsrs_state,
			last_review = excluded.last_review`,
		sch.CardID, fmtTime(sch.Due), sch.Stability, sch.Difficulty, sch.ElapsedDays,
		sch.ScheduledDays, sch.Reps, sch.Lapses, sch.FSRSState, fmtTimePtr(sch.LastReview)); err != nil {
		return fmt.Errorf("store: record review: schedule: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO reviews (`+reviewCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ID, r.CardID, string(r.Rating), string(r.Suggested), r.Answer, fmtTime(r.ReviewedAt)); err != nil {
		return fmt.Errorf("store: record review: review: %w", err)
	}
	return tx.Commit()
}
