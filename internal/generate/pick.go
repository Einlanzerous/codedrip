package generate

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/store"
)

const (
	// minFileLines skips files too small to teach anything: a one-line
	// version file or an empty package doc.
	minFileLines = 10
	// minFileBytes lets the curriculum skip obviously tiny files without
	// reading them.
	minFileBytes = 120
	grepLimit    = 4000
)

// pick is one file the curriculum chose, and why.
type pick struct {
	sourceID, path string
	score          float64
	origin         string
}

// curriculum scores every synced file and returns n picks spread across
// sources: each round takes the best remaining file of every source, sources
// ordered by that file's score, so a large repository cannot take every slot.
// busy are files that already have an open generate job.
func (s *Service) curriculum(ctx context.Context, n int, busy map[store.FileKey]bool) ([]pick, error) {
	if n <= 0 {
		return nil, nil
	}
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	covered, err := s.store.ItemCountsByFile(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	type queue struct {
		cands []pick
		next  int
	}
	var queues []*queue
	for _, src := range sources {
		if src.SHA == "" {
			continue
		}
		if _, ok := s.syncer.Repo(src.ID); !ok {
			continue
		}
		files, err := s.store.ListFiles(ctx, src.ID)
		if err != nil {
			return nil, err
		}
		q := &queue{}
		for _, f := range files {
			k := store.FileKey{SourceID: src.ID, Path: f.Path}
			if f.Size < minFileBytes || busy[k] {
				continue
			}
			score, why := fileScore(f, covered[k], now)
			q.cands = append(q.cands, pick{sourceID: src.ID, path: f.Path, score: score, origin: why})
		}
		if len(q.cands) == 0 {
			continue
		}
		sort.SliceStable(q.cands, func(i, j int) bool { return q.cands[i].score > q.cands[j].score })
		queues = append(queues, q)
	}

	var out []pick
	for len(out) < n {
		// The order of a round is by each source's best remaining file.
		sort.SliceStable(queues, func(i, j int) bool {
			return headScore(queues[i].cands, queues[i].next) > headScore(queues[j].cands, queues[j].next)
		})
		progressed := false
		for _, q := range queues {
			if len(out) >= n {
				break
			}
			for q.next < len(q.cands) {
				c := q.cands[q.next]
				q.next++
				if s.longEnough(ctx, c.sourceID, c.path) {
					out = append(out, c)
					progressed = true
					break
				}
			}
		}
		if !progressed {
			break
		}
	}
	return out, nil
}

func headScore(c []pick, i int) float64 {
	if i >= len(c) {
		return -1
	}
	return c[i].score
}

// fileScore is (AI share of the file's commits + 0.2) x recency x 1/(1 +
// items already grounded in it). The 0.2 keeps hand-written files in the
// running; recency is 3x inside a week and 1.5x inside a month.
func fileScore(f domain.File, items int, now time.Time) (float64, string) {
	share := 0.0
	if f.Commits > 0 {
		share = float64(f.AICommits) / float64(f.Commits)
	}
	recency, when := 1.0, ""
	if f.LastCommitAt != nil {
		age := now.Sub(*f.LastCommitAt)
		switch {
		case age <= 7*24*time.Hour:
			recency, when = 3, "changed this week"
		case age <= 30*24*time.Hour:
			recency, when = 1.5, "changed this month"
		}
	}
	score := (share + 0.2) * recency / float64(1+items)
	parts := []string{fmt.Sprintf("%d%% AI-authored file", int(math.Round(share*100)))}
	if when != "" {
		parts = append(parts, when)
	}
	if items == 0 {
		parts = append(parts, "nothing written about it yet")
	}
	return score, "curriculum: " + strings.Join(parts, ", ")
}

func (s *Service) longEnough(ctx context.Context, sourceID, path string) bool {
	src, err := s.store.GetSource(ctx, sourceID)
	if err != nil {
		return false
	}
	repo, ok := s.syncer.Repo(sourceID)
	if !ok {
		return false
	}
	data, err := repo.ReadFile(ctx, src.SHA, path)
	if err != nil {
		return false
	}
	return len(newFileText(string(data)).lines) >= minFileLines
}

// topicStop are words a question is made of that name no subject.
var topicStop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`about across actually between could differ difference does doing done
		explain from have here into just know like make many much need over should show some tell than that
		their them then there these they thing this those through under very want were what when where
		which while with work works would your`) {
		topicStop[w] = true
	}
}

// topicTerms are the search terms of a free-text topic: its words of four
// letters or more, less question words, with a plural or verb ending trimmed
// so "entrypoints" finds "entrypoint" and "verifies" finds "verif".
func topicTerms(topic string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range words(topic) {
		if len(w) < 4 || topicStop[w] {
			continue
		}
		w = stem(w)
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ies", "ing", "es", "ed", "s"} {
		if len(w) > len(suf)+3 && strings.HasSuffix(w, suf) && !strings.HasSuffix(w, "ss") {
			return strings.TrimSuffix(w, suf)
		}
	}
	return w
}

// topicMatch is one file that matches a topic, with the window around its
// densest hits.
type topicMatch struct {
	sourceID, path string
	score          float64
	terms          int
	hitLines       []int
	hitTerms       map[int]map[string]bool
}

// errNoTopicMatch is the job failure for a topic nothing in the estate
// covers. The pipeline never writes from the model's memory instead.
func errNoTopicMatch(topic string) error {
	return fmt.Errorf("no estate source matches the topic %q; nothing was written", topic)
}

