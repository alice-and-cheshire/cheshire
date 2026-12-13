package reporting

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// personal — what must never leave the home in this fixture: names (in their case forms), rooms,
// station and device names, entity ids, the address and e-mail, the private turn's text.
var personal = []string{"маш", "петр", "пётр", "иванов", "анн", "ванн", "кухон", "кухн", "7f3a", "bathroom", "192.168",
	"homeassistant.local", "example.ru", "диабет", "gh-token"}

func clean(t *testing.T, what, text string) {
	t.Helper()
	low := strings.ToLower(text)
	for _, p := range personal {
		if strings.Contains(low, p) {
			t.Errorf("%s leaks %q:\n%s", what, p, text)
		}
	}
}

// The voice path: the tool returns at once, the report waits for its turn in the journal, the model
// sees only scrubbed text, its leaky answer is scrubbed again, and the issue is posted.
func TestVoiceReportPostedAtOnce(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Report(context.Background(), "ты не включила лампу в ванной, Маша ждала"); err != nil {
		t.Fatal(err)
	}
	f.addTurns() // the turn reaches the journal after the tool returned
	f.svc.Wait()

	rep := f.store.only(t)
	if rep.Status != reports.Sent || !strings.HasPrefix(rep.IssueURL, "https://github.com/alice-and-cheshire/cheshire/issues/") ||
		rep.Source != reports.SourceVoice || rep.Station != "Кухонная колонка" {
		t.Fatalf("%+v", rep)
	}
	sent := f.gh.sent()
	if len(sent) != 1 || len(sent[0].Labels) != 1 || sent[0].Labels[0] != "from-speaker" {
		t.Fatalf("sent %+v", sent)
	}
	issue := sent[0]
	clean(t, "title", issue.Title)
	clean(t, "body", issue.Body)
	clean(t, "stored complaint", rep.Complaint)
	clean(t, "stored body", rep.Body)
	for _, p := range f.llm.prompts {
		clean(t, "the model's prompt", p)
	}
	for _, want := range []string{"## What happened", "## Expected", "## Possible cause", "Technical context", "home_control",
		"report_problem", "light.entity-1", "room-1", "station-1", "claude-haiku-5-5", "20261212-1", "yandexmidi", "<ip>"} {
		if !strings.Contains(issue.Body, want) {
			t.Errorf("body has no %q:\n%s", want, issue.Body)
		}
	}
	// The other station's turn and the private one are not in the context.
	if strings.Contains(issue.Body, "другая колонка") || strings.Count(issue.Body, "[") < 2 {
		t.Errorf("context:\n%s", issue.Body)
	}
	if len([]rune(issue.Title)) > maxTitle {
		t.Errorf("title too long: %q", issue.Title)
	}
}

func TestNotConfigured(t *testing.T) {
	f := newFixture(t)
	delete(f.src, settings.GitHubToken)
	if err := f.svc.Report(context.Background(), "x"); !errors.Is(err, hubtools.ErrReportsOff) {
		t.Fatalf("%v", err)
	}
	var none *Service
	if err := none.Report(context.Background(), "x"); !errors.Is(err, hubtools.ErrReportsOff) {
		t.Fatalf("nil: %v", err)
	}
	f.svc.Wait()
	if list, _ := f.store.ListReports(context.Background(), 0); len(list) != 0 {
		t.Fatalf("stored %+v", list)
	}
}

// With review the report waits as a draft; an admin edits and sends it, once.
func TestReviewDraftEditSend(t *testing.T) {
	f := newFixture(t)
	f.src[settings.IssuesReview] = "true"
	f.src[settings.IssuesLabels] = " bug , from-speaker,"
	f.addTurns()
	ctx := context.Background()
	if err := f.svc.Report(ctx, "ты не включила лампу"); err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	rep := f.store.only(t)
	if rep.Status != reports.Draft || len(f.gh.sent()) != 0 {
		t.Fatalf("%+v", rep)
	}
	if _, err := f.svc.Save(ctx, rep.ID, " ", "b"); err == nil {
		t.Fatal("empty title saved")
	}
	// An admin's edit goes out through the scrubber too.
	rep, err := f.svc.Save(ctx, rep.ID, "Lamp not turned on for Маша", "Body with 10.0.0.7")
	if err != nil {
		t.Fatal(err)
	}
	rep, err = f.svc.Send(ctx, rep.ID)
	if err != nil || rep.Status != reports.Sent {
		t.Fatalf("%+v %v", rep, err)
	}
	sent := f.gh.sent()
	if len(sent) != 1 || strings.Contains(sent[0].Title, "Маша") || strings.Contains(sent[0].Body, "10.0.0.7") ||
		strings.Join(sent[0].Labels, ",") != "bug,from-speaker" {
		t.Fatalf("%+v", sent)
	}
	if _, err := f.svc.Send(ctx, rep.ID); err == nil || len(f.gh.sent()) != 1 {
		t.Fatalf("sent twice: %v", err)
	}
	if _, err := f.svc.Save(ctx, rep.ID, "t", "b"); err == nil {
		t.Fatal("a sent report edited")
	}
	if _, err := f.svc.Discard(ctx, rep.ID); err == nil {
		t.Fatal("a sent report discarded")
	}
}

