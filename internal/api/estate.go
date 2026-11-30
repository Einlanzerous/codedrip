package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// ProviderStatus is one provider's liveness, supplied by whatever owns the
// providers.
type ProviderStatus struct {
	Up     bool
	Detail string
}

func (a *api) registerEstate(mux *http.ServeMux) {
	if a.Estate == nil || a.Store == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/estate", a.getEstate)
	if a.Syncer == nil {
		return
	}
	mux.HandleFunc("POST /api/v1/sources/sync", a.ownerOnly(a.startSync))
	mux.HandleFunc("POST /api/v1/items/{id}/reverify", a.ownerOnly(a.reverify))
}

type providerJSON struct {
	ID             string             `json:"id"`
	Kind           string             `json:"kind"`
	Model          string             `json:"model"`
	Label          string             `json:"label"`
	MaxSensitivity domain.Sensitivity `json:"max_sensitivity"`
	Web            bool               `json:"web"`
	Up             bool               `json:"up"`
	Detail         string             `json:"detail"`
}

type routingJSON struct {
	Writer  []string `json:"writer"`
	Checker []string `json:"checker"`
	Grader  []string `json:"grader"`
	Chat    []string `json:"chat"`
	Rules   []string `json:"rules"`
}

type redactionJSON struct {
	Classes   []string `json:"classes"`
	DenyHosts int      `json:"deny_hosts"`
}

type estateJSON struct {
	ID         string                `json:"id"`
	Title      string                `json:"title"`
	Meta       string                `json:"meta"`
	Peers      []domain.Peer         `json:"peers"`
	Store      string                `json:"store"`
	ConfigPath string                `json:"config_path,omitempty"`
	ConfigYAML string                `json:"config_yaml,omitempty"`
	Sources    []domain.Source       `json:"sources"`
	Providers  []providerJSON        `json:"providers"`
	Routing    routingJSON           `json:"routing"`
	Review     domain.ReviewSettings `json:"review"`
	Redaction  redactionJSON         `json:"redaction"`
}

