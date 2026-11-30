package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrExists is returned when a row the caller meant to create is already
// there.
var ErrExists = errors.New("store: already exists")

// AddLearn records that a user asked to learn a fact. It is ErrExists when that
// user already has. The insert is the conflict check, so two quick clicks
// cannot both pass it.
func (s *Store) AddLearn(ctx context.Context, userID, factID string, at time.Time) error {
	if userID == "" {
		return ErrNoUser
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO learns (user_id, fact_id, created_at)
		VALUES (?, ?, ?) ON CONFLICT(user_id, fact_id) DO NOTHING`, userID, factID, fmtTime(nowIfZero(at)))
	if err != nil {
		return fmt.Errorf("store: add learn: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("store: add learn: %w", err)
	} else if n == 0 {
		return ErrExists
	}
	return nil
}

// DeleteLearn removes a user's learn row. It undoes AddLearn when the card
// proposal that should follow it could not be queued.
func (s *Store) DeleteLearn(ctx context.Context, userID, factID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM learns WHERE user_id = ? AND fact_id = ?`, userID, factID); err != nil {
		return fmt.Errorf("store: delete learn: %w", err)
	}
	return nil
}

// LearnedBy returns the facts one user asked to learn.
func (s *Store) LearnedBy(ctx context.Context, userID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT fact_id FROM learns WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: learned by: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: learned by: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}