// A failed delivery is kept as failed with the reason, and an admin can send it again.
func TestDeliveryFailsThenRetried(t *testing.T) {
	f := newFixture(t)
	f.gh.status = 401
	f.addTurns()
	ctx := context.Background()
	if err := f.svc.Report(ctx, "не работает"); err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	rep := f.store.only(t)
	if rep.Status != reports.Failed || !strings.Contains(rep.Error, "401") || strings.Contains(rep.Error, "gh-token") {
		t.Fatalf("%+v", rep)
	}
	delete(f.src, settings.GitHubToken)
	if _, err := f.svc.Send(ctx, rep.ID); !errors.Is(err, hubtools.ErrReportsOff) {
		t.Fatalf("without a token: %v", err)
	}
	f.src[settings.GitHubToken] = "gh-token"
	f.gh.status = 0
	rep, err := f.svc.Send(ctx, rep.ID)
	if err != nil || rep.Status != reports.Sent || rep.Error != "" {
		t.Fatalf("%+v %v", rep, err)
	}
}

// Without a model, or when it fails or talks nonsense, the template writes the issue.
func TestTemplateFallback(t *testing.T) {
	for name, setup := range map[string]func(f *fixture){
		"error":    func(f *fixture) { f.llm.err = errBoom },
		"nonsense": func(f *fixture) { f.llm.answer = "I cannot do that." },
		"bad json": func(f *fixture) { f.llm.answer = `{"title": 5}` },
		"no title": func(f *fixture) { f.llm.answer = `{"title": " ", "what_happened": "x"}` },
		"no model": func(f *fixture) { f.svc.d.LLM = nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setup(f)
			f.addTurns()
			if err := f.svc.Report(context.Background(), "ты не включила лампу в ванной, Маша ждала"); err != nil {
				t.Fatal(err)
			}
			f.svc.Wait()
			rep := f.store.only(t)
			if rep.Status != reports.Sent || !strings.HasPrefix(rep.Title, "Complaint: ты не включила light.entity-1") {
				t.Fatalf("%+v", rep)
			}
			clean(t, "template body", rep.Body)
			clean(t, "template title", rep.Title)
		})
	}
}