func (a *api) getEstate(w http.ResponseWriter, r *http.Request) {
	e := a.Estate
	stored, err := a.Store.ListSources(r.Context())
	if err != nil {
		a.internalError(w, err)
		return
	}
	byID := make(map[string]domain.Source, len(stored))
	for _, s := range stored {
		byID[s.ID] = s
	}
	// Configured order, with a row for a source that has not synced yet.
	sources := make([]domain.Source, 0, len(e.Sources))
	for _, spec := range e.Sources {
		s, ok := byID[spec.ID]
		if !ok {
			s = domain.Source{ID: spec.ID, Kind: spec.Kind, Service: spec.Service,
				Location: firstNonEmpty(spec.URL, spec.Path), Pin: spec.Pin, Sensitivity: spec.Sensitivity}
		}
		sources = append(sources, s)
	}

	var status map[string]ProviderStatus
	if a.ProviderStatus != nil {
		status = a.ProviderStatus(r.Context())
	}
	ids := make([]string, 0, len(e.Providers))
	for id := range e.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	providers := make([]providerJSON, 0, len(ids))
	for _, id := range ids {
		p := e.Providers[id]
		pj := providerJSON{ID: id, Kind: p.Kind, Model: p.Model, Label: p.Label(),
			MaxSensitivity: p.MaxSensitivity, Web: p.Web, Detail: "not checked"}
		if st, ok := status[id]; ok {
			pj.Up, pj.Detail = st.Up, st.Detail
		}
		providers = append(providers, pj)
	}

	peers := e.Peers
	if peers == nil {
		peers = []domain.Peer{}
	}
	// The file names the owners (access.owners), so only an owner is shown it
	// or where it lives; omitempty drops both keys for anyone else.
	var configPath, configYAML string
	if userFrom(r.Context()).Owner {
		configPath, configYAML = e.Path, e.Raw
	}
	writeJSON(w, http.StatusOK, estateJSON{
		ID: e.ID, Title: e.Title, Meta: estateMeta(a),
		Peers: peers, Store: e.Store, ConfigPath: configPath, ConfigYAML: configYAML,
		Sources: sources, Providers: providers,
		Routing: routingJSON{
			Writer: nonNil(e.Routing.Writer), Checker: nonNil(e.Routing.Checker),
			Grader: nonNil(e.Routing.Grader), Chat: nonNil(e.Routing.Chat),
			Rules: routingRules(a),
		},
		Review: e.Review,
		// The classes are the built-in redaction patterns; the redact package
		// owns them, this is their public name.
		Redaction: redactionJSON{
			Classes:   []string{"env_value", "token", "email", "host"},
			DenyHosts: len(e.Redaction.DenyHosts),
		},
	})
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// providerLabels are the display names of the provider kinds, in the order the
// meta line lists them.
var providerLabels = []struct{ kind, label string }{
	{domain.ProviderOllama, "Ollama"},
	{domain.ProviderClaudeCode, "Claude Code"},
}

// estateMeta is "N services · Ollama + Claude Code".
func estateMeta(a *api) string {
	services := map[string]bool{}
	for _, s := range a.Estate.Sources {
		services[s.Service] = true
	}
	noun := "services"
	if len(services) == 1 {
		noun = "service"
	}
	meta := fmt.Sprintf("%d %s", len(services), noun)
	var kinds []string
	for _, k := range providerLabels {
		for _, p := range a.Estate.Providers {
			if p.Kind == k.kind {
				kinds = append(kinds, k.label)
				break
			}
		}
	}
	if len(kinds) > 0 {
		meta += " · " + strings.Join(kinds, " + ")
	}
	return meta
}

// routingRules renders the routing config as the sentences the Estate screen
// shows. They are derived from the config, so they cannot drift from it, and
// the last two state rules the router has no way to break.
func routingRules(a *api) []string {
	e := a.Estate
	var rules []string
	for _, tier := range []domain.Sensitivity{domain.Private, domain.Internal} {
		var ok []string
		for id, p := range e.Providers {
			if p.MaxSensitivity.Rank() >= tier.Rank() {
				ok = append(ok, id)
			}
		}
		sort.Strings(ok)
		if len(ok) == 0 {
			rules = append(rules, fmt.Sprintf("%s sources are never sent to a model: no provider is cleared for them.", capitalize(string(tier))))
			continue
		}
		rules = append(rules, fmt.Sprintf("%s sources may be sent only to %s.", capitalize(string(tier)), strings.Join(ok, ", ")))
	}
	for _, role := range []domain.Role{domain.RoleWriter, domain.RoleChecker, domain.RoleGrader, domain.RoleChat} {
		order := e.Routing.For(role)
		if len(order) == 0 {
			rules = append(rules, fmt.Sprintf("The %s has no provider configured, so its jobs wait.", role))
			continue
		}
		rules = append(rules, fmt.Sprintf("The %s role prefers %s.", role, strings.Join(order, ", then ")))
	}
	return append(rules,
		"There is no fallback: a job waits when no allowed model is up.",
		"The checker is never the model that wrote the card.",
	)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (a *api) internalError(w http.ResponseWriter, err error) {
	a.Logger.Error("request failed", "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

// startSync runs the sync in the background: it can take a while on a large
// repository, and the UI reads the result from the sources list.
func (a *api) startSync(w http.ResponseWriter, r *http.Request) {
	ctx := context.WithoutCancel(r.Context())
	go func() {
		if _, err := a.Syncer.Sync(ctx); err != nil && !errors.Is(err, source.ErrBusy) {
			a.Logger.Error("sync failed", "error", err.Error())
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

func (a *api) reverify(w http.ResponseWriter, r *http.Request) {
	it, err := a.Store.GetItem(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	if it.State != domain.StateStale {
		writeError(w, http.StatusConflict, "conflict", "only a stale item can be re-verified")
		return
	}
	out, err := a.Syncer.Reverify(r.Context(), it)
	if errors.Is(err, source.ErrQuoteGone) {
		writeError(w, http.StatusConflict, "blocked",
			"the quoted text is gone from the file at the current revision; regenerate the item instead")
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
