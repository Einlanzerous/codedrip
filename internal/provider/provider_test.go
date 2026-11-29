package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/redact"
)

func prompt(system, user string) redact.Prompt {
	return redact.New(domain.RedactionSettings{}).Prompt(system, user)
}

func TestOllamaChatShape(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"{\"answer\":\"4\"}"},"done":true,"done_reason":"stop"}`))
	}))
	defer srv.Close()

	p, err := New(domain.ProviderSpec{ID: "gemma", Kind: domain.ProviderOllama, URL: srv.URL, Model: "gemma4:31b"})
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}}}`)
	resp, err := p.Complete(context.Background(), Request{Prompt: prompt("sys", "2+2"), Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != `{"answer":"4"}` || resp.Label != "gemma/gemma4:31b" {
		t.Fatalf("resp %+v", resp)
	}
	if got["model"] != "gemma4:31b" || got["stream"] != false || got["think"] != false {
		t.Fatalf("request %v", got)
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || msgs[1].(map[string]any)["content"] != "2+2" {
		t.Fatalf("messages %v", msgs)
	}
	var want any
	_ = json.Unmarshal(schema, &want)
	if !reflect.DeepEqual(got["format"], want) {
		t.Fatalf("schema not passed through: %v", got["format"])
	}
	opts := got["options"].(map[string]any)
	if opts["num_ctx"].(float64) < 8192 || opts["temperature"].(float64) > 0.5 {
		t.Fatalf("options %v", opts)
	}
}

func TestOllamaNoSchemaOmitsFormat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"message":{"content":"hi"},"done":true,"done_reason":"stop"}`))
	}))
	defer srv.Close()
	p, _ := New(domain.ProviderSpec{ID: "g", Kind: domain.ProviderOllama, URL: srv.URL, Model: "m"})
	if _, err := p.Complete(context.Background(), Request{Prompt: prompt("", "hi")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["format"]; ok {
		t.Fatalf("format sent without a schema: %v", got["format"])
	}
	if n := len(got["messages"].([]any)); n != 1 {
		t.Fatalf("empty system prompt should not be sent, got %d messages", n)
	}
}

func TestOllamaCutOffIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":{"content":"{\"ans"},"done":true,"done_reason":"length"}`))
	}))
	defer srv.Close()
	p, _ := New(domain.ProviderSpec{ID: "g", Kind: domain.ProviderOllama, URL: srv.URL, Model: "m"})
	if _, err := p.Complete(context.Background(), Request{Prompt: prompt("", "x")}); err == nil {
		t.Fatal("a length cut-off must be an error")
	}
}

func TestOllamaUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			t.Errorf("Up must only list tags, got %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"gemma4:31b","model":"gemma4:31b"},{"name":"nomic-embed-text:latest","model":"nomic-embed-text:latest"}]}`))
	}))
	defer srv.Close()
	has, _ := New(domain.ProviderSpec{ID: "a", Kind: domain.ProviderOllama, URL: srv.URL, Model: "gemma4:31b"})
	if err := has.Up(context.Background()); err != nil {
		t.Fatalf("model present should be up: %v", err)
	}
	latest, _ := New(domain.ProviderSpec{ID: "c", Kind: domain.ProviderOllama, URL: srv.URL, Model: "nomic-embed-text"})
	if err := latest.Up(context.Background()); err != nil {
		t.Fatalf("implicit :latest should match: %v", err)
	}
	missing, _ := New(domain.ProviderSpec{ID: "b", Kind: domain.ProviderOllama, URL: srv.URL, Model: "gemma4:e4b"})
	if err := missing.Up(context.Background()); err == nil || !strings.Contains(err.Error(), "not pulled") {
		t.Fatalf("missing model should be down, got %v", err)
	}
	gone, _ := New(domain.ProviderSpec{ID: "d", Kind: domain.ProviderOllama, URL: "http://127.0.0.1:1", Model: "x"})
	if err := gone.Up(context.Background()); err == nil {
		t.Fatal("unreachable server should be down")
	}
}

func TestNewUnknownKind(t *testing.T) {
	if _, err := New(domain.ProviderSpec{ID: "x", Kind: "carrier-pigeon"}); err == nil {
		t.Fatal("expected error")
	}
}

