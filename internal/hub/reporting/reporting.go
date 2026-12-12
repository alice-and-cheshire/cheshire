// Package reporting turns complaints into GitHub issues of the Cheshire project: a person says
// «Алиса, запиши жалобу: ты не включила лампу в ванной» (the report_problem tool,
// internal/hub/hubtools), or an admin presses «Сообщить о проблеме» on a turn page. The hub then
//
//  1. gathers context: the complaint, the last turns of that station from the turn journal (what
//     was heard, the route, tool calls with their errors, the answer, latencies), the hub version,
//     the station's firmware and platform, the model names and the station's WARN/ERROR lines
//     around those turns; turns marked private (personal memory) are left out entirely;
//  2. strips personal data with internal/redact, with a dictionary of this home's people, users,
//     stations, rooms and Home Assistant entities;
//  3. lets the configured model write the issue in English (collect.go, writer.go); without a
//     model, or when it fails, a template does;
//  4. scrubs the result once more and either keeps it as a draft for an admin
//     (CHESHIRE_ISSUES_REVIEW=true) or posts it at once (internal/github).
//
// Only the scrubbed text is stored (internal/reports, table reports). A voice turn does not wait:
// the report is built in the background after the turn has been written to the journal.
package reporting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
	"github.com/alice-and-cheshire/cheshire/internal/github"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/inventory"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"go.opentelemetry.io/otel/metric"
	"google.golang.org/adk/v2/model"
)

// Ports the service reads the home through. Each is optional: a missing one only makes the context
// or the dictionary poorer.
type (
	// StationList — the station registry (stations.Registry).
	StationList interface{ List() []*stations.Station }
	// PeopleList — people with voice profiles (people.Voices).
	PeopleList interface{ List() []people.VoiceSummary }
	// UserList — the UI's users (the store).
	UserList interface {
		ListUsers(ctx context.Context) ([]accounts.Account, error)
	}
	// DeviceNames — what Home Assistant calls things (inventory.Inventory).
	DeviceNames interface{ Vocabulary() inventory.Vocabulary }
	// TurnStation — the station of a running turn (hub.TurnRouter).
	TurnStation interface {
		TurnStation(ctx context.Context) *stations.Station
	}
	// HubReader — the hub's read model (uiapi.ReadModel): the turn journal, station logs and the
	// overview with versions. It exists only after the hub is built: Attach.
	HubReader interface {
		Overview() uiapi.Overview
		Turns() (turnlog.Store, uiapi.TurnMemory)
		Logs(limit int, deviceID string, minError bool) []uiapi.LogLine
	}
	// currentSettings — a source that can give the settings as they are now, not at start.
	currentSettings interface {
		CurrentSettings(ctx context.Context) (settings.Source, error)
	}
)

// Deps — what the service is built from.
type Deps struct {
	Log   *slog.Logger
	Store reports.Store
	// Settings — the GitHub keys; read at every report (CurrentSettings when the source has it), so a
	// token saved in the UI works without a restart.
	Settings settings.Source
	// LLM — the model that writes the issue; nil means the template.
	LLM      model.LLM
	Stations StationList
	Users    UserList
	Devices  DeviceNames
	Turn     TurnStation
	// TTS — the synthesis provider and model or voice, for the context ("stream qwen3-tts").
	TTS string
	// Meter — the hub's meter (telemetry.Metrics.Meter); nil means no metrics.
	Meter metric.Meter
	// GitHubURL — the API base (tests); "" means api.github.com.
	GitHubURL string
	// UserAgent — "cheshire-hub/<version>".
	UserAgent string
}

// Timings of the voice path; variables so tests can shorten them.
var (
	// settleWait — how long a voice report waits for its own turn to reach the journal (the turn
	// ends after the answer has been spoken); settlePoll — how often it looks.
	settleWait = 90 * time.Second
	settlePoll = 2 * time.Second
)

const (
	// contextTurns — how many turns of the station go into a report.
	contextTurns = 5
	// voicePerHour — voice reports per hour for the whole hub: a game of «пожалуйся» must not
	// flood the project's issues.
	voicePerHour = 6
	buildTimeout = 3 * time.Minute
)

// ErrTooMany — the hourly limit of voice reports is reached. The model reads it.
var ErrTooMany = errors.New("слишком много жалоб за час, попробуйте позже")

