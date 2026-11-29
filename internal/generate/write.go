package generate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

// Claim bases the writer may give. The checker and then code decide the
// claim's status; the basis only says where the writer thinks it comes from.
const (
	basisExcerpt  = "excerpt"
	basisCitation = "citation"
	basisNone     = "none"
)

// draft is one item as the writer returns it, before any check.
type draft struct {
	Type    string `json:"type"`
	Kind    string `json:"kind"`
	Domain  string `json:"domain"`
	Concept string `json:"concept"`
	Prompt  string `json:"prompt"`
	Answer  string `json:"answer"`
	// QuoteStartLine and QuoteEndLine are the lines of the numbered excerpt the
	// item rests on; code cuts the quote from the file. Quote is the older way,
	// kept for an edit or a model that ignores the range, and is matched
	// verbatim only when no range is given.
	QuoteStartLine int             `json:"quote_start_line"`
	QuoteEndLine   int             `json:"quote_end_line"`
	Quote          string          `json:"quote"`
	Claims         []draftClaim    `json:"claims"`
	Citations      []draftCitation `json:"citations"`
}

type draftClaim struct {
	Text  string `json:"text"`
	Basis string `json:"basis"`
	// Citation indexes the draft's citations, or is -1.
	Citation int `json:"citation"`
}

type draftCitation struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	URL   string `json:"url"`
	Path  string `json:"path"`
}

var cardKinds = []string{string(domain.KindRecall), string(domain.KindExplain), string(domain.KindSpotRisk),
	string(domain.KindTracePath), string(domain.KindTradeOff)}

// writerSchema is the structured output the writer must return. Ollama turns
// it into a grammar, so the enums are enforced while decoding.
var writerSchema = mustJSON(map[string]any{
	"type":     "object",
	"required": []string{"items"},
	"properties": map[string]any{
		"items": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":     "object",
				"required": []string{"type", "kind", "domain", "concept", "quote_start_line", "quote_end_line", "prompt", "answer", "claims", "citations"},
				"properties": map[string]any{
					"type":    map[string]any{"type": "string", "enum": []string{"fact", "card"}},
					"kind":    map[string]any{"type": "string", "enum": append([]string{"none"}, cardKinds...)},
					"domain":  map[string]any{"type": "string", "enum": domain.Domains},
					"concept": map[string]any{"type": "string"},
					// Line numbers, not text: a model that must copy text gets
					// it slightly wrong, and a wrong copy blocks a good item.
					"quote_start_line": map[string]any{"type": "integer"},
					"quote_end_line":   map[string]any{"type": "integer"},
					"prompt":           map[string]any{"type": "string"},
					"answer":           map[string]any{"type": "string"},
					"claims": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"text", "basis", "citation"},
							"properties": map[string]any{
								"text":     map[string]any{"type": "string"},
								"basis":    map[string]any{"type": "string", "enum": []string{basisExcerpt, basisCitation, basisNone}},
								"citation": map[string]any{"type": "integer"},
							},
						},
					},
					"citations": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"kind", "label", "url", "path"},
							"properties": map[string]any{
								"kind":  map[string]any{"type": "string", "enum": []string{"web", "estate"}},
								"label": map[string]any{"type": "string"},
								"url":   map[string]any{"type": "string"},
								"path":  map[string]any{"type": "string"},
							},
						},
					},
				},
			},
		},
	},
})

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

