package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

func scanThread(sc scanner) (domain.Thread, error) {
	var t domain.Thread
	var mode, created, updated string
	if err := sc.Scan(&t.ID, &t.UserID, &mode, &t.Title, &created, &updated); err != nil {
		return t, err
	}
	t.Mode = domain.ThreadMode(mode)
	var err error
	if t.CreatedAt, err = parseTime(created); err != nil {
		return t, err
	}
	t.UpdatedAt, err = parseTime(updated)
	return t, err
}

// CreateThread inserts a thread, filling its id and times when empty. The
// thread must name its user.
func (s *Store) CreateThread(ctx context.Context, t *domain.Thread) error {
	if t.UserID == "" {
		return ErrNoUser
	}
	t.ID = idOr(t.ID)
	t.CreatedAt = nowIfZero(t.CreatedAt)
	t.UpdatedAt = nowIfZero(t.UpdatedAt)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO threads (`+threadCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.UserID, string(t.Mode), t.Title, fmtTime(t.CreatedAt), fmtTime(t.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: create thread: %w", err)
	}
	return nil
}

const threadCols = `id, user_id, mode, title, created_at, updated_at`

// ListThreads returns one user's threads, most recently touched first.
func (s *Store) ListThreads(ctx context.Context, userID string) ([]domain.Thread, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+threadCols+`
		FROM threads WHERE user_id = ? ORDER BY updated_at DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list threads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Thread{}
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list threads: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetThread returns one thread whoever owns it: the chat job reads it this way.
// A request on behalf of a user checks Thread.UserID (chat.Service does).
func (s *Store) GetThread(ctx context.Context, id string) (domain.Thread, error) {
	t, err := scanThread(s.db.QueryRowContext(ctx,
		`SELECT `+threadCols+` FROM threads WHERE id = ?`, id))
	if err != nil {
		return t, notFound(err)
	}
	return t, nil
}

// TouchThread sets a thread's updated_at to now.
func (s *Store) TouchThread(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE threads SET updated_at = ? WHERE id = ?`,
		fmtTime(time.Now()), id)
	if err != nil {
		return fmt.Errorf("store: touch thread: %w", err)
	}
	return affected(res)
}

const messageCols = `id, thread_id, role, state, body, claims, citations, sources, provider, error, created_at`

func messageArgs(m *domain.Message) ([]any, error) {
	claims, err := jsonArray(m.Claims)
	if err != nil {
		return nil, err
	}
	cites, err := jsonArray(m.Citations)
	if err != nil {
		return nil, err
	}
	sources, err := jsonArray(m.Sources)
	if err != nil {
		return nil, err
	}
	return []any{m.ID, m.ThreadID, m.Role, m.State, m.Body, claims, cites, sources,
		m.Provider, m.Error, fmtTime(m.CreatedAt)}, nil
}

// AddMessage inserts a message, filling its id and time when empty.
func (s *Store) AddMessage(ctx context.Context, m *domain.Message) error {
	m.ID = idOr(m.ID)
	m.CreatedAt = nowIfZero(m.CreatedAt)
	args, err := messageArgs(m)
	if err != nil {
		return fmt.Errorf("store: add message: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO messages (`+messageCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	if err != nil {
		return fmt.Errorf("store: add message: %w", err)
	}
	return nil
}

// UpdateMessage rewrites the whole row of an existing message, which is how a
// pending answer is filled in.
func (s *Store) UpdateMessage(ctx context.Context, m *domain.Message) error {
	args, err := messageArgs(m)
	if err != nil {
		return fmt.Errorf("store: update message: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET thread_id = ?, role = ?, state = ?,
		body = ?, claims = ?, citations = ?, sources = ?, provider = ?, error = ?, created_at = ?
		WHERE id = ?`, append(args[1:], m.ID)...)
	if err != nil {
		return fmt.Errorf("store: update message: %w", err)
	}
	return affected(res)
}

// ListMessages returns a thread's messages, oldest first.
func (s *Store) ListMessages(ctx context.Context, threadID string) ([]domain.Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+messageCols+` FROM messages
		WHERE thread_id = ? ORDER BY created_at, id`, threadID)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Message{}
	for rows.Next() {
		var m domain.Message
		var claims, cites, sources, created string
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.Role, &m.State, &m.Body, &claims, &cites,
			&sources, &m.Provider, &m.Error, &created); err != nil {
			return nil, fmt.Errorf("store: list messages: %w", err)
		}
		if m.Claims, err = unmarshalArray[domain.Claim](claims); err != nil {
			return nil, fmt.Errorf("store: message claims: %w", err)
		}
		if m.Citations, err = unmarshalArray[domain.Citation](cites); err != nil {
			return nil, fmt.Errorf("store: message citations: %w", err)
		}
		if m.Sources, err = unmarshalArray[domain.Excerpt](sources); err != nil {
			return nil, fmt.Errorf("store: message sources: %w", err)
		}
		if m.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
