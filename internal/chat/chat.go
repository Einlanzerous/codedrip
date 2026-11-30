// Package chat answers questions about the estate in threads. A question
// becomes a chat job; the job retrieves redacted, line-numbered excerpts from
// the sources the chosen provider may see, asks the model for prose plus
// claims, and then code, never the model, decides which claims are verified:
// a claim is verified only when its quote is found in the excerpt it names or
// its web URL resolves through the guarded fetcher.
//
// Two rules from CLAUDE.md shape where retrieval and routing meet. Invariant 4
// (routing never falls back): a job's sensitivity is the highest among the
// sources it actually retrieved from, and a named provider is used or the job
// waits. Invariant 5: every prompt is built through the redactor.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/queue"
	"github.com/Einlanzerous/codedrip/internal/redact"
	"github.com/Einlanzerous/codedrip/internal/store"
)

const (
	maxMessageBytes = 8000
	titleRunes      = 70
	// maxCardFiles bounds how many generate jobs one "make cards" starts; each
	// is a writer call and a check call.
	maxCardFiles = 3
)

// Options wires a Service.
type Options struct {
	Estate   *estate.Estate
	Store    *store.Store
	Redactor *redact.Redactor
	Router   *provider.Router
	Queue    *queue.Queue
	// Generate supplies retrieval and the generation pipeline cards go through.
	Generate *generate.Service
	// Fetcher resolves web citations. Nil is a Fetcher with the public-address
	// guard; tests inject one that can reach an httptest server.
	Fetcher *generate.Fetcher
	Logger  *slog.Logger
}

// Service is the chat feature.
type Service struct {
	est    *estate.Estate
	specs  map[string]domain.SourceSpec
	provs  map[string]domain.ProviderSpec
	store  *store.Store
	red    *redact.Redactor
	router *provider.Router
	queue  *queue.Queue
	gen    *generate.Service
	fetch  *generate.Fetcher
	log    *slog.Logger
}

// New builds the service and registers the chat job handler on the queue.
func New(o Options) *Service {
	s := &Service{est: o.Estate, store: o.Store, red: o.Redactor, router: o.Router, queue: o.Queue,
		gen: o.Generate, fetch: o.Fetcher, log: o.Logger,
		specs: map[string]domain.SourceSpec{}, provs: map[string]domain.ProviderSpec{}}
	for _, spec := range o.Estate.Sources {
		s.specs[spec.ID] = spec
	}
	for id, spec := range o.Estate.Providers {
		if spec.ID == "" {
			spec.ID = id
		}
		s.provs[id] = spec
	}
	if s.fetch == nil {
		s.fetch = &generate.Fetcher{}
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.queue.Handle(domain.JobChat, s.runChat)
	return s
}

func refuse(code, format string, args ...any) error {
	return &generate.Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Request is the body of POST /threads and POST /threads/{id}/messages. Mode
// is read only when creating a thread.
type Request struct {
	Mode     domain.ThreadMode `json:"mode"`
	Message  string            `json:"message"`
	Mentions []string          `json:"mentions"`
	Web      bool              `json:"web"`
	Provider string            `json:"provider"`
}

// jobPayload is a chat job's payload. It holds ids and the resolved scope, not
// the question: the handler reads the thread from the store.
type jobPayload struct {
	ThreadID    string           `json:"thread_id"`
	UserID      string           `json:"user_id"`
	AssistantID string           `json:"assistant_id"`
	Scopes      []generate.Scope `json:"scopes,omitempty"`
	Web         bool             `json:"web,omitempty"`
	Provider    string           `json:"provider,omitempty"`
}

// route is a request's scope and provider choice after validation.
type route struct {
	scopes []generate.Scope
	// sens is the highest sensitivity among the mentioned sources, public with
	// no mention. It is only the bound used to refuse a request; the job's own
	// sensitivity is set from what retrieval actually read.
	sens domain.Sensitivity
}

// resolve turns a request's mentions into scopes and checks the provider
// choice against them, refusing at once what routing could never allow so the
// user hears why instead of watching a job wait forever.
func (s *Service) resolve(req Request, mentions []string) (route, error) {
	r := route{sens: domain.Public}
	seen := map[generate.Scope]bool{}
	for _, m := range mentions {
		m = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m), "@"))
		id, prefix, _ := strings.Cut(m, "/")
		prefix = strings.TrimPrefix(strings.TrimPrefix(prefix, "./"), "/")
		spec, ok := s.specs[id]
		if id == "" || !ok {
			return r, refuse(generate.CodeBadRequest, "%q is not a source of this estate", m)
		}
		sc := generate.Scope{SourceID: id, Prefix: prefix}
		if !seen[sc] {
			seen[sc] = true
			r.scopes = append(r.scopes, sc)
		}
		if spec.Sensitivity.Rank() > r.sens.Rank() {
			r.sens = spec.Sensitivity
		}
	}

	chatList := s.est.Routing.For(domain.RoleChat)
	if req.Provider != "" {
		spec, ok := s.provs[req.Provider]
		switch {
		case !ok:
			return r, refuse(generate.CodeBadRequest, "provider %q is not configured", req.Provider)
		case !slices.Contains(chatList, req.Provider):
			return r, refuse(generate.CodeBadRequest, "provider %q is not in the chat routing list (%s), so it may not answer chat", req.Provider, strings.Join(chatList, ", "))
		case spec.MaxSensitivity.Rank() < r.sens.Rank():
			return r, refuse(generate.CodeBadRequest, "provider %q may see up to %s sources, and the mentioned sources reach %s", req.Provider, spec.MaxSensitivity, r.sens)
		case req.Web && !spec.Web:
			return r, refuse(generate.CodeBadRequest, "provider %q is not configured for web research", req.Provider)
		}
		return r, nil
	}
	if req.Web {
		ok := false
		for _, id := range chatList {
			if spec, found := s.provs[id]; found && spec.Web && spec.MaxSensitivity.Rank() >= r.sens.Rank() {
				ok = true
			}
		}
		if !ok {
			return r, refuse(generate.CodeBadRequest, "web research needs a chat provider configured with web: true that may see %s sources, and none is", r.sens)
		}
	}
	return r, nil
}

