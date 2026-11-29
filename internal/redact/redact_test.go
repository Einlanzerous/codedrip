package redact

import (
	"strings"
	"testing"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// Fixtures are assembled at run time so the source holds no string that a
// secret scanner would mistake for a real credential.
func fakes() map[string]string {
	rep := strings.Repeat
	return map[string]string{
		"github":    "ghp_" + rep("a1", 20),
		"githubpat": "github_pat_" + rep("B2", 15),
		"sk":        "sk-" + rep("x9", 15),
		"skant":     "sk-ant-" + rep("Zz1", 10),
		"aws":       "AKIA" + rep("Q7", 8),
		"slack":     "xoxb-" + rep("1234567890", 2),
		"jwt":       "eyJ" + rep("h", 10) + ".eyJ" + rep("p", 10) + "." + rep("s", 12),
		"bearer":    "Bearer " + rep("t0k", 10),
		"hex":       strings.Repeat("9f", 20),
	}
}

func TestRedactClasses(t *testing.T) {
	f := fakes()
	r := New(domain.RedactionSettings{DenyHosts: []string{"corp.example.com"}})

	cases := []struct {
		name  string
		in    string
		class string
		gone  string
		keep  string
	}{
		{"env equals", "DB_PASSWORD=hunter2hunter2", ClassEnvValue, "hunter2hunter2", "DB_PASSWORD="},
		{"env yaml", "  api_key: abc123def", ClassEnvValue, "abc123def", "api_key:"},
		{"env quoted json", `{"clientSecret": "s3cr3t-value"}`, ClassEnvValue, "s3cr3t-value", `"clientSecret"`},
		{"env dsn", "SENTRY_DSN=https://abc@o1.ingest.example/9", ClassEnvValue, "ingest.example", "SENTRY_DSN="},
		{"env key suffix", "STRIPE_KEY=whatever", ClassEnvValue, "whatever", "STRIPE_KEY="},
		{"hex after secret key", "SIGNING_SECRET=" + f["hex"], ClassToken, f["hex"], "SIGNING_SECRET="},
		{"github", "token " + f["github"], ClassToken, f["github"], ""},
		{"github pat", f["githubpat"], ClassToken, f["githubpat"], ""},
		{"sk", "key " + f["sk"], ClassToken, f["sk"], ""},
		{"sk-ant", f["skant"], ClassToken, f["skant"], ""},
		{"aws", "id " + f["aws"], ClassToken, f["aws"], ""},
		{"slack", f["slack"], ClassToken, f["slack"], ""},
		{"jwt", "jwt " + f["jwt"], ClassToken, f["jwt"], ""},
		{"bearer", "Authorization: " + f["bearer"], ClassToken, strings.TrimPrefix(f["bearer"], "Bearer "), "Bearer "},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----", ClassToken, "MIIBOgIBAAJBAK", ""},
		{"url creds", "postgres://app:pw1234@db.internal:5432/app", ClassToken, "pw1234", "postgres://"},
		{"email", "ask bob.smith@example.org please", ClassEmail, "bob.smith@example.org", "ask "},
		{"host", "curl https://git.corp.example.com/x", ClassHost, "git.corp.example.com", "curl https://"},
		{"host case", "CORP.Example.COM is down", ClassHost, "CORP.Example.COM", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, rep := r.Redact(c.in)
			if strings.Contains(out, c.gone) {
				t.Fatalf("secret survived: %q", out)
			}
			if c.keep != "" && !strings.Contains(out, c.keep) {
				t.Fatalf("structure lost, want %q in %q", c.keep, out)
			}
			if rep[c.class] == 0 {
				t.Fatalf("class %s not reported: %v (out %q)", c.class, rep, out)
			}
			if !strings.Contains(out, "[REDACTED:") {
				t.Fatalf("no placeholder in %q", out)
			}
			if again := r.Scan(out); again.Total() != 0 {
				t.Fatalf("redacted text still trips the scan: %v in %q", again, out)
			}
		})
	}
}

func TestSurvivors(t *testing.T) {
	r := New(domain.RedactionSettings{})
	sha := "0123456789abcdef0123456789abcdef01234567"
	digest := "sha256:" + strings.Repeat("ab12", 16)
	in := `services:
  app:
    image: ghcr.io/einlanzerous/app@` + digest + `
    environment:
      DB_PASSWORD: ${DB_PASSWORD}
      API_TOKEN: $API_TOKEN
      EMPTY_SECRET:
      SESSION_SECRET=
      max_tokens: 2048
      author: Someone
    # pinned at ` + sha + `
    git: git@github.com:Einlanzerous/codedrip.git
`
	out, rep := r.Redact(in)
	if out != in {
		t.Fatalf("expected no change, got:\n%s\nreport %v", out, rep)
	}
	if rep.Total() != 0 {
		t.Fatalf("report should be empty: %v", rep)
	}
	for _, c := range []string{"commit: " + sha, "revision=" + sha} {
		if got, _ := r.Redact(c); got != c {
			t.Fatalf("sha was touched: %q", got)
		}
	}
}

func TestScanAgreesWithRedact(t *testing.T) {
	f := fakes()
	r := New(domain.RedactionSettings{DenyHosts: []string{"corp.example.com"}})
	in := "PASSWORD=abcdef\n" + f["github"] + " bob@example.org git.corp.example.com " + f["bearer"]
	_, a := r.Redact(in)
	b := r.Scan(in)
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("scan %v vs redact %v", b, a)
	}
	for k, v := range a {
		if b[k] != v {
			t.Fatalf("class %s: scan %d redact %d", k, b[k], v)
		}
	}
}

func TestDenyHostSuffixOnly(t *testing.T) {
	r := New(domain.RedactionSettings{DenyHosts: []string{"corp.example.com"}})
	out, rep := r.Redact("a.b.corp.example.com and notcorp.example.com and corp.example.com.evil.io")
	if rep[ClassHost] < 2 {
		t.Fatalf("want deny host and subdomain redacted: %q", out)
	}
	if !strings.Contains(out, "notcorp.example.com") {
		t.Fatalf("a different host that merely ends in the same letters was redacted: %q", out)
	}
}

func TestPromptCarriesRedactedText(t *testing.T) {
	f := fakes()
	r := New(domain.RedactionSettings{})
	p := r.Prompt("be brief "+f["sk"], "PASSWORD=zzzzzz and "+f["aws"])
	if strings.Contains(p.System()+p.User(), f["sk"]) || strings.Contains(p.User(), "zzzzzz") {
		t.Fatalf("raw text in prompt: %q %q", p.System(), p.User())
	}
	if p.Report()[ClassToken] != 2 || p.Report()[ClassEnvValue] != 1 {
		t.Fatalf("report %v", p.Report())
	}
}
