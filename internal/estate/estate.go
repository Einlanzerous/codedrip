// Package estate reads an estate.yaml, the profile that names one estate and
// bounds what a process may read and send. One estate per process.
package estate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// Estate is a loaded and validated estate.yaml.
type Estate struct {
	ID         string                         `yaml:"estate"`
	Title      string                         `yaml:"title"`
	Store      string                         `yaml:"store"`
	Peers      []domain.Peer                  `yaml:"peers"`
	Providers  map[string]domain.ProviderSpec `yaml:"providers"`
	Routing    domain.Routing                 `yaml:"routing"`
	Sources    []domain.SourceSpec            `yaml:"sources"`
	Redaction  domain.RedactionSettings       `yaml:"redaction"`
	Review     domain.ReviewSettings          `yaml:"review"`
	Generation domain.GenerationSettings      `yaml:"generation"`
	// Access is nil when the section is absent: then every request is the
	// local owner and an Access assertion, if one arrives, is ignored.
	Access *domain.AccessSettings `yaml:"access"`

	// Path is the absolute path of the file this was read from.
	Path string `yaml:"-"`
	// Raw is the file text as written, served so the UI can show the config.
	Raw string `yaml:"-"`
}

// Load reads, defaults and validates the estate file at path. Unknown keys are
// an error, so a typo cannot silently drop a routing or redaction rule.
func Load(path string) (*Estate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	var e Estate
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&e); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: file is empty", path)
		}
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	e.Path = abs
	e.Raw = string(raw)
	if err := e.finish(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &e, nil
}

// MirrorDir is where url sources are mirrored, beside the store.
func (e *Estate) MirrorDir() string {
	return filepath.Join(filepath.Dir(e.Store), "mirrors")
}

func (e *Estate) finish() error {
	if e.ID == "" {
		return errors.New("estate: the estate id is required")
	}
	if e.Store == "" {
		e.Store = filepath.Join(filepath.Dir(e.Path), e.ID+".db")
	} else {
		e.Store = expandHome(e.Store)
	}
	if e.Review.TargetRecall == 0 {
		e.Review.TargetRecall = 0.90
	}
	if r := e.Review.TargetRecall; r <= 0.7 || r >= 0.99 {
		return fmt.Errorf("review.target_recall: %v is outside (0.7, 0.99)", r)
	}
	if e.Review.MaxNewPerDay == 0 {
		e.Review.MaxNewPerDay = 8
	}

	ids := make([]string, 0, len(e.Providers))
	for id := range e.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		p := e.Providers[id]
		p.ID = id
		switch p.Kind {
		case domain.ProviderOllama, domain.ProviderClaudeCode:
		default:
			return fmt.Errorf("providers.%s.kind: unknown provider kind %q (want %s or %s)",
				id, p.Kind, domain.ProviderOllama, domain.ProviderClaudeCode)
		}
		if p.MaxSensitivity == "" {
			p.MaxSensitivity = domain.Public
		}
		if err := checkSensitivity(fmt.Sprintf("providers.%s.max_sensitivity", id), p.MaxSensitivity); err != nil {
			return err
		}
		e.Providers[id] = p
	}

	for _, role := range []domain.Role{domain.RoleWriter, domain.RoleChecker, domain.RoleGrader, domain.RoleChat} {
		for _, id := range e.Routing.For(role) {
			if _, ok := e.Providers[id]; !ok {
				return fmt.Errorf("routing.%s: unknown provider %q", role, id)
			}
		}
	}

	if err := e.finishAccess(); err != nil {
		return err
	}

	seen := map[string]bool{}
	for i := range e.Sources {
		s := &e.Sources[i]
		if s.ID == "" {
			return fmt.Errorf("sources[%d].id: required", i)
		}
		at := fmt.Sprintf("sources[%s]", s.ID)
		if seen[s.ID] {
			return fmt.Errorf("sources: duplicate source id %q", s.ID)
		}
		seen[s.ID] = true
		if s.Kind == "" {
			s.Kind = "git"
		}
		if s.Kind != "git" {
			return fmt.Errorf("%s.kind: unsupported source kind %q (want git)", at, s.Kind)
		}
		if (s.URL == "") == (s.Path == "") {
			return fmt.Errorf("%s: exactly one of url and path must be set", at)
		}
		s.Path = expandHome(s.Path)
		if s.Pin == "" {
			s.Pin = "HEAD"
		}
		if s.Sensitivity == "" {
			s.Sensitivity = domain.Internal
		}
		if err := checkSensitivity(at+".sensitivity", s.Sensitivity); err != nil {
			return err
		}
		if s.Service == "" {
			s.Service = s.ID
		}
	}
	return nil
}

// finishAccess validates the access section when there is one. An empty
// `access:` key decodes to nil and counts as absent.
func (e *Estate) finishAccess() error {
	a := e.Access
	if a == nil {
		return nil
	}
	a.TeamDomain = strings.TrimSpace(a.TeamDomain)
	a.Audience = strings.TrimSpace(a.Audience)
	if a.TeamDomain == "" {
		return errors.New("access.team_domain: required when the access section is present")
	}
	if a.Audience == "" {
		return errors.New("access.audience: required when the access section is present")
	}
	owners := make([]string, 0, len(a.Owners))
	for i, o := range a.Owners {
		o = strings.ToLower(strings.TrimSpace(o))
		if !strings.Contains(o, "@") {
			return fmt.Errorf("access.owners[%d]: %q is not an email address", i, a.Owners[i])
		}
		owners = append(owners, o)
	}
	a.Owners = owners
	return nil
}

func checkSensitivity(field string, s domain.Sensitivity) error {
	switch s {
	case domain.Public, domain.Internal, domain.Private:
		return nil
	}
	return fmt.Errorf("%s: unknown sensitivity %q (want public, internal or private)", field, s)
}

// expandHome turns a leading ~ into the home directory.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~"))
}
