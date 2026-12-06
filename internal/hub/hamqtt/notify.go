// notify.go — HA notifications in the stations' voice: MQTT notify (cheshire/<node>/notify for one
// station, cheshire/hub/notify for all). notify.send_message sends the text as is; an automation
// using mqtt.publish can send JSON with flags.
package hamqtt

import (
	"encoding/json"
	"strings"
)

// Notification — what to say.
type Notification struct {
	Text string
	// Chime — a notification sound before the text. Plain text from notify comes with the sound.
	Chime bool
	// ExpectReply — after the phrase the speaker listens for a reply without the wake word; the text
	// goes to the agent as context («Выключить свет в коридоре?»).
	ExpectReply bool
}

// parseNotification — plain text or JSON {"message"|"text", "title", "chime", "expect_reply"}.
func parseNotification(payload []byte) (Notification, bool) {
	raw := strings.TrimSpace(string(payload))
	if raw == "" {
		return Notification{}, false
	}
	if !strings.HasPrefix(raw, "{") {
		return Notification{Text: raw, Chime: true}, true
	}
	var in struct {
		Message     string `json:"message"`
		Text        string `json:"text"`
		Title       string `json:"title"`
		Chime       *bool  `json:"chime"`
		ExpectReply bool   `json:"expect_reply"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return Notification{Text: raw, Chime: true}, true // not JSON but text with a brace
	}
	n := Notification{Text: strings.TrimSpace(in.Message), Chime: true, ExpectReply: in.ExpectReply}
	if n.Text == "" {
		n.Text = strings.TrimSpace(in.Text)
	}
	if t := strings.TrimSpace(in.Title); t != "" {
		n.Text = strings.TrimRight(t, ".!") + ". " + n.Text
	}
	if in.Chime != nil {
		n.Chime = *in.Chime
	}
	return n, strings.TrimSpace(n.Text) != ""
}

func (c *Client) notify(deviceID string, payload []byte) {
	n, ok := parseNotification(payload)
	if !ok {
		c.log.Warn("MQTT: empty notification", "device", deviceID)
		return
	}
	c.hub.Notify(deviceID, n)
}
