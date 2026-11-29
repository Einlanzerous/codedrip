// Package redact is the pass every prompt goes through before it leaves the
// process (CLAUDE.md invariant 5).
//
// The guarantee is structural. Prompt has unexported fields and its only
// constructor is (*Redactor).Prompt, and provider.Request takes a Prompt, so a
// call path that skips redaction does not compile. A new provider cannot forget
// the pass because it never sees raw text.
//
// Replacements are stable placeholders such as [REDACTED:token], so a model can
// still read the structure of what it was given. Git SHAs and image digests are
// never touched: cards cite them, and breaking them breaks grounding.
package redact

import (
	"regexp"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// Classes of redaction, the keys of a Report.
const (
	ClassEnvValue = "env_value"
	ClassToken    = "token"
	ClassEmail    = "email"
	ClassHost     = "host"
)

// Report counts what was stripped, by class.
type Report map[string]int

// Total is the number of redactions across all classes.
func (r Report) Total() int {
	n := 0
	for _, c := range r {
		n += c
	}
	return n
}

func (r Report) merge(o Report) {
	for k, v := range o {
		r[k] += v
	}
}

func placeholder(class string) string { return "[REDACTED:" + class + "]" }

// Token patterns, applied in order. Where a pattern must keep a prefix (the
// scheme of a URL, the word Bearer) the keep part is group 1.
var (
	pemBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)
	urlCreds = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^\s/:@"'<>\[]+:[^\s/@"'<>]+@`)
	bearer   = regexp.MustCompile(`(?i)\b((?:Bearer|Basic)\s+)[A-Za-z0-9._~+/=\-]{20,}`)

	tokenPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}`),
		regexp.MustCompile(`\bsk-(?:ant-)?[A-Za-z0-9_\-]{20,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.eyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}`),
	}

	email = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)

	// KEY=value, KEY: value, "key": "value". The value is a quoted string or a
	// run up to whitespace or a delimiter; it never spans lines.
	assignment = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.\-]*)(["']?[ \t]*(?::=|==|=>|[:=])[ \t]*)("[^"\n]*"|'[^'\n]*'|[^\s"',;#]+)`)

	camelKey  = regexp.MustCompile(`[a-z0-9]Key$`)
	hexOrB64  = regexp.MustCompile(`^[A-Za-z0-9+/=_\-]{32,}$`)
	allHex    = regexp.MustCompile(`^[0-9a-fA-F]{32,}$`)
	secretish = []string{"PASSWORD", "PASSWD", "SECRET", "TOKEN", "APIKEY", "PRIVATEKEY", "CREDENTIAL", "AUTH", "DSN"}
)

// Redactor strips secrets and identifying strings from text.
type Redactor struct {
	hosts []*regexp.Regexp
}

// New builds a Redactor with the estate's deny-listed hostnames.
func New(s domain.RedactionSettings) *Redactor {
	r := &Redactor{}
	for _, h := range s.DenyHosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		// Matches the host itself and any longer hostname ending in it.
		r.hosts = append(r.hosts, regexp.MustCompile(`(?i)\b(?:[a-z0-9\-]+\.)*`+regexp.QuoteMeta(h)+`\b`))
	}
	return r
}

// Redact returns text with every secret-looking span replaced by a placeholder,
// and a count by class. Redacting already-redacted text changes nothing.
func (r *Redactor) Redact(text string) (string, Report) {
	rep := Report{}
	sub := func(class string) func(string) string {
		return func(string) string {
			rep[class]++
			return placeholder(class)
		}
	}

	text = pemBlock.ReplaceAllStringFunc(text, sub(ClassToken))
	text = urlCreds.ReplaceAllStringFunc(text, func(m string) string {
		rep[ClassToken]++
		return urlCreds.FindStringSubmatch(m)[1] + placeholder(ClassToken) + "@"
	})
	text = bearer.ReplaceAllStringFunc(text, func(m string) string {
		rep[ClassToken]++
		return bearer.FindStringSubmatch(m)[1] + placeholder(ClassToken)
	})
	for _, p := range tokenPatterns {
		text = p.ReplaceAllStringFunc(text, sub(ClassToken))
	}

	text = assignment.ReplaceAllStringFunc(text, func(m string) string {
		g := assignment.FindStringSubmatch(m)
		key, sep, val := g[1], g[2], g[3]
		if !secretKey(key) {
			return m
		}
		quote, inner := "", val
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') {
			quote, inner = val[:1], val[1:len(val)-1]
		}
		if !isSecretValue(inner) {
			return m
		}
		class := ClassEnvValue
		if hexOrB64.MatchString(inner) && (allHex.MatchString(inner) || hasLetterAndDigit(inner)) {
			class = ClassToken
		}
		rep[class]++
		return key + sep + quote + placeholder(class) + quote
	})

	text = email.ReplaceAllStringFunc(text, func(m string) string {
		// A git remote like git@github.com:org/repo is how sources are cited,
		// not a person.
		if strings.EqualFold(m[:strings.IndexByte(m, '@')], "git") {
			return m
		}
		rep[ClassEmail]++
		return placeholder(ClassEmail)
	})
	for _, h := range r.hosts {
		text = h.ReplaceAllStringFunc(text, sub(ClassHost))
	}
	return text, rep
}

// Scan reports what Redact would strip without returning the rewrite. It is the
// same code path, so the two cannot disagree.
func (r *Redactor) Scan(text string) Report {
	_, rep := r.Redact(text)
	return rep
}

// Prompt is text that has been through Redact. The zero value is empty and
// carries no raw text; there is no other way to make one.
type Prompt struct {
	system, user string
	report       Report
}

// Prompt redacts a system and a user message and returns the only value a
// provider accepts.
func (r *Redactor) Prompt(system, user string) Prompt {
	s, rs := r.Redact(system)
	u, ru := r.Redact(user)
	rs.merge(ru)
	return Prompt{system: s, user: u, report: rs}
}

// System is the redacted system message.
func (p Prompt) System() string { return p.system }

// User is the redacted user message.
func (p Prompt) User() string { return p.user }

// Report is what was stripped from both messages, for the job record.
func (p Prompt) Report() Report { return p.report }

// secretKey reports whether a key name looks like it names a secret. Names are
// compared without separators so api_key, API-KEY and apiKey all match.
func secretKey(key string) bool {
	norm := strings.ToUpper(strings.NewReplacer("_", "", "-", "", ".", "").Replace(key))
	// max_tokens is a number, not a credential; AUTHOR is a name.
	norm = strings.ReplaceAll(norm, "TOKENS", "")
	norm = strings.ReplaceAll(norm, "AUTHOR", "")
	for _, w := range secretish {
		if strings.Contains(norm, w) {
			return true
		}
	}
	up := strings.ToUpper(key)
	return strings.HasSuffix(up, "_KEY") || strings.HasSuffix(up, "-KEY") || camelKey.MatchString(key)
}

// isSecretValue is false for values that are not secrets: empty, variable
// references and templates, existing placeholders, literals, and the auth
// scheme word that precedes a token handled elsewhere.
func isSecretValue(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || strings.HasPrefix(v, "$") || strings.HasPrefix(v, "{{") ||
		strings.HasPrefix(v, "[REDACTED:") || strings.HasPrefix(v, "<") {
		return false
	}
	switch strings.ToLower(v) {
	case "true", "false", "null", "nil", "none", "undefined", "bearer", "basic":
		return false
	}
	return true
}

func hasLetterAndDigit(s string) bool {
	var l, d bool
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			d = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			l = true
		}
	}
	return l && d
}
