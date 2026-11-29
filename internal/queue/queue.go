// Package queue is the persisted job queue. One worker runs jobs one at a time,
// because the local GPU serves one request at a time.
//
// A handler that cannot find an allowed provider returns an error wrapping
// provider.ErrNoProvider; the job then waits and is retried after a backoff,
// and the wait does not count as a failure (CLAUDE.md invariant 4: a job waits,
// it is never rerouted to a provider that may not see it).
package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/provider"
)

// Store is the persistence the queue needs. *store.Store satisfies it.
type Store interface {
	CreateJob(ctx context.Context, j *domain.Job) error
	UpdateJob(ctx context.Context, j *domain.Job) error
	GetJob(ctx context.Context, id string) (*domain.Job, error)
	// ListJobs returns jobs in any of the states, oldest first.
	ListJobs(ctx context.Context, states []domain.JobState, limit int) ([]domain.Job, error)
	// RequeueRunning puts jobs a crash left running back in the queue.
	RequeueRunning(ctx context.Context) error
}

// Handler does the work of one job. Its result is stored as JSON. It records
// which provider ran and what was redacted by setting job.Provider and
// job.Redactions, which the worker persists.
type Handler func(ctx context.Context, job *domain.Job) (result any, err error)

// Options tunes timing; the zero value is the production setting.
type Options struct {
	// Idle is how long the worker sleeps with nothing runnable.
	Idle time.Duration
	// BackoffStart and BackoffMax bound the wait between tries of a job that
	// found no provider; it doubles each time.
	BackoffStart, BackoffMax time.Duration
	// MaxAttempts is how many times a failing job runs before it is failed.
	MaxAttempts int
	// RetryDelay is the pause before a failed job's next attempt.
	RetryDelay time.Duration
	Now        func() time.Time
	Logger     *slog.Logger
}

