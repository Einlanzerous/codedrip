package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func tempRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestServeNeedsAnEstate(t *testing.T) {
	err := run([]string{"serve", "--estate", filepath.Join(t.TempDir(), "missing.yaml")}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no usable estate file") {
		t.Fatalf("err = %v", err)
	}
}

func TestSourcesSync(t *testing.T) {
	good, root := tempRepo(t), t.TempDir()
	write := func(yaml string) string {
		p := filepath.Join(root, "estate.yaml")
		if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var out bytes.Buffer
	if err := run([]string{"sources", "sync", "--estate", write("estate: t\nsources:\n  - { id: good, path: " + good + " }\n")}, &out); err != nil {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "good") || !strings.Contains(out.String(), "0/1") {
		t.Errorf("table = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "t.db")); err != nil {
		t.Errorf("the store should default beside the estate file: %v", err)
	}

	out.Reset()
	err := run([]string{"sources", "sync", "--estate", write("estate: t\nsources:\n  - { id: good, path: " + good + " }\n  - { id: bad, path: " + filepath.Join(root, "nope") + " }\n")}, &out)
	if err == nil || !strings.Contains(err.Error(), "1 of 2") {
		t.Errorf("a failing source must make the command fail: %v", err)
	}
	if !strings.Contains(out.String(), "bad") {
		t.Errorf("table = %q", out.String())
	}
	if err := run([]string{"sources"}, &out); err == nil {
		t.Error("sources without a subcommand should fail")
	}
}

func TestGenerateRefusesBeforeQueueing(t *testing.T) {
	good, root := tempRepo(t), t.TempDir()
	p := filepath.Join(root, "estate.yaml")
	if err := os.WriteFile(p, []byte("estate: t\nsources:\n  - { id: good, path: "+good+" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"sources", "sync", "--estate", p}, &out); err != nil {
		t.Fatal(err)
	}
	// a.go is one line, so the curriculum has nothing to pick.
	if err := run([]string{"generate", "--estate", p}, &out); err == nil || !strings.Contains(err.Error(), "no synced file") {
		t.Fatalf("curriculum: %v", err)
	}
	if err := run([]string{"generate", "--estate", p, "--topic", "x", "--source", "good", "--path", "a.go"}, &out); err == nil ||
		!strings.Contains(err.Error(), "not both") {
		t.Fatalf("topic and file: %v", err)
	}
	if err := run([]string{"generate", "--estate", p, "extra"}, &out); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("stray argument: %v", err)
	}
}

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