// Service builds, keeps and sends reports.
type Service struct {
	d   Deps
	log *slog.Logger
	tel *telemetry
	now func() time.Time

	mu     sync.Mutex
	hub    HubReader
	people PeopleList
	recent []time.Time // voice reports of the last hour
	sendMu sync.Mutex  // one delivery at a time: a double click must not open two issues
	wg     sync.WaitGroup
}

// New — the service over d.
func New(d Deps) *Service {
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d, log: log, tel: newTelemetry(d.Meter), now: time.Now}
}

// Attach gives the service the hub's read model and its people once the hub exists (both are built
// inside it).
func (s *Service) Attach(h HubReader, p PeopleList) {
	s.mu.Lock()
	s.hub, s.people = h, p
	s.mu.Unlock()
}

func (s *Service) reader() HubReader {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hub
}

// Wait waits for the reports being built in the background (tests, shutdown).
func (s *Service) Wait() { s.wg.Wait() }

// config — the GitHub settings as they are now.
type config struct {
	token  string
	repo   string
	labels []string
	review bool
}

func (c config) configured() bool { return c.token != "" }

func (s *Service) config(ctx context.Context) config {
	src := s.d.Settings
	if cur, ok := src.(currentSettings); ok {
		if now, err := cur.CurrentSettings(ctx); err == nil {
			src = now
		}
	}
	if src == nil {
		return config{repo: settings.DefaultIssues}
	}
	c := config{
		token: strings.TrimSpace(settings.Raw(src, settings.GitHubToken)),
		repo:  settings.String(src, settings.IssuesRepo, settings.DefaultIssues),
	}
	for _, l := range strings.Split(settings.String(src, settings.IssuesLabels, "from-speaker"), ",") {
		if l = strings.TrimSpace(l); l != "" {
			c.labels = append(c.labels, l)
		}
	}
	c.review, _ = settings.Bool(src, settings.IssuesReview, false)
	return c
}

// Report — the report_problem tool (hubtools.Reports): accepts the complaint of ctx's turn and builds
// the report in the background.
func (s *Service) Report(ctx context.Context, complaint string) error {
	if s == nil {
		return hubtools.ErrReportsOff
	}
	if !s.config(ctx).configured() {
		s.count(ctx, reports.SourceVoice, "not_configured")
		return hubtools.ErrReportsOff
	}
	if !s.allowVoice() {
		s.count(ctx, reports.SourceVoice, "rate_limited")
		return ErrTooMany
	}
	var st *stations.Station
	if s.d.Turn != nil {
		st = s.d.Turn.TurnStation(ctx)
	}
	at := s.now()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
		defer cancel()
		s.voiceReport(bctx, complaint, st, at)
	}()
	return nil
}

func (s *Service) allowVoice() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.now().Add(-time.Hour)
	kept := s.recent[:0]
	for _, t := range s.recent {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	s.recent = kept
	if len(s.recent) >= voicePerHour {
		return false
	}
	s.recent = append(s.recent, s.now())
	return true
}

// voiceReport waits for the complaint's turn in the journal, then builds and files the report.
func (s *Service) voiceReport(ctx context.Context, complaint string, st *stations.Station, at time.Time) {
	in := input{source: reports.SourceVoice, complaint: complaint, at: at}
	if st != nil {
		in.deviceID, in.station = st.DeviceID, st.DisplayName()
	}
	in.turns = s.waitTurns(ctx, in.deviceID, at)
	if _, err := s.file(ctx, in); err != nil {
		s.log.Warn("problem report failed", "source", in.source, "err", err)
	}
}

// CreateFromTurn — «Сообщить о проблеме» on a turn page: a report about turn id and the turns of
// its station before it; comment is the admin's own words (may be empty). Built synchronously.
func (s *Service) CreateFromTurn(ctx context.Context, id, comment string) (reports.Report, error) {
	h := s.reader()
	if h == nil {
		return reports.Report{}, errors.New("журнал ходов недоступен")
	}
	store, _ := h.Turns()
	t, err := store.Get(ctx, id)
	if err != nil {
		return reports.Report{}, err
	}
	if t == nil {
		return reports.Report{}, reports.ErrNotFound
	}
	if t.Private {
		return reports.Report{}, ErrPrivate
	}
	in := input{source: reports.SourceUI, complaint: strings.TrimSpace(comment), at: t.At, deviceID: t.DeviceID,
		station: t.Station, turnID: t.ID}
	in.turns = s.turnsBefore(ctx, *t)
	return s.file(ctx, in)
}

