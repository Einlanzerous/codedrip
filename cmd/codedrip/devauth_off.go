//go:build !codedrip_devauth

package main

import (
	"log/slog"

	"github.com/Einlanzerous/codedrip/internal/api"
)

// devVerifier is nil in every normal build: the real Cloudflare Access
// verifier is used. See devauth.go for the test-only build.
func devVerifier(*slog.Logger) api.Verifier { return nil }
