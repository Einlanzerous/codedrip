package generate

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// windowLines is how much of a large file the writer sees at once: enough
	// for a function or a compose service with its neighbours, small enough
	// that a 31B model on one GPU answers in under a minute.
	windowLines = 150
	// wholeFileLines is the size up to which a file is shown whole rather than
	// windowed; cutting a 170-line file into a 150-line window loses context
	// for nothing.
	wholeFileLines = 180
	// contextLines is how much of the file around the quote is stored as the
	// excerpt the grounding pane shows and the checker reads.
	contextLines = 5
	// minQuoteChars and minQuoteWords reject quotes too small to ground
	// anything, like a lone brace or "return nil".
	minQuoteChars = 12
	minQuoteWords = 2
	// longQuoteLines warns about a quote that is most of a window: it no
	// longer says which lines the item rests on.
	longQuoteLines = 25
)

// fileText is a file at a SHA after redaction, split into lines.
type fileText struct {
	text  string
	lines []string
}

func newFileText(text string) fileText {
	lines := strings.Split(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1] // a trailing newline is not another line
	}
	return fileText{text: text, lines: lines}
}

// window is an inclusive 1-based line range.
type window struct{ start, end int }

func (w window) contains(line int) bool { return line >= w.start && line <= w.end }

// windowAround centres a window on a line range, clamped to the file.
func (f fileText) windowAround(start, end int) window {
	return f.windowSized(start, end, windowLines, wholeFileLines)
}

// windowSized centres a window of size lines on a line range, clamped to the
// file; a file of whole lines or fewer is shown entire.
func (f fileText) windowSized(start, end, size, whole int) window {
	n := len(f.lines)
	if n <= whole {
		return window{1, max(n, 1)}
	}
	mid := (start + end) / 2
	s := max(1, mid-size/2)
	e := min(n, s+size-1)
	s = max(1, e-size+1)
	return window{s, e}
}

// numbered renders the window with line numbers, the form the writer gets.
func (f fileText) numbered(w window) string {
	var b strings.Builder
	for i := w.start; i <= w.end && i <= len(f.lines); i++ {
		fmt.Fprintf(&b, "%4d| %s\n", i, f.lines[i-1])
	}
	return b.String()
}

// slice returns lines start..end joined, clamped to the file.
func (f fileText) slice(start, end int) string {
	start, end = max(1, start), min(len(f.lines), end)
	if start > end {
		return ""
	}
	return strings.Join(f.lines[start-1:end], "\n")
}

// normalised is text with every whitespace run collapsed to one space, the
// ends trimmed, and a comment marker that opens a line dropped. offs maps each
// byte of norm back to its byte in the original.
//
// Dropping the markers is deliberate: a model quoting a two-line comment
// writes the words of both lines but often leaves out the second "//", and
// the words are what the item rests on. Markdown's "**" and "__" emphasis is
// dropped for the same reason: models quote the words and lose the stars.
// Both sides are normalised alike, so nothing else about the text is loosened.
type normalised struct {
	norm string
	offs []int
}

// lineMarkers are comment openers dropped at the start of a line when a space
// or the end of the line follows them, so "*ptr" or "#!/bin/sh" stay.
var lineMarkers = []string{"//", "#", "--", "*", ";"}

func normalise(s string) normalised {
	var b strings.Builder
	offs := make([]int, 0, len(s))
	space, lineStart := false, true
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			space = true
			if r == '\n' {
				lineStart = true
			}
			i += size
			continue
		}
		if lineStart {
			lineStart = false
			if m := markerAt(s, i); m > 0 {
				space = true
				i += m
				continue
			}
		}
		if strings.HasPrefix(s[i:], "**") || strings.HasPrefix(s[i:], "__") {
			i += 2
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
			offs = append(offs, i)
		}
		space = false
		for k := 0; k < size; k++ {
			b.WriteByte(s[i+k])
			offs = append(offs, i+k)
		}
		i += size
	}
	return normalised{norm: b.String(), offs: offs}
}

// markerAt is the length of a line-opening comment marker at s[i:], or 0.
func markerAt(s string, i int) int {
	for _, m := range lineMarkers {
		if !strings.HasPrefix(s[i:], m) {
			continue
		}
		j := i + len(m)
		if j == len(s) || s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r' {
			return len(m)
		}
	}
	return 0
}

// lineNumberPrefix is the "  12| " the writer was shown. Models copy it into
// quotes often enough that stripping it is worth doing, and it is never part
// of the file.
var lineNumberPrefix = regexp.MustCompile(`^\s*\d+\s?\| ?`)

func stripLineNumbers(q string) (string, bool) {
	lines := strings.Split(q, "\n")
	found := false
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if !lineNumberPrefix.MatchString(l) {
			return q, false
		}
		lines[i] = lineNumberPrefix.ReplaceAllString(l, "")
		found = true
	}
	return strings.Join(lines, "\n"), found
}

// quoteMatch is where a quote was found.
type quoteMatch struct {
	quote      string // the file's own text for the span, verbatim
	start, end int    // 1-based lines
}

// findQuote looks for q in the file comparing with whitespace runs collapsed,
// so re-indented or re-wrapped copying still matches but a changed word does
// not. Of several occurrences the one nearest the window wins.
func (f fileText) findQuote(q string, near window) (quoteMatch, bool) {
	if m, ok := f.findNormalised(q, near); ok {
		return m, true
	}
	if stripped, ok := stripLineNumbers(q); ok {
		return f.findNormalised(stripped, near)
	}
	return quoteMatch{}, false
}

func (f fileText) findNormalised(q string, near window) (quoteMatch, bool) {
	nq := normalise(q).norm
	if nq == "" {
		return quoteMatch{}, false
	}
	nf := normalise(f.text)
	best, bestDist := quoteMatch{}, -1
	for from := 0; ; {
		i := strings.Index(nf.norm[from:], nq)
		if i < 0 {
			break
		}
		i += from
		startByte := nf.offs[i]
		endByte := nf.offs[i+len(nq)-1] + 1
		m := quoteMatch{
			quote: f.text[startByte:endByte],
			start: strings.Count(f.text[:startByte], "\n") + 1,
			end:   strings.Count(f.text[:endByte], "\n") + 1,
		}
		d := 0
		switch {
		case m.end < near.start:
			d = near.start - m.end
		case m.start > near.end:
			d = m.start - near.end
		}
		if bestDist < 0 || d < bestDist {
			best, bestDist = m, d
		}
		from = i + 1
	}
	return best, bestDist >= 0
}

// trivialQuote reports whether a quote is too small to rest an item on.
func trivialQuote(q string) bool {
	n := normalise(q).norm
	if len(strings.ReplaceAll(n, " ", "")) < minQuoteChars {
		return true
	}
	words := 0
	for _, w := range strings.FieldsFunc(n, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) >= 2 {
			words++
		}
	}
	return words < minQuoteWords
}
