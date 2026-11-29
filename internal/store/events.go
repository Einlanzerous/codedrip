package store

import (
	"context"
	"fmt"
	"time"
)

// Event is a row of the events table: something the feed noticed, such as a
// source moving. There is no domain type for it yet.
type Event struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"` // "drift"
	Service  string    `json:"service"`
	SourceID string    `json:"source_id,omitempty"`
	Path     string    `json:"path,omitempty"`
	OldSHA   string    `json:"old_sha,omitempty"`
	NewSHA   string    `json:"new_sha,omitempty"`
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
}

// AddEvent inserts an event, filling its id and time when empty.
func (s *Store) AddEvent(ctx context.Context, e *Event) error {
	e.ID = idOr(e.ID)
	e.At = nowIfZero(e.At)
	_, err := s.db.ExecContext(ctx, `INSERT INTO events
		(id, kind, service, source_id, path, old_sha, new_sha, text, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Kind, e.Service, e.SourceID, e.Path, e.OldSHA, e.NewSHA, e.Text, fmtTime(e.At))
	if err != nil {
		return fmt.Errorf("store: add event: %w", err)
	}
	return nil
}

// ListEvents returns events at or after since, newest first. A zero limit
// means no limit.
func (s *Store) ListEvents(ctx context.Context, since time.Time, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, service, source_id, path,
		old_sha, new_sha, text, created_at FROM events
		WHERE created_at >= ? ORDER BY created_at DESC, id LIMIT ?`,
		fmtTime(since), limitOrAll(limit))
	if err != nil {
		return nil, fmt.Errorf("store: list events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var at string
		if err := rows.Scan(&e.ID, &e.Kind, &e.Service, &e.SourceID, &e.Path,
			&e.OldSHA, &e.NewSHA, &e.Text, &at); err != nil {
			return nil, fmt.Errorf("store: list events: %w", err)
		}
		if e.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// limitOrAll maps a zero or negative limit to SQLite's "no limit".
func limitOrAll(n int) int {
	if n <= 0 {
		return -1
	}
	return n
}
