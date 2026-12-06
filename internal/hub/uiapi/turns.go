// turns.go — the turn journal (list, record, audio) and station logs in the UI.
package uiapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

func (a *api) handleTurns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := turnlog.Query{Limit: 50, DeviceID: q.Get("device_id"), Route: q.Get("route"), SpeakerID: q.Get("speaker_id"),
		Q: strings.TrimSpace(q.Get("q"))}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			httpjson.Error(w, http.StatusBadRequest, "limit: 1..200")
			return
		}
		query.Limit = min(n, 200)
	}
	if v := q.Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			httpjson.Error(w, http.StatusBadRequest, "before: RFC 3339")
			return
		}
		query.Before = t
	}
	_, journal := a.p.Read.Turns()
	turns, store := a.listTurns(r, query)
	out := make([]turnlog.Summary, 0, len(turns))
	for _, t := range turns {
		s := t.Summary()
		s.HasAudio = journal.HasAudio(t.ID) // the recording lives only in this pod's memory
		out = append(out, s)
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"turns": out, "store": store})
}

// listTurns — from the journal store; if the database did not answer, from memory, and the response says so.
func (a *api) listTurns(r *http.Request, q turnlog.Query) ([]turnlog.Turn, string) {
	store, journal := a.p.Read.Turns()
	turns, err := store.List(r.Context(), q)
	if err == nil {
		return turns, store.Name()
	}
	a.log.Warn("turn store unavailable, serving memory", "store", store.Name(), "err", err)
	turns, _ = journal.List(r.Context(), q)
	return turns, journal.Name()
}

func (a *api) handleTurn(w http.ResponseWriter, r *http.Request) {
	store, journal := a.p.Read.Turns()
	id := r.PathValue("id")
	t, err := store.Get(r.Context(), id)
	if err != nil || t == nil {
		// The turn has just ended and has not reached the database yet, or the database does not answer.
		t, _ = journal.Get(r.Context(), id)
	}
	if t == nil {
		httpjson.Error(w, http.StatusNotFound, "нет такого хода")
		return
	}
	t.HasAudio = journal.HasAudio(id)
	httpjson.Write(w, http.StatusOK, t)
}

func (a *api) handleTurnAudio(w http.ResponseWriter, r *http.Request) {
	_, journal := a.p.Read.Turns()
	ogg, ok := journal.Audio(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/ogg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(ogg)
}

func (a *api) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 200
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			httpjson.Error(w, http.StatusBadRequest, "limit: 1..2000")
			return
		}
		limit = min(n, LogsKeep)
	}
	minError := false
	switch strings.ToUpper(q.Get("level")) {
	case "", "WARN", "WARNING", "INFO", "DEBUG":
	case "ERROR":
		minError = true
	default:
		httpjson.Error(w, http.StatusBadRequest, "level: WARN | ERROR")
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"lines": a.p.Read.Logs(limit, q.Get("device_id"), minError)})
}