// The voice report does not wait forever for its turn: after settleWait it takes the latest ones.
func TestVoiceWithoutItsTurn(t *testing.T) {
	f := newFixture(t)
	settleWait = 50 * time.Millisecond
	f.addTurns()
	// The complaint's turn never arrives (a hub without a journal database would still have the ring).
	f.hub.turns = turnlog.NewMemory()
	f.hub.turns.Add(turnlog.Turn{ID: "T1", At: f.at.Add(-time.Minute), DeviceID: "STATION-7F3A", Text: "включи свет",
		Route: "llm", Outcome: "ok"}, nil)
	if err := f.svc.Report(context.Background(), "не слышит"); err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	if rep := f.store.only(t); rep.Status != reports.Sent || !strings.Contains(rep.Body, "включи свет") {
		t.Fatalf("%+v", rep)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFixture(t)
	f.src[settings.IssuesReview] = "true"
	f.svc.Attach(nil, nil) // no journal: reports are built from the complaint alone
	ctx := context.Background()
	for i := range voicePerHour {
		if err := f.svc.Report(ctx, "жалоба"); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if err := f.svc.Report(ctx, "жалоба"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("limit: %v", err)
	}
	f.svc.now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	if err := f.svc.Report(ctx, "жалоба"); err != nil {
		t.Fatalf("after an hour: %v", err)
	}
	f.svc.Wait()
	if list, _ := f.store.ListReports(ctx, 0); len(list) != voicePerHour+1 {
		t.Fatalf("%d reports", len(list))
	}
}

func TestCreateFromTurn(t *testing.T) {
	f := newFixture(t)
	f.addTurns()
	ctx := context.Background()
	if _, err := f.svc.CreateFromTurn(ctx, "T2", ""); !errors.Is(err, ErrPrivate) {
		t.Fatalf("private: %v", err)
	}
	if _, err := f.svc.CreateFromTurn(ctx, "nope", ""); !errors.Is(err, reports.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	rep, err := f.svc.CreateFromTurn(ctx, "T1", "")
	if err != nil || rep.Status != reports.Sent || rep.Source != reports.SourceUI || rep.TurnID != "T1" {
		t.Fatalf("%+v %v", rep, err)
	}
	if p := f.llm.prompts[len(f.llm.prompts)-1]; !strings.Contains(p, "an admin flagged") || strings.Contains(p, "запиши жалобу") {
		t.Fatalf("prompt: %s", p)
	}
	f.svc.Attach(nil, nil)
	if _, err := f.svc.CreateFromTurn(ctx, "T1", ""); err == nil {
		t.Fatal("without a journal")
	}
}

// A report that cannot be stored is not sent either.
func TestStoreFailure(t *testing.T) {
	f := newFixture(t)
	f.store.fail = errBoom
	f.addTurns()
	if _, err := f.svc.CreateFromTurn(context.Background(), "T1", "x"); !errors.Is(err, errBoom) {
		t.Fatalf("%v", err)
	}
	if len(f.gh.sent()) != 0 {
		t.Fatal("sent without storing")
	}
}

func TestLogLinesInContext(t *testing.T) {
	f := newFixture(t)
	f.addTurns()
	f.hub.logs = []uiapi.LogLine{
		{At: f.at.Add(-30 * time.Second), Level: "ERROR", Process: "audiod", Text: "wifi lost, gateway 192.168.1.1"},
		{At: f.at.Add(-time.Hour), Level: "WARN", Process: "cheshired", Text: "too old"},
	}
	rep, err := f.svc.CreateFromTurn(context.Background(), "T3", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rep.Body, "ERROR audiod: wifi lost, gateway <ip>") || strings.Contains(rep.Body, "too old") {
		t.Fatalf("logs:\n%s", rep.Body)
	}
}

func TestClip(t *testing.T) {
	if got := clip("  short  title ", 80); got != "short title" {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("слово ", 30)
	if got := clip(long, 80); len([]rune(got)) > 80 || !strings.HasSuffix(got, "…") {
		t.Fatalf("%q", got)
	}
}

// A model that escapes newlines twice inside the JSON string gets its list back (issue #1: the
// Context bullets were joined by a literal \n).
func TestParseIssueUnescapesNewlines(t *testing.T) {
	answer := `{"title":"T","what_happened":"W","expected":"E","context":"- Station: station-1\\n- Turn [5]: ok\\n- Tool report_problem took 1ms","possible_cause":""}`
	got, err := parseIssue(answer)
	if err != nil {
		t.Fatal(err)
	}
	if got.Context != "- Station: station-1\n- Turn [5]: ok\n- Tool report_problem took 1ms" {
		t.Fatalf("%q", got.Context)
	}
	if b := body(got, "tech", reports.SourceVoice); !strings.Contains(b, "## Context\n\n- Station: station-1\n- Turn [5]: ok\n") {
		t.Fatalf("body:\n%s", b)
	}
}

// The home's coordinates from zone.home are in the scrubber's dictionary (issue #5): the agent may
// have searched with them.
func TestScrubberKnowsHome(t *testing.T) {
	svc := New(Deps{Devices: devices{Home: &hass.Place{Lat: 52.520008, Lon: 13.404954}}})
	out := svc.scrubber(context.Background(), input{}).Scrub(`web_search {"query":"открытый магазин рядом 52.52 13.40"}`)
	if strings.Contains(out, "52.5") || strings.Contains(out, "13.4") || !strings.Contains(out, "<coordinate>") {
		t.Fatalf("%q", out)
	}
}
