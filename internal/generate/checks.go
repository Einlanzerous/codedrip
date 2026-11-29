package generate

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// Word bounds for one_idea. A card answer is meant to be said aloud in one
// breath; past 90 words it is a paragraph and teaches several things.
const (
	cardAnswerWarn, cardAnswerFail = 60, 90
	promptWarn, promptFail         = 40, 60
	factAnswerWarn, factAnswerFail = 60, 90
	// duplicateAt is the similarity at which an item is a near-duplicate.
	duplicateAt = 0.8
)

var checkTitles = map[string]string{
	domain.CheckQuote:     "Quote occurs verbatim in the source",
	domain.CheckCitations: "Citations resolve",
	domain.CheckClaims:    "Claims checked by a second model",
	domain.CheckSecrets:   "No secrets",
	domain.CheckDuplicate: "Not a near-duplicate",
	domain.CheckOneIdea:   "One idea, within length",
}

// checkOrder is the order Triage shows checks in.
var checkOrder = []string{domain.CheckQuote, domain.CheckCitations, domain.CheckClaims,
	domain.CheckSecrets, domain.CheckDuplicate, domain.CheckOneIdea}

func check(id string, out domain.CheckOutcome, detail string) domain.Check {
	return domain.Check{ID: id, Outcome: out, Title: checkTitles[id], Detail: detail}
}

// setCheck replaces or adds a check and keeps the Triage order.
func setCheck(it *domain.Item, c domain.Check) {
	kept := it.Checks[:0:0]
	for _, x := range it.Checks {
		if x.ID != c.ID {
			kept = append(kept, x)
		}
	}
	kept = append(kept, c)
	rank := map[string]int{}
	for i, id := range checkOrder {
		rank[id] = i
	}
	sort.SliceStable(kept, func(i, j int) bool { return rank[kept[i].ID] < rank[kept[j].ID] })
	it.Checks = kept
}

// firstFail returns the first failing check, if any.
func firstFail(checks []domain.Check) (domain.Check, bool) {
	for _, c := range checks {
		if c.Outcome == domain.CheckFail {
			return c, true
		}
	}
	return domain.Check{}, false
}

func allPass(checks []domain.Check) bool {
	for _, c := range checks {
		if c.Outcome != domain.CheckPass {
			return false
		}
	}
	return true
}

// blockReason is the sentence Triage shows for a blocked item.
func blockReason(c domain.Check) string {
	return c.Title + ": " + c.Detail
}

// maxRangeLines caps a writer-named range. Past it the lines no longer say
// what the item rests on.
const maxRangeLines = 25

// checkQuote grounds the item in the file. When the writer named a line range
// the quote is cut from the redacted file at the SHA, so it is verbatim by
// construction and the check is about the range. Otherwise the quote text must
// occur in the file. Either way the excerpt's lines, quote and context text
// come from the file, never from what the model wrote.
func checkQuote(f fileText, near window, quote string, start, end int, x *domain.Excerpt) domain.Check {
	if start != 0 || end != 0 {
		return checkRange(f, near, start, end, x)
	}
	if strings.TrimSpace(quote) == "" {
		return check(domain.CheckQuote, domain.CheckFail, "the writer gave no quote")
	}
	if trivialQuote(quote) {
		return check(domain.CheckQuote, domain.CheckFail, "the quote is too short to ground anything")
	}
	m, ok := f.findQuote(quote, near)
	if !ok {
		x.Quote = strings.TrimSpace(quote)
		x.StartLine, x.EndLine = near.start, near.end
		x.Text = ""
		return check(domain.CheckQuote, domain.CheckFail,
			fmt.Sprintf("the quoted text does not occur in %s at %s", x.Path, short(x.SHA)))
	}
	x.Quote, x.StartLine, x.EndLine = m.quote, m.start, m.end
	x.Text = f.slice(m.start-contextLines, m.end+contextLines)
	span := fmt.Sprintf("lines %d-%d", m.start, m.end)
	if m.start == m.end {
		span = fmt.Sprintf("line %d", m.start)
	}
	if n := m.end - m.start + 1; n > longQuoteLines {
		return check(domain.CheckQuote, domain.CheckWarn,
			fmt.Sprintf("matches %s, but %d lines is more than the item can rest on", span, n))
	}
	return check(domain.CheckQuote, domain.CheckPass, "matches "+span)
}

// checkRange validates a writer-named range against the window it was shown.
func checkRange(f fileText, shown window, start, end int, x *domain.Excerpt) domain.Check {
	fail := func(format string, a ...any) domain.Check {
		return check(domain.CheckQuote, domain.CheckFail, fmt.Sprintf(format, a...))
	}
	// Keep something Triage can show and an edit can start from: the writer's
	// lines clamped into the window, at most a quote's worth of them.
	s := min(max(start, shown.start), shown.end)
	e := min(max(end, s), min(shown.end, s+maxRangeLines-1))
	x.StartLine, x.EndLine, x.Quote, x.Text = s, e, f.slice(s, e), ""
	switch {
	case !shown.contains(start) || !shown.contains(end):
		return fail("lines %d-%d are outside the excerpt shown to the writer (lines %d-%d)", start, end, shown.start, shown.end)
	case start > end:
		return fail("the line range %d-%d is inverted", start, end)
	case end-start+1 > maxRangeLines:
		return fail("lines %d-%d are %d lines; more than %d is not a quote", start, end, end-start+1, maxRangeLines)
	}
	cut := f.slice(start, end)
	if trivialRange(cut) {
		return fail("lines %d-%d hold nothing to ground an item (blank or only punctuation)", start, end)
	}
	x.Quote, x.StartLine, x.EndLine = cut, start, end
	x.Text = f.slice(start-contextLines, end+contextLines)
	span := fmt.Sprintf("lines %d-%d", start, end)
	if start == end {
		span = fmt.Sprintf("line %d", start)
	}
	return check(domain.CheckQuote, domain.CheckPass, fmt.Sprintf("%s of %s at %s", span, x.Path, short(x.SHA)))
}

