package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/generate"
	"github.com/Einlanzerous/codedrip/internal/provider"
	"github.com/Einlanzerous/codedrip/internal/redact"
)

// Result is a finished chat job's result.
type Result struct {
	MessageID string `json:"message_id"`
	// Excerpts is how many estate excerpts the model was given.
	Excerpts int `json:"excerpts"`
	// Verified and Inferred count the answer's claims.
	Verified int `json:"verified"`
	Inferred int `json:"inferred"`
	// NoMatch is set when nothing in the estate matched and no model was called.
	NoMatch bool `json:"no_match,omitempty"`
}

const noMatchBody = "No estate source matched this question, so I have not answered it from memory.\n\nName where to look with `@source` or `@source/path`, or ask with the words the code itself uses (a service, file, setting or command name)."

// runChat is the chat job.
func (s *Service) runChat(ctx context.Context, job *domain.Job) (any, error) {
	var p jobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, fmt.Errorf("chat payload: %w", err)
	}
	msgs, err := s.store.ListMessages(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	ai := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ID == p.AssistantID })
	ui := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ID == p.UserID })
	if ai < 0 || ui < 0 {
		return nil, fmt.Errorf("chat: thread %s no longer has the exchange this job answers", p.ThreadID)
	}
	if msgs[ai].State != "pending" {
		return Result{MessageID: p.AssistantID}, nil // answered by an earlier attempt
	}
	th, err := s.store.GetThread(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	asst := msgs[ai]
	res, err := s.answer(ctx, job, th.Mode, p, msgs[:ui], msgs[ui].Body, &asst)
	switch {
	case err == nil:
		asst.State = "done"
		if uerr := s.store.UpdateMessage(ctx, &asst); uerr != nil {
			return nil, uerr
		}
		return res, nil
	case errors.Is(err, provider.ErrNoProvider):
		// The message stays pending: the job waits and runs when a provider
		// that may see these sources is up.
		return nil, err
	}
	// Only the last attempt tells the user: until then the queue retries and
	// the answer is still coming.
	if job.Attempts >= s.queue.MaxAttempts() && ctx.Err() == nil {
		asst.State, asst.Error = "failed", s.readable(err)
		if uerr := s.store.UpdateMessage(ctx, &asst); uerr != nil {
			s.log.Error("chat: could not record a failed answer", "message", asst.ID, "error", uerr.Error())
		}
	}
	return nil, err
}

// readable is an error as the user sees it: redacted and bounded.
func (s *Service) readable(err error) string {
	msg, _ := s.red.Redact(err.Error())
	return "The answer could not be written: " + clip(msg, 300)
}