// topicMatches greps every synced source for a topic's terms and ranks the
// files that hold them (see rankFiles).
func (s *Service) topicMatches(ctx context.Context, topic string) ([]topicMatch, error) {
	terms := topicTerms(topic)
	if len(terms) == 0 {
		return nil, errNoTopicMatch(topic)
	}
	out, err := s.rankFiles(ctx, terms, nil, nil)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errNoTopicMatch(topic)
	}
	return out, nil
}

// rankFiles greps the synced sources at their pinned SHAs and ranks files by
// how many distinct terms they contain, rarer terms counting for more, with a
// bonus for a term in the path. A file must match at least two terms (or the
// only one) so a common word alone cannot pull in an unrelated file. srcOK and
// pathOK, when set, limit which sources and files are searched at all, so text
// a caller may not see is never read. Chat searches through this with its scope.
func (s *Service) rankFiles(ctx context.Context, terms []string, srcOK func(sourceID string) bool, pathOK func(sourceID, path string) bool) ([]topicMatch, error) {
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	type fileHits struct {
		m     *topicMatch
		terms map[string]bool
	}
	byFile := map[store.FileKey]*fileHits{}
	termFiles := map[string]int{}
	totalFiles := 0
	for _, src := range sources {
		repo, ok := s.syncer.Repo(src.ID)
		if src.SHA == "" || !ok || (srcOK != nil && !srcOK(src.ID)) {
			continue
		}
		files, err := s.store.ListFiles(ctx, src.ID)
		if err != nil {
			return nil, err
		}
		var paths []string
		for _, f := range files {
			if pathOK == nil || pathOK(src.ID, f.Path) {
				paths = append(paths, f.Path)
			}
		}
		totalFiles += len(paths)
		hits, err := repo.Grep(ctx, src.SHA, terms, paths, grepLimit)
		if err != nil {
			return nil, fmt.Errorf("grep %s: %w", src.ID, err)
		}
		for _, h := range hits {
			k := store.FileKey{SourceID: src.ID, Path: h.Path}
			fh := byFile[k]
			if fh == nil {
				fh = &fileHits{m: &topicMatch{sourceID: src.ID, path: h.Path, hitTerms: map[int]map[string]bool{}}, terms: map[string]bool{}}
				byFile[k] = fh
			}
			low := strings.ToLower(h.Text)
			lineTerms := map[string]bool{}
			for _, t := range terms {
				if strings.Contains(low, t) {
					lineTerms[t] = true
					if !fh.terms[t] {
						fh.terms[t] = true
						termFiles[t]++
					}
				}
			}
			fh.m.hitLines = append(fh.m.hitLines, h.Line)
			fh.m.hitTerms[h.Line] = lineTerms
		}
	}
	need := min(2, len(terms))
	var out []topicMatch
	for _, fh := range byFile {
		if len(fh.terms) < need {
			continue
		}
		score := 0.0
		low := strings.ToLower(fh.m.path)
		for t := range fh.terms {
			idf := math.Log(1 + float64(totalFiles)/float64(max(1, termFiles[t])))
			score += idf
			if strings.Contains(low, t) {
				score += idf / 2
			}
		}
		// Many hits help a little; distinct terms are what make a match.
		score *= 1 + math.Log(float64(len(fh.m.hitLines)))/10
		fh.m.score, fh.m.terms = score, len(fh.terms)
		out = append(out, *fh.m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].sourceID+out[i].path < out[j].sourceID+out[j].path
	})
	return out, nil
}

// topicWindow picks the window of the file holding the most distinct terms,
// then the most hits.
func topicWindow(f fileText, m topicMatch) window {
	return sizedTopicWindow(f, m, windowLines, wholeFileLines)
}

// sizedTopicWindow is topicWindow for a window of size lines, with a file of
// whole lines or fewer shown entire. Chat reads smaller windows than the
// writer does.
func sizedTopicWindow(f fileText, m topicMatch, size, whole int) window {
	if len(f.lines) <= whole {
		return window{1, max(1, len(f.lines))}
	}
	best, bestTerms, bestHits := window{1, min(size, len(f.lines))}, -1, -1
	for _, line := range m.hitLines {
		w := f.windowSized(line, line, size, whole)
		ts := map[string]bool{}
		hits := 0
		for _, l := range m.hitLines {
			if w.contains(l) {
				hits++
				for t := range m.hitTerms[l] {
					ts[t] = true
				}
			}
		}
		if len(ts) > bestTerms || (len(ts) == bestTerms && hits > bestHits) {
			best, bestTerms, bestHits = w, len(ts), hits
		}
	}
	return best
}

// curriculumWindow picks the window of a large file that existing items cover
// least, preferring dense code over blank lines.
func curriculumWindow(f fileText, items []domain.Item) window {
	if len(f.lines) <= wholeFileLines {
		return window{1, max(1, len(f.lines))}
	}
	best, bestScore := window{1, windowLines}, math.Inf(-1)
	for start := 1; start <= len(f.lines); start += windowLines / 2 {
		w := window{start, min(len(f.lines), start+windowLines-1)}
		score := 0.0
		for i := w.start; i <= w.end; i++ {
			l := strings.TrimSpace(f.lines[i-1])
			switch {
			case l == "":
			case markerAt(l, 0) > 0 || strings.HasPrefix(l, "/*"):
				// A comment is usually where the reason for a choice is written
				// down, which is the best material there is.
				score += 3
			default:
				score++
			}
		}
		for _, it := range items {
			lo, hi := max(w.start, it.Excerpt.StartLine), min(w.end, it.Excerpt.EndLine)
			if lo <= hi {
				score -= 3 * float64(hi-lo+1+2*contextLines)
			}
		}
		if score > bestScore {
			best, bestScore = w, score
		}
		if w.end == len(f.lines) {
			break
		}
	}
	return best
}
