// actions.go — UI actions: say, volume, stop, display, listen, update, ring, do-not-disturb, sleep
// timer, noise. The body is JSON (httpjson.Guard checked that before parsing), the response is
// {"ok":true} or {"error":…}; the error texts are Russian because the UI shows them verbatim.
package uiapi

import (
	"net/http"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
)

func (a *api) handleAnnounce(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text        string   `json:"text"`
		DeviceIDs   []string `json:"device_ids"`
		Chime       bool     `json:"chime"`
		ExpectReply bool     `json:"expect_reply"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || len([]rune(req.Text)) > 1000 {
		httpjson.Error(w, http.StatusBadRequest, "нужен текст до 1000 символов")
		return
	}
	names, err := a.p.Stations.Announce(r.Context(), req.DeviceIDs,
		Announcement{Text: req.Text, Chime: req.Chime, ExpectReply: req.ExpectReply})
	if err != nil {
		writeErr(w, err, http.StatusBadGateway)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"ok": true, "stations": names})
}

func (a *api) handleVolume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Level    *int   `json:"level"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if req.DeviceID == "" || req.Level == nil || *req.Level < 0 || *req.Level > 100 {
		httpjson.Error(w, http.StatusBadRequest, "нужны device_id и level 0..100")
		return
	}
	a.command(w, req.DeviceID, &stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{
		Change: &stationv1.SetVolume_Level{Level: uint32(*req.Level)},
	}}})
}

func (a *api) handleStop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := a.p.Stations.Stop(req.DeviceID); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

func (a *api) handleDisplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID   string `json:"device_id"`
		Text       string `json:"text"`
		Scroll     bool   `json:"scroll"`
		DurationMS int    `json:"duration_ms"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.DurationMS == 0 {
		req.DurationMS = 5000
	}
	if req.DeviceID == "" || req.Text == "" || len([]rune(req.Text)) > 120 || req.DurationMS < 500 || req.DurationMS > 120_000 {
		httpjson.Error(w, http.StatusBadRequest, "нужны device_id, текст до 120 символов и duration_ms 500..120000")
		return
	}
	if err := a.p.Stations.Send(req.DeviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Display{Display: &stationv1.DisplayShow{
		Text: req.Text, Scroll: req.Scroll, DurationMs: int32(req.DurationMS),
	}}}); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

func (a *api) handleListen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if req.DeviceID == "" {
		httpjson.Error(w, http.StatusBadRequest, "нужен device_id")
		return
	}
	if err := a.p.Stations.Listen(req.DeviceID); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

func (a *api) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := a.p.Stations.OfferUpdate(r.Context(), req.DeviceID); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

// handleAlarm — stop or snooze a station's ring.
func (a *api) handleAlarm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Action   string `json:"action"`
		TimerID  string `json:"timer_id"`
		Minutes  int    `json:"minutes"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	action, ok := map[string]stationv1.AlarmAction{
		"stop": stationv1.AlarmAction_ALARM_ACTION_STOP, "snooze": stationv1.AlarmAction_ALARM_ACTION_SNOOZE,
	}[req.Action]
	if req.DeviceID == "" || !ok || req.Minutes < 0 || req.Minutes > 120 {
		httpjson.Error(w, http.StatusBadRequest, "нужны device_id, action stop|snooze и minutes 0..120")
		return
	}
	if err := a.p.Controls.AlarmControl(r.Context(), req.DeviceID, req.TimerID, action, time.Duration(req.Minutes)*time.Minute, "ui"); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

// handleDND — a station's do-not-disturb switch.
func (a *api) handleDND(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		On       *bool  `json:"on"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if req.DeviceID == "" || req.On == nil {
		httpjson.Error(w, http.StatusBadRequest, "нужны device_id и on")
		return
	}
	if err := a.p.Controls.SetDND(r.Context(), req.DeviceID, *req.On, "ui"); err != nil {
		writeErr(w, err, http.StatusNotFound)
		return
	}
	httpjson.OK(w)
}

// handleSleep — a station's sleep timer: minutes 0 cancels it.
func (a *api) handleSleep(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Minutes  *int   `json:"minutes"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if req.Minutes == nil || *req.Minutes < 0 || *req.Minutes > 480 {
		httpjson.Error(w, http.StatusBadRequest, "нужны device_id и minutes 0..480")
		return
	}
	if err := a.p.Controls.SleepTimer(r.Context(), req.DeviceID, time.Duration(*req.Minutes)*time.Minute); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

// handleNoise — noise on a station: color "" turns it off. No connected station gives 409, a bad
// colour 400 (the port returns it WithStatus).
func (a *api) handleNoise(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Color    string `json:"color"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := a.p.Controls.Noise(r.Context(), req.DeviceID, req.Color); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

// command — a command to one station with a UI response.
func (a *api) command(w http.ResponseWriter, deviceID string, cmd *stationv1.Command) {
	if err := a.p.Stations.Send(deviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: cmd}}); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}
