// Package app builds the one object graph a codedrip process runs on: the
// estate, its store, the sources, the redactor, the providers behind their
// router, and the job queue. Subcommands and the HTTP server both start here,
// so there is one place where a provider could be constructed without the
// router or a prompt without the redactor, and it does neither.
package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/review"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// App is the wired process.
type App struct {
	Logger   *slog.Logger
	Estate   *estate.Estate
	Store    *store.Store
	Syncer   *source.Syncer
	Redactor *redact.Redactor
	Router   *provider.Router
	Queue    *queue.Queue
	Review   *review.Service
}

// Open loads the estate file, opens and migrates its store, and wires the
// rest. An estate is required: a process with no profile has nothing to serve
// and no boundary to enforce.
func Open(ctx context.Context, estatePath string, logger *slog.Logger) (*App, error) {
	est, err := estate.Load(estatePath)
	if err != nil {
		return nil, fmt.Errorf("no usable estate file (set --estate or CODEDRIP_ESTATE): %w", err)
	}
	providers := make(map[string]provider.Provider, len(est.Providers))
	for id, spec := range est.Providers {
		p, err := provider.New(spec)
		if err != nil {
			return nil, fmt.Errorf("provider %s: %w", id, err)
		}
		providers[id] = p
	}
	st, err := store.Open(ctx, est.Store)
	if err != nil {
		return nil, err
	}
	a := &App{
		Logger:   logger,
		Estate:   est,
		Store:    st,
		Syncer:   source.NewSyncer(st, est, logger),
		Redactor: redact.New(est.Redaction),
		Router:   provider.NewRouter(providers, est.Routing),
		Queue:    queue.New(st, queue.Options{Logger: logger}),
	}
	// New registers the grade handler on the queue.
	a.Review = review.New(review.Config{
		Store: st, Queue: a.Queue, Router: a.Router, Redactor: a.Redactor, Settings: est.Review,
	})
	return a, nil
}

// Close releases the store.
func (a *App) Close() error { return a.Store.Close() }
