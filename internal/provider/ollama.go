package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const (
	defaultOllamaURL = "http://localhost:11434"
	// A local 31B model on one GPU can take several minutes for a long card
	// batch, mostly loading and prompt evaluation.
	ollamaTimeout = 15 * time.Minute
	ollamaNumCtx  = 16384
	// Cards are small; a cap stops a runaway decode from holding the one GPU.
	ollamaNumPredict = 8192
)

type ollama struct {
	spec domain.ProviderSpec
	base string
	http *http.Client
}

func newOllama(spec domain.ProviderSpec) *ollama {
	base := strings.TrimRight(spec.URL, "/")
	if base == "" {
		base = defaultOllamaURL
	}
	return &ollama{spec: spec, base: base, http: &http.Client{Timeout: ollamaTimeout}}
}

func (o *ollama) Spec() domain.ProviderSpec { return o.spec }

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
	// Think is always false. gemma4 advertises the thinking capability and
	// Ollama turns it on by default; combined with a JSON-schema format the
	// constrained decode can degenerate into runs of "/////" (Sextant's
	// finding, 2026-08-26). Card writing needs no scratchpad.
	Think     bool            `json:"think"`
	Format    json.RawMessage `json:"format,omitempty"`
	KeepAlive string          `json:"keep_alive"`
	Options   map[string]any  `json:"options"`
}

type chatResponse struct {
	Message    chatMessage `json:"message"`
	Done       bool        `json:"done"`
	DoneReason string      `json:"done_reason"`
	Error      string      `json:"error"`
}

func (o *ollama) Complete(ctx context.Context, req Request) (Response, error) {
	msgs := make([]chatMessage, 0, 2)
	if s := req.Prompt.System(); s != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: s})
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: req.Prompt.User()})

	body, err := json.Marshal(chatRequest{
		Model:     o.spec.Model,
		Messages:  msgs,
		Stream:    false,
		Format:    req.Schema,
		KeepAlive: "30m",
		Options: map[string]any{
			"temperature": 0.2,
			"num_ctx":     ollamaNumCtx,
			"num_predict": ollamaNumPredict,
			// Sextant's lesson: mmap of a model larger than free RAM thrashes.
			"use_mmap": false,
		},
	})
	if err != nil {
		return Response{}, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(hreq)
	if err != nil {
		return Response{}, fmt.Errorf("ollama %s: %w", o.spec.ID, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, fmt.Errorf("ollama %s: read: %w", o.spec.ID, err)
	}
	if resp.StatusCode != http.StatusOK {
		return Response{}, fmt.Errorf("ollama %s: status %d: %s", o.spec.ID, resp.StatusCode, truncate(string(raw), 300))
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Response{}, fmt.Errorf("ollama %s: decode: %w", o.spec.ID, err)
	}
	if out.Error != "" {
		return Response{}, fmt.Errorf("ollama %s: %s", o.spec.ID, out.Error)
	}
	// A cut-off structured answer is invalid JSON; fail loudly instead.
	if !out.Done || out.DoneReason == "length" {
		return Response{}, fmt.Errorf("ollama %s: generation cut off (done_reason %q)", o.spec.ID, out.DoneReason)
	}
	if strings.TrimSpace(out.Message.Content) == "" {
		return Response{}, fmt.Errorf("ollama %s: empty response", o.spec.ID)
	}
	return Response{Text: out.Message.Content, Label: o.spec.Label()}, nil
}

// Up asks the server which models it has. It spends no tokens and does not
// load the model.
func (o *ollama) Up(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+"/api/tags", nil)
	if err != nil {
		return err
	}
	resp, err := o.http.Do(hreq)
	if err != nil {
		return fmt.Errorf("ollama unreachable at %s: %w", o.base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama at %s: status %d", o.base, resp.StatusCode)
	}
	var tags struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return fmt.Errorf("ollama at %s: decode tags: %w", o.base, err)
	}
	want := o.spec.Model
	for _, m := range tags.Models {
		if sameModel(m.Name, want) || sameModel(m.Model, want) {
			return nil
		}
	}
	return fmt.Errorf("model %q is not pulled on %s", want, o.base)
}

// sameModel treats "gemma4" and "gemma4:latest" as the same model, as Ollama does.
func sameModel(have, want string) bool {
	norm := func(s string) string {
		if !strings.Contains(s, ":") {
			return s + ":latest"
		}
		return s
	}
	return have != "" && norm(have) == norm(want)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
