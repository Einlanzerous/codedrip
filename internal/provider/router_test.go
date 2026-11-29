package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

type fake struct {
	spec  domain.ProviderSpec
	down  bool
	calls int
}

func (f *fake) Spec() domain.ProviderSpec { return f.spec }
func (f *fake) Up(context.Context) error {
	f.calls++
	if f.down {
		return errors.New("down")
	}
	return nil
}
func (f *fake) Complete(context.Context, Request) (Response, error) {
	return Response{Text: "ok", Label: f.spec.Label()}, nil
}

func fk(id string, max domain.Sensitivity, web bool) *fake {
	return &fake{spec: domain.ProviderSpec{ID: id, Model: "m", MaxSensitivity: max, Web: web}}
}

func router(routing domain.Routing, ps ...*fake) *Router {
	m := map[string]Provider{}
	for _, p := range ps {
		m[p.spec.ID] = p
	}
	return NewRouter(m, routing)
}

func TestPrivateNeverLeavesItsBoundary(t *testing.T) {
	cloud := fk("claude", domain.Internal, false)
	r := router(domain.Routing{Writer: []string{"claude"}}, cloud)
	_, err := r.Pick(context.Background(), domain.RoleWriter, domain.Private)
	if !errors.Is(err, ErrNoProvider) {
		t.Fatalf("private job reached an internal provider: %v", err)
	}
	if cloud.calls != 0 {
		t.Fatal("a provider that may not see the job should not even be probed")
	}
	// The same provider is fine for a job it may see.
	if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Internal); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateGoesToCoveringProviderEvenIfLater(t *testing.T) {
	cloud := fk("claude", domain.Internal, false)
	local := fk("gemma", domain.Private, false)
	r := router(domain.Routing{Chat: []string{"claude", "gemma"}}, cloud, local)
	p, err := r.Pick(context.Background(), domain.RoleChat, domain.Private)
	if err != nil || p.Spec().ID != "gemma" {
		t.Fatalf("got %v %v", p, err)
	}
}

func TestOrderOfPreferenceAndDownSkipped(t *testing.T) {
	a, b := fk("a", domain.Private, false), fk("b", domain.Private, false)
	r := router(domain.Routing{Grader: []string{"a", "b"}}, a, b)
	p, _ := r.Pick(context.Background(), domain.RoleGrader, domain.Public)
	if p.Spec().ID != "a" {
		t.Fatalf("preference order ignored: %s", p.Spec().ID)
	}

	a2, b2 := fk("a", domain.Private, false), fk("b", domain.Private, false)
	a2.down = true
	r = router(domain.Routing{Grader: []string{"a", "b"}}, a2, b2)
	p, err := r.Pick(context.Background(), domain.RoleGrader, domain.Public)
	if err != nil || p.Spec().ID != "b" {
		t.Fatalf("down provider not skipped: %v %v", p, err)
	}
	b2.down = true
	r = router(domain.Routing{Grader: []string{"a", "b"}}, a2, b2)
	if _, err := r.Pick(context.Background(), domain.RoleGrader, domain.Public); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("want ErrNoProvider, got %v", err)
	}
}

func TestUnlistedProviderIsNeverUsed(t *testing.T) {
	listed := fk("a", domain.Private, false)
	listed.down = true
	other := fk("b", domain.Private, false)
	r := router(domain.Routing{Writer: []string{"a"}}, listed, other)
	if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Public); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("fell back outside the role's list: %v", err)
	}
	if _, err := r.Pick(context.Background(), domain.RoleChat, domain.Public); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("a role with no list must wait: %v", err)
	}
}

func TestExcludeKeepsCheckerOffWriter(t *testing.T) {
	g := fk("gemma", domain.Private, false)
	c := fk("claude", domain.Internal, false)
	r := router(domain.Routing{Checker: []string{"gemma", "claude"}}, g, c)
	p, err := r.Pick(context.Background(), domain.RoleChecker, domain.Internal, g.spec.Label())
	if err != nil || p.Spec().ID != "claude" {
		t.Fatalf("got %v %v", p, err)
	}
	only := router(domain.Routing{Checker: []string{"gemma"}}, g)
	if _, err := only.Pick(context.Background(), domain.RoleChecker, domain.Internal, g.spec.Label()); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("checker fell back to the writer: %v", err)
	}
}

func TestWebNeedsSpecFlag(t *testing.T) {
	noWeb := fk("a", domain.Private, false)
	web := fk("b", domain.Private, true)
	r := router(domain.Routing{Writer: []string{"a", "b"}}, noWeb, web)
	p, err := r.PickWeb(context.Background(), domain.RoleWriter, domain.Public)
	if err != nil || p.Spec().ID != "b" {
		t.Fatalf("got %v %v", p, err)
	}
	r = router(domain.Routing{Writer: []string{"a"}}, noWeb)
	if _, err := r.PickWeb(context.Background(), domain.RoleWriter, domain.Public); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("web pick without the flag: %v", err)
	}
}

func TestUpIsCachedAndStatusRefreshes(t *testing.T) {
	a := fk("a", domain.Private, false)
	r := router(domain.Routing{Writer: []string{"a"}}, a)
	now := time.Unix(1000, 0)
	r.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Public); err != nil {
			t.Fatal(err)
		}
	}
	if a.calls != 1 {
		t.Fatalf("Up probed %d times within the TTL", a.calls)
	}
	a.down = true
	if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Public); err != nil {
		t.Fatal("cached result should still hold")
	}
	now = now.Add(upTTL + time.Second)
	if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Public); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("stale cache not refreshed: %v", err)
	}
	a.down = false
	st := r.Status(context.Background())
	if !st["a"].Up {
		t.Fatalf("status %+v", st)
	}
	if _, err := r.Pick(context.Background(), domain.RoleWriter, domain.Public); err != nil {
		t.Fatal("Status should refresh the cache")
	}
}
