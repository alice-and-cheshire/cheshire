package hubtools

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestToolsRegister(t *testing.T) {
	tools, err := Tools(Ports{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name())
	}
	want := []string{"announce", "do_not_disturb", "sleep_timer", "noise", "personal_memory", "report_problem"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools %v, want %v", names, want)
	}
}

// Without a port the tool answers the model with an error rather than crashing.
func TestNoHub(t *testing.T) {
	ctx := context.Background()
	for name, got := range map[string]string{
		"announce":        runIntercom(ctx, nil, intercomArgs{Where: []string{"всем"}, Text: "x"}).Error,
		"do_not_disturb":  runDND(ctx, nil, dndArgs{Action: "on"}).Error,
		"sleep_timer":     runSleep(ctx, nil, time.UTC, sleepArgs{Action: "status"}).Error,
		"noise":           runNoise(ctx, nil, noiseArgs{Color: "white"}).Error,
		"personal_memory": runMemory(ctx, nil, memoryArgs{Action: "list"}).Error,
		"report_problem":  runReport(ctx, nil, reportArgs{Complaint: "x"}).Error,
	} {
		if got != errNoHub.Error() {
			t.Errorf("%s without a hub: %q", name, got)
		}
	}
}

type fakeIntercom struct {
	places []string
	text   string
	res    IntercomResult
	err    error
}

func (f *fakeIntercom) Intercom(_ context.Context, places []string, text string) (IntercomResult, error) {
	f.places, f.text = places, text
	return f.res, f.err
}

func TestIntercom(t *testing.T) {
	ctx := context.Background()
	f := &fakeIntercom{res: IntercomResult{Spoken: []string{"Спальня"}, Offline: []string{"Кухня"}, Missing: []string{"гараж"}}}
	r := runIntercom(ctx, f, intercomArgs{Where: []string{"спальня", "кухня", "гараж"}, Text: "  Ужин готов. "})
	if !r.Ok || f.text != "Ужин готов." || !slices.Equal(r.Spoken, []string{"Спальня"}) || len(r.Offline) != 1 || len(r.Missing) != 1 {
		t.Fatalf("intercom: %+v, said %q", r, f.text)
	}
	if r := runIntercom(ctx, f, intercomArgs{Where: []string{"спальня"}, Text: " "}); r.Error == "" {
		t.Fatal("empty text")
	}
	if r := runIntercom(ctx, f, intercomArgs{Text: "x"}); r.Error == "" {
		t.Fatal("no places")
	}
	f.res = IntercomResult{DND: []string{"Спальня"}}
	if r := runIntercom(ctx, f, intercomArgs{Where: []string{"спальня"}, Text: "x"}); r.Ok || len(r.DND) != 1 {
		t.Fatalf("nobody heard: %+v", r)
	}
	f.err = errors.New("нет такого места")
	if r := runIntercom(ctx, f, intercomArgs{Where: []string{"x"}, Text: "x"}); r.Error != "нет такого места" {
		t.Fatalf("error: %+v", r)
	}
}

type fakeDND struct {
	place string
	on    bool
	err   error
}

func (f *fakeDND) SetDND(_ context.Context, place string, on bool) ([]string, error) {
	f.place, f.on = place, on
	return []string{"Кабинет"}, f.err
}

func (f *fakeDND) DNDStatus(_ context.Context, place string) (map[string]bool, error) {
	f.place = place
	return map[string]bool{"Кабинет": f.on}, f.err
}

func TestDND(t *testing.T) {
	ctx := context.Background()
	f := &fakeDND{}
	if r := runDND(ctx, f, dndArgs{Action: "on", Where: "кабинет"}); !r.Ok || !f.on || f.place != "кабинет" || r.Stations[0] != "Кабинет" {
		t.Fatalf("turn on: %+v %+v", r, f)
	}
	if r := runDND(ctx, f, dndArgs{Action: "status"}); !r.Ok || !r.State["Кабинет"] || f.place != "" {
		t.Fatalf("status: %+v", r)
	}
	if r := runDND(ctx, f, dndArgs{Action: "off"}); !r.Ok || f.on {
		t.Fatalf("turn off: %+v", r)
	}
	if r := runDND(ctx, f, dndArgs{Action: "toggle"}); r.Error == "" {
		t.Fatal("bad action")
	}
	f.err = errors.New("нет места")
	for _, a := range []string{"on", "status"} {
		if r := runDND(ctx, f, dndArgs{Action: a}); r.Error != "нет места" {
			t.Fatalf("%s with an error: %+v", a, r)
		}
	}
}

