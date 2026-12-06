package hass

import (
	"context"
	"testing"

	"github.com/gorilla/websocket"
)

func TestDevicesByIdentifier(t *testing.T) {
	f := newScriptedHA(t, "auth_ok", 1, func(conn *websocket.Conn, cmds []map[string]any) {
		result(conn, cmds[0], true, `[
			{"id":"dev-bedroom","identifiers":[["mqtt","cheshire_r10f"]]},
			{"id":"dev-other","identifiers":[["zha","cheshire_r10f"],["mqtt","something"]]},
			{"id":"dev-odd","identifiers":[["mqtt"]]}
		]`)
	})
	h := &Client{URL: f.srv.URL, Token: "tok"}
	got, err := h.DevicesByIdentifier(context.Background(), "mqtt", []string{"cheshire_r10f", "cheshire_gone"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["cheshire_r10f"] != "dev-bedroom" {
		t.Fatalf("devices: %v", got)
	}
	if _, err := (&Client{}).DevicesByIdentifier(context.Background(), "mqtt", nil); err == nil {
		t.Fatal("without HA it is an error")
	}
}
