package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const (
	claudeBinEnv  = "CODEDRIP_CLAUDE_BIN"
	claudeTimeout = 10 * time.Minute
)

// claudeCode runs `claude -p` once per request. Flags, and why:
//
//	-p --output-format json     one envelope on stdout, parsed for result and is_error
//	--model                     the spec's model
//	--system-prompt-file        the system prompt replaces Claude Code's own; a file
//	                            because argv is visible in `ps`
//	--tools ""                  no tools; "WebSearch,WebFetch" only when the request
//	                            asks and the spec allows (with --allowedTools so -p
//	                            does not stop to ask permission)
//	--strict-mcp-config         no MCP servers, since none are passed
//	--setting-sources ""        no user, project or local settings or hooks
//	--disable-slash-commands    no skills
//	--no-session-persistence    nothing written to ~/.claude/projects
//	--json-schema               structured output when the request has a schema
//
// The prompt goes on stdin and the working directory is an empty temp dir, so
// no project CLAUDE.md can leak into the run.
type claudeCode struct {
	spec domain.ProviderSpec
}

func newClaudeCode(spec domain.ProviderSpec) *claudeCode { return &claudeCode{spec: spec} }

func (c *claudeCode) Spec() domain.ProviderSpec { return c.spec }

func claudeBin() (string, error) {
	bin := os.Getenv(claudeBinEnv)
	if bin == "" {
		bin = "claude"
	}
	return exec.LookPath(bin)
}

func (c *claudeCode) env() []string {
	env := os.Environ()
	for k, v := range c.spec.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// Up resolves the binary and runs `claude --version`, which makes no API call.
func (c *claudeCode) Up(ctx context.Context) error {
	bin, err := claudeBin()
	if err != nil {
		return fmt.Errorf("claude binary not found (set %s): %w", claudeBinEnv, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = c.env()
	cmd.Dir = os.TempDir()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("claude --version failed: %w: %s", err, truncate(string(out), 200))
	}
	return nil
}

type claudeEnvelope struct {
	IsError          bool            `json:"is_error"`
	Subtype          string          `json:"subtype"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

func (c *claudeCode) Complete(ctx context.Context, req Request) (Response, error) {
	bin, err := claudeBin()
	if err != nil {
		return Response{}, fmt.Errorf("claude binary not found (set %s): %w", claudeBinEnv, err)
	}
	ctx, cancel := context.WithTimeout(ctx, claudeTimeout)
	defer cancel()

	// The run dir is the working directory and must stay empty; the system
	// prompt file lives beside it, not in it.
	runDir, err := os.MkdirTemp("", "codedrip-claude-run-*")
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = os.RemoveAll(runDir) }()
	args := []string{
		"-p", "--output-format", "json",
		"--model", c.spec.Model,
		"--no-session-persistence",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--disable-slash-commands",
	}
	if req.Web && c.spec.Web {
		args = append(args, "--tools", "WebSearch,WebFetch", "--allowedTools", "WebSearch,WebFetch")
	} else {
		args = append(args, "--tools", "")
	}
	if len(req.Schema) > 0 {
		args = append(args, "--json-schema", string(req.Schema))
	}
	if sys := req.Prompt.System(); sys != "" {
		fileDir, err := os.MkdirTemp("", "codedrip-claude-sys-*")
		if err != nil {
			return Response{}, err
		}
		defer func() { _ = os.RemoveAll(fileDir) }()
		path := filepath.Join(fileDir, "system.txt")
		if err := os.WriteFile(path, []byte(sys), 0o600); err != nil {
			return Response{}, err
		}
		args = append(args, "--system-prompt-file", path)
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = runDir
	cmd.Env = c.env()
	cmd.Stdin = strings.NewReader(req.Prompt.User())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()

	// A failed run still prints an envelope with the reason, so parse first.
	var env claudeEnvelope
	if jerr := json.Unmarshal(stdout.Bytes(), &env); jerr != nil {
		if runErr != nil {
			if ctx.Err() != nil {
				return Response{}, fmt.Errorf("claude %s: %w", c.spec.ID, ctx.Err())
			}
			return Response{}, fmt.Errorf("claude %s: %w: %s", c.spec.ID, runErr, truncate(stderr.String(), 300))
		}
		return Response{}, fmt.Errorf("claude %s: decode envelope: %w", c.spec.ID, jerr)
	}
	if env.IsError {
		return Response{}, fmt.Errorf("claude %s: %s: %s", c.spec.ID, env.Subtype, truncate(env.Result, 300))
	}
	if runErr != nil {
		return Response{}, fmt.Errorf("claude %s: %w", c.spec.ID, runErr)
	}
	text := env.Result
	// With --json-schema the validated object is in structured_output; result
	// can be empty or prose around it.
	if len(req.Schema) > 0 && len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		text = string(env.StructuredOutput)
	}
	if strings.TrimSpace(text) == "" {
		return Response{}, errors.New("claude " + c.spec.ID + ": empty result")
	}
	return Response{Text: text, Label: c.spec.Label()}, nil
}