// fakeClaude writes a stand-in for the claude binary that records how it was
// run into a directory and prints the given envelope.
func fakeClaude(t *testing.T, envelope string) (rec string) {
	t.Helper()
	dir := t.TempDir()
	rec = filepath.Join(dir, "rec")
	if err := os.Mkdir(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "9.9.9 (fake)"; exit 0; fi
printf '%s\n' "$@" > "$REC/argv"
cat > "$REC/stdin"
pwd > "$REC/cwd"
ls -A > "$REC/cwdls"
printf '%s' "$CODEDRIP_TEST_SWITCH" > "$REC/switch"
# the system prompt file is read now, before the caller removes it
for a in "$@"; do if [ "$prev" = "--system-prompt-file" ]; then cat "$a" > "$REC/system"; fi; prev="$a"; done
cat <<'EOF'
` + envelope + `
EOF
`
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claudeBinEnv, bin)
	t.Setenv("REC", rec)
	return rec
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func argvAfter(argv []string, flag string) (string, bool) {
	for i, a := range argv {
		if a == flag && i+1 < len(argv) {
			return argv[i+1], true
		}
	}
	return "", false
}

func TestClaudeCodeRun(t *testing.T) {
	rec := fakeClaude(t, `{"type":"result","is_error":false,"result":"hello there"}`)
	spec := domain.ProviderSpec{ID: "claude", Kind: domain.ProviderClaudeCode, Model: "sonnet", Env: map[string]string{"CODEDRIP_TEST_SWITCH": "on"}}
	p, _ := New(spec)

	secretish := "the-user-prompt-body"
	resp, err := p.Complete(context.Background(), Request{Prompt: prompt("be terse", secretish)})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "hello there" || resp.Label != "claude/sonnet" {
		t.Fatalf("resp %+v", resp)
	}
	if got := readFile(t, filepath.Join(rec, "stdin")); got != secretish {
		t.Fatalf("stdin = %q", got)
	}
	argv := readFile(t, filepath.Join(rec, "argv"))
	if strings.Contains(argv, secretish) || strings.Contains(argv, "be terse") {
		t.Fatalf("prompt text leaked into argv:\n%s", argv)
	}
	args := strings.Split(strings.TrimSuffix(argv, "\n"), "\n")
	if m, _ := argvAfter(args, "--model"); m != "sonnet" {
		t.Fatalf("model arg %q", m)
	}
	if tools, ok := argvAfter(args, "--tools"); !ok || tools != "" {
		t.Fatalf("tools must be explicitly empty, got %q (present %v)", tools, ok)
	}
	if _, ok := argvAfter(args, "--allowedTools"); ok {
		t.Fatal("no tools may be allowed without web")
	}
	if strings.Contains(argv, "WebSearch") || strings.Contains(argv, "WebFetch") {
		t.Fatalf("web tools without web: %s", argv)
	}
	for _, want := range []string{"-p", "--no-session-persistence", "--strict-mcp-config", "--disable-slash-commands"} {
		if !strings.Contains("\n"+argv, "\n"+want+"\n") {
			t.Fatalf("missing %s in\n%s", want, argv)
		}
	}
	if got := readFile(t, filepath.Join(rec, "system")); got != "be terse" {
		t.Fatalf("system prompt file = %q", got)
	}
	if got := readFile(t, filepath.Join(rec, "switch")); got != "on" {
		t.Fatalf("Spec.Env not applied: %q", got)
	}
	cwd := strings.TrimSpace(readFile(t, filepath.Join(rec, "cwd")))
	if !strings.HasPrefix(filepath.Base(cwd), "codedrip-claude-run-") {
		t.Fatalf("cwd %q is not a fresh temp dir", cwd)
	}
	if ls := strings.TrimSpace(readFile(t, filepath.Join(rec, "cwdls"))); ls != "" {
		t.Fatalf("cwd was not empty: %q", ls)
	}
	if _, err := os.Stat(cwd); err == nil {
		t.Fatal("temp dir should be removed after the run")
	}
}

func TestClaudeCodeWebNeedsBothFlags(t *testing.T) {
	cases := []struct {
		reqWeb, specWeb, want bool
	}{{true, true, true}, {true, false, false}, {false, true, false}, {false, false, false}}
	for _, c := range cases {
		rec := fakeClaude(t, `{"is_error":false,"result":"ok"}`)
		p, _ := New(domain.ProviderSpec{ID: "c", Kind: domain.ProviderClaudeCode, Model: "m", Web: c.specWeb})
		if _, err := p.Complete(context.Background(), Request{Prompt: prompt("", "q"), Web: c.reqWeb}); err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSuffix(readFile(t, filepath.Join(rec, "argv")), "\n"), "\n")
		tools, _ := argvAfter(args, "--tools")
		if c.want && tools != "WebSearch,WebFetch" {
			t.Fatalf("req %v spec %v: tools %q", c.reqWeb, c.specWeb, tools)
		}
		if !c.want && tools != "" {
			t.Fatalf("req %v spec %v: tools %q", c.reqWeb, c.specWeb, tools)
		}
	}
}

func TestClaudeCodeSchema(t *testing.T) {
	rec := fakeClaude(t, `{"is_error":false,"result":"","structured_output":{"answer":"4"}}`)
	p, _ := New(domain.ProviderSpec{ID: "c", Kind: domain.ProviderClaudeCode, Model: "m"})
	schema := json.RawMessage(`{"type":"object"}`)
	resp, err := p.Complete(context.Background(), Request{Prompt: prompt("", "q"), Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != `{"answer":"4"}` {
		t.Fatalf("text %q", resp.Text)
	}
	args := strings.Split(strings.TrimSuffix(readFile(t, filepath.Join(rec, "argv")), "\n"), "\n")
	if s, _ := argvAfter(args, "--json-schema"); s != string(schema) {
		t.Fatalf("schema arg %q", s)
	}
}

func TestClaudeCodeIsErrorIsAnError(t *testing.T) {
	fakeClaude(t, `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"rate limited"}`)
	p, _ := New(domain.ProviderSpec{ID: "c", Kind: domain.ProviderClaudeCode, Model: "m"})
	_, err := p.Complete(context.Background(), Request{Prompt: prompt("", "q")})
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("want is_error surfaced, got %v", err)
	}
}

func TestClaudeCodeUp(t *testing.T) {
	fakeClaude(t, `{}`)
	p, _ := New(domain.ProviderSpec{ID: "c", Kind: domain.ProviderClaudeCode, Model: "m"})
	if err := p.Up(context.Background()); err != nil {
		t.Fatalf("up: %v", err)
	}
	t.Setenv(claudeBinEnv, filepath.Join(t.TempDir(), "nope"))
	if err := p.Up(context.Background()); err == nil {
		t.Fatal("missing binary should be down")
	}
}
