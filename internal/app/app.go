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

	"github.com/Einlanzerous/codedrip/internal/chat"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/generate"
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
	// Generate is generation, grounding and the Triage actions; it registers
	// the generate and check job handlers on Queue.
	Generate *generate.Service
	// Review is FSRS scheduling and stats; it registers the grade handler.
	Review *review.Service
	// Chat answers thread messages from estate excerpts; it registers the chat
	// job handler on Queue.
	Chat *chat.Service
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
	red := redact.New(est.Redaction)
	syncer := source.NewSyncer(st, est, logger)
	// Items quote redacted text, so re-verifying one must compare against the
	// file redacted the same way.
	syncer.SetContentFilter(generate.Redacted(red))
	router := provider.NewRouter(providers, est.Routing)
	q := queue.New(st, queue.Options{Logger: logger})
	gen := generate.New(generate.Options{Estate: est, Store: st, Syncer: syncer, Redactor: red,
		Router: router, Queue: q, Logger: logger})
	return &App{
		Logger:   logger,
		Estate:   est,
		Store:    st,
		Syncer:   syncer,
		Redactor: red,
		Router:   router,
		Queue:    q,
		Generate: gen,
		Review:   review.New(review.Config{Store: st, Queue: q, Router: router, Redactor: red, Settings: est.Review}),
		Chat: chat.New(chat.Options{Estate: est, Store: st, Redactor: red, Router: router, Queue: q,
			Generate: gen, Logger: logger}),
	}, nil
}

// Close releases the store.
func (a *App) Close() error { return a.Store.Close() }
