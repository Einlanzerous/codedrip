// Package generate turns estate sources into facts and cards that cannot
// invent: it picks what to write about, has the writer model annotate a
// redacted excerpt, checks the result deterministically against the file at
// its pinned SHA, has a second model tag each claim verified or inferred, and
// only then stores the item.
//
// All model work runs as queue jobs. A generate job writes drafts; each draft
// that passes the deterministic checks gets its own check job, and the item is
// created when that job lands it. A draft that fails a deterministic check is
// stored at once as blocked, with an empty checked_by, so Triage can show why.
package generate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/source"
	"github.com/Einlanzerous/codedrip/internal/store"
)

// Error is a refusal the API maps to a status: Code is one of not_found,
// bad_request, conflict or blocked (docs/api.md).
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// Error codes.
const (
	CodeNotFound   = "not_found"
	CodeBadRequest = "bad_request"
	CodeConflict   = "conflict"
	CodeBlocked    = "blocked"
)

func refuse(code, format string, args ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Options wires a Service.
type Options struct {
	Estate   *estate.Estate
	Store    *store.Store
	Syncer   *source.Syncer
	Redactor *redact.Redactor
	Router   *provider.Router
	Queue    *queue.Queue
	Logger   *slog.Logger
	// Fetcher resolves web citations. Nil is a Fetcher with the public-address
	// guard.
	Fetcher *Fetcher
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Service is generation, grounding and the Triage actions.
type Service struct {
	est    *estate.Estate
	specs  map[string]domain.SourceSpec
	store  *store.Store
	syncer *source.Syncer
	red    *redact.Redactor
	router *provider.Router
	queue  *queue.Queue
	fetch  *Fetcher
	log    *slog.Logger
	now    func() time.Time
}

// New builds the service and registers its job handlers on the queue.
func New(o Options) *Service {
	s := &Service{
		est: o.Estate, store: o.Store, syncer: o.Syncer, red: o.Redactor,
		router: o.Router, queue: o.Queue, fetch: o.Fetcher, log: o.Logger, now: o.Now,
		specs: map[string]domain.SourceSpec{},
	}
	for _, spec := range o.Estate.Sources {
		s.specs[spec.ID] = spec
	}
	if s.fetch == nil {
		s.fetch = &Fetcher{}
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.queue.Handle(domain.JobGenerate, s.runGenerate)
	s.queue.Handle(domain.JobCheck, s.runCheck)
	return s
}

// Generation modes, recorded in the job payload.
const (
	modeCurriculum = "curriculum"
	modeFile       = "file"
	modeTopic      = "topic"
	modeLearn      = "learn"
	modeRegenerate = "regenerate"
)

// genPayload is a generate job's payload.
type genPayload struct {
	Mode     string `json:"mode"`
	SourceID string `json:"source_id,omitempty"`
	Path     string `json:"path,omitempty"`
	Topic    string `json:"topic,omitempty"`
	// Rank is which of a topic's matching files this job writes from.
	Rank  int `json:"rank,omitempty"`
	Facts int `json:"facts"`
	Cards int `json:"cards"`
	// FactID is the fact a learn job turns into a card.
	FactID string `json:"fact_id,omitempty"`
	// Replaces is the item a regenerate job rejects once its new item lands.
	Replaces string `json:"replaces,omitempty"`
	Origin   string `json:"origin,omitempty"`
}

// GenerateResult is a finished generate job's result.
type GenerateResult struct {
	SourceID string `json:"source_id"`
	Path     string `json:"path"`
	Lines    string `json:"lines"`
	Drafts   int    `json:"drafts"`
	// Blocked are the items stored blocked at once; CheckJobs are the jobs
	// that will land the rest.
	Blocked   []string `json:"blocked"`
	CheckJobs []string `json:"check_jobs"`
	Note      string   `json:"note,omitempty"`
}

// CheckResult is a finished check job's result.
type CheckResult struct {
	ItemID string           `json:"item_id"`
	State  domain.ItemState `json:"state"`
}

// candidate is an item on its way through the checks. It is the check job's
// payload, so it carries what the checker needs: the claims' bases as the
// writer gave them and the fetched text of each resolved citation.
type candidate struct {
	Item        domain.Item        `json:"item"`
	Basis       []string           `json:"basis"`
	RefTexts    map[int]string     `json:"ref_texts,omitempty"`
	Sensitivity domain.Sensitivity `json:"sensitivity"`
	Replaces    string             `json:"replaces,omitempty"`
	// QuoteStart and QuoteEnd are the writer's line range, 0 when it gave none.
	QuoteStart int `json:"quote_start,omitempty"`
	QuoteEnd   int `json:"quote_end,omitempty"`
	// Recheck is set for an existing item an edit unblocked: it is updated in
	// place instead of created.
	Recheck bool `json:"recheck,omitempty"`
}

// target is the excerpt a generate job writes from.
type target struct {
	sourceID, service, path string
	sha, blob               string
	sens                    domain.Sensitivity
	file                    fileText
	win                     window
	report                  redact.Report
	origin                  string
	topic                   string
	fact                    *domain.Item
	redo                    *domain.Item
	// existing are the prompts of items already grounded in this file, so
	// the writer teaches something new instead of a near-duplicate.
	existing []string
}

// maxExisting bounds how many earlier prompts the writer is shown.
const maxExisting = 8

// readRedacted reads a file at a SHA and redacts it. The redacted text is what
// the writer sees, what the quote is checked against and what is stored, so a
// secret in the file cannot reach a prompt or the store.
func (s *Service) readRedacted(ctx context.Context, sourceID, sha, path string) (fileText, redact.Report, error) {
	repo, ok := s.syncer.Repo(sourceID)
	if !ok {
		return fileText{}, nil, fmt.Errorf("source %q is not in the estate", sourceID)
	}
	data, err := repo.ReadFile(ctx, sha, path)
	if err != nil {
		return fileText{}, nil, err
	}
	text, rep := s.red.Redact(string(data))
	return newFileText(text), rep, nil
}

// Redacted is the transform generation grounds quotes in; the syncer's
// Reverify is given the same one so the two agree.
func Redacted(r *redact.Redactor) func(string) string {
	return func(s string) string {
		out, _ := r.Redact(s)
		return out
	}
}

func (s *Service) syncedSource(ctx context.Context, id string) (domain.Source, domain.SourceSpec, error) {
	spec, ok := s.specs[id]
	if !ok {
		return domain.Source{}, spec, refuse(CodeBadRequest, "source %q is not in the estate", id)
	}
	src, err := s.store.GetSource(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && src.SHA == "") {
		return src, spec, refuse(CodeConflict, "source %q has not been synced", id)
	}
	return src, spec, err
}

// resolveTarget turns a payload into the file, SHA and window to write from.
func (s *Service) resolveTarget(ctx context.Context, p genPayload) (*target, error) {
	t := &target{origin: p.Origin}
	var near *domain.Item
	var match *topicMatch
	switch p.Mode {
	case modeCurriculum, modeFile:
		t.sourceID, t.path = p.SourceID, p.Path
	case modeTopic:
		matches, err := s.topicMatches(ctx, p.Topic)
		if err != nil {
			return nil, err
		}
		if p.Rank >= len(matches) {
			return nil, fmt.Errorf("only %d estate files match the topic %q; nothing was written", len(matches), p.Topic)
		}
		match = &matches[p.Rank]
		t.sourceID, t.path, t.topic = match.sourceID, match.path, p.Topic
	case modeLearn:
		fact, err := s.store.GetItem(ctx, p.FactID)
		if err != nil {
			return nil, fmt.Errorf("fact %s: %w", p.FactID, err)
		}
		t.sourceID, t.path, t.fact, near = fact.Excerpt.SourceID, fact.Excerpt.Path, &fact, &fact
	case modeRegenerate:
		old, err := s.store.GetItem(ctx, p.Replaces)
		if err != nil {
			return nil, fmt.Errorf("item %s: %w", p.Replaces, err)
		}
		t.sourceID, t.path, t.redo, near = old.Excerpt.SourceID, old.Excerpt.Path, &old, &old
	default:
		return nil, fmt.Errorf("unknown generate mode %q", p.Mode)
	}
	src, spec, err := s.syncedSource(ctx, t.sourceID)
	if err != nil {
		return nil, err
	}
	t.service, t.sha, t.sens = spec.Service, src.SHA, spec.Sensitivity
	f, err := s.store.GetFile(ctx, t.sourceID, t.path)
	if err != nil {
		return nil, fmt.Errorf("%s is not a synced file of %s: %w", t.path, t.sourceID, err)
	}
	t.blob = f.BlobSHA
	if t.file, t.report, err = s.readRedacted(ctx, t.sourceID, t.sha, t.path); err != nil {
		return nil, err
	}
	items, _, err := s.store.ListItems(ctx, store.ItemFilter{SourceID: t.sourceID, Path: t.path})
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if len(t.existing) < maxExisting && it.State != domain.StateRejected {
			t.existing = append(t.existing, clip(it.Prompt, 160))
		}
	}
	switch {
	case match != nil:
		t.win = topicWindow(t.file, *match)
	case near != nil:
		t.win = t.file.windowAround(near.Excerpt.StartLine, near.Excerpt.EndLine)
	default:
		t.win = curriculumWindow(t.file, items)
	}
	return t, nil
}

// runGenerate is the generate job: excerpt, write, check deterministically,
// then store blocked drafts and queue a check job for each of the rest.
func (s *Service) runGenerate(ctx context.Context, job *domain.Job) (any, error) {
	var p genPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, fmt.Errorf("generate payload: %w", err)
	}
	t, err := s.resolveTarget(ctx, p)
	if err != nil {
		return nil, err
	}
	job.Sensitivity = t.sens
	prov, err := s.router.Pick(ctx, domain.RoleWriter, t.sens)
	if err != nil {
		return nil, err
	}
	prompt := s.red.Prompt(writerSystem, writerUser(t, p.Facts, p.Cards))
	job.Provider = prov.Spec().Label()
	job.Redactions = mergeReports(t.report, prompt.Report())
	resp, err := prov.Complete(ctx, provider.Request{Prompt: prompt, Schema: writerSchema})
	if err != nil {
		return nil, err
	}
	writer := resp.Label
	if writer == "" {
		writer = prov.Spec().Label()
	}
	drafts, err := parseDrafts(resp.Text, p.Facts, p.Cards)
	if err != nil {
		return nil, err
	}

	res := GenerateResult{SourceID: t.sourceID, Path: t.path, Lines: fmt.Sprintf("%d-%d", t.win.start, t.win.end),
		Drafts: len(drafts), Blocked: []string{}, CheckJobs: []string{}}
	if len(drafts) == 0 {
		res.Note = "the writer found nothing worth an item in this excerpt"
		return res, nil
	}
	var siblings []domain.Item
	for _, d := range drafts {
		c := s.candidate(t, d, writer, p)
		if err := s.deterministic(ctx, &c, t.file, t.win, siblings); err != nil {
			return nil, err
		}
		if _, failed := firstFail(c.Item.Checks); failed {
			it, err := s.land(ctx, &c)
			if err != nil {
				return nil, err
			}
			res.Blocked = append(res.Blocked, it.ID)
			continue
		}
		siblings = append(siblings, c.Item)
		cj, err := s.queue.Enqueue(ctx, domain.JobCheck, t.sens, c)
		if err != nil {
			return nil, err
		}
		res.CheckJobs = append(res.CheckJobs, cj.ID)
	}
	s.log.Info("generate: drafts written", "job", job.ID, "source", t.sourceID, "path", t.path,
		"drafts", len(drafts), "blocked", len(res.Blocked), "to_check", len(res.CheckJobs), "writer", writer)
	return res, nil
}

func mergeReports(rs ...redact.Report) map[string]int {
	out := map[string]int{}
	for _, r := range rs {
		for k, v := range r {
			out[k] += v
		}
	}
	return out
}

// candidate builds the item a draft describes. Everything about where it is
// grounded comes from the target, not from the model.
func (s *Service) candidate(t *target, d draft, writer string, p genPayload) candidate {
	it := domain.Item{
		Type:    domain.ItemType(d.Type),
		Service: t.service,
		Domain:  coerceDomain(d.Domain),
		Concept: clip(strings.TrimSpace(d.Concept), 60),
		Prompt:  strings.TrimSpace(d.Prompt),
		Answer:  strings.TrimSpace(d.Answer),
		Origin:  t.origin,
		Excerpt: domain.Excerpt{SourceID: t.sourceID, Path: t.path, SHA: t.sha, BlobSHA: t.blob},
		// The item's own file is always its first citation: the excerpt is
		// the primary source.
		Citations: []domain.Citation{{Kind: domain.CiteEstate, Label: t.path, SourceID: t.sourceID, Path: t.path, SHA: t.sha}},
		WrittenBy: writer,
	}
	if it.Type == domain.TypeCard {
		it.Kind = coerceKind(d.Kind)
	}
	switch {
	case t.fact != nil:
		it.FactID = t.fact.ID
	case t.redo != nil:
		it.FactID = t.redo.FactID // a regenerated learned card keeps its fact
	}
	// Map the writer's citation indexes onto the item's. A citation of the
	// item's own file is the excerpt, and an empty one is dropped.
	idx := make([]int, len(d.Citations))
	for i, dc := range d.Citations {
		idx[i] = -1
		switch strings.ToLower(dc.Kind) {
		case "web":
			u := strings.TrimSpace(dc.URL)
			if u == "" {
				continue
			}
			it.Citations = append(it.Citations, domain.Citation{Kind: domain.CiteWeb, Label: labelOr(dc.Label, u), URL: u})
		case "estate":
			path := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(dc.Path), "./"), "/")
			if path == "" {
				continue
			}
			if path == t.path {
				idx[i] = 0
				continue
			}
			it.Citations = append(it.Citations, domain.Citation{Kind: domain.CiteEstate, Label: labelOr(dc.Label, path),
				SourceID: t.sourceID, Path: path, SHA: t.sha})
		default:
			continue
		}
		idx[i] = len(it.Citations) - 1
	}
	c := candidate{Sensitivity: t.sens, Replaces: p.Replaces}
	for _, dc := range d.Claims {
		text := strings.TrimSpace(dc.Text)
		if text == "" {
			continue
		}
		basis := dc.Basis
		cl := domain.Claim{Text: text, Status: domain.Inferred}
		switch {
		case basis == basisCitation && dc.Citation >= 0 && dc.Citation < len(idx) && idx[dc.Citation] == 0:
			basis = basisExcerpt
		case basis == basisCitation && dc.Citation >= 0 && dc.Citation < len(idx) && idx[dc.Citation] > 0:
			k := idx[dc.Citation]
			cl.Citation = &k
		case basis == basisCitation:
			// A claim pointing at a citation that does not exist rests on nothing.
			basis = basisNone
		case basis != basisExcerpt:
			basis = basisNone
		}
		it.Claims = append(it.Claims, cl)
		c.Basis = append(c.Basis, basis)
	}
	// An item with no claims listed still claims what it says.
	if len(it.Claims) == 0 {
		text := it.Answer
		if it.Type == domain.TypeFact {
			text = it.Prompt
		}
		it.Claims = []domain.Claim{{Text: text, Status: domain.Inferred}}
		c.Basis = []string{basisExcerpt}
	}
	c.Item = it
	c.Item.Excerpt.Quote = d.Quote
	c.QuoteStart, c.QuoteEnd = d.QuoteStartLine, d.QuoteEndLine
	return c
}