type fakeSleep struct {
	after []time.Duration
	at    time.Time
	err   error
}

func (f *fakeSleep) SleepTimer(_ context.Context, after time.Duration) (time.Time, error) {
	f.after = append(f.after, after)
	return f.at, f.err
}

func (f *fakeSleep) SleepTimerStatus(context.Context) time.Time { return f.at }

func TestSleep(t *testing.T) {
	ctx := context.Background()
	berlin := time.FixedZone("CET", 3600)
	f := &fakeSleep{at: time.Date(2026, 12, 5, 22, 45, 0, 0, time.UTC)}
	if r := runSleep(ctx, f, berlin, sleepArgs{Action: "set", Minutes: 30}); !r.Ok || r.At != "23:45" || f.after[0] != 30*time.Minute {
		t.Fatalf("set: %+v", r)
	}
	if r := runSleep(ctx, f, berlin, sleepArgs{Action: "status"}); !r.Ok || r.At != "23:45" {
		t.Fatalf("status: %+v", r)
	}
	if r := runSleep(ctx, f, berlin, sleepArgs{Action: "cancel"}); !r.Ok || f.after[1] != 0 {
		t.Fatalf("cancel: %+v", r)
	}
	for _, bad := range []sleepArgs{{Action: "set"}, {Action: "set", Minutes: 481}, {Action: "later"}} {
		if r := runSleep(ctx, f, berlin, bad); r.Error == "" {
			t.Fatalf("%+v accepted", bad)
		}
	}
	f.at = time.Time{}
	if r := runSleep(ctx, f, berlin, sleepArgs{Action: "status"}); !r.Ok || r.At != "" {
		t.Fatalf("no timer: %+v", r)
	}
	f.err = errors.New("станция хода неизвестна")
	for _, a := range []sleepArgs{{Action: "set", Minutes: 5}, {Action: "cancel"}} {
		if r := runSleep(ctx, f, berlin, a); r.Error != "станция хода неизвестна" {
			t.Fatalf("%+v with an error: %+v", a, r)
		}
	}
}

type fakeNoise struct {
	color string
	forAt time.Duration
	err   error
}

func (f *fakeNoise) Noise(_ context.Context, color string, forAt time.Duration) error {
	f.color, f.forAt = color, forAt
	return f.err
}

func TestNoise(t *testing.T) {
	ctx := context.Background()
	f := &fakeNoise{}
	if r := runNoise(ctx, f, noiseArgs{Color: "pink", Minutes: 45}); !r.Ok || f.color != "pink" || f.forAt != 45*time.Minute {
		t.Fatalf("pink: %+v %+v", r, f)
	}
	if r := runNoise(ctx, f, noiseArgs{Color: "stop"}); !r.Ok || f.color != "" {
		t.Fatalf("stop: %+v", f)
	}
	for _, bad := range []noiseArgs{{Color: "green"}, {Color: "white", Minutes: -1}, {Color: "white", Minutes: 601}} {
		if r := runNoise(ctx, f, bad); r.Error == "" {
			t.Fatalf("%+v accepted", bad)
		}
	}
	f.err = errors.New("шум не играет")
	if r := runNoise(ctx, f, noiseArgs{}); r.Error != "шум не играет" {
		t.Fatalf("error: %+v", r)
	}
}

type fakeMemory struct {
	facts []MemoryFact
	err   error
}

func (f *fakeMemory) Remember(_ context.Context, text string) (MemoryFact, error) {
	if f.err != nil {
		return MemoryFact{}, f.err
	}
	fact := MemoryFact{ID: "f1", Text: text}
	f.facts = append(f.facts, fact)
	return fact, nil
}

func (f *fakeMemory) Memories(context.Context) ([]MemoryFact, error) { return f.facts, f.err }

func (f *fakeMemory) Forget(_ context.Context, id string, all bool) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	n := len(f.facts)
	if !all {
		n = 0
		f.facts = slices.DeleteFunc(f.facts, func(x MemoryFact) bool {
			if x.ID == id {
				n++
			}
			return x.ID == id
		})
		return n, nil
	}
	f.facts = nil
	return n, nil
}

