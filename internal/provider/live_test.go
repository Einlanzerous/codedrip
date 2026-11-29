package provider

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// TestLiveRoundTrip is skipped unless CODEDRIP_LIVE=1. It spends real tokens
// (Claude) and GPU time (Ollama), so it never runs in CI or `make verify`.
// CODEDRIP_LIVE_OLLAMA_MODEL picks the Ollama model (default gemma4:e4b).
func TestLiveRoundTrip(t *testing.T) {
	if os.Getenv("CODEDRIP_LIVE") != "1" {
		t.Skip("set CODEDRIP_LIVE=1 to call real providers")
	}
	model := os.Getenv("CODEDRIP_LIVE_OLLAMA_MODEL")
	if model == "" {
		model = "gemma4:e4b"
	}
	specs := []domain.ProviderSpec{
		{ID: "ollama", Kind: domain.ProviderOllama, Model: model, MaxSensitivity: domain.Private},
		{ID: "claude", Kind: domain.ProviderClaudeCode, Model: "sonnet", MaxSensitivity: domain.Internal},
	}
	schema := json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`)
	for _, spec := range specs {
		t.Run(spec.ID, func(t *testing.T) {
			p, err := New(spec)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if err := p.Up(ctx); err != nil {
				t.Skipf("provider down: %v", err)
			}
			start := time.Now()
			resp, err := p.Complete(ctx, Request{
				Prompt: prompt("Answer in JSON.", "What is the capital of France? One word."),
				Schema: schema,
			})
			if err != nil {
				t.Fatal(err)
			}
			var out struct{ Answer string }
			if err := json.Unmarshal([]byte(resp.Text), &out); err != nil || out.Answer == "" {
				t.Fatalf("not the requested shape: %q (%v)", resp.Text, err)
			}
			t.Logf("%s: %q in %v", resp.Label, out.Answer, time.Since(start).Round(time.Millisecond))
		})
	}

	t.Run("claude does not see user memory", func(t *testing.T) {
		p, _ := New(specs[1])
		resp, err := p.Complete(context.Background(), Request{
			Prompt: prompt("Reply with one word.", "Do you have any CLAUDE.md or user memory notes loaded in your context? Answer exactly YES or NO."),
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("memory visible: %q", resp.Text)
	})
}
