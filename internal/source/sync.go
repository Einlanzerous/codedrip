package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// ErrBusy is returned by Sync when another sync is already running.
var ErrBusy = errors.New("source: a sync is already running")

// ErrQuoteGone is returned by Reverify when the item's quote no longer occurs
// in the file: the item has to be regenerated.
var ErrQuoteGone = errors.New("source: the quoted text is gone from the file")

// Syncer keeps the store's view of every configured source current.
type Syncer struct {
	store *store.Store
	est   *estate.Estate
	log   *slog.Logger
	repos map[string]*Repo
	mu    sync.Mutex
	// content turns a file as stored into the text items are grounded in.
	// Generation grounds quotes in redacted text, so Reverify must compare
	// against the same transform or a quote with a placeholder never matches.
	content func(string) string
}

// NewSyncer builds a syncer over the estate's sources.
func NewSyncer(st *store.Store, est *estate.Estate, log *slog.Logger) *Syncer {
	repos := make(map[string]*Repo, len(est.Sources))
	for _, spec := range est.Sources {
		repos[spec.ID] = NewRepo(spec, est.MirrorDir())
	}
	return &Syncer{store: st, est: est, log: log, repos: repos}
}

// SetContentFilter sets the transform Reverify applies to a file before it
// looks for the quote. Call it before the syncer is used; nil means the raw
// file. A function value keeps the redact package out of this one.
func (s *Syncer) SetContentFilter(f func(string) string) { s.content = f }

// Repo returns the repository of a configured source.
func (s *Syncer) Repo(id string) (*Repo, bool) {
	r, ok := s.repos[id]
	return r, ok
}

// Result is the outcome of syncing one source.
type Result struct {
	SourceID     string
	SHA          string
	Files        int
	AICommits    int
	TotalCommits int
	Err          error
}

// Sync resolves, lists and measures every configured source, then marks items
// whose file changed as stale. A failing source records its error and does not
// stop the others. A second call while one runs returns ErrBusy at once.
func (s *Syncer) Sync(ctx context.Context) ([]Result, error) {
	if !s.mu.TryLock() {
		return nil, ErrBusy
	}
	defer s.mu.Unlock()

	ids := make([]string, 0, len(s.est.Sources))
	for _, spec := range s.est.Sources {
		ids = append(ids, spec.ID)
	}
	if err := s.store.MarkSourcesRemovedExcept(ctx, ids); err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(s.est.Sources))
	for _, spec := range s.est.Sources {
		res := s.syncOne(ctx, spec)
		if res.Err != nil {
			s.log.Warn("source sync failed", "source", spec.ID, "error", res.Err.Error())
			s.recordFailure(ctx, spec, res.Err)
		}
		results = append(results, res)
	}
	return results, nil
}

func (s *Syncer) syncOne(ctx context.Context, spec domain.SourceSpec) Result {
	res := Result{SourceID: spec.ID}
	repo := s.repos[spec.ID]
	if err := repo.Update(ctx); err != nil {
		res.Err = err
		return res
	}
	sha, err := repo.Resolve(ctx, spec.Pin)
	if err != nil {
		res.Err = err
		return res
	}
	entries, err := repo.ListFiles(ctx, sha)
	if err != nil {
		res.Err = err
		return res
	}
	stats, err := repo.CommitStats(ctx, sha)
	if err != nil {
		res.Err = err
		return res
	}

	files := make([]domain.File, 0, len(entries))
	for _, e := range entries {
		f := domain.File{SourceID: spec.ID, Path: e.Path, BlobSHA: e.BlobSHA, Size: e.Size}
		if fs, ok := stats.Files[e.Path]; ok {
			f.Commits, f.AICommits = fs.Commits, fs.AICommits
			if !fs.LastCommitAt.IsZero() {
				at := fs.LastCommitAt
				f.LastCommitAt = &at
			}
		}
		files = append(files, f)
	}
	now := time.Now().UTC()
	src := domain.Source{
		ID: spec.ID, Kind: spec.Kind, Service: spec.Service, Location: location(spec),
		Pin: spec.Pin, Sensitivity: spec.Sensitivity, SHA: sha, FileCount: len(files),
		SyncedAt: &now, AICommits: stats.AICommits, TotalCommits: stats.TotalCommits,
	}
	if err := s.store.UpsertSource(ctx, &src); err != nil {
		res.Err = err
		return res
	}
	if err := s.store.ReplaceFiles(ctx, spec.ID, files); err != nil {
		res.Err = err
		return res
	}
	if err := s.drift(ctx, spec, files); err != nil {
		res.Err = fmt.Errorf("drift: %w", err)
		return res
	}
	res.SHA, res.Files, res.AICommits, res.TotalCommits = sha, len(files), stats.AICommits, stats.TotalCommits
	return res
}

func location(spec domain.SourceSpec) string {
	if spec.URL != "" {
		return spec.URL
	}
	return spec.Path
}

// recordFailure stores the error on the source row and keeps whatever the last
// good sync recorded, so a flaky remote does not blank the feed.
func (s *Syncer) recordFailure(ctx context.Context, spec domain.SourceSpec, cause error) {
	src, err := s.store.GetSource(ctx, spec.ID)
	if err != nil {
		src = domain.Source{ID: spec.ID}
	}
	src.Kind, src.Service, src.Location = spec.Kind, spec.Service, location(spec)
	src.Pin, src.Sensitivity, src.SyncError = spec.Pin, spec.Sensitivity, cause.Error()
	if err := s.store.UpsertSource(ctx, &src); err != nil {
		s.log.Error("recording a sync failure failed", "source", spec.ID, "error", err.Error())
	}
}

