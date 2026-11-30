package domain

// The shapes below are sections of estate.yaml. They live here, not in the
// estate package, so the packages they configure can take them without
// importing the loader.

// Provider kinds.
const (
	ProviderOllama     = "ollama"
	ProviderClaudeCode = "claude-code"
)

// ProviderSpec configures one model provider.
type ProviderSpec struct {
	// ID is the key under `providers:`; the loader fills it in.
	ID    string `yaml:"-" json:"id"`
	Kind  string `yaml:"kind" json:"kind"`
	URL   string `yaml:"url" json:"url,omitempty"`
	Model string `yaml:"model" json:"model"`
	// MaxSensitivity is the most sensitive source this provider may be sent.
	// The loader defaults it to public, so an unset value can only tighten.
	MaxSensitivity Sensitivity `yaml:"max_sensitivity" json:"max_sensitivity"`
	// Web allows web research through this provider.
	Web bool `yaml:"web" json:"web"`
	// Env is added to the provider process's environment. Non-secret switches
	// only; credentials come from the serve process's own environment.
	Env map[string]string `yaml:"env" json:"env,omitempty"`
}

// Label is the "id/model" string recorded on items and jobs.
func (p ProviderSpec) Label() string { return p.ID + "/" + p.Model }

// Role is what a model is asked to do; routing is configured per role.
type Role string

const (
	RoleWriter  Role = "writer"
	RoleChecker Role = "checker"
	RoleGrader  Role = "grader"
	RoleChat    Role = "chat"
)

// Routing lists provider IDs per role, in order of preference.
type Routing struct {
	Writer  []string `yaml:"writer" json:"writer"`
	Checker []string `yaml:"checker" json:"checker"`
	Grader  []string `yaml:"grader" json:"grader"`
	Chat    []string `yaml:"chat" json:"chat"`
}

// For returns the preference list for a role.
func (r Routing) For(role Role) []string {
	switch role {
	case RoleWriter:
		return r.Writer
	case RoleChecker:
		return r.Checker
	case RoleGrader:
		return r.Grader
	case RoleChat:
		return r.Chat
	}
	return nil
}

// SourceSpec configures one source. Exactly one of URL and Path is set: a URL
// is mirrored under the store directory and fetched on sync, a Path is read in
// place and never fetched or written.
type SourceSpec struct {
	ID          string      `yaml:"id" json:"id"`
	Kind        string      `yaml:"kind" json:"kind"`
	URL         string      `yaml:"url" json:"url,omitempty"`
	Path        string      `yaml:"path" json:"path,omitempty"`
	Pin         string      `yaml:"pin" json:"pin"`
	Service     string      `yaml:"service" json:"service"`
	Sensitivity Sensitivity `yaml:"sensitivity" json:"sensitivity"`
	Include     []string    `yaml:"include" json:"include,omitempty"`
	Exclude     []string    `yaml:"exclude" json:"exclude,omitempty"`
}

// Peer is another estate's server, listed for the estate switcher only.
type Peer struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	Meta  string `yaml:"meta" json:"meta"`
	URL   string `yaml:"url" json:"url"`
}

// ReviewSettings tunes FSRS and the daily intake.
type ReviewSettings struct {
	TargetRecall float64 `yaml:"target_recall" json:"target_recall"`
	MaxNewPerDay int     `yaml:"max_new_per_day" json:"max_new_per_day"`
}

// GenerationSettings tunes the scheduled generation run.
type GenerationSettings struct {
	// DailyAt is local time "HH:MM"; empty disables the scheduled run.
	DailyAt     string `yaml:"daily_at" json:"daily_at"`
	FactsPerRun int    `yaml:"facts_per_run" json:"facts_per_run"`
	CardsPerRun int    `yaml:"cards_per_run" json:"cards_per_run"`
}

// AccessSettings turns on identity from Cloudflare Access. With it, a request
// carrying an Access assertion is verified and becomes that user; a request
// with none is still the local owner (see internal/api/identity.go).
type AccessSettings struct {
	// TeamDomain is the Zero Trust team domain, e.g. "example.cloudflareaccess.com".
	TeamDomain string `yaml:"team_domain" json:"team_domain"`
	// Audience is the Access application's AUD tag.
	Audience string `yaml:"audience" json:"audience"`
	// Owners are the emails that are the estate owner through Access. The
	// loader lowercases and trims them.
	Owners []string `yaml:"owners" json:"owners"`
}

// RedactionSettings extends the built-in redaction classes.
type RedactionSettings struct {
	DenyHosts []string `yaml:"deny_hosts" json:"deny_hosts"`
}