func labelOr(label, fallback string) string {
	if l := strings.TrimSpace(label); l != "" {
		return clip(l, 120)
	}
	return fallback
}

// deterministic runs every check that needs no model, in Triage order.
func (s *Service) deterministic(ctx context.Context, c *candidate, f fileText, near window, siblings []domain.Item) error {
	it := &c.Item
	it.Checks = nil
	setCheck(it, checkQuote(f, near, it.Excerpt.Quote, c.QuoteStart, c.QuoteEnd, &it.Excerpt))
	setCheck(it, s.checkCitations(ctx, c))
	setCheck(it, s.checkSecrets(it))
	dup, err := s.checkDuplicate(ctx, it, siblings, c.Replaces)
	if err != nil {
		return err
	}
	setCheck(it, dup)
	setCheck(it, checkOneIdea(it))
	return nil
}

// checkCitations resolves every citation and keeps the text of each one the
// checker may rely on. The item's own file needs no text: it is the excerpt.
func (s *Service) checkCitations(ctx context.Context, c *candidate) domain.Check {
	it := &c.Item
	c.RefTexts = map[int]string{}
	about := it.Prompt + " " + it.Answer
	for _, cl := range it.Claims {
		about += " " + cl.Text
	}
	var fails, warns []string
	for i := range it.Citations {
		cite := &it.Citations[i]
		cite.Resolved = false
		switch cite.Kind {
		case domain.CiteEstate:
			repo, ok := s.syncer.Repo(cite.SourceID)
			if !ok || cite.SourceID != it.Excerpt.SourceID {
				fails = append(fails, fmt.Sprintf("%s: not a file of this source", cite.Path))
				continue
			}
			if _, err := repo.BlobSHA(ctx, cite.SHA, cite.Path); err != nil {
				fails = append(fails, fmt.Sprintf("%s: no such file at %s", cite.Path, short(cite.SHA)))
				continue
			}
			cite.Resolved = true
			if i == 0 {
				continue
			}
			// Only a synced file's text is read: the include and secret-path
			// rules decided what may be sent to a model.
			if _, err := s.store.GetFile(ctx, cite.SourceID, cite.Path); err != nil {
				continue
			}
			if f, _, err := s.readRedacted(ctx, cite.SourceID, cite.SHA, cite.Path); err == nil {
				c.RefTexts[i] = relevantText(f.text, about, refTextCap)
			}
		case domain.CiteWeb:
			r := s.fetch.Fetch(ctx, cite.URL)
			switch {
			case r.ok:
				cite.Resolved = true
				c.RefTexts[i] = relevantText(r.text, about, refTextCap)
			case r.fail:
				fails = append(fails, fmt.Sprintf("%s: %s", cite.URL, r.detail))
			default:
				warns = append(warns, fmt.Sprintf("%s: %s", cite.URL, r.detail))
			}
		}
	}
	switch {
	case len(fails) > 0:
		return check(domain.CheckCitations, domain.CheckFail, strings.Join(fails, "; "))
	case len(warns) > 0:
		return check(domain.CheckCitations, domain.CheckWarn, "unresolved, so they support nothing: "+strings.Join(warns, "; "))
	}
	return check(domain.CheckCitations, domain.CheckPass, plural(len(it.Citations), "citation")+" resolved")
}

