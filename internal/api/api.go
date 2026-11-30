// Package api is CodeDrip's HTTP surface: /healthz, the JSON API under /api/,
// and the embedded web app behind a SPA fallback.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Einlanzerous/codedrip/internal/app"
	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/review"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
	"github.com/Einlanzerous/codedrip/internal/webui"
)

// Deps is what the handlers need. Later tickets add the store, the estate and
// the providers here.
type Deps struct {
	// Version is bare semver or "dev" (PRINCIPLES §4); the caller never guesses it.
	Version string
	// Commit is the full 40-hex sha, or nil.
	Commit *string
	Logger *slog.Logger
	// Web is the built app. Nil means the embedded one (webui.FS()).
	Web fs.FS

	// Estate, Store and Syncer are nil only in tests of the shell; the estate
	// routes are registered when Estate and Store are set.
	Estate *estate.Estate
	Store  *store.Store
	Syncer *source.Syncer
	// ProviderStatus reports which providers answer right now. Nil means
	// providers are reported as not checked.
	ProviderStatus func(ctx context.Context) map[string]ProviderStatus

	// App is the wired process. When set, New fills the fields above from it;
	// handlers that need the queue, the router or the redactor read it here.
	App *app.App
	// Review serves the queue, ratings, stats and today routes. Filled from App
	// when that is set.
	Review *review.Service
	// Verifier checks Cloudflare Access assertions when the estate has an
	// access section. serve passes the real one; tests pass a fake.
	Verifier Verifier
}

type api struct {
	Deps
	// access is the estate's access section, nil when there is none.
	access *domain.AccessSettings
	owners map[string]bool
	// unconfiguredOnce logs the "assertions but no access section" warning once.
	unconfiguredOnce sync.Once
}

// New returns the router. /healthz and the /api/ catch-all are registered
// ahead of the SPA, so neither can ever be answered with the shell.
func New(deps Deps) http.Handler {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if deps.Web == nil {
		deps.Web = webui.FS()
	}
	if deps.App != nil {
		deps.Logger = deps.App.Logger
		deps.Estate, deps.Store, deps.Syncer = deps.App.Estate, deps.App.Store, deps.App.Syncer
		deps.Review = deps.App.Review
		router := deps.App.Router
		deps.ProviderStatus = func(ctx context.Context) map[string]ProviderStatus {
			out := map[string]ProviderStatus{}
			for id, st := range router.Status(ctx) {
				out[id] = ProviderStatus{Up: st.Up, Detail: st.Detail}
			}
			return out
		}
	}
	a := &api{Deps: deps}
	if deps.Estate != nil && deps.Estate.Access != nil {
		a.access = deps.Estate.Access
		a.owners = map[string]bool{}
		for _, o := range a.access.Owners {
			a.owners[o] = true
		}
	}

	// Every /api/ route, the JSON 404 included, runs behind identify.
	// /healthz and the SPA shell do not: health is unauthenticated by
	// PRINCIPLES §4, and the shell holds no estate data.
	apiMux := http.NewServeMux()
	// Register /api/ routes here, above the catch-all.
	apiMux.HandleFunc("GET /api/v1/me", a.me)
	a.registerEstate(apiMux)
	a.registerItems(apiMux)
	a.registerReview(apiMux)
	a.registerChat(apiMux)
	apiMux.HandleFunc("/api/", a.apiNotFound)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.Handle("/api/", a.identify(apiMux))
	mux.Handle("/", a.spa())
	return mux
}

type health struct {
	Status  string  `json:"status"`
	Version string  `json:"version"`
	SHA     *string `json:"sha"`
}

func (a *api) healthz(w http.ResponseWriter, r *http.Request) {
	if a.Store != nil {
		if err := a.Store.Ping(r.Context()); err != nil {
			a.Logger.Error("healthz: store ping failed", "error", err.Error())
			writeJSON(w, http.StatusServiceUnavailable, health{Status: "degraded", Version: a.Version, SHA: a.Commit})
			return
		}
	}
	writeJSON(w, http.StatusOK, health{Status: "ok", Version: a.Version, SHA: a.Commit})
}

// apiNotFound keeps an unmatched /api/ request from falling through to the SPA.
func (a *api) apiNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "no such API route")
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: msg}})
}

// spa serves a file from the build as itself and any other path as index.html,
// so vue-router can route it. Under /assets/ a missing file is a 404: answering
// a stale script URL with HTML would only fail later, and more confusingly.
func (a *api) spa() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "index.html" {
			a.shell(w)
			return
		}
		if a.serveFile(w, r, name) {
			return
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		a.shell(w)
	})
}

// shell serves index.html, or 503 when there is no build.
func (a *api) shell(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-cache")
	body, err := fs.ReadFile(a.Web, "index.html")
	if err != nil {
		http.Error(w, "web UI not built (run make web-build)", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body)
}

// serveFile writes name from the build if it is a regular file there, and
// reports whether it did.
func (a *api) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	f, err := a.Web.Open(name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.Logger.Error("opening a web file failed", "error", err)
		}
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	// A zero modtime keeps Last-Modified off; the hash in the name is the version.
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}
