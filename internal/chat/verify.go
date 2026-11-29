package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/generate"
)

// modelClaim is one claim as the model returns it. Anything else the model
// adds, a "status" included, is dropped by the decoder and never read.
type modelClaim struct {
	Text     string `json:"text"`
	Quote    string `json:"quote"`
	Excerpt  int    `json:"excerpt"`
	WebURL   string `json:"web_url"`
	WebLabel string `json:"web_label"`
}

type modelAnswer struct {
	Body   string       `json:"body"`
	Claims []modelClaim `json:"claims"`
}

// parseAnswer reads the model's JSON, tolerating a code fence or prose around it.
func parseAnswer(text string) (modelAnswer, error) {
	var a modelAnswer
	if i, k := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && k > i {
		text = text[i : k+1]
	}
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		return a, fmt.Errorf("unreadable answer from the model: %w", err)
	}
	a.Body = strings.TrimSpace(a.Body)
	if a.Body == "" {
		return a, fmt.Errorf("the model returned an empty answer")
	}
	return a, nil
}

// maxWebChecks bounds the pages fetched to check one answer.
const maxWebChecks = 6

// verifyClaims applies the claim rule in code. A claim is verified only when
//
//   - its quote occurs, by generation's matcher, in the excerpt it names, or
//   - web research was on and its URL resolves through the guarded fetcher.
//
// Every other claim is inferred with a note saying why. It returns the claims,
// the citations they index and the excerpts with Quote set where one verified.
func (s *Service) verifyClaims(ctx context.Context, in []modelClaim, passages []generate.Passage, web bool) ([]domain.Claim, []domain.Citation, []domain.Excerpt) {
	claims := []domain.Claim{}
	cites := []domain.Citation{}
	excerpts := make([]domain.Excerpt, len(passages))
	for i, p := range passages {
		excerpts[i] = p.Excerpt
	}
	byExcerpt := map[int]int{}
	byURL := map[string]int{}
	checked := map[string]string{} // url -> "" when resolved, else why not

	for _, mc := range in {
		text := strings.TrimSpace(mc.Text)
		if text == "" {
			continue
		}
		cl := domain.Claim{Text: text, Status: domain.Inferred}
		quote, url := strings.TrimSpace(mc.Quote), strings.TrimSpace(mc.WebURL)

		note := ""
		if quote != "" {
			n := mc.Excerpt
			switch {
			case n < 1 || n > len(passages):
				note = "the quote does not say which supplied excerpt it comes from"
			case generate.TrivialQuote(quote):
				note = "the quote is too short to support the claim"
			default:
				if verbatim, _, _, ok := generate.FindQuote(passages[n-1].Excerpt.Text, quote); !ok {
					note = fmt.Sprintf("the quote is not in excerpt %d", n)
				} else {
					idx, seen := byExcerpt[n]
					if !seen {
						x := passages[n-1].Excerpt
						cites = append(cites, domain.Citation{Kind: domain.CiteEstate, SourceID: x.SourceID, Path: x.Path,
							SHA: x.SHA, Label: fmt.Sprintf("%s @%s", x.Path, short(x.SHA)), Resolved: true})
						idx = len(cites) - 1
						byExcerpt[n] = idx
					}
					if excerpts[n-1].Quote == "" {
						excerpts[n-1].Quote = verbatim
					}
					cl.Status, cl.Citation = domain.Verified, &idx
				}
			}
		}
		if cl.Status != domain.Verified && url != "" {
			switch {
			case !web:
				note = joinNote(note, "web research was not enabled for this answer")
			default:
				why, seen := checked[url]
				if !seen {
					if len(checked) >= maxWebChecks {
						why = "too many web citations to check"
					} else if ok, detail := s.fetch.Resolve(ctx, url); !ok {
						why = detail
					}
					checked[url] = why
				}
				if why != "" {
					note = joinNote(note, "the cited page did not resolve: "+why)
					break
				}
				idx, seen := byURL[url]
				if !seen {
					label := strings.TrimSpace(mc.WebLabel)
					if label == "" {
						label = url
					}
					cites = append(cites, domain.Citation{Kind: domain.CiteWeb, Label: clip(label, 120), URL: url, Resolved: true})
					idx = len(cites) - 1
					byURL[url] = idx
				}
				cl.Status, cl.Citation = domain.Verified, &idx
			}
		}
		if cl.Status != domain.Verified {
			if note == "" {
				note = "no quote from a fetched source"
			}
			cl.Note = note
		}
		claims = append(claims, cl)
	}
	return claims, cites, excerpts
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
