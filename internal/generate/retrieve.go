package generate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// This file is the part of generation that chat reuses: finding the files of
// the estate that match a question, cutting redacted numbered windows out of
// them, and the quote matcher. Chat gets the same retrieval and the same
// notion of "quoted verbatim" as the writer, not a copy of either.

// TopicTerms are the search terms of free text, as generation derives them for
// a topic.
func TopicTerms(text string) []string { return topicTerms(text) }

// TrivialQuote reports whether a quote is too small to rest a claim on.
func TrivialQuote(q string) bool { return trivialQuote(q) }

// FindQuote looks for quote in text with generation's matcher: whitespace runs
// collapsed, a line-opening comment marker and markdown emphasis dropped, a
// leading "12| " line number stripped. It returns the text's own words for the
// span and its 1-based line range.
func FindQuote(text, quote string) (verbatim string, start, end int, ok bool) {
	f := newFileText(text)
	m, ok := f.findQuote(quote, window{1, max(1, len(f.lines))})
	return m.quote, m.start, m.end, ok
}

// Resolve reports whether a web URL answers 2xx through the guarded fetcher,
// and why not if it does not. The guard refuses private addresses at lookup
// and again at dial time.
func (f *Fetcher) Resolve(ctx context.Context, raw string) (ok bool, detail string) {
	r := f.Fetch(ctx, raw)
	return r.ok, r.detail
}

// Scope limits a search to one source, and to the files under Prefix when it
// is set. A Prefix that is exactly a file names that file.
type Scope struct {
	SourceID string
	Prefix   string
}

func (sc Scope) covers(sourceID, path string) bool {
	return sc.SourceID == sourceID && strings.HasPrefix(path, sc.Prefix)
}

// PassageQuery asks for the passages of the estate that answer a question.
type PassageQuery struct {
	Terms []string
	// Scopes limit the search; empty searches every source.
	Scopes []Scope
	// MaxSensitivity, when set, is the most sensitive source that may be read.
	// Sources above it are not searched, so their text is never loaded.
	MaxSensitivity domain.Sensitivity
	// MaxPassages, WindowLines and MaxBytes bound the result: how many files,
	// how many lines of each and how many bytes of each.
	MaxPassages, WindowLines, MaxBytes int
}

// Passage is one redacted window of a file at the source's synced SHA.
type Passage struct {
	// Excerpt carries the plain redacted lines in Text; Quote is empty.
	Excerpt domain.Excerpt
	// Numbered is the same lines with line numbers, the form a model reads.
	Numbered    string
	Sensitivity domain.Sensitivity
	// Redactions is what the redactor stripped from the file.
	Redactions redact.Report
}

// Passages finds the files that match the terms (or that the scope names
// outright) and returns the best window of each, best file first. It returns
// nothing, and no error, when nothing matches: the caller says so rather than
// answering from memory.
func (s *Service) Passages(ctx context.Context, q PassageQuery) ([]Passage, error) {
	allowed := func(id string) bool {
		spec, ok := s.specs[id]
		if !ok {
			return false
		}
		return q.MaxSensitivity == "" || spec.Sensitivity.Rank() <= q.MaxSensitivity.Rank()
	}
	srcOK := func(id string) bool {
		if !allowed(id) {
			return false
		}
		if len(q.Scopes) == 0 {
			return true
		}
		for _, sc := range q.Scopes {
			if sc.SourceID == id {
				return true
			}
		}
		return false
	}
	pathOK := func(id, path string) bool {
		if len(q.Scopes) == 0 {
			return true
		}
		for _, sc := range q.Scopes {
			if sc.covers(id, path) {
				return true
			}
		}
		return false
	}
	var matches []topicMatch
	// A scope that names a file reads it even if no term hits it: asking
	// about a file by name is the clearest retrieval there is.
	named := map[store.FileKey]bool{}
	for _, sc := range q.Scopes {
		if sc.Prefix == "" || !srcOK(sc.SourceID) {
			continue
		}
		if _, err := s.store.GetFile(ctx, sc.SourceID, sc.Prefix); err == nil {
			k := store.FileKey{SourceID: sc.SourceID, Path: sc.Prefix}
			if !named[k] {
				named[k] = true
				matches = append(matches, topicMatch{sourceID: sc.SourceID, path: sc.Prefix, score: math.MaxFloat64})
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if len(q.Terms) > 0 {
		ranked, err := s.rankFiles(ctx, q.Terms, srcOK, pathOK)
		if err != nil {
			return nil, err
		}
		for _, m := range ranked {
			if k := (store.FileKey{SourceID: m.sourceID, Path: m.path}); named[k] {
				// Keep the hits so the named file's window centres on them.
				for i := range matches {
					if matches[i].sourceID == m.sourceID && matches[i].path == m.path {
						m.score = math.MaxFloat64
						matches[i] = m
					}
				}
				continue
			}
			matches = append(matches, m)
		}
	}
	var out []Passage
	for _, m := range matches {
		if len(out) >= q.MaxPassages {
			break
		}
		p, err := s.passage(ctx, m, q.WindowLines, q.MaxBytes)
		if err != nil {
			// One unreadable file must not sink the answer; the rest still stand.
			s.log.Warn("chat: passage skipped", "source", m.sourceID, "path", m.path, "error", err.Error())
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) passage(ctx context.Context, m topicMatch, lines, maxBytes int) (Passage, error) {
	src, err := s.store.GetSource(ctx, m.sourceID)
	if err != nil {
		return Passage{}, err
	}
	f, err := s.store.GetFile(ctx, m.sourceID, m.path)
	if err != nil {
		return Passage{}, fmt.Errorf("%s is not a synced file of %s: %w", m.path, m.sourceID, err)
	}
	ft, rep, err := s.readRedacted(ctx, m.sourceID, src.SHA, m.path)
	if err != nil {
		return Passage{}, err
	}
	w := sizedTopicWindow(ft, m, lines, lines+lines/3)
	// A window of very long lines is cut short rather than blowing the prompt.
	for w.end > w.start && len(ft.slice(w.start, w.end)) > maxBytes {
		w.end--
	}
	return Passage{
		Excerpt: domain.Excerpt{SourceID: m.sourceID, Path: m.path, SHA: src.SHA, BlobSHA: f.BlobSHA,
			StartLine: w.start, EndLine: w.end, Text: ft.slice(w.start, w.end)},
		Numbered:    ft.numbered(w),
		Sensitivity: s.specs[m.sourceID].Sensitivity,
		Redactions:  rep,
	}, nil
}
