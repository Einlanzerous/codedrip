//go:build !codedrip_devauth

package main

import (
	"io"
	"log/slog"
	"testing"
)

// The build make and CI produce must use the real verifier. If this fails, the
// test-only header-trusting verifier has leaked into a normal build.
func TestNormalBuildHasNoDevAuth(t *testing.T) {
	if v := devVerifier(slog.New(slog.NewJSONHandler(io.Discard, nil))); v != nil {
		t.Fatalf("devVerifier = %T in a build without codedrip_devauth", v)
	}
}