const writerSystem = `You write study material for one engineer about systems they run but did not write by hand. You are given one excerpt of one file from their own repositories, with line numbers. Everything you write must be checkable against that excerpt.

How to write:
- Annotate, do not free-associate. Say what these lines do and what they show about the system. Prefer something a reader would only know from this file over general knowledge they could find anywhere.
- One idea per item. If you have two ideas, write two items or drop one.
- A fact has a front (prompt) and a back (answer). The front is a single surprising, concrete statement about this system, at most 30 words; it is a statement, never a question. Keep the numbers, names, ports, paths and values from the excerpt. The back says why it matters in at most 50 words.
- A card has a question (prompt) and an answer. The question must be answerable from memory by someone who studied the lines you chose; ask about this system, not about the technology in general. The answer is under 60 words. Pick its kind: recall (a name, value or rule), explain_why (the reason for a choice), spot_risk (what breaks or leaks if it changes), trace_path (how a request or value flows), trade_off (what was given up). For a fact, kind is "none".
- quote_start_line and quote_end_line: the first and last line number, as shown in the excerpt, of the smallest contiguous range of lines the item's claims rest on, usually one to twelve lines. A range over twenty-five lines is rejected and the item is lost, so when the claims are spread over a long block, quote only the few lines that carry the main claim and write about that. Do not copy any text; the lines are cut from the file for you. When a comment sits above the code it explains, start at the comment. Pick the lines the item is about, usually a comment that explains a choice together with the code it explains, not a nearby heading or a blank line. Every claim must be stated by, or follow plainly from, those lines.
- claims: list each factual statement the prompt and answer make, one sentence each. basis "excerpt" when the quoted lines or the rest of the excerpt state it; basis "citation" when one of your citations states it (give its index); basis "none" when it is your own knowledge or reading between the lines. Separate what the source says from what it implies: an implication is basis "none", and that is fine. citation is -1 unless basis is "citation".
- citations: optional. A web citation is a primary source you know exists at exactly that https URL, such as the vendor's own documentation page. Never invent or guess a URL; when unsure, leave the citation out and give claims about the vendor's behaviour basis "none". An estate citation is another file of this same repository that the excerpt names, given by its path. For a web citation path is ""; for an estate citation url is "".
- domain: Security, Architecture, Networking, Data, or Release & ops.
- concept: a short reusable concept name of two to five words, such as "Traefik entrypoints" or "SQLite WAL mode". Not a file name.
- What is worth learning: a decision and its reason, a limit or default and its consequence, an ordering or invariant the code relies on, a failure the code guards against, how a request or value flows. Comments that explain why are the best material.
- Skip trivia: import lists, license headers, CSS colours and spacing, a version number with nothing to say about it, a restatement of a function's name. If nothing in the excerpt is worth learning, return {"items": []}.
- Write the number of facts and cards asked for whenever the excerpt supports them, facts first. A fact and a card from the same excerpt teach different things.

Return only JSON matching the schema.`

// writerUser is the user message for one excerpt.
func writerUser(t *target, facts, cards int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Service: %s\nRepository: %s\nFile: %s at commit %s\n", t.service, t.sourceID, t.path, short(t.sha))
	fmt.Fprintf(&b, "Excerpt: lines %d-%d of %d\n\n", t.win.start, t.win.end, len(t.file.lines))
	switch {
	case t.topic != "":
		fmt.Fprintf(&b, "The engineer asked: %q\nWrite only about what this excerpt shows that bears on the question. If it does not bear on it, return no items.\n\n", t.topic)
	case t.fact != nil:
		fmt.Fprintf(&b, "Turn this fact into one card that tests it. The card must rest on lines of this excerpt.\nFact: %s\nWhy it matters: %s\n\n", t.fact.Prompt, t.fact.Answer)
	case t.redo != nil:
		fmt.Fprintf(&b, "An earlier item from this file was set aside")
		if t.redo.BlockReason != "" {
			fmt.Fprintf(&b, " (%s)", t.redo.BlockReason)
		}
		fmt.Fprintf(&b, ". It said: %q. Write a better one about the same lines.\n\n", t.redo.Prompt)
	}
	if len(t.existing) > 0 {
		b.WriteString("Already written about this file; teach something else:\n")
		for _, p := range t.existing {
			fmt.Fprintf(&b, "- %s\n", p)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Write %s, fewer only if the excerpt does not support them.\n\n", wantPhrase(facts, cards))
	b.WriteString("<excerpt>\n")
	b.WriteString(t.file.numbered(t.win))
	b.WriteString("</excerpt>\n")
	return b.String()
}

func wantPhrase(facts, cards int) string {
	var parts []string
	if facts > 0 {
		parts = append(parts, plural(facts, "fact"))
	}
	if cards > 0 {
		parts = append(parts, plural(cards, "card"))
	}
	return strings.Join(parts, " and ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// parseDrafts decodes the writer's output, tolerating a fenced block, and
// keeps at most the asked-for number of each type.
func parseDrafts(text string, facts, cards int) ([]draft, error) {
	var out struct {
		Items []draft `json:"items"`
	}
	if err := json.Unmarshal([]byte(unfence(text)), &out); err != nil {
		return nil, fmt.Errorf("writer output is not the expected JSON: %w", err)
	}
	var kept []draft
	nf, nc := 0, 0
	for _, d := range out.Items {
		switch d.Type {
		case string(domain.TypeFact):
			if nf >= facts {
				continue
			}
			nf++
		case string(domain.TypeCard):
			if nc >= cards {
				continue
			}
			nc++
		default:
			continue
		}
		kept = append(kept, d)
	}
	return kept, nil
}

func unfence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```json")
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	return strings.TrimSpace(s)
}

// coerceDomain maps the writer's domain onto the closed set.
func coerceDomain(d string) string {
	for _, x := range domain.Domains {
		if strings.EqualFold(strings.TrimSpace(d), x) {
			return x
		}
	}
	return "Architecture"
}

func coerceKind(k string) domain.CardKind {
	for _, x := range cardKinds {
		if k == x {
			return domain.CardKind(x)
		}
	}
	return domain.KindRecall
}
