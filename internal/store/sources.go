package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const sourceCols = `id, kind, service, location, pin, sensitivity, sha, file_count,
	synced_at, sync_error, ai_commits, total_commits`

func scanSource(sc scanner) (domain.Source, error) {
	var s domain.Source
	var synced sql.NullString
	var sens string
	if err := sc.Scan(&s.ID, &s.Kind, &s.Service, &s.Location, &s.Pin, &sens, &s.SHA,
		&s.FileCount, &synced, &s.SyncError, &s.AICommits, &s.TotalCommits); err != nil {
		return s, err
	}
	s.Sensitivity = domain.Sensitivity(sens)
	t, err := parseTimePtr(synced)
	if err != nil {
		return s, err
	}
	s.SyncedAt = t
	return s, nil
}

// UpsertSource inserts or replaces a source row and clears its removed mark.
func (s *Store) UpsertSource(ctx context.Context, src *domain.Source) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sources (`+sourceCols+`, removed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET
			kind = excluded.kind, service = excluded.service, location = excluded.location,
			pin = excluded.pin, sensitivity = excluded.sensitivity, sha = excluded.sha,
			file_count = excluded.file_count, synced_at = excluded.synced_at,
			sync_error = excluded.sync_error, ai_commits = excluded.ai_commits,
			total_commits = excluded.total_commits, removed = 0`,
		src.ID, src.Kind, src.Service, src.Location, src.Pin, string(src.Sensitivity), src.SHA,
		src.FileCount, fmtTimePtr(src.SyncedAt), src.SyncError, src.AICommits, src.TotalCommits)
	if err != nil {
		return fmt.Errorf("store: upsert source %s: %w", src.ID, err)
	}
	return nil
}

// ListSources returns the sources still in the estate, by id.
func (s *Store) ListSources(ctx context.Context) ([]domain.Source, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sourceCols+` FROM sources WHERE removed = 0 ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list sources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Source
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list sources: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetSource returns one source, including one marked removed: items grounded
// in it still need their parent.
func (s *Store) GetSource(ctx context.Context, id string) (domain.Source, error) {
	src, err := scanSource(s.db.QueryRowContext(ctx,
		`SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
	if err != nil {
		return src, notFound(err)
	}
	return src, nil
}

// MarkSourcesRemovedExcept marks every source not in ids as removed.
func (s *Store) MarkSourcesRemovedExcept(ctx context.Context, ids []string) error {
	q := `UPDATE sources SET removed = 1`
	var args []any
	if len(ids) > 0 {
		q += ` WHERE id NOT IN (?` + strings.Repeat(",?", len(ids)-1) + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("store: mark sources removed: %w", err)
	}
	return nil
}

// ReplaceFiles swaps a source's whole file set in one transaction.
func (s *Store) ReplaceFiles(ctx context.Context, sourceID string, files []domain.File) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: replace files: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE source_id = ?`, sourceID); err != nil {
		return fmt.Errorf("store: replace files: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO files
		(source_id, path, blob_sha, size, ai_commits, commits, last_commit_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("store: replace files: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, f := range files {
		if _, err := stmt.ExecContext(ctx, sourceID, f.Path, f.BlobSHA, f.Size,
			f.AICommits, f.Commits, fmtTimePtr(f.LastCommitAt)); err != nil {
			return fmt.Errorf("store: replace files: insert %s: %w", f.Path, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: replace files: %w", err)
	}
	return nil
}

const fileCols = `source_id, path, blob_sha, size, ai_commits, commits, last_commit_at`

func scanFile(sc scanner) (domain.File, error) {
	var f domain.File
	var last sql.NullString
	if err := sc.Scan(&f.SourceID, &f.Path, &f.BlobSHA, &f.Size, &f.AICommits, &f.Commits, &last); err != nil {
		return f, err
	}
	t, err := parseTimePtr(last)
	if err != nil {
		return f, err
	}
	f.LastCommitAt = t
	return f, nil
}

// ListFiles returns a source's files by path.
func (s *Store) ListFiles(ctx context.Context, sourceID string) ([]domain.File, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE source_id = ? ORDER BY path`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("store: list files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list files: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetFile returns one file of a source.
func (s *Store) GetFile(ctx context.Context, sourceID, path string) (domain.File, error) {
	f, err := scanFile(s.db.QueryRowContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE source_id = ? AND path = ?`, sourceID, path))
	if err != nil {
		return f, notFound(err)
	}
	return f, nil
}
