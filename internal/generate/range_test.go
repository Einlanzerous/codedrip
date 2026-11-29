package generate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// ranged is a draft that names lines instead of copying text.
func ranged(start, end int) draft {
	d := good()
	d.Quote = ""
	d.QuoteStartLine, d.QuoteEndLine = start, end
	return d
}

func TestRangeInsideWindowIsCutFromTheFile(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(ranged(5, 7))
	e.proposeFile("svc/main.go")

	it := e.onlyItem()
	c := checkOf(it, domain.CheckQuote)
	if c.Outcome != domain.CheckPass || !contains(c.Detail, "lines 5-7 of svc/main.go at ") {
		t.Fatalf("quote check %+v", c)
	}
	want := "// Retry policy for the upstream call. Three attempts is enough to ride out a\n" +
		"// deploy of the upstream, and more would hold the worker past its lease.\n" +
		"const maxAttempts = 3"
	if it.Excerpt.Quote != want || it.Excerpt.StartLine != 5 || it.Excerpt.EndLine != 7 {
		t.Errorf("excerpt %q lines %d-%d", it.Excerpt.Quote, it.Excerpt.StartLine, it.Excerpt.EndLine)
	}
	if it.State != domain.StateProposed {
		t.Errorf("state %s", it.State)
	}
}

func TestBadRangesFailQuoteMatch(t *testing.T) {
	long := "package svc\n" + strings.Repeat("// padding line that says something\n", 40) + "const x = 1\n"
	for name, tc := range map[string]struct {
		start, end int
		detail     string
		file       string // replaces main.go when set
	}{
		"outside the window": {1, 99, "outside the excerpt", ""},
		"inverted":           {7, 5, "inverted", ""},
		"over long":          {2, 30, "more than 25", long},
		"blank line":         {2, 2, "nothing to ground", ""},
		"lone brace":         {21, 21, "nothing to ground", ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"svc/main.go": mainGo}
			if tc.file != "" {
				files["svc/main.go"] = tc.file
			}
			e := newEnvWith(t, files, nil)
			e.writer.respond = writes(ranged(tc.start, tc.end))
			e.proposeFile("svc/main.go")
			it := e.onlyItem()
			c := checkOf(it, domain.CheckQuote)
			if it.State != domain.StateBlocked || c.Outcome != domain.CheckFail || !contains(c.Detail, tc.detail) {
				t.Fatalf("state %s, check %+v", it.State, c)
			}
		})
	}
}

func TestRedactionHappensBeforeTheCut(t *testing.T) {
	e := newEnv(t)
	d := ranged(12, 12) // const apiToken = "<secret>"
	d.Prompt = "What does svc keep in apiToken?"
	d.Answer = "The upstream API token."
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	for _, it := range e.items() {
		raw, _ := json.Marshal(it)
		if strings.Contains(string(raw), secretToken) {
			t.Fatalf("the secret landed in item %s", it.ID)
		}
		if !contains(it.Excerpt.Quote, "[REDACTED:") {
			t.Errorf("quote %q should hold the placeholder", it.Excerpt.Quote)
		}
	}
}

func TestEveryClaimInferredWarnsTheLinesDoNotSupportThem(t *testing.T) {
	e := newEnv(t)
	e.writer.respond = writes(ranged(10, 10))
	e.checker.respond = verifies(domain.Inferred, "none", -1)
	e.proposeFile("svc/main.go")
	it := e.onlyItem()
	c := checkOf(it, domain.CheckClaims)
	if it.State != domain.StateProposed || c.Outcome != domain.CheckWarn ||
		c.Detail != "none of the claims is supported by the quoted lines" {
		t.Fatalf("%s %+v", it.State, c)
	}
}

func TestNeitherRangeNorQuoteFails(t *testing.T) {
	e := newEnv(t)
	d := good()
	d.Quote = ""
	e.writer.respond = writes(d)
	e.proposeFile("svc/main.go")
	if it := e.onlyItem(); it.State != domain.StateBlocked || !contains(checkOf(it, domain.CheckQuote).Detail, "no quote") {
		t.Fatalf("%s %+v", it.State, it.Checks)
	}
}
