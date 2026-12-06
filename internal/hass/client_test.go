package hass

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConversation(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/conversation/process" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected request %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		switch body["text"] {
		case "включи свет": // matched: HA ran it itself
			_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Включил свет в спальне."}},"response_type":"action_done"}}`))
		case "как дела": // matched, older speech shape: a bare string
			_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":"Всё хорошо."},"response_type":"query_answer"}}`))
		default: // no intent matched
			_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Извините, я не понял."}},"response_type":"error"}}`))
		}
	}))
	defer srv.Close()

	ha := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}

	res, err := ha.Conversation(context.Background(), "включи свет", "", "ru")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Handled || res.Speech != "Включил свет в спальне." || res.ConversationID != "ha-1" {
		t.Fatalf("a matched intent is handled: %+v", res)
	}
	body := bodies[0]
	if body["agent_id"] != "conversation.home_assistant" || body["language"] != "ru" || body["conversation_id"] != nil {
		t.Fatalf("request body %v", body)
	}

	if res, err = ha.Conversation(context.Background(), "как дела", "ha-1", ""); err != nil {
		t.Fatal(err)
	}
	if !res.Handled || res.Speech != "Всё хорошо." {
		t.Fatalf("query answers count too, and speech.plain may be a string: %+v", res)
	}
	if bodies[1]["conversation_id"] != "ha-1" || bodies[1]["language"] != nil {
		t.Fatalf("the HA conversation continues, language stays HA's default: %v", bodies[1])
	}

	if res, err = ha.Conversation(context.Background(), "что-то странное", "ha-1", ""); err != nil {
		t.Fatal(err)
	}
	if res.Handled {
		t.Fatalf("a miss must go to the model: %+v", res)
	}
	if bodies[1]["device_id"] != nil {
		t.Fatalf("no device, no device_id: %v", bodies[1])
	}

	// The station is known: HA gets its device and works out the room itself.
	if _, err = ha.Converse(context.Background(), ConversationQuery{Text: "включи свет", DeviceID: "dev-kitchen"}); err != nil {
		t.Fatal(err)
	}
	if bodies[3]["device_id"] != "dev-kitchen" {
		t.Fatalf("device_id must reach HA: %v", bodies[3])
	}
}

func TestStatesAndBearer(t *testing.T) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`[{"entity_id":"media_player.station","attributes":{"alice_state":"BUSY"}}]`))
	}))
	defer srv.Close()
	ha := &Client{URL: srv.URL, Token: "tok"}
	if got, err := ha.states(context.Background()); err != nil || len(got) != 1 || got[0].EntityID != "media_player.station" {
		t.Fatalf("states %v %v", got, err)
	}
	// MCP uses its own client, but with the same token.
	tr := ha.MCPTransport()
	if tr == nil {
		t.Fatal("transport")
	}
	rt := bearer{token: "tok", base: http.DefaultTransport}
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if req.Header.Get("Authorization") != "" || auth[len(auth)-1] != "Bearer tok" {
		t.Fatalf("the bearer must go on a clone: %v / %q", auth, req.Header.Get("Authorization"))
	}
}
