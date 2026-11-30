package estate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "estate.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const full = `
estate: home
title: Home
providers:
  gemma:  { kind: ollama, url: "http://localhost:11434", model: "gemma4:31b", max_sensitivity: private }
  claude: { kind: claude-code, model: sonnet }
routing:
  writer: [gemma]
  checker: [claude, gemma]
sources:
  - id: argosy
    path: ~/projects/argosy
    service: Argosy
  - id: remote
    url: git@github.com:x/y.git
    pin: main
    sensitivity: private
`

func TestLoadDefaults(t *testing.T) {
	e, err := Load(write(t, full))
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if want := filepath.Join(filepath.Dir(e.Path), "home.db"); e.Store != want {
		t.Errorf("store = %q, want %q", e.Store, want)
	}
	if want := filepath.Join(filepath.Dir(e.Path), "mirrors"); e.MirrorDir() != want {
		t.Errorf("mirror dir = %q, want %q", e.MirrorDir(), want)
	}
	if e.Raw != full || e.Path == "" {
		t.Error("Raw and Path should be set")
	}
	if e.Review.TargetRecall != 0.90 || e.Review.MaxNewPerDay != 8 {
		t.Errorf("review defaults = %+v", e.Review)
	}
	if got := e.Providers["claude"]; got.MaxSensitivity != domain.Public || got.ID != "claude" {
		t.Errorf("claude = %+v, want public and id filled", got)
	}
	if got := e.Providers["gemma"]; got.MaxSensitivity != domain.Private || got.Label() != "gemma/gemma4:31b" {
		t.Errorf("gemma = %+v", got)
	}
	a := e.Sources[0]
	if a.Kind != "git" || a.Pin != "HEAD" || a.Sensitivity != domain.Internal || a.Path != filepath.Join(home, "projects/argosy") {
		t.Errorf("source defaults = %+v", a)
	}
	if e.Sources[1].Sensitivity != domain.Private || e.Sources[1].Pin != "main" {
		t.Errorf("explicit values were overwritten: %+v", e.Sources[1])
	}
}

func TestLoadExpandsStore(t *testing.T) {
	e, err := Load(write(t, "estate: a\nstore: ~/x/a.db\n"))
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if e.Store != filepath.Join(home, "x/a.db") {
		t.Errorf("store = %q", e.Store)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"no id", "title: x\n", "estate id is required"},
		{"unknown key", "estate: a\nroutng: {}\n", "routng"},
		{"unknown nested key", "estate: a\nreview: { target_recal: 0.9 }\n", "target_recal"},
		{"provider kind", "estate: a\nproviders:\n  x: { kind: openai }\n", "providers.x.kind"},
		{"provider sensitivity", "estate: a\nproviders:\n  x: { kind: ollama, max_sensitivity: secret }\n", "providers.x.max_sensitivity"},
		{"routing unknown", "estate: a\nrouting:\n  writer: [ghost]\n", `routing.writer: unknown provider "ghost"`},
		{"both url and path", "estate: a\nsources:\n  - { id: s, url: u, path: p }\n", "exactly one of url and path"},
		{"neither url nor path", "estate: a\nsources:\n  - { id: s }\n", "exactly one of url and path"},
		{"duplicate source", "estate: a\nsources:\n  - { id: s, path: p }\n  - { id: s, path: q }\n", `duplicate source id "s"`},
		{"source sensitivity", "estate: a\nsources:\n  - { id: s, path: p, sensitivity: hush }\n", "sources[s].sensitivity"},
		{"source kind", "estate: a\nsources:\n  - { id: s, path: p, kind: s3 }\n", "sources[s].kind"},
		{"recall low", "estate: a\nreview: { target_recall: 0.7 }\n", "target_recall"},
		{"recall high", "estate: a\nreview: { target_recall: 0.99 }\n", "target_recall"},
		{"malformed", "estate: [unterminated\n", "parse"},
		{"empty", "", "empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(write(t, tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestAccessSection(t *testing.T) {
	e, err := Load(write(t, full))
	if err != nil || e.Access != nil {
		t.Fatalf("no section should leave Access nil: %+v, %v", e.Access, err)
	}
	e, err = Load(write(t, full+`
access:
  team_domain: " example.cloudflareaccess.com "
  audience: aud-tag
  owners: [" Owner@Example.com "]
`))
	if err != nil {
		t.Fatal(err)
	}
	if e.Access.TeamDomain != "example.cloudflareaccess.com" || e.Access.Audience != "aud-tag" ||
		len(e.Access.Owners) != 1 || e.Access.Owners[0] != "owner@example.com" {
		t.Errorf("access = %+v", e.Access)
	}
	for name, body := range map[string]string{
		"no team domain": "access:\n  audience: a\n",
		"no audience":    "access:\n  team_domain: example.cloudflareaccess.com\n",
		"bad owner":      "access:\n  team_domain: t\n  audience: a\n  owners: [nobody]\n",
		"unknown key":    "access:\n  team_domain: t\n  audience: a\n  owner: [a@example.com]\n",
	} {
		if _, err := Load(write(t, full+body)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestLoadMissing(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); !os.IsNotExist(err) {
		t.Fatalf("err = %v, want not-exist", err)
	}
}
