package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Einlanzerous/construct-server/pkg/cfaccess"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// AssertionHeader is where Cloudflare Access puts its signed assertion on every
// request it proxies. Only the header is read, never the CF_Authorization
// cookie: a browser attaches the cookie to any request, the edge sets the
// header.
const AssertionHeader = "Cf-Access-Jwt-Assertion"

// maxAssertionBytes bounds the assertion before anything parses it. A real one
// is one to two kilobytes.
const maxAssertionBytes = 16 << 10

// How a user was identified.
const (
	ViaLocal  = "local"
	ViaAccess = "access"
)

// User is who a request is for. ID keys every per-user row (schedules,
// reviews, learns, threads): the local owner's is domain.LocalUserID, an Access
// user's is their email.
type User struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Owner bool   `json:"owner"`
	Via   string `json:"via"`
}

// localOwner is the user of a request with no Access assertion.
var localOwner = User{ID: domain.LocalUserID, Owner: true, Via: ViaLocal}

// Verifier is the part of cfaccess.Verifier the middleware uses, so tests can
// stand in a fake and never reach Cloudflare. The one implementation in a
// release build is *cfaccess.Verifier (estate rule: there is one Access
// verifier, and it is imported, never written).
type Verifier interface {
	VerifyAudience(ctx context.Context, token string, audiences ...string) (*cfaccess.Claims, error)
}

// NewVerifier builds the estate's Cloudflare Access verifier for the access
// section. Principal mode is on so a service token is told apart from a
// person, and refused. It does no network I/O; the caller starts Run.
func NewVerifier(a domain.AccessSettings, logger *slog.Logger) (*cfaccess.Verifier, error) {
	return cfaccess.New(cfaccess.Config{
		TeamDomain:       a.TeamDomain,
		Audience:         []string{a.Audience},
		RequirePrincipal: true,
		Logger:           logger,
	})
}

type userKey struct{}

// userFrom returns the request's user. Every /api/ route runs behind identify,
// so a missing user is a wiring bug; the zero User has an empty ID, which the
// store refuses, and is no owner.
func userFrom(ctx context.Context) User {
	u, _ := ctx.Value(userKey{}).(User)
	return u
}

// identify resolves every /api/ request to a User and puts it in the context.
//
// A request with NO assertion is the local owner. That is the unauthenticated
// local path and it is deliberate: the same binary serves the LAN port and runs
// at work in a container with nothing in front of it, and there it is the
// owner's own deck. Do not "fix" it into a refusal. Anything that reaches the
// port without passing Cloudflare is the operator's network to guard.
//
// A request WITH an assertion, when the estate has an access section, is
// verified and never downgraded: invalid, expired or for another audience is
// 401, a service token is 403. Without an access section the header is
// ignored (there is nothing to verify it against) and one warning is logged.
func (a *api) identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values(AssertionHeader)
		if len(values) == 0 || (len(values) == 1 && values[0] == "") {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, localOwner)))
			return
		}
		if a.access == nil {
			a.unconfiguredOnce.Do(func() {
				a.Logger.Warn("Cloudflare Access assertions are arriving but estate.yaml has no access section; every request is treated as the local owner")
			})
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, localOwner)))
			return
		}
		u, status, code, msg := a.verify(r.Context(), values)
		if status != 0 {
			writeError(w, status, code, msg)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	})
}

// verify turns assertion header values into a user, or the refusal to send.
// The verifier's message is not echoed: it can quote fields the caller chose,
// and which check failed is no business of the caller's.
func (a *api) verify(ctx context.Context, values []string) (User, int, string, string) {
	const expired = "your sign-in is not valid or has expired; reload the page to sign in again"
	switch {
	case len(values) > 1:
		// The edge sets exactly one. Two means something in between added one.
		return User{}, http.StatusUnauthorized, "unauthorized", expired
	case len(values[0]) > maxAssertionBytes:
		return User{}, http.StatusUnauthorized, "unauthorized", expired
	case a.Verifier == nil:
		a.Logger.Error("access is configured but no verifier is wired; refusing the assertion")
		return User{}, http.StatusServiceUnavailable, "unavailable", "sign-in cannot be checked right now"
	}
	claims, err := a.Verifier.VerifyAudience(ctx, values[0], a.access.Audience)
	if errors.Is(err, cfaccess.ErrNoKeys) {
		// Nothing to verify against yet: Cloudflare's keys could not be
		// fetched. That is not the user's fault, and not a pass either.
		a.Logger.Warn("access assertion refused: no signing keys are loaded")
		return User{}, http.StatusServiceUnavailable, "unavailable", "sign-in cannot be checked right now; try again shortly"
	}
	if err != nil {
		a.Logger.Info("access assertion refused", "reason", refusalReason(err))
		return User{}, http.StatusUnauthorized, "unauthorized", expired
	}
	if claims.Kind != cfaccess.PrincipalPerson {
		return User{}, http.StatusForbidden, "forbidden", "a service token has no learner; sign in as a person"
	}
	email, ok := normalizeEmail(claims.Email)
	if !ok {
		return User{}, http.StatusForbidden, "forbidden", "the signed-in email is not a plain address"
	}
	if a.owners[email] {
		// The owner through Cloudflare is the same learner as the local path,
		// so the phone and the LAN browser share one history.
		return User{ID: domain.LocalUserID, Email: email, Owner: true, Via: ViaAccess}, 0, "", ""
	}
	return User{ID: email, Email: email, Via: ViaAccess}, 0, "", ""
}

// refusalReason is a fixed code for the log, never the verifier's message.
func refusalReason(err error) string {
	for _, m := range []struct {
		err    error
		reason string
	}{
		{cfaccess.ErrMalformed, "malformed"},
		{cfaccess.ErrUnsupportedAlgorithm, "algorithm"},
		{cfaccess.ErrUnknownKey, "unknown_key"},
		{cfaccess.ErrSignature, "signature"},
		{cfaccess.ErrIssuer, "issuer"},
		{cfaccess.ErrAudience, "audience"},
		{cfaccess.ErrExpired, "expired"},
		{cfaccess.ErrNotYetValid, "not_yet_valid"},
		{cfaccess.ErrNoPrincipal, "no_principal"},
		{cfaccess.ErrAmbiguousPrincipal, "ambiguous_principal"},
	} {
		if errors.Is(err, m.err) {
			return m.reason
		}
	}
	return "invalid"
}

// normalizeEmail trims and lowercases an address. Only printable ASCII is
// accepted, and only ASCII letters are folded: Unicode case mapping would let
// a lookalike (the Kelvin sign lowercases to "k") become an owner's address.
func normalizeEmail(s string) (string, bool) {
	s = strings.Trim(s, " \t")
	if s == "" || len(s) > 254 || strings.Count(s, "@") != 1 {
		return "", false
	}
	b := []byte(s)
	for i, ch := range b {
		switch {
		case ch <= ' ' || ch >= 0x7f:
			return "", false
		case 'A' <= ch && ch <= 'Z':
			b[i] = ch + ('a' - 'A')
		}
	}
	return string(b), true
}

// ownerOnly wraps a handler that only the estate owner may call: Triage and
// its actions, proposing, flagging, source sync. Anyone else is 403. A new
// owner-only route is one wrap at registration.
func (a *api) ownerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !userFrom(r.Context()).Owner {
			writeError(w, http.StatusForbidden, "forbidden", "only the estate owner can do this")
			return
		}
		h(w, r)
	}
}

func (a *api) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, userFrom(r.Context()))
}
