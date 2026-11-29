package main

import (
	"strings"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	defer func(v string) { version = v }(version)
	for in, want := range map[string]string{
		"": "dev", "latest": "dev", "v1.2.3": "dev", "0.1.0-3-gabc1234": "dev",
		"1.2.3": "1.2.3", "0.1.0": "0.1.0",
	} {
		version = in
		if got := buildVersion(); got != want {
			t.Errorf("buildVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildCommit(t *testing.T) {
	defer func(c string) { commit = c }(commit)
	full := strings.Repeat("ab", 20)
	for in, want := range map[string]bool{
		"": false, "abc1234": false, strings.ToUpper(full): false, strings.Repeat("g", 40): false, full: true,
	} {
		commit = in
		if got := buildCommit() != nil; got != want {
			t.Errorf("buildCommit(%q) non-nil = %v, want %v", in, got, want)
		}
	}
}