// ErrPrivate — the turn was about a person's memory: it never leaves the hub.
var ErrPrivate = errors.New("личный разговор: жалобу из него не собрать")

// file builds the report, stores it and, without review, sends it.
func (s *Service) file(ctx context.Context, in input) (reports.Report, error) {
	cfg := s.config(ctx)
	rep, how := s.build(ctx, in)
	if err := s.d.Store.PutReport(ctx, rep); err != nil {
		s.count(ctx, in.source, "error")
		return reports.Report{}, err
	}
	s.log.Info("problem report built", "id", rep.ID, "source", in.source, "station", in.station, "turns", len(in.turns),
		"writer", how)
	if cfg.review || !cfg.configured() {
		s.count(ctx, in.source, string(reports.Draft))
		return rep, nil
	}
	return s.deliver(ctx, rep, cfg)
}

// Send — «Отправить в GitHub» for a draft or a failed report.
func (s *Service) Send(ctx context.Context, id string) (reports.Report, error) {
	rep, err := s.d.Store.GetReport(ctx, id)
	if err != nil {
		return reports.Report{}, err
	}
	if !rep.Status.Editable() {
		return rep, fmt.Errorf("жалоба уже %s", statusWord[rep.Status])
	}
	cfg := s.config(ctx)
	if !cfg.configured() {
		return rep, hubtools.ErrReportsOff
	}
	return s.deliver(ctx, rep, cfg)
}

var statusWord = map[reports.Status]string{reports.Sent: "отправлена", reports.Discarded: "отклонена"}

// deliver opens the issue; the report becomes sent or failed either way.
func (s *Service) deliver(ctx context.Context, rep reports.Report, cfg config) (reports.Report, error) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	// Last pass: an admin's edits and anything else go out only through the scrubber.
	scrub := s.scrubber(ctx, input{}).Scrub
	gh := &github.Client{BaseURL: s.d.GitHubURL, Token: cfg.token, UserAgent: s.d.UserAgent}
	created, err := gh.CreateIssue(ctx, cfg.repo, github.Issue{Title: scrub(rep.Title), Body: scrub(rep.Body), Labels: cfg.labels})
	rep.UpdatedAt = s.now()
	if err != nil {
		rep.Status, rep.Error = reports.Failed, err.Error()
		s.log.Warn("problem report not delivered", "id", rep.ID, "repo", cfg.repo, "err", err)
	} else {
		rep.Status, rep.Error, rep.IssueURL = reports.Sent, "", created.URL
		s.log.Info("problem report sent", "id", rep.ID, "issue", created.URL, "labels_dropped", created.LabelsDropped)
	}
	s.count(ctx, rep.Source, string(rep.Status))
	if perr := s.d.Store.PutReport(ctx, rep); perr != nil {
		return rep, perr
	}
	return rep, err
}

// Save — an admin's edit of a draft's title and body.
func (s *Service) Save(ctx context.Context, id, title, body string) (reports.Report, error) {
	rep, err := s.d.Store.GetReport(ctx, id)
	if err != nil {
		return reports.Report{}, err
	}
	if !rep.Status.Editable() {
		return rep, fmt.Errorf("жалоба уже %s", statusWord[rep.Status])
	}
	if title = strings.TrimSpace(title); title == "" {
		return rep, errors.New("нужен заголовок")
	}
	rep.Title, rep.Body, rep.UpdatedAt = clip(title, maxTitle), body, s.now()
	return rep, s.d.Store.PutReport(ctx, rep)
}

// Discard — «Отклонить»: the report stays in the list but is never sent.
func (s *Service) Discard(ctx context.Context, id string) (reports.Report, error) {
	rep, err := s.d.Store.GetReport(ctx, id)
	if err != nil {
		return reports.Report{}, err
	}
	if !rep.Status.Editable() {
		return rep, fmt.Errorf("жалоба уже %s", statusWord[rep.Status])
	}
	rep.Status, rep.UpdatedAt = reports.Discarded, s.now()
	return rep, s.d.Store.PutReport(ctx, rep)
}

// count records the outcome of a report.
func (s *Service) count(ctx context.Context, source, outcome string) {
	if s != nil {
		s.tel.count(ctx, source, outcome)
	}
}
