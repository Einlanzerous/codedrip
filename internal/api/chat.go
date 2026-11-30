package api

import (
	"net/http"

	"github.com/Einlanzerous/codedrip/internal/chat"
	"github.com/Einlanzerous/codedrip/internal/domain"
)

// registerChat adds the thread routes. They need the chat service, which only
// a wired App has.
func (a *api) registerChat(mux *http.ServeMux) {
	if a.App == nil || a.App.Chat == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/threads", a.listThreads)
	mux.HandleFunc("POST /api/v1/threads", a.createThread)
	mux.HandleFunc("GET /api/v1/threads/{id}", a.getThread)
	mux.HandleFunc("POST /api/v1/threads/{id}/messages", a.sendMessage)
	mux.HandleFunc("POST /api/v1/threads/{id}/cards", a.ownerOnly(a.threadCards))
}

type threadView struct {
	Thread   domain.Thread    `json:"thread"`
	Messages []domain.Message `json:"messages"`
}

func (a *api) listThreads(w http.ResponseWriter, r *http.Request) {
	ts, err := a.App.Chat.Threads(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listJSON[domain.Thread]{Items: ts, Total: len(ts)})
}

func (a *api) createThread(w http.ResponseWriter, r *http.Request) {
	var req chat.Request
	if !decodeBody(w, r, &req) {
		return
	}
	th, msgs, err := a.App.Chat.CreateThread(r.Context(), userFrom(r.Context()).ID, req)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, threadView{Thread: th, Messages: msgs})
}

func (a *api) getThread(w http.ResponseWriter, r *http.Request) {
	th, msgs, err := a.App.Chat.Thread(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, threadView{Thread: th, Messages: msgs})
}

func (a *api) sendMessage(w http.ResponseWriter, r *http.Request) {
	var req chat.Request
	if !decodeBody(w, r, &req) {
		return
	}
	_, msgs, err := a.App.Chat.Send(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"), req)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string][]domain.Message{"messages": msgs})
}

func (a *api) threadCards(w http.ResponseWriter, r *http.Request) {
	jobs, err := a.App.Chat.ProposeCards(r.Context(), userFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string][]*domain.Job{"jobs": jobs})
}