// mentionToken finds @source and @source/path in a message body.
var mentionToken = regexp.MustCompile(`(?:^|\s)@([A-Za-z0-9][A-Za-z0-9._-]*(?:/[^\s]*)?)`)

// inheritedMentions are the mentions of the latest earlier user message that
// had any known source in it. A follow-up that names nothing keeps the thread's
// scope; the composer clears after each send, so otherwise it would silently
// widen to the whole estate.
func (s *Service) inheritedMentions(msgs []domain.Message) []string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		var out []string
		for _, m := range mentionToken.FindAllStringSubmatch(msgs[i].Body, -1) {
			tok := strings.TrimRight(m[1], ".,;:!?)")
			if id, _, _ := strings.Cut(tok, "/"); s.specs[id].ID != "" {
				out = append(out, tok)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func validate(req *Request) error {
	req.Message = strings.TrimSpace(req.Message)
	switch {
	case req.Message == "":
		return refuse(generate.CodeBadRequest, "message is required")
	case len(req.Message) > maxMessageBytes:
		return refuse(generate.CodeBadRequest, "message is over %d bytes", maxMessageBytes)
	}
	return nil
}

// CreateThread starts a thread with its first exchange.
func (s *Service) CreateThread(ctx context.Context, userID string, req Request) (domain.Thread, []domain.Message, error) {
	if err := validate(&req); err != nil {
		return domain.Thread{}, nil, err
	}
	switch req.Mode {
	case "":
		req.Mode = domain.ModeExplain
	case domain.ModeExplain, domain.ModeDeeper, domain.ModeRevisit:
	default:
		return domain.Thread{}, nil, refuse(generate.CodeBadRequest, "mode must be explain, deeper or revisit")
	}
	rt, err := s.resolve(req, req.Mentions)
	if err != nil {
		return domain.Thread{}, nil, err
	}
	th := domain.Thread{UserID: userID, Mode: req.Mode, Title: title(req.Message)}
	if err := s.store.CreateThread(ctx, &th); err != nil {
		return th, nil, err
	}
	msgs, err := s.exchange(ctx, th, req, rt)
	return th, msgs, err
}

// Send adds an exchange to a thread. It is refused with conflict while the
// thread's last answer is still pending: the answers are written in order and
// the second would not see the first.
func (s *Service) Send(ctx context.Context, userID, threadID string, req Request) (domain.Thread, []domain.Message, error) {
	if err := validate(&req); err != nil {
		return domain.Thread{}, nil, err
	}
	th, err := s.ownThread(ctx, userID, threadID)
	if err != nil {
		return th, nil, err
	}
	prior, err := s.store.ListMessages(ctx, threadID)
	if err != nil {
		return th, nil, err
	}
	for _, m := range prior {
		if m.State == "pending" {
			return th, nil, refuse(generate.CodeConflict, "the last answer in this thread is still being written")
		}
	}
	mentions := req.Mentions
	if len(mentions) == 0 {
		mentions = s.inheritedMentions(prior)
	}
	rt, err := s.resolve(req, mentions)
	if err != nil {
		return th, nil, err
	}
	msgs, err := s.exchange(ctx, th, req, rt)
	if err == nil {
		_ = s.store.TouchThread(ctx, th.ID)
	}
	return th, msgs, err
}

// exchange stores the user's message and a pending answer and enqueues the job
// that fills it.
func (s *Service) exchange(ctx context.Context, th domain.Thread, req Request, rt route) ([]domain.Message, error) {
	user := domain.Message{ThreadID: th.ID, Role: "user", State: "done", Body: req.Message,
		Claims: []domain.Claim{}, Citations: []domain.Citation{}, Sources: []domain.Excerpt{}}
	if err := s.store.AddMessage(ctx, &user); err != nil {
		return nil, err
	}
	asst := domain.Message{ThreadID: th.ID, Role: "assistant", State: "pending",
		Claims: []domain.Claim{}, Citations: []domain.Citation{}, Sources: []domain.Excerpt{},
		// The answer sorts after the question even within one clock tick.
		CreatedAt: user.CreatedAt.Add(time.Millisecond)}
	if err := s.store.AddMessage(ctx, &asst); err != nil {
		return nil, err
	}
	_, err := s.queue.Enqueue(ctx, domain.JobChat, rt.sens, jobPayload{ThreadID: th.ID, UserID: user.ID,
		AssistantID: asst.ID, Scopes: rt.scopes, Web: req.Web, Provider: req.Provider})
	if err != nil {
		asst.State, asst.Error = "failed", "the answer could not be queued"
		_ = s.store.UpdateMessage(ctx, &asst)
		return nil, err
	}
	return []domain.Message{user, asst}, nil
}

// ownThread loads a thread for its user. Someone else's thread answers exactly
// as a missing one does, so an id cannot be probed for existence.
func (s *Service) ownThread(ctx context.Context, userID, id string) (domain.Thread, error) {
	th, err := s.store.GetThread(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && th.UserID != userID) {
		return domain.Thread{}, refuse(generate.CodeNotFound, "no such thread")
	}
	return th, err
}

// Threads lists a user's threads, newest first.
func (s *Service) Threads(ctx context.Context, userID string) ([]domain.Thread, error) {
	return s.store.ListThreads(ctx, userID)
}

// Thread returns one of a user's threads and its messages, oldest first.
func (s *Service) Thread(ctx context.Context, userID, id string) (domain.Thread, []domain.Message, error) {
	th, err := s.ownThread(ctx, userID, id)
	if err != nil {
		return th, nil, err
	}
	msgs, err := s.store.ListMessages(ctx, id)
	return th, msgs, err
}

// ProposeCards starts generation jobs for the files the thread's last answer
// verified claims in. The cards then go through the same checks and Triage as
// any other. With no verified claim there is nothing to ground a card in, and
// the answer is conflict.
func (s *Service) ProposeCards(ctx context.Context, userID, threadID string) ([]*domain.Job, error) {
	_, msgs, err := s.Thread(ctx, userID, threadID)
	if err != nil {
		return nil, err
	}
	var last *domain.Message
	for i := len(msgs) - 1; i >= 0 && last == nil; i-- {
		if msgs[i].Role == "assistant" && msgs[i].State == "done" {
			last = &msgs[i]
		}
	}
	if last == nil {
		return nil, refuse(generate.CodeConflict, "the thread has no finished answer to make cards from")
	}
	type file struct{ source, path string }
	var files []file
	for _, cl := range last.Claims {
		if cl.Status != domain.Verified || cl.Citation == nil || *cl.Citation < 0 || *cl.Citation >= len(last.Citations) {
			continue
		}
		c := last.Citations[*cl.Citation]
		f := file{c.SourceID, c.Path}
		if c.Kind == domain.CiteEstate && !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, refuse(generate.CodeConflict, "the last answer has no verified claim from an estate file to ground a card in")
	}
	var jobs []*domain.Job
	for _, f := range files[:min(len(files), maxCardFiles)] {
		js, err := s.gen.Propose(ctx, generate.ProposeRequest{SourceID: f.source, Path: f.path})
		if err != nil {
			return jobs, err
		}
		jobs = append(jobs, js...)
	}
	return jobs, nil
}

// title is the first message on one line, cut to titleRunes at a word.
func title(msg string) string {
	t := strings.Join(strings.Fields(msg), " ")
	if utf8.RuneCountInString(t) <= titleRunes {
		return t
	}
	cut := string([]rune(t)[:titleRunes])
	if i := strings.LastIndex(cut, " "); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut + "…"
}
