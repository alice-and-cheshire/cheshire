package hub

import (
	"testing"
	"time"
)

func TestAsksTime(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		// a live utterance: the model answered it with «без восемнадцати минут девять вечера» (2026-11-06)
		{"время.", true},
		{"Время?", true},
		{"сколько времени", true},
		{"Сколько сейчас времени?", true},
		{"Сколько время?", true},
		{"сколько часов", true},
		{"который час", true},
		{"Который сейчас час?", true},
		{"какой сейчас час", true},
		{"какое сейчас время", true},
		{"Скажи, который час.", true},
		{"Подскажи время, пожалуйста.", true},
		{"Сейчас сколько времени?", true},
		{"А сколько времени?", true},

		{"", false},
		{"час", false},
		{"сейчас", false},
		{"сколько времени до полуночи", false},
		{"Сколько часов идёт фильм?", false},
		{"Который час в Токио?", false},
		{"Время в Нью-Йорке.", false},
		{"поставь таймер на это время", false},
		{"время вышло", false},
		{"какая погода", false},
	}
	for _, tc := range cases {
		if got := asksTime(tc.text); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestSpokenTime(t *testing.T) {
	cases := []struct {
		h, m int
		want string
	}{
		{18, 43, "Сейчас восемнадцать сорок три."},
		{18, 5, "Сейчас восемнадцать ноль пять."},
		{18, 0, "Сейчас восемнадцать ноль ноль."},
		{9, 41, "Сейчас девять сорок один."},
		{0, 10, "Сейчас ноль десять."},
		{21, 1, "Сейчас двадцать один ноль один."},
	}
	for _, tc := range cases {
		if got := spokenTime(time.Date(2026, 11, 6, tc.h, tc.m, 30, 0, time.UTC)); got != tc.want {
			t.Errorf("%02d:%02d: %q, want %q", tc.h, tc.m, got, tc.want)
		}
	}
}

// The time is spoken by the home clock: the hub in the cluster lives in UTC.
func TestHubTimeUsesHomeZone(t *testing.T) {
	berlin := time.FixedZone("CET", 3600)
	h := newTestHubWith(discardLog(), Config{SpeachesURL: "http://stt", TTSURL: "ws://tts"}, Deps{Stations: testRegistry(t), Location: berlin})
	if got := h.turn.clock.now(); got.Location() != berlin {
		t.Fatalf("zone %v", got.Location())
	}
	h = newTestHub(discardLog(), Config{SpeachesURL: "http://stt", TTSURL: "ws://tts"}, testRegistry(t))
	if got := h.turn.clock.now(); got.Location() != time.Local {
		t.Fatalf("without the setting: zone %v", got.Location())
	}
}

// A question about the time does not reach the model: there is nobody here to miscount.
func TestTimeQuestionSkipsModel(t *testing.T) {
	m := &scriptModel{reply: answering("Сейчас без восемнадцати минут девять вечера.")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, время.", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if m.said() != nil {
		t.Fatalf("the question went to the model: %v", m.said())
	}
	if tts.spoken.Load() != 1 {
		t.Fatalf("%d syntheses, want one", tts.spoken.Load())
	}
}

// The spoken time cuts the seconds off as the station's clock face does (clock.localFrame): at
// 15:10:59 both say 15:10, never 15:11 (issue #6).
func TestSpokenTimeTruncatesLikeDisplay(t *testing.T) {
	if got := spokenTime(time.Date(2026, 12, 13, 15, 10, 59, 999e6, time.UTC)); got != "Сейчас пятнадцать десять." {
		t.Fatalf("%q", got)
	}
}