// runCheck is the check job: a model other than the writer tags each claim,
// code enforces what it may not decide, and the item lands.
func (s *Service) runCheck(ctx context.Context, job *domain.Job) (any, error) {
	var c candidate
	if err := json.Unmarshal(job.Payload, &c); err != nil {
		return nil, fmt.Errorf("check payload: %w", err)
	}
	// Another item may have landed while this one queued.
	dup, err := s.checkDuplicate(ctx, &c.Item, nil, c.Replaces)
	if err != nil {
		return nil, err
	}
	setCheck(&c.Item, dup)
	if _, failed := firstFail(c.Item.Checks); failed {
		it, err := s.land(ctx, &c)
		if err != nil {
			return nil, err
		}
		return CheckResult{ItemID: it.ID, State: it.State}, nil
	}

	job.Sensitivity = c.Sensitivity
	prov, err := s.router.Pick(ctx, domain.RoleChecker, c.Sensitivity, c.Item.WrittenBy)
	if err != nil {
		return nil, err
	}
	prompt := s.red.Prompt(checkerSystem, checkerUser(&c))
	job.Provider = prov.Spec().Label()
	job.Redactions = mergeReports(prompt.Report())
	resp, err := prov.Complete(ctx, provider.Request{Prompt: prompt, Schema: checkerSchema})
	if err != nil {
		return nil, err
	}
	vs, err := parseVerdicts(resp.Text)
	if err != nil {
		return nil, err
	}
	inferred := applyVerdicts(&c, vs)
	setCheck(&c.Item, claimsCheck(inferred, len(c.Item.Claims)))
	c.Item.CheckedBy = resp.Label
	if c.Item.CheckedBy == "" {
		c.Item.CheckedBy = prov.Spec().Label()
	}
	it, err := s.land(ctx, &c)
	if err != nil {
		return nil, err
	}
	s.log.Info("generate: item landed", "job", job.ID, "item", it.ID, "type", it.Type, "state", it.State,
		"inferred", inferred, "written_by", it.WrittenBy, "checked_by", it.CheckedBy)
	return CheckResult{ItemID: it.ID, State: it.State}, nil
}

