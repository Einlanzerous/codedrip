package api

import (
	"errors"
	"net/http"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/review"
	"github.com/Einlanzerous/codedrip/internal/store"
)

func (a *api) registerReview(mux *http.ServeMux) {
	if a.Review == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/review/queue", a.reviewQueue)
	mux.HandleFunc("POST /api/v1/review/{id}/suggest", a.reviewSuggest)
	mux.HandleFunc("POST /api/v1/review/{id}/rate", a.reviewRate)
	mux.HandleFunc("POST /api/v1/items/{id}/flag", a.ownerOnly(a.flagItem))
	mux.HandleFunc("GET /api/v1/stats", a.stats)
	mux.HandleFunc("GET /api/v1/today", a.today)
	mux.HandleFunc("GET /api/v1/concepts", a.concepts)
}

// decodeBody is readBody answering a bad request itself.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := readBody(r, v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "the request body is not valid JSON for this route")
		return false
	}
	return true
}

// reviewError maps the review package's errors to the envelope in docs/api.md.
func (a *api) reviewError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such card")
	case errors.Is(err, review.ErrNotReviewable):
		writeError(w, http.StatusConflict, "conflict", "only an approved card can be reviewed")
	case errors.Is(err, review.ErrBadRating):
		writeError(w, http.StatusBadRequest, "bad_request", "rating must be again, hard, good or easy")
	default:
		a.internalError(w, err)
	}
}

func (a *api) reviewQueue(w http.ResponseWriter, r *http.Request) {
	items, err := a.Review.Queue(r.Context(), userFrom(r.Context()).ID, a.Review.Now())
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (a *api) reviewSuggest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Answer string `json:"answer"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	job, err := a.Review.Suggest(r.Context(), r.PathValue("id"), body.Answer)
	if err != nil {
		a.reviewError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (a *api) reviewRate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rating    domain.Rating `json:"rating"`
		Answer    string        `json:"answer"`
		Suggested domain.Rating `json:"suggested"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	sch, rev, err := a.Review.Rate(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"), body.Rating, body.Answer, body.Suggested, a.Review.Now())
	if err != nil {
		a.reviewError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule": sch, "review": rev})
}

func (a *api) flagItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	it, err := a.Review.Flag(r.Context(), r.PathValue("id"), body.Reason)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return
	}
	if errors.Is(err, review.ErrNotReviewable) {
		writeError(w, http.StatusConflict, "conflict", "only an approved item can be flagged")
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (a *api) stats(w http.ResponseWriter, r *http.Request) {
	out, err := a.Review.Stats(r.Context(), userFrom(r.Context()).ID, a.Review.Now())
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) today(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	out, err := a.Review.Today(r.Context(), u.ID, a.Review.Now())
	if err != nil {
		a.internalError(w, err)
		return
	}
	if !u.Owner {
		// Triage is the owner's; its queue sizes are nothing a learner acts on.
		out.Triage = review.TriageCounts{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) concepts(w http.ResponseWriter, r *http.Request) {
	items, err := a.Review.Concepts(r.Context(), userFrom(r.Context()).ID, a.Review.Now())
	if err != nil {
		a.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}