func TestMemory(t *testing.T) {
	ctx := context.Background()
	f := &fakeMemory{}
	if r := runMemory(ctx, f, memoryArgs{Action: "save", Text: "не ест мясо"}); !r.Ok || r.Id != "f1" {
		t.Fatalf("save: %+v", r)
	}
	if r := runMemory(ctx, f, memoryArgs{Action: "list"}); !r.Ok || r.Count != 1 || r.Facts[0].Text != "не ест мясо" {
		t.Fatalf("list: %+v", r)
	}
	if r := runMemory(ctx, f, memoryArgs{Action: "forget", Id: " "}); r.Error == "" {
		t.Fatal("forget without an id")
	}
	if r := runMemory(ctx, f, memoryArgs{Action: "forget", Id: "f1"}); !r.Ok || r.Forgotten != 1 {
		t.Fatalf("forget: %+v", r)
	}
	_, _ = f.Remember(ctx, "любит джаз")
	if r := runMemory(ctx, f, memoryArgs{Action: "forget_all"}); !r.Ok || r.Forgotten != 1 || len(f.facts) != 0 {
		t.Fatalf("forget everything: %+v", r)
	}
	if r := runMemory(ctx, f, memoryArgs{Action: "remember"}); r.Error == "" {
		t.Fatal("bad action")
	}
	f.err = ErrUnknownSpeaker
	for _, a := range []memoryArgs{{Action: "save", Text: "x"}, {Action: "list"}, {Action: "forget", Id: "f1"}, {Action: "forget_all"}} {
		if r := runMemory(ctx, f, a); r.Error != ErrUnknownSpeaker.Error() {
			t.Fatalf("%+v without a voice: %+v", a, r)
		}
	}
}

type fakeReports struct {
	got []string
	err error
}

func (f *fakeReports) Report(_ context.Context, complaint string) error {
	f.got = append(f.got, complaint)
	return f.err
}

func TestReport(t *testing.T) {
	ctx := context.Background()
	f := &fakeReports{}
	if r := runReport(ctx, f, reportArgs{Complaint: "  ты не включила лампу  "}); !r.Ok || r.Say != "Записала, отправлю разработчикам." ||
		!slices.Equal(f.got, []string{"ты не включила лампу"}) {
		t.Fatalf("%+v %v", r, f.got)
	}
	if r := runReport(ctx, f, reportArgs{Complaint: " "}); r.Ok || r.Error == "" || len(f.got) != 1 {
		t.Fatalf("empty: %+v", r)
	}
	f.err = ErrReportsOff
	if r := runReport(ctx, f, reportArgs{Complaint: "ты не слышишь"}); r.Ok || r.Error != "Отправка жалоб не настроена." {
		t.Fatalf("off: %+v", r)
	}
	f.err = errors.New("хранилище недоступно")
	if r := runReport(ctx, f, reportArgs{Complaint: "ты не слышишь"}); r.Ok || r.Error != "хранилище недоступно" {
		t.Fatalf("failed: %+v", r)
	}
}

// A complaint that only repeats the request is not filed: the model is told to ask (issues #1, #3).
func TestReportWithoutSubstance(t *testing.T) {
	ctx := context.Background()
	for _, c := range []string{
		"Пользователь просит записать жалобу, суть не уточнил",
		"Пользователь просит записать жалобу, суть не уточнила",
		"запиши жалобу",
		"Алиса, запиши жалобу.",
		"Хочу пожаловаться разработчикам",
		"Жалоба без подробностей",
		"Пользователь хочет оставить жалобу, не сказал, на что",
		"плохо",
		"User asks to file a complaint, did not specify",
	} {
		f := &fakeReports{}
		r := runReport(ctx, f, reportArgs{Complaint: c})
		if r.Ok || r.Ask != "Что записать?" || r.Error == "" || len(f.got) != 0 {
			t.Errorf("%q: %+v, filed %v", c, r, f.got)
		}
	}
	for _, c := range []string{
		"Скорость ветра нужно называть в метрах в секунду и говорить, насколько ветер сильный.",
		"Ассистент отправляет пустые жалобы, если пользователь ничего не сказал по существу, вместо того чтобы переспросить, в чём жалоба.",
		"Не знаешь, где я нахожусь, хотя раньше у тебя был адрес",
		"не слышишь",
		"ты не уточнила, какую лампу",
		"ты не включила лампу",
	} {
		f := &fakeReports{}
		if r := runReport(ctx, f, reportArgs{Complaint: c}); !r.Ok || len(f.got) != 1 {
			t.Errorf("%q: %+v", c, r)
		}
	}
}
