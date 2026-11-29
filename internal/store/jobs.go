package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const jobCols = `id, kind, state, sensitivity, payload, result, provider, redactions,
	attempts, error, created_at, started_at, finished_at`

func scanJob(sc scanner) (domain.Job, error) {
	var j domain.Job
	var kind, state, sens, payload, result, redactions, created string
	var started, finished sql.NullString
	if err := sc.Scan(&j.ID, &kind, &state, &sens, &payload, &result, &j.Provider, &redactions,
		&j.Attempts, &j.Error, &created, &started, &finished); err != nil {
		return j, err
	}
	j.Kind, j.State, j.Sensitivity = domain.JobKind(kind), domain.JobState(state), domain.Sensitivity(sens)
	j.Payload = []byte(payload)
	if result != "" {
		j.Result = []byte(result)
	}
	if redactions != "" && redactions != "{}" {
		if err := json.Unmarshal([]byte(redactions), &j.Redactions); err != nil {
			return j, fmt.Errorf("redactions: %w", err)
		}
	}
	var err error
	if j.CreatedAt, err = parseTime(created); err != nil {
		return j, err
	}
	if j.StartedAt, err = parseTimePtr(started); err != nil {
		return j, err
	}
	j.FinishedAt, err = parseTimePtr(finished)
	return j, err
}

func redactionsJSON(m map[string]int) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	return string(b), err
}

// CreateJob inserts a job, filling its id, creation time and, when empty, the
// queued state.
func (s *Store) CreateJob(ctx context.Context, j *domain.Job) error {
	j.ID = idOr(j.ID)
	j.CreatedAt = nowIfZero(j.CreatedAt)
	if j.State == "" {
		j.State = domain.JobQueued
	}
	red, err := redactionsJSON(j.Redactions)
	if err != nil {
		return fmt.Errorf("store: create job: %w", err)
	}
	payload := j.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, string(j.Kind), string(j.State), string(j.Sensitivity), string(payload),
		string(j.Result), j.Provider, red, j.Attempts, j.Error, fmtTime(j.CreatedAt),
		fmtTimePtr(j.StartedAt), fmtTimePtr(j.FinishedAt))
	if err != nil {
		return fmt.Errorf("store: create job: %w", err)
	}
	return nil
}

// NextJob atomically takes the oldest queued or waiting job: it becomes
// running with started_at set and one more attempt. ErrNotFound when none.
func (s *Store) NextJob(ctx context.Context) (*domain.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: next job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	j, err := scanJob(tx.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs
		WHERE state IN ('queued', 'waiting') ORDER BY created_at, id LIMIT 1`))
	if err != nil {
		return nil, notFound(err)
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE jobs SET state = 'running', started_at = ?, attempts = attempts + 1 WHERE id = ?`,
		fmtTime(now), j.ID); err != nil {
		return nil, fmt.Errorf("store: next job: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: next job: %w", err)
	}
	j.State, j.StartedAt = domain.JobRunning, &now
	j.Attempts++
	return &j, nil
}

// UpdateJob rewrites the whole row of an existing job.
func (s *Store) UpdateJob(ctx context.Context, j *domain.Job) error {
	red, err := redactionsJSON(j.Redactions)
	if err != nil {
		return fmt.Errorf("store: update job: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET kind = ?, state = ?, sensitivity = ?,
		payload = ?, result = ?, provider = ?, redactions = ?, attempts = ?, error = ?,
		created_at = ?, started_at = ?, finished_at = ? WHERE id = ?`,
		string(j.Kind), string(j.State), string(j.Sensitivity), string(j.Payload), string(j.Result),
		j.Provider, red, j.Attempts, j.Error, fmtTime(j.CreatedAt),
		fmtTimePtr(j.StartedAt), fmtTimePtr(j.FinishedAt), j.ID)
	if err != nil {
		return fmt.Errorf("store: update job: %w", err)
	}
	return affected(res)
}

// GetJob returns one job.
func (s *Store) GetJob(ctx context.Context, id string) (*domain.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	return &j, nil
}

// ListJobs returns jobs in the given states (all when empty), newest first.
func (s *Store) ListJobs(ctx context.Context, states []domain.JobState, limit int) ([]domain.Job, error) {
	q := `SELECT ` + jobCols + ` FROM jobs`
	var args []any
	if len(states) > 0 {
		q += ` WHERE state IN (?` + strings.Repeat(",?", len(states)-1) + `)`
		for _, st := range states {
			args = append(args, string(st))
		}
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC, id LIMIT ?`,
		append(args, limitOrAll(limit))...)
	if err != nil {
		return nil, fmt.Errorf("store: list jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list jobs: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// RequeueRunning puts jobs a crashed process left running back in the queue.
func (s *Store) RequeueRunning(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = 'queued' WHERE state = 'running'`); err != nil {
		return fmt.Errorf("store: requeue running jobs: %w", err)
	}
	return nil
}
