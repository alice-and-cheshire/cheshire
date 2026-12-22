package hass

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

// The config API as HA serves it (components/config/view.py): GET 404 for a missing item, POST 400
// with "Message malformed" for a bad one, DELETE 400 "Resource not found".
func TestConfigItems(t *testing.T) {
	stored := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("no token")
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/config/automation/config/")
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path == "/api/states" {
				_, _ = w.Write([]byte(`[{"entity_id":"automation.x","state":"on","attributes":{"id":"cheshire_1"}}]`))
				return
			}
			cfg, ok := stored[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Resource not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(cfg)
		case http.MethodPost:
			var cfg map[string]any
			_ = json.NewDecoder(r.Body).Decode(&cfg)
			if cfg["triggers"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"Message malformed: required key not provided @ data['triggers']"}`))
				return
			}
			stored[id] = cfg
			_, _ = w.Write([]byte(`{"result":"ok"}`))
		case http.MethodDelete:
			if _, ok := stored[id]; !ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"Resource not found"}`))
				return
			}
			delete(stored, id)
			_, _ = w.Write([]byte(`{"result":"ok"}`))
		}
	}))
	defer srv.Close()
	h := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}
	ctx := context.Background()
	if _, err := h.ConfigItem(ctx, KindAutomation, "cheshire_1"); !errors.Is(err, ErrNoConfigItem) {
		t.Fatalf("missing: %v", err)
	}
	err := h.SaveConfigItem(ctx, KindAutomation, "cheshire_1", map[string]any{"alias": "x"})
	if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "data['triggers']") {
		t.Fatalf("bad config: %v", err)
	}
	if err := h.SaveConfigItem(ctx, KindAutomation, "cheshire_1", map[string]any{"alias": "x", "triggers": []any{}}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := h.ConfigItem(ctx, KindAutomation, "cheshire_1"); err != nil || cfg["alias"] != "x" {
		t.Fatalf("read back: %v %v", cfg, err)
	}
	if err := h.DeleteConfigItem(ctx, KindAutomation, "cheshire_1"); err != nil {
		t.Fatal(err)
	}
	if err := h.DeleteConfigItem(ctx, KindAutomation, "cheshire_1"); !errors.Is(err, ErrNoConfigItem) {
		t.Fatalf("second delete: %v", err)
	}
	states, err := h.States(ctx)
	if err != nil || len(states) != 1 || states[0].Attributes["id"] != "cheshire_1" {
		t.Fatalf("states %+v %v", states, err)
	}
	var se *StatusError
	if err := h.call(ctx, http.MethodGet, "/api/config/automation/config/none", nil, nil); !errors.As(err, &se) || se.Status != 404 {
		t.Fatalf("status error: %v", err)
	}
}

// validate_config over the WebSocket: per block valid/error; an old HA does not know the command.
func TestValidateBlocks(t *testing.T) {
	var got map[string]any
	reply := map[string]any{}
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]any
		_ = conn.ReadJSON(&auth)
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		if err := conn.ReadJSON(&got); err != nil {
			return
		}
		out := map[string]any{"id": got["id"], "type": "result"}
		for k, v := range reply {
			out[k] = v
		}
		_ = conn.WriteJSON(out)
	}))
	defer srv.Close()
	h := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}
	ctx := context.Background()

	reply = map[string]any{"success": true, "result": map[string]any{
		"triggers": map[string]any{"valid": true}, "actions": map[string]any{"valid": true}}}
	if err := h.ValidateBlocks(ctx, []any{map[string]any{"trigger": "time"}}, nil, []any{}); err != nil {
		t.Fatal(err)
	}
	if got["type"] != "validate_config" || got["triggers"] == nil || got["actions"] == nil || got["conditions"] != nil {
		t.Fatalf("command %v", got)
	}

	reply = map[string]any{"success": true, "result": map[string]any{
		"triggers": map[string]any{"valid": true}, "actions": map[string]any{"valid": false, "error": "Unknown action"}}}
	if err := h.ValidateBlocks(ctx, []any{}, nil, []any{}); !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "actions: Unknown action") {
		t.Fatalf("invalid: %v", err)
	}

	reply = map[string]any{"success": false, "error": map[string]any{"code": "unknown_command", "message": "Unknown command."}}
	if err := h.ValidateBlocks(ctx, nil, nil, []any{}); !errors.Is(err, ErrValidateUnsupported) {
		t.Fatalf("old HA: %v", err)
	}
	reply = map[string]any{"success": false, "error": map[string]any{"code": "unauthorized", "message": "no"}}
	if err := h.ValidateBlocks(ctx, nil, nil, []any{}); err == nil || errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("other failure: %v", err)
	}
	reply = map[string]any{"success": true, "result": "garbage"}
	if err := h.ValidateBlocks(ctx, nil, nil, []any{}); err == nil {
		t.Fatal("a garbage result is an error")
	}
	if err := (&Client{}).ValidateBlocks(ctx, nil, nil, nil); err == nil {
		t.Fatal("no HA, no validation")
	}
}