// trivialRange is looser than trivialQuote: a real one-line setting such as
// "port: 8080" is short but worth quoting. Blank text, bare punctuation and a
// lone brace are not.
func trivialRange(cut string) bool {
	n := 0
	for _, r := range cut {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n < 4
}

// checkSecrets runs the redaction patterns over what the item would show. The
// excerpt was redacted before the model saw it, so a hit here is the model
// producing something secret-shaped on its own.
func (s *Service) checkSecrets(it *domain.Item) domain.Check {
	var found []string
	for name, text := range map[string]string{"prompt": it.Prompt, "answer": it.Answer, "quote": it.Excerpt.Quote} {
		if rep := s.red.Scan(text); rep.Total() > 0 {
			found = append(found, name)
		}
	}
	if len(found) > 0 {
		sort.Strings(found)
		return check(domain.CheckSecrets, domain.CheckFail,
			"secret-shaped text in the "+strings.Join(found, ", "))
	}
	return check(domain.CheckSecrets, domain.CheckPass, "nothing matched the redaction patterns")
}

// checkOneIdea bounds the item's length in words.
func checkOneIdea(it *domain.Item) domain.Check {
	type bound struct {
		name       string
		words      int
		warn, fail int
	}
	answerWarn, answerFail := cardAnswerWarn, cardAnswerFail
	if it.Type == domain.TypeFact {
		answerWarn, answerFail = factAnswerWarn, factAnswerFail
	}
	bounds := []bound{
		{"prompt", wordCount(it.Prompt), promptWarn, promptFail},
		{"answer", wordCount(it.Answer), answerWarn, answerFail},
	}
	for _, b := range bounds {
		if b.words == 0 {
			return check(domain.CheckOneIdea, domain.CheckFail, "the "+b.name+" is empty")
		}
	}
	out, detail := domain.CheckPass, fmt.Sprintf("prompt %d words, answer %d words", bounds[0].words, bounds[1].words)
	for _, b := range bounds {
		switch {
		case b.words > b.fail:
			return check(domain.CheckOneIdea, domain.CheckFail,
				fmt.Sprintf("the %s is %d words; over %d is more than one idea", b.name, b.words, b.fail))
		case b.words > b.warn:
			out = domain.CheckWarn
			detail = fmt.Sprintf("the %s is %d words; aim for %d or fewer", b.name, b.words, b.warn)
		}
	}
	return check(domain.CheckOneIdea, out, detail)
}

func wordCount(s string) int { return len(strings.Fields(s)) }

// checkDuplicate compares the item with existing items of the same service
// and type that are not rejected or blocked, and with the siblings written
// alongside it. A blocked item is not in anyone's deck, so it must not block
// the original it duplicates. exclude are items that may legitimately overlap:
// the one being replaced.
func (s *Service) checkDuplicate(ctx context.Context, it *domain.Item, siblings []domain.Item, exclude ...string) (domain.Check, error) {
	existing, _, err := s.store.ListItems(ctx, store.ItemFilter{
		Types:   []domain.ItemType{it.Type},
		Service: it.Service,
		States: []domain.ItemState{domain.StateProposed, domain.StateApproved,
			domain.StateStale, domain.StateFlagged},
	})
	if err != nil {
		return domain.Check{}, err
	}
	skip := map[string]bool{it.ID: it.ID != ""}
	for _, id := range exclude {
		skip[id] = true
	}
	me := itemVector(it)
	best, bestPrompt := 0.0, ""
	for _, other := range append(existing, siblings...) {
		if other.ID != "" && skip[other.ID] {
			continue
		}
		if sim := cosine(me, itemVector(&other)); sim > best {
			best, bestPrompt = sim, other.Prompt
		}
	}
	pct := int(math.Round(best * 100))
	if best >= duplicateAt {
		return check(domain.CheckDuplicate, domain.CheckFail,
			fmt.Sprintf("%d%% similar to %q", pct, clip(bestPrompt, 80))), nil
	}
	return check(domain.CheckDuplicate, domain.CheckPass, fmt.Sprintf("closest existing item is %d%% similar", pct)), nil
}

// stopWords carry no topic. Without dropping them two unrelated cards that
// both ask "what does the ... do when ..." look alike.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an and are as at be by can do does for from has have how
		in is it its of on or that the this to was what when where which who why will with
		not no but if into than then so such their there these they those you your we our
		uses use used each any all only also more most other same before after`) {
		stopWords[w] = true
	}
}

func words(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		if len(w) >= 2 && !stopWords[w] {
			out = append(out, w)
		}
	}
	return out
}

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range words(s) {
		out[w] = true
	}
	return out
}

// itemVector is word unigram and bigram counts of the prompt and answer.
// Bigrams make "port 443 open" and "443 port open" differ a little, which is
// right: reordered words are usually the same idea, but not always.
func itemVector(it *domain.Item) map[string]float64 {
	v := map[string]float64{}
	ws := words(it.Prompt + " " + it.Answer)
	for i, w := range ws {
		v[w]++
		if i > 0 {
			v[ws[i-1]+" "+w] += 0.5
		}
	}
	return v
}

func cosine(a, b map[string]float64) float64 {
	var dot, na, nb float64
	for k, x := range a {
		na += x * x
		dot += x * b[k]
	}
	for _, y := range b {
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
