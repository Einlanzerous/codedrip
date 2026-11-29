package store

import (
	"context"
	"fmt"
)

// FileKey names one file of one source.
type FileKey struct {
	SourceID string
	Path     string
}

// ItemCountsByFile counts every item grounded in each file, rejected ones
// included: the curriculum uses it to prefer files nothing has been written
// about, and a file whose items the owner rejected has been tried.
func (s *Store) ItemCountsByFile(ctx context.Context) (map[FileKey]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, path, COUNT(*) FROM items GROUP BY source_id, path`)
	if err != nil {
		return nil, fmt.Errorf("store: item counts by file: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[FileKey]int{}
	for rows.Next() {
		var k FileKey
		var n int
		if err := rows.Scan(&k.SourceID, &k.Path, &n); err != nil {
			return nil, fmt.Errorf("store: item counts by file: %w", err)
		}
		out[k] = n
	}
	return out, rows.Err()
}

// LearnedFactIDs returns the facts a card that is not rejected was made from.
func (s *Store) LearnedFactIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT fact_id FROM items
		WHERE type = 'card' AND fact_id != '' AND state != 'rejected'`)
	if err != nil {
		return nil, fmt.Errorf("store: learned facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: learned facts: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}