// errSelfChecked is the refusal to store an item whose checker is its writer
// (CLAUDE.md invariant 3).
var errSelfChecked = errors.New("generate: refusing to store an item checked by its own writer or by nobody")

// land decides the item's state and stores it. A blocked item was never
// model-checked, so its checked_by is empty and its claims stay inferred; any
// other item must have a checker that is not its writer. A card always waits
// for the owner. A fact goes straight to the Today deck only when every check
// passed and no claim is inferred, which is what its VERIFIED badge means.
func (s *Service) land(ctx context.Context, c *candidate) (domain.Item, error) {
	it := c.Item
	if fail, blocked := firstFail(it.Checks); blocked {
		it.State, it.BlockReason, it.CheckedBy, it.ApprovedAt = domain.StateBlocked, blockReason(fail), "", nil
		for i := range it.Claims {
			it.Claims[i].Status, it.Claims[i].Note = domain.Inferred, "not checked: the item was blocked first"
		}
		setCheck(&it, check(domain.CheckClaims, domain.CheckWarn, "not checked by a second model: blocked first"))
	} else {
		if it.CheckedBy == "" || it.CheckedBy == it.WrittenBy {
			return it, errSelfChecked
		}
		it.BlockReason = ""
		it.State = domain.StateProposed
		if it.Type == domain.TypeFact && allPass(it.Checks) && !anyInferred(it.Claims) {
			now := s.now().UTC()
			it.State, it.ApprovedAt = domain.StateApproved, &now
		}
	}
	if c.Recheck {
		if err := s.store.UpdateItem(ctx, &it); err != nil {
			return it, err
		}
	} else {
		it.ID, it.CreatedAt = "", time.Time{}
		if err := s.store.CreateItem(ctx, &it); err != nil {
			return it, err
		}
	}
	if c.Replaces != "" && c.Replaces != it.ID {
		if err := s.store.SetItemState(ctx, c.Replaces, domain.StateRejected, ""); err != nil && !errors.Is(err, store.ErrNotFound) {
			return it, err
		}
	}
	return it, nil
}

func anyInferred(cs []domain.Claim) bool {
	for _, c := range cs {
		if c.Status != domain.Verified {
			return true
		}
	}
	return false
}
