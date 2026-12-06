// overview.go — GET /ui/api/overview and a station's telemetry history.
package uiapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
)

func (a *api) handleOverview(w http.ResponseWriter, _ *http.Request) {
	ov := a.p.Read.Overview()
	ov.Spotify = Spotify{Streams: []SpotifyStream{}}
	if a.p.Music != nil {
		ov.Spotify = a.p.Music.Spotify()
	}
	httpjson.Write(w, http.StatusOK, ov)
}

func (a *api) handleHistory(w http.ResponseWriter, r *http.Request) {
	all, ok := a.p.Read.History(r.PathValue("device_id"))
	if !ok {
		httpjson.Error(w, http.StatusNotFound, "нет такой станции")
		return
	}
	minutes := 60
	if v := r.URL.Query().Get("minutes"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1440 {
			httpjson.Error(w, http.StatusBadRequest, "minutes: 1..1440")
			return
		}
		minutes = n
	}
	from := time.Now().Add(-time.Duration(minutes) * time.Minute)
	points := []HistoryPoint{}
	for _, p := range all {
		if !p.At.Before(from) {
			points = append(points, p)
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"points": points})
}
