// Package provider puts the two model backends, Ollama and Claude Code
// headless, behind one interface, and routes a job to one of them.
//
// Request.Prompt is a redact.Prompt, which only a Redactor can build, so no
// provider can be reached with unredacted text (CLAUDE.md invariant 5). The
// Router never falls back past the role's list and never relaxes the
// sensitivity rule (invariant 4).
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/redact"
)

// Request is one completion.
type Request struct {
	Prompt redact.Prompt
	// Schema, when set, is a JSON Schema the output must satisfy.
	Schema json.RawMessage
	// Web asks for web research. It is honoured only by a provider whose spec
	// has web: true.
	Web bool
}

// Response is the model's text, and the "provider/model" label that produced
// it (recorded as written_by or checked_by).
type Response struct {
	Text  string
	Label string
}

// Provider is one configured model backend.
type Provider interface {
	Spec() domain.ProviderSpec
	// Up reports whether the provider can take a request now. It must be cheap
	// and must not spend tokens.
	Up(ctx context.Context) error
	Complete(ctx context.Context, req Request) (Response, error)
}

// ErrNoProvider means no provider in the role's list is allowed and up. The
// queue treats it as "wait", never as a failure.
var ErrNoProvider = errors.New("no provider available")

// New builds the provider for a spec's kind.
func New(spec domain.ProviderSpec) (Provider, error) {
	switch spec.Kind {
	case domain.ProviderOllama:
		return newOllama(spec), nil
	case domain.ProviderClaudeCode:
		return newClaudeCode(spec), nil
	}
	return nil, fmt.Errorf("provider %q: unknown kind %q", spec.ID, spec.Kind)
}
