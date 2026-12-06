package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/hub/quiet"
)

// volumes — the SetVolume levels the station received.
func volumes(d *uiRecordingDownlink) []uint32 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []uint32
	for _, c := range d.commands {
		if v := c.GetVolume(); v != nil {
			out = append(out, v.GetLevel())
		}
	}
	return out
}

func TestDNDCapsAndRestoresVolume(t *testing.T) {
	h, down, ui := newUIHub(t)
	ctx := context.Background()
	h.c.setVolume(testDevice, 40, false)
	if err := h.quiet.DND.SetDND(ctx, testDevice, true, "test"); err != nil {
		t.Fatal(err)
	}
	if got := volumes(down); len(got) != 1 || got[0] != defaultDNDVolume {
		t.Fatalf("ceiling: %v", got)
	}
	h.c.setVolume(testDevice, defaultDNDVolume, false)    // the station reported a new volume
	_ = h.quiet.DND.SetDND(ctx, testDevice, true, "test") // a repeat does nothing
	_ = h.quiet.DND.SetDND(ctx, testDevice, false, "test")
	if got := volumes(down); len(got) != 2 || got[1] != 40 {
		t.Fatalf("volume restore: %v", got)
	}

	// Turned up at night: in the morning the volume is not touched.
	h.c.setVolume(testDevice, 40, false)
	_ = h.quiet.DND.SetDND(ctx, testDevice, true, "test")
	h.c.setVolume(testDevice, 35, false)
	_ = h.quiet.DND.SetDND(ctx, testDevice, false, "test")
	if got := volumes(down); len(got) != 3 {
		t.Fatalf("the person's volume was overwritten: %v", got)
	}

	if r := uiPost(t, ui, "/ui/api/dnd", `{"device_id":"`+testDevice+`","on":true}`); r.Code != http.StatusOK {
		t.Fatalf("POST dnd: %d %s", r.Code, r.Body.String())
	}
	if !strings.Contains(uiGet(t, ui, "/ui/api/overview").Body.String(), `"dnd":{"on":true,"volume_cap":25}`) {
		t.Fatal("overview without dnd")
	}
	if r := uiPost(t, ui, "/ui/api/dnd", `{"device_id":"`+testDevice+`"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("without on: %d", r.Code)
	}
}

// The volume is unknown when turning on: the ceiling comes with the station's first report.
func TestDNDPendingCap(t *testing.T) {
	h, down, _ := newUIHub(t)
	_ = h.quiet.DND.SetDND(context.Background(), testDevice, true, "test")
	if len(volumes(down)) != 0 {
		t.Fatal("volume set blind")
	}
	h.quiet.DND.OnVolume(testDevice, 60)
	h.quiet.DND.OnVolume(testDevice, 60)
	if got := volumes(down); len(got) != 1 || got[0] != defaultDNDVolume {
		t.Fatalf("ceiling from the report: %v", got)
	}
}

// At night notifications and intercom are silent, not alarms.
func TestDNDDropsAnnouncementsOnly(t *testing.T) {
	tts := newFakeTTS(t)
	h := newTestHub(discardLog(), Config{TTSURL: tts.url}, testRegistry(t))
	sess := &stationSession{st: h.c.reg.List()[0], stream: &uiRecordingDownlink{}}
	_ = h.quiet.DND.SetDND(context.Background(), testDevice, true, "test")
	for _, kind := range []string{"announce", "notify", "intercom"} {
		if err := h.say.announce(context.Background(), sess, kind, utterance{Text: "Ужин готов."}); !errors.Is(err, errDND) {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	if tts.spoken.Load() != 0 {
		t.Fatal("an announcement played in do-not-disturb")
	}
	if err := h.say.announce(context.Background(), sess, "timer", utterance{Text: phraseTimeUp}); err != nil {
		t.Fatal(err)
	}
	if tts.spoken.Load() != 1 {
		t.Fatal("the timer did not play")
	}
}

func TestDNDByVoice(t *testing.T) {
	text := "Алиса, не беспокоить."
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return text, 0 }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "mode on", func() bool { return env.h.quiet.DND.DNDOn(testDevice) })
	waitFor(t, "answer", env.station.hasLast)
	text = "Алиса, режим не беспокоить выключи."
	env.speakTurn(t, 2)
	waitFor(t, "mode off", func() bool { return !env.h.quiet.DND.DNDOn(testDevice) })
	if m.said() != nil {
		t.Fatalf("model called for nothing: %v", m.said())
	}
}

func TestAsksDND(t *testing.T) {
	for text, want := range map[string]bool{
		"не беспокоить": true, "включи режим не беспокоить": true, "Ночной режим.": true,
		"выключи режим не беспокоить": false, "режим не беспокоить выключи": false, "отключи ночной режим": false,
	} {
		if on, ok := asksDND(text); !ok || on != want {
			t.Errorf("%q: on=%v ok=%v", text, on, ok)
		}
	}
	for _, text := range []string{"не беспокоить в спальне", "почему ты меня беспокоишь", "включи свет"} {
		if _, ok := asksDND(text); ok {
			t.Errorf("%q is not about the mode", text)
		}
	}
}

// CHESHIRE_DND_SCHEDULE: windows by room, name or device_id in lowercase; across midnight
// From > To. The windows then live in quiet (internal/hub/quiet); main passes them there as they are.
func TestDNDSchedule(t *testing.T) {
	sched, err := parseDNDSchedule("bedroom=23:00-07:00; Кабинет=13:00-14:30")
	if err != nil {
		t.Fatal(err)
	}
	if sched["bedroom"] != (DNDWindow{From: 23 * 60, To: 7 * 60}) || sched["кабинет"] != (DNDWindow{From: 13 * 60, To: 14*60 + 30}) {
		t.Fatalf("windows: %+v", sched)
	}
	for _, bad := range []string{"bedroom", "bedroom=23:00", "=23:00-07:00", "bedroom=25:00-07:00", "b=07:00-07:00"} {
		if _, err := parseDNDSchedule(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if defaultDNDVolume != quiet.DefaultVolumeCap {
		t.Fatalf("default ceiling: setting %d, quiet %d", defaultDNDVolume, quiet.DefaultVolumeCap)
	}
	// The window is visible in the UI.
	cfg := Config{DNDSchedule: sched}
	h := newTestHub(discardLog(), cfg, testRegistry(t))
	if row := h.overview().Stations[0]; row.DND.Schedule != "23:00-07:00" || row.DND.VolumeCap != defaultDNDVolume {
		t.Fatalf("UI: %+v", row.DND)
	}
}

// The retained state after a hub restart does not override a mode already set.
func TestDNDRestore(t *testing.T) {
	h, _, _ := newUIHub(t)
	a := haHub{c: h.c, sched: h.sched, dnd: h.quiet.DND, say: h.say}
	a.RestoreDND(strings.ToLower(testDevice), true)
	if !h.quiet.DND.DNDOn(testDevice) {
		t.Fatal("not restored")
	}
	_ = h.quiet.DND.SetDND(context.Background(), testDevice, false, "ui")
	a.RestoreDND(strings.ToLower(testDevice), true)
	if h.quiet.DND.DNDOn(testDevice) {
		t.Fatal("the retained echo overrode the switch")
	}
}
