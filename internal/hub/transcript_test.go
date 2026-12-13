package hub

import (
	"testing"
)

func TestCleanTranscript(t *testing.T) {
	cases := []struct {
		raw, want string
		wakeOnly  bool
	}{
		// live utterances from the hub's logs, November 2026
		{"Алиса, включи свет на кухне.", "включи свет на кухне.", false},
		{"Алиса. Ася, я правда хочу услышать.", "Ася, я правда хочу услышать.", false},
		{"Алиса, да?", "да?", false},
		{"Алиса.", "", true},
		{"Алиса?", "", true},
		{"алиса", "", true},
		{"", "", false},
		{"  ", "", false},
		{"Включи всю подсветку.", "Включи всю подсветку.", false},
		{"Алиса, Алиса, стоп", "стоп", false},
		// a whisper loop on the prompt: one phrase instead of six
		{"Алиса, громкость 80. Алиса, громкость 80. Алиса, громкость 80. Алиса, громкость 80. Алиса, громкость 80. Алиса, громкость 80.",
			"громкость 80.", false},
		// ordinary speech does not suffer
		{"Нет. Нет.", "Нет. Нет.", false},
		{"Алисандр Пушкин", "Алисандр Пушкин", false},
		{"Алиса — это кто?", "это кто?", false},
		{"...", "", false},
		// other wake words (wake_word yandex, yasmina)
		{"Яндекс, сколько времени?", "сколько времени?", false},
		{"Ясмина, включи свет.", "включи свет.", false},
		{"Яндекс.", "", true},
		{"Yandex, погода", "погода", false},
		{"Яндекс Алиса, стоп", "стоп", false},
		{"Яндексовый браузер", "Яндексовый браузер", false},
	}
	for _, c := range cases {
		got := cleanTranscript(c.raw)
		if got.Text != c.want || got.WakeOnly != c.wakeOnly {
			t.Errorf("%q → %+v, want %q wakeOnly=%v", c.raw, got, c.want, c.wakeOnly)
		}
	}
}

func TestStopPhrase(t *testing.T) {
	cases := []struct {
		raw  string
		stop bool
	}{
		// a live utterance: the hub gave it to the model, and it read out the forecast (2026-11-06)
		{"Алиса, стоп.", true},
		{"Алиса, Алиса, стоп", true},
		{"Стоп!", true},
		{"стоп, стоп, стоп", true},
		{"Стоп. Алиса, стоп.", true},
		{"Алиса, хватит.", true},
		{"Ну хватит уже!", true},
		{"Всё, стоп.", true},
		{"Хватит, спасибо.", true},
		{"Алиса, замолчи.", true},
		{"Алиса, помолчи, пожалуйста.", true},
		{"Алиса, ЗАМОЛЧИ!", true},
		{"Яндекс, хватит.", true},
		{"Стоп. Ясмина, стоп.", true},

		// requests for the model and devices
		{"Алиса.", false},
		{"", false},
		{"Да.", false},
		{"Всё, спасибо.", false},
		{"Нет.", false},
		{"стоп-кран", false},
		{"стопка", false},
		{"Что значит стоп?", false},
		{"Стоп музыка.", false},
		{"Стоп, а какая погода завтра?", false},
		{"Хватит на сегодня кофе?", false},
		{"останови музыку", false},
		{"отмена", false},
		{"стоп 5", false},
	}
	for _, c := range cases {
		if got := cleanTranscript(c.raw).Stop; got != c.stop {
			t.Errorf("%q: Stop=%v, want %v", c.raw, got, c.stop)
		}
	}
}

// The fast routes see the utterance without the address, whatever the wake word.
func TestFastRoutesAfterAnyWakeWord(t *testing.T) {
	for _, raw := range []string{"Яндекс, сколько времени?", "Ясмина, который час?", "Алиса, сколько времени"} {
		if !asksTime(cleanTranscript(raw).Text) {
			t.Errorf("%q missed the time route", raw)
		}
	}
	// The model gets the utterance without the address.
	if got := cleanTranscript("Яндекс, какая погода?").Text; got != "какая погода?" {
		t.Errorf("weather after «Яндекс»: %q, want «какая погода?»", got)
	}
}

// A spotter turn without the name in the speech is a false trigger; real Midi texts from 2026-11-28.
func TestWakeConfirmed(t *testing.T) {
	cases := []struct {
		start, raw string
		want       bool
	}{
		{"wake", "Алиса, погода.", true},
		{"wake", "Яндекс, сколько времени?", true},
		{"wake", "Элиса, включи свет", true},
		{"wake", "Лиса, стоп", true},
		{"wake", "Ой, Алиса, громче", true},
		{"wake", "Alice, stop.", true},
		{"wake", "Алиса.", true},
		{"wake", "", true}, // empty is the empty route, not a false wake
		{"wake", "Я знаю, просто...", false},
		{"wake", "Я все время думаю, что это какой-то прыщ.", false},
		{"wake", "Сейчас меня вот лошадь пнует.", false},
		{"wake", "Посмотрим.", false},
		{"wake", "Лисабон — столица Португалии", false},
		{"followup", "Да, включи", true},
		{"button", "Какая погода?", true},
		{"hub", "Посмотрим.", true},
	}
	for _, c := range cases {
		if got := wakeConfirmed(turnInput{start: c.start}, cleanTranscript(c.raw)); got != c.want {
			t.Errorf("wakeConfirmed(%s, %q) = %v, want %v", c.start, c.raw, got, c.want)
		}
	}
}

// A wake while the agent waited for a reply: a plausible reply counts without the name, noise and
// a lone word do not (issue #6).
func TestWakeConfirmedInFollowup(t *testing.T) {
	reply := "Когда ты говоришь временно, дисплей может отображаться другое время."
	cases := []struct {
		raw      string
		noSpeech bool
		want     bool
	}{
		{reply, false, true},
		{reply, true, false}, // the station heard no speech: the text is whisper's guess
		{"Посмотрим.", false, false},
		{"Продолжение следует.", false, true}, // a hallucination is empty: the silent empty route
		{"Алиса, добавь жалобу", false, true},
	}
	for _, c := range cases {
		in := turnInput{start: startWake, inFollowup: true, noSpeech: c.noSpeech}
		if got := wakeConfirmed(in, cleanTranscript(c.raw)); got != c.want {
			t.Errorf("in follow-up (noSpeech %v) %q = %v, want %v", c.noSpeech, c.raw, got, c.want)
		}
	}
	if wakeConfirmed(turnInput{start: startWake}, cleanTranscript(reply)) {
		t.Fatal("outside a follow-up the same text is a false wake")
	}
}

// Credits whisper hears in noise are not an utterance.
func TestHallucinationsAreEmpty(t *testing.T) {
	for _, raw := range []string{
		"Субтитры создавал DimaTorzok",
		"Продолжение следует.",
		"Продолжение следует...",
		"Редактор субтитров А.Синецкая Корректор А.Егорова",
		"Спасибо за просмотр!",
		"Алиса, продолжение следует.",
		"Музыка",
		"[Аплодисменты]",
	} {
		if got := cleanTranscript(raw); got.Text != "" {
			t.Errorf("%q → %q, want empty", raw, got.Text)
		}
	}
	// Similar but real requests stay.
	for _, raw := range []string{"Алиса, включи музыку погромче", "Спасибо, Алиса", "Музыка погромче", "Смех да и только"} {
		if got := cleanTranscript(raw); got.Text == "" {
			t.Errorf("%q became empty", raw)
		}
	}
}