// answer fills asst for one question and reports what it did. History is the
// messages before the question.
func (s *Service) answer(ctx context.Context, job *domain.Job, mode domain.ThreadMode, p jobPayload,
	history []domain.Message, question string, asst *domain.Message) (Result, error) {
	// A named provider is the only one this job may use: every other chat
	// provider is excluded, so a down or too-restricted choice makes the job
	// wait and never swaps it for another.
	var exclude []string
	if p.Provider != "" {
		for _, id := range s.est.Routing.For(domain.RoleChat) {
			if spec, ok := s.provs[id]; ok && id != p.Provider {
				exclude = append(exclude, spec.Label())
			}
		}
	}
	pick := func(sens domain.Sensitivity) (provider.Provider, error) {
		if p.Web {
			return s.router.PickWeb(ctx, domain.RoleChat, sens, exclude...)
		}
		return s.router.Pick(ctx, domain.RoleChat, sens, exclude...)
	}

	// The most sensitive source retrieval may read. A named provider's own
	// maximum bounds it. With mentions the user chose the sources, so they are
	// read and the provider is picked for what was read. With neither, the
	// provider is decided first, for the least restrictive case, and retrieval
	// is limited to what it may see: a private source can never ride into a
	// prompt for a provider that may not see it.
	var prov provider.Provider
	var ceiling domain.Sensitivity
	switch {
	case p.Provider != "":
		spec, ok := s.provs[p.Provider]
		if !ok {
			return Result{}, fmt.Errorf("provider %q is no longer configured", p.Provider)
		}
		ceiling = spec.MaxSensitivity
	case len(p.Scopes) == 0:
		var err error
		if prov, err = pick(domain.Public); err != nil {
			return Result{}, err
		}
		ceiling = prov.Spec().MaxSensitivity
	}

	passages, err := s.gen.Passages(ctx, generate.PassageQuery{
		Terms: s.terms(question, history), Scopes: p.Scopes, MaxSensitivity: ceiling,
		MaxPassages: maxPassages, WindowLines: passageLines, MaxBytes: passageBytes,
	})
	if err != nil {
		return Result{}, err
	}
	sens := domain.Public
	reports := make([]redact.Report, 0, len(passages)+1)
	for _, ps := range passages {
		if ps.Sensitivity.Rank() > sens.Rank() {
			sens = ps.Sensitivity
		}
		reports = append(reports, ps.Redactions)
	}
	job.Sensitivity = sens
	job.Redactions = mergeReports(reports...)

	res := Result{MessageID: asst.ID, Excerpts: len(passages)}
	if len(passages) == 0 && !p.Web {
		asst.Body, res.NoMatch = noMatchBody+s.unsyncedNote(ctx, p.Scopes), true
		return res, nil
	}

	if prov == nil || prov.Spec().MaxSensitivity.Rank() < sens.Rank() {
		if prov, err = pick(sens); err != nil {
			return Result{}, err
		}
	}
	spec := prov.Spec()
	job.Provider = spec.Label()
	prompt := s.red.Prompt(systemPrompt(mode, p.Web), userPrompt(recent(history), passages, question))
	job.Redactions = mergeReports(append(reports, prompt.Report())...)
	web := p.Web && spec.Web
	resp, err := prov.Complete(ctx, provider.Request{Prompt: prompt, Schema: answerSchema, Web: web})
	if err != nil {
		return Result{}, err
	}
	ans, err := parseAnswer(resp.Text)
	if err != nil {
		return Result{}, err
	}
	asst.Body = ans.Body
	asst.Claims, asst.Citations, asst.Sources = s.verifyClaims(ctx, ans.Claims, passages, web)
	asst.Provider = resp.Label
	if asst.Provider == "" {
		asst.Provider = spec.Label()
	}
	for _, c := range asst.Claims {
		if c.Status == domain.Verified {
			res.Verified++
		} else {
			res.Inferred++
		}
	}
	s.log.Info("chat: answered", "job", job.ID, "thread", p.ThreadID, "provider", asst.Provider,
		"excerpts", len(passages), "verified", res.Verified, "inferred", res.Inferred)
	return res, nil
}

// terms are the search terms of the question, topped up from earlier user
// messages when the question alone has too few ("and what about the second
// one?").
func (s *Service) terms(question string, history []domain.Message) []string {
	terms := generate.TopicTerms(question)
	for i := len(history) - 1; i >= 0 && len(terms) < 4; i-- {
		if history[i].Role != "user" {
			continue
		}
		for _, t := range generate.TopicTerms(history[i].Body) {
			if len(terms) < 8 && !slices.Contains(terms, t) {
				terms = append(terms, t)
			}
		}
	}
	return terms
}

// unsyncedNote tells the user when a mentioned source has never been synced,
// the one reason a named source can have nothing to read.
func (s *Service) unsyncedNote(ctx context.Context, scopes []generate.Scope) string {
	var names []string
	for _, sc := range scopes {
		if src, err := s.store.GetSource(ctx, sc.SourceID); err != nil || src.SHA == "" {
			if !slices.Contains(names, sc.SourceID) {
				names = append(names, sc.SourceID)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\n\nThese sources have not been synced yet: " + strings.Join(names, ", ") + "."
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