func (o *Options) defaults() {
	if o.Idle == 0 {
		o.Idle = 2 * time.Second
	}
	if o.BackoffStart == 0 {
		o.BackoffStart = 30 * time.Second
	}
	if o.BackoffMax == 0 {
		o.BackoffMax = 10 * time.Minute
	}
	if o.MaxAttempts == 0 {
		o.MaxAttempts = 3
	}
	if o.RetryDelay == 0 {
		o.RetryDelay = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// scanLimit bounds how many open jobs one pass looks at.
const scanLimit = 500

// Queue runs persisted jobs through registered handlers.
type Queue struct {
	st  Store
	opt Options
	// kick wakes an idle worker.
	kick chan struct{}

	mu       sync.Mutex
	handlers map[domain.JobKind]Handler
	// notBefore is in memory only. After a restart every open job is eligible
	// at once, which at worst costs one extra look for a provider.
	notBefore map[string]time.Time
	waits     map[string]int
}

// New builds a Queue over a store.
func New(st Store, opt Options) *Queue {
	opt.defaults()
	return &Queue{
		st:        st,
		opt:       opt,
		kick:      make(chan struct{}, 1),
		handlers:  map[domain.JobKind]Handler{},
		notBefore: map[string]time.Time{},
		waits:     map[string]int{},
	}
}

// MaxAttempts is how many times a failing job runs before it is failed. A
// handler that has to tell the user a job is over reads it to know whether the
// attempt it is on is the last.
func (q *Queue) MaxAttempts() int { return q.opt.MaxAttempts }

// Handle registers the handler for a job kind. Register before Run.
func (q *Queue) Handle(kind domain.JobKind, h Handler) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[kind] = h
}

// Enqueue persists a job and wakes the worker.
func (q *Queue) Enqueue(ctx context.Context, kind domain.JobKind, sens domain.Sensitivity, payload any) (*domain.Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("queue: encode payload: %w", err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	j := &domain.Job{
		ID:          hex.EncodeToString(id),
		Kind:        kind,
		State:       domain.JobQueued,
		Sensitivity: sens,
		Payload:     raw,
		CreatedAt:   q.opt.Now().UTC(),
	}
	if err := q.st.CreateJob(ctx, j); err != nil {
		return nil, err
	}
	q.Kick()
	return j, nil
}

// Kick wakes the worker, for example after a provider comes back.
func (q *Queue) Kick() {
	select {
	case q.kick <- struct{}{}:
	default:
	}
}

// Run is the worker loop. It returns when ctx is done.
func (q *Queue) Run(ctx context.Context) error {
	if err := q.st.RequeueRunning(ctx); err != nil {
		return fmt.Errorf("queue: requeue running jobs: %w", err)
	}
	for ctx.Err() == nil {
		ran, err := q.runOne(ctx)
		if err != nil {
			q.opt.Logger.Error("queue: worker pass failed", "error", err.Error())
		}
		if ran {
			continue
		}
		select {
		case <-ctx.Done():
		case <-q.kick:
		case <-time.After(q.opt.Idle):
		}
	}
	return nil
}

// next picks the oldest open job that is eligible now. It does not use a
// "take the oldest" store call: that would hand back a waiting job still in
// backoff every time and block newer runnable ones.
func (q *Queue) next(ctx context.Context) (*domain.Job, error) {
	jobs, err := q.st.ListJobs(ctx, []domain.JobState{domain.JobQueued, domain.JobWaiting}, scanLimit)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(jobs, func(i, k int) bool { return jobs[i].CreatedAt.Before(jobs[k].CreatedAt) })
	now := q.opt.Now()
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range jobs {
		if nb, ok := q.notBefore[jobs[i].ID]; ok && now.Before(nb) {
			continue
		}
		return &jobs[i], nil
	}
	return nil, nil
}

// runOne runs at most one job and reports whether it did.
func (q *Queue) runOne(ctx context.Context) (bool, error) {
	job, err := q.next(ctx)
	if err != nil || job == nil {
		return false, err
	}
	q.mu.Lock()
	h, ok := q.handlers[job.Kind]
	q.mu.Unlock()

	now := q.opt.Now().UTC()
	job.State = domain.JobRunning
	job.Attempts++
	job.StartedAt = &now
	if err := q.st.UpdateJob(ctx, job); err != nil {
		return false, err
	}
	if !ok {
		return true, q.finish(ctx, job, domain.JobFailed, fmt.Errorf("no handler for job kind %q", job.Kind))
	}

	result, herr := q.call(ctx, h, job)

	// A shutdown mid-job leaves it unfinished, not failed or waiting.
	wctx := context.WithoutCancel(ctx)
	switch {
	case herr == nil:
		raw, merr := json.Marshal(result)
		if merr != nil {
			return true, q.finish(wctx, job, domain.JobFailed, fmt.Errorf("encode result: %w", merr))
		}
		job.Result = raw
		return true, q.finish(wctx, job, domain.JobDone, nil)
	case ctx.Err() != nil:
		job.State = domain.JobQueued
		job.Attempts--
		return true, q.st.UpdateJob(wctx, job)
	case errors.Is(herr, provider.ErrNoProvider):
		return true, q.wait(wctx, job, herr)
	case job.Attempts >= q.opt.MaxAttempts:
		return true, q.finish(wctx, job, domain.JobFailed, herr)
	default:
		q.mu.Lock()
		q.notBefore[job.ID] = q.opt.Now().Add(q.opt.RetryDelay)
		q.mu.Unlock()
		job.State = domain.JobQueued
		job.Error = herr.Error()
		return true, q.st.UpdateJob(wctx, job)
	}
}

// call runs a handler and turns a panic into an error so one bad job cannot
// take the worker down.
func (q *Queue) call(ctx context.Context, h Handler, job *domain.Job) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, job)
}

// wait parks a job with no allowed provider. Waiting is not a failure, so the
// attempt is given back.
func (q *Queue) wait(ctx context.Context, job *domain.Job, reason error) error {
	q.mu.Lock()
	n := q.waits[job.ID]
	q.waits[job.ID] = n + 1
	d := q.opt.BackoffStart << min(n, 30)
	if d > q.opt.BackoffMax || d <= 0 {
		d = q.opt.BackoffMax
	}
	q.notBefore[job.ID] = q.opt.Now().Add(d)
	q.mu.Unlock()

	job.State = domain.JobWaiting
	job.Attempts--
	job.Error = reason.Error()
	return q.st.UpdateJob(ctx, job)
}

// finish records a terminal state.
func (q *Queue) finish(ctx context.Context, job *domain.Job, state domain.JobState, cause error) error {
	now := q.opt.Now().UTC()
	job.State = state
	job.FinishedAt = &now
	if cause != nil {
		job.Error = cause.Error()
	} else {
		job.Error = ""
	}
	q.mu.Lock()
	delete(q.notBefore, job.ID)
	delete(q.waits, job.ID)
	q.mu.Unlock()
	return q.st.UpdateJob(ctx, job)
}