// driftGroup collects what one changed file affects.
type driftGroup struct {
	service, oldBlob, newBlob string
	cards, facts              int
}

// drift marks approved and proposed items stale when their file's blob moved
// or the file is gone, and records one event per changed file. Items in other
// states are left alone: a rejected item has nothing to go stale, and a
// flagged or blocked one is already out of the deck.
func (s *Syncer) drift(ctx context.Context, spec domain.SourceSpec, files []domain.File) error {
	blobs := make(map[string]string, len(files))
	for _, f := range files {
		blobs[f.Path] = f.BlobSHA
	}
	items, err := s.store.ItemsForSource(ctx, spec.ID, domain.StateApproved, domain.StateProposed)
	if err != nil {
		return err
	}
	groups := map[string]*driftGroup{}
	var order []string
	for _, it := range items {
		cur, present := blobs[it.Excerpt.Path]
		if present && cur == it.Excerpt.BlobSHA {
			continue
		}
		newPart := "removed"
		if present {
			newPart = short(cur)
		}
		reason := fmt.Sprintf("source changed: %s -> %s", short(it.Excerpt.BlobSHA), newPart)
		if err := s.store.SetItemState(ctx, it.ID, domain.StateStale, reason); err != nil {
			return err
		}
		g := groups[it.Excerpt.Path]
		if g == nil {
			g = &driftGroup{service: it.Service, oldBlob: it.Excerpt.BlobSHA, newBlob: cur}
			groups[it.Excerpt.Path] = g
			order = append(order, it.Excerpt.Path)
		}
		if it.Type == domain.TypeCard {
			g.cards++
		} else {
			g.facts++
		}
	}
	for _, p := range order {
		g := groups[p]
		text := fmt.Sprintf("%s changed (%s -> %s): %s now stale", p, short(g.oldBlob),
			orRemoved(g.newBlob), affects(g.cards, g.facts))
		ev := store.Event{Kind: "drift", Service: g.service, SourceID: spec.ID, Path: p,
			OldSHA: g.oldBlob, NewSHA: g.newBlob, Text: text}
		if err := s.store.AddEvent(ctx, &ev); err != nil {
			return err
		}
	}
	return nil
}

func orRemoved(blob string) string {
	if blob == "" {
		return "removed"
	}
	return short(blob)
}

func affects(cards, facts int) string {
	var parts []string
	if cards > 0 {
		parts = append(parts, plural(cards, "card"))
	}
	if facts > 0 {
		parts = append(parts, plural(facts, "fact"))
	}
	return strings.Join(parts, " and ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// Reverify re-pins a stale item to the source's current commit when its quote
// still occurs verbatim in the file, and saves it. If the quote is gone it
// returns ErrQuoteGone and leaves the item untouched. No model is involved.
func (s *Syncer) Reverify(ctx context.Context, item domain.Item) (domain.Item, error) {
	x := item.Excerpt
	repo, ok := s.repos[x.SourceID]
	if !ok {
		return item, fmt.Errorf("source %q is no longer in the estate", x.SourceID)
	}
	if isSecretPath(x.Path) {
		return item, ErrQuoteGone
	}
	src, err := s.store.GetSource(ctx, x.SourceID)
	if err != nil {
		return item, err
	}
	if src.SHA == "" {
		return item, fmt.Errorf("source %q has not been synced", x.SourceID)
	}
	data, err := repo.ReadFile(ctx, src.SHA, x.Path)
	if err != nil {
		// A file deleted at the new commit is the same outcome as a deleted quote.
		if _, e := repo.BlobSHA(ctx, src.SHA, x.Path); e != nil {
			return item, ErrQuoteGone
		}
		return item, err
	}
	content := string(data)
	if s.content != nil {
		content = s.content(content)
	}
	if x.Quote == "" || !strings.Contains(content, x.Quote) {
		return item, ErrQuoteGone
	}
	blob, err := repo.BlobSHA(ctx, src.SHA, x.Path)
	if err != nil {
		return item, err
	}

	// Keep the excerpt as wide as it was: the same lines of context around the
	// quote, in the new file's line numbers.
	before, after := contextLines(x)
	lines := strings.Split(content, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1] // a trailing newline is not another line
	}
	qStart := strings.Count(content[:strings.Index(content, x.Quote)], "\n") + 1
	qEnd := qStart + strings.Count(strings.TrimRight(x.Quote, "\n"), "\n")
	start := max(1, qStart-before)
	end := min(len(lines), qEnd+after)

	out := item
	out.Excerpt.SHA, out.Excerpt.BlobSHA = src.SHA, blob
	out.Excerpt.StartLine, out.Excerpt.EndLine = start, end
	out.Excerpt.Text = strings.Join(lines[start-1:end], "\n")
	out.State = domain.StateProposed
	if item.ApprovedAt != nil {
		out.State = domain.StateApproved
	}
	out.StaleReason = ""
	if err := s.store.UpdateItem(ctx, &out); err != nil {
		return item, err
	}
	return out, nil
}

// contextLines counts the lines the old excerpt showed before and after the
// quote. A quote that cannot be located in the old text means no context.
func contextLines(x domain.Excerpt) (before, after int) {
	i := strings.Index(x.Text, x.Quote)
	if i < 0 || x.Quote == "" {
		return 0, 0
	}
	before = strings.Count(x.Text[:i], "\n")
	total := strings.Count(strings.TrimRight(x.Text, "\n"), "\n") + 1
	quoted := strings.Count(strings.TrimRight(x.Quote, "\n"), "\n") + 1
	return before, max(0, total-before-quoted)
}
