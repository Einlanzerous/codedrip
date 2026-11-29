package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// upTTL is how long an Up result is trusted. Probing on every Pick would put a
// network call or a process spawn in front of each job.
const upTTL = 30 * time.Second

// Status is a provider's reachability for the Estate page.
type Status struct {
	Up     bool   `json:"up"`
	Detail string `json:"detail"`
}

type upEntry struct {
	at  time.Time
	err error
}

// Router chooses a provider for a role. It consults only the role's own
// preference list: there is no fallback to any other provider and the
// sensitivity rule is never relaxed (CLAUDE.md invariant 4).
type Router struct {
	providers map[string]Provider
	routing   domain.Routing
	now       func() time.Time

	mu sync.Mutex
	up map[string]upEntry
}

// NewRouter builds a Router over providers keyed by ID.
func NewRouter(providers map[string]Provider, routing domain.Routing) *Router {
	return &Router{providers: providers, routing: routing, now: time.Now, up: map[string]upEntry{}}
}

// Pick returns the first provider in the role's list that is allowed to see
// sens, is not in exclude (by Label; the checker passes the writer's), and is
// up. It returns ErrNoProvider, listing why each candidate was skipped, when
// none qualifies.
func (r *Router) Pick(ctx context.Context, role domain.Role, sens domain.Sensitivity, exclude ...string) (Provider, error) {
	return r.pick(ctx, role, sens, false, exclude)
}

// PickWeb is Pick for a request that needs web research: the provider's spec
// must also have web: true.
func (r *Router) PickWeb(ctx context.Context, role domain.Role, sens domain.Sensitivity, exclude ...string) (Provider, error) {
	return r.pick(ctx, role, sens, true, exclude)
}

func (r *Router) pick(ctx context.Context, role domain.Role, sens domain.Sensitivity, web bool, exclude []string) (Provider, error) {
	ids := r.routing.For(role)
	var why []string
	for _, id := range ids {
		p, ok := r.providers[id]
		if !ok {
			why = append(why, id+": not configured")
			continue
		}
		spec := p.Spec()
		switch {
		case spec.MaxSensitivity.Rank() < sens.Rank():
			why = append(why, fmt.Sprintf("%s: max sensitivity %s is below %s", id, spec.MaxSensitivity, sens))
			continue
		case slices.Contains(exclude, spec.Label()):
			why = append(why, id+": excluded ("+spec.Label()+")")
			continue
		case web && !spec.Web:
			why = append(why, id+": web research not enabled")
			continue
		}
		if err := r.check(ctx, id, p, false); err != nil {
			why = append(why, id+": down: "+err.Error())
			continue
		}
		return p, nil
	}
	if len(ids) == 0 {
		why = append(why, "routing lists no provider for this role")
	}
	return nil, fmt.Errorf("%w for %s at %s: %s", ErrNoProvider, role, sens, strings.Join(why, "; "))
}

// check returns the provider's Up error, from cache unless force is set.
func (r *Router) check(ctx context.Context, id string, p Provider, force bool) error {
	r.mu.Lock()
	e, ok := r.up[id]
	r.mu.Unlock()
	if ok && !force && r.now().Sub(e.at) < upTTL {
		return e.err
	}
	err := p.Up(ctx)
	r.mu.Lock()
	r.up[id] = upEntry{at: r.now(), err: err}
	r.mu.Unlock()
	return err
}

// Status probes every provider now, bypassing the cache, for the Estate page.
func (r *Router) Status(ctx context.Context) map[string]Status {
	out := make(map[string]Status, len(r.providers))
	for id, p := range r.providers {
		if err := r.check(ctx, id, p, true); err != nil {
			out[id] = Status{Up: false, Detail: err.Error()}
			continue
		}
		out[id] = Status{Up: true, Detail: "ready"}
	}
	return out
}
