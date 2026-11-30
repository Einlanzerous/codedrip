package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/generate"
)

const (
	defaultLimit = 50
	maxLimit     = 200
	maxBody      = 64 << 10
)

// registerItems adds the facts, Triage, item, propose and job routes. They
// need the generate service, which only a wired App has.
func (a *api) registerItems(mux *http.ServeMux) {
	if a.App == nil || a.App.Generate == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/facts", a.listFacts)
	mux.HandleFunc("POST /api/v1/facts/{id}/learn", a.learnFact)
	mux.HandleFunc("GET /api/v1/triage", a.ownerOnly(a.triage))
	mux.HandleFunc("GET /api/v1/items/{id}", a.getItem)
	mux.HandleFunc("PATCH /api/v1/items/{id}", a.ownerOnly(a.editItem))
	mux.HandleFunc("POST /api/v1/items/{id}/approve", a.ownerOnly(a.approveItem))
	mux.HandleFunc("POST /api/v1/items/{id}/reject", a.ownerOnly(a.rejectItem))
	mux.HandleFunc("POST /api/v1/items/{id}/regenerate", a.ownerOnly(a.regenerateItem))
	mux.HandleFunc("POST /api/v1/propose", a.ownerOnly(a.propose))
	mux.HandleFunc("GET /api/v1/jobs/{id}", a.getJob)
	mux.HandleFunc("GET /api/v1/jobs", a.ownerOnly(a.listJobs))
}

type listJSON[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// page reads limit and offset: limit defaults to 50 and is capped at 200.
func page(r *http.Request) (limit, offset int, err error) {
	limit, offset = defaultLimit, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 {
			return 0, 0, errors.New("limit must be a positive integer")
		}
		limit = min(limit, maxLimit)
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if offset, err = strconv.Atoi(v); err != nil || offset < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
	}
	return limit, offset, nil
}

// fail writes a generate refusal with its status, and anything else as a 500.
func (a *api) fail(w http.ResponseWriter, err error) {
	var ge *generate.Error
	if !errors.As(err, &ge) {
		a.internalError(w, err)
		return
	}
	status := map[string]int{
		generate.CodeNotFound:   http.StatusNotFound,
		generate.CodeBadRequest: http.StatusBadRequest,
		generate.CodeConflict:   http.StatusConflict,
		generate.CodeBlocked:    http.StatusConflict,
	}[ge.Code]
	if status == 0 {
		status = http.StatusInternalServerError
	}
	writeError(w, status, ge.Code, ge.Msg)
}

// readBody decodes a JSON body into v. An empty body leaves v as it is.
func readBody(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxBody {
		return errors.New("body too large")
	}
	if len(body) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func (a *api) listFacts(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := page(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	facts, total, err := a.App.Generate.Facts(r.Context(), userFrom(r.Context()).ID, r.URL.Query().Get("service"), limit, offset)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listJSON[generate.Fact]{Items: facts, Total: total})
}

func (a *api) learnFact(w http.ResponseWriter, r *http.Request) {
	job, err := a.App.Generate.Learn(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	// No job means the fact already has its card (or one on the way): the
	// learn is recorded and there is nothing to wait for.
	status := http.StatusAccepted
	if job == nil {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]*domain.Job{"job": job})
}

func (a *api) triage(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := page(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	q := r.URL.Query()
	p, err := a.App.Generate.Triage(r.Context(), q.Get("queue"), domain.ItemType(q.Get("type")), limit, offset)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *api) getItem(w http.ResponseWriter, r *http.Request) {
	it, err := a.App.Generate.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (a *api) editItem(w http.ResponseWriter, r *http.Request) {
	var p generate.Patch
	if err := readBody(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "body must be JSON with any of prompt, answer, concept, domain, kind: "+err.Error())
		return
	}
	it, err := a.App.Generate.Edit(r.Context(), r.PathValue("id"), p)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (a *api) approveItem(w http.ResponseWriter, r *http.Request) {
	it, err := a.App.Generate.Approve(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (a *api) rejectItem(w http.ResponseWriter, r *http.Request) {
	it, err := a.App.Generate.Reject(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (a *api) regenerateItem(w http.ResponseWriter, r *http.Request) {
	job, err := a.App.Generate.Regenerate(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]*domain.Job{"job": job})
}

func (a *api) propose(w http.ResponseWriter, r *http.Request) {
	var req generate.ProposeRequest
	if err := readBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "body must be {}, {\"topic\"} or {\"source_id\", \"path\"}: "+err.Error())
		return
	}
	jobs, err := a.App.Generate.Propose(r.Context(), req)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string][]*domain.Job{"jobs": jobs})
}

func (a *api) getJob(w http.ResponseWriter, r *http.Request) {
	j, err := a.App.Generate.Job(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *api) listJobs(w http.ResponseWriter, r *http.Request) {
	limit, _, err := page(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	jobs, err := a.App.Generate.Jobs(r.Context(), r.URL.Query().Get("state"), limit)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listJSON[domain.Job]{Items: jobs, Total: len(jobs)})
}
