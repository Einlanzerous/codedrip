//go:build codedrip_devauth

// TEST-ONLY. This file is compiled only with `-tags codedrip_devauth`, which
// no Make target, CI job or release passes. It replaces the Cloudflare Access
// verifier with one that believes the header, so two learners can be exercised
// against a copy of a store without Cloudflare. A binary built with it lets
// anyone who can reach the port claim any email: never run one where Access
// is meant to mean something.

package main

import (
	"context"
	"log/slog"
	"strings"

	"github.com/Einlanzerous/construct-server/pkg/cfaccess"

	"github.com/Einlanzerous/codedrip/internal/api"
)

// devAuthPrefix marks an unsigned test assertion: "devauth:<email>".
const devAuthPrefix = "devauth:"

type devAuth struct{}

func (devAuth) VerifyAudience(_ context.Context, token string, _ ...string) (*cfaccess.Claims, error) {
	email, ok := strings.CutPrefix(token, devAuthPrefix)
	if !ok || email == "" {
		return nil, cfaccess.ErrSignature
	}
	return &cfaccess.Claims{Email: email, Kind: cfaccess.PrincipalPerson}, nil
}

func devVerifier(logger *slog.Logger) api.Verifier {
	logger.Warn("TEST-ONLY codedrip_devauth build: Access assertions are NOT verified; `" +
		api.AssertionHeader + ": " + devAuthPrefix + "<email>` signs in as anyone")
	return devAuth{}
}
