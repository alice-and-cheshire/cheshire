package reporting

// collect.go: what a report is made of: the turns of the station, its log lines, the versions,
// and the dictionary of this home's words the scrubber takes out.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/redact"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// input — a report before it is built: the raw complaint and turns. It never leaves this package
// unscrubbed and is never stored.
type input struct {
	source    string
	complaint string
	at        time.Time
	deviceID  string
	station   string
	turnID    string
	// turns — the station's turns, oldest first, private ones already left out.
	turns []turnlog.Turn
}

// waitTurns waits until the complaint's own turn (the one that called report_problem) is in the
// journal, then returns it with the turns before it. Without it after settleWait, the latest turns.
func (s *Service) waitTurns(ctx context.Context, deviceID string, at time.Time) []turnlog.Turn {
	h := s.reader()
	if h == nil || deviceID == "" {
		return nil
	}
	store, _ := h.Turns()
	deadline := s.now().Add(settleWait)
	for {
		list, err := store.List(ctx, turnlog.Query{DeviceID: deviceID, Limit: contextTurns * 2})
		if err == nil {
			for _, t := range list {
				if !t.At.Before(at.Add(-2*time.Minute)) && calls(t, hubtools.ReportTool) {
					return s.turnsBefore(ctx, t)
				}
			}
		}
		if !s.now().Before(deadline) {
			return publicTurns(list, contextTurns)
		}
		select {
		case <-ctx.Done():
			return publicTurns(list, contextTurns)
		case <-time.After(settlePoll):
		}
	}
}

func calls(t turnlog.Turn, tool string) bool {
	return slices.ContainsFunc(t.Tools, func(c turnlog.ToolCall) bool { return c.Name == tool })
}

// turnsBefore — turn t and the turns of its station before it, oldest first, without private ones.
func (s *Service) turnsBefore(ctx context.Context, t turnlog.Turn) []turnlog.Turn {
	h := s.reader()
	if h == nil {
		return publicTurns([]turnlog.Turn{t}, 1)
	}
	store, _ := h.Turns()
	list, err := store.List(ctx, turnlog.Query{DeviceID: t.DeviceID, Before: t.At, Limit: contextTurns * 2})
	if err != nil {
		list = nil
	}
	return publicTurns(append([]turnlog.Turn{t}, list...), contextTurns)
}

// publicTurns — up to n of newest-first turns without private ones, oldest first. A private turn
// (personal memory) is left out whole: not even its route goes into a report.
func publicTurns(newestFirst []turnlog.Turn, n int) []turnlog.Turn {
	var out []turnlog.Turn
	for _, t := range newestFirst {
		if t.Private {
			continue
		}
		if len(out) == n {
			break
		}
		out = append(out, t)
	}
	slices.Reverse(out)
	return out
}

// scrubber — a scrubber with everything this home calls by name, plus the names in the turns of in.
func (s *Service) scrubber(ctx context.Context, in input) *redact.Scrubber {
	var d redact.Dictionary
	add := func(kind string, words ...string) {
		var ws []string
		for _, w := range words {
			if w = strings.TrimSpace(w); w != "" {
				ws = append(ws, w)
			}
		}
		if len(ws) > 0 {
			d.Groups = append(d.Groups, redact.Group{Kind: kind, Words: ws})
		}
	}
	s.mu.Lock()
	ppl := s.people
	s.mu.Unlock()
	if ppl != nil {
		for _, p := range ppl.List() {
			add(redact.KindPerson, p.Name)
		}
	}
	if s.d.Users != nil {
		if users, err := s.d.Users.ListUsers(ctx); err == nil {
			for _, u := range users {
				add(redact.KindPerson, u.DisplayName, u.Username)
			}
		}
	}
	if s.d.Stations != nil {
		for _, st := range s.d.Stations.List() {
			add(redact.KindStation, st.Name, st.DeviceID)
			add(redact.KindRoom, st.Room)
		}
	}
	if s.d.Devices != nil {
		v := s.d.Devices.Vocabulary()
		for _, a := range v.Areas {
			add(redact.KindRoom, a)
		}
		for _, e := range v.Entities {
			d.Groups = append(d.Groups, redact.Group{Kind: redact.KindEntity, EntityID: e.ID, Words: e.Names})
		}
		// The home's coordinates in any spelling: the agent knows them for «ближайший» questions
		// and may have put them into a search.
		if v.Home != nil {
			d.Points = append(d.Points, redact.Point{Lat: v.Home.Lat, Lon: v.Home.Lon})
		}
	}
	add(redact.KindStation, in.station, in.deviceID)
	for _, t := range in.turns {
		add(redact.KindPerson, t.Speaker)
		add(redact.KindStation, t.Station, t.DeviceID)
		add(redact.KindRoom, t.Room)
	}
	d.Keep = s.keepWords(in)
	return redact.New(d)
}

// keepWords — versions and model names: the scrubber would take some of them for keys.
func (s *Service) keepWords(in input) []string {
	var keep []string
	if h := s.reader(); h != nil {
		hub := h.Overview().Hub
		keep = append(keep, hub.Version, hub.BundleVersion, hub.LLMModel, hub.STTModel)
	}
	for _, t := range in.turns {
		keep = append(keep, t.Firmware, t.Model, t.STTModel)
	}
	return append(keep, strings.TrimSpace(s.d.TTS))
}

// facts — the versions and providers of the hub and the station: names only, never an address or a key.
type facts struct {
	hub, llm, stt, tts string
	platform, firmware string
}

func (s *Service) factsOf(in input) facts {
	f := facts{tts: strings.TrimSpace(s.d.TTS)}
	h := s.reader()
	if h == nil {
		return f
	}
	o := h.Overview()
	f.hub = o.Hub.Version
	f.llm = strings.TrimSpace(o.Hub.LLMModel + " " + effort(o.Hub.LLMEffort))
	f.stt = o.Hub.STTModel
	for _, st := range o.Stations {
		if st.DeviceID == in.deviceID {
			f.platform, f.firmware = st.Platform, st.Firmware
		}
	}
	return f
}

func effort(e string) string {
	if e == "" {
		return ""
	}
	return "(effort " + e + ")"
}

// logLines — the station's WARN/ERROR lines from a minute before its first turn to a minute after
// the report, oldest first, at most maxLogLines.
func (s *Service) logLines(in input) []uiapi.LogLine {
	h := s.reader()
	if h == nil || in.deviceID == "" {
		return nil
	}
	from := in.at.Add(-10 * time.Minute)
	if len(in.turns) > 0 {
		from = in.turns[0].At.Add(-time.Minute)
	}
	to := in.at.Add(time.Minute)
	var out []uiapi.LogLine
	for _, l := range h.Logs(uiapi.LogsKeep, in.deviceID, false) {
		if !l.At.Before(from) && !l.At.After(to) {
			out = append(out, l)
		}
	}
	slices.Reverse(out)
	if len(out) > maxLogLines {
		out = out[len(out)-maxLogLines:]
	}
	return out
}

const (
	maxLogLines = 20
	maxToolText = 400
)

// render — the context of a report as plain text, before scrubbing. Times are relative to the
// report: a clock time says more about a home than the developer needs.
func render(in input, f facts, logs []uiapi.LogLine) string {
	var b strings.Builder
	rel := func(t time.Time) string {
		d := in.at.Sub(t).Round(time.Second)
		if d < 0 {
			return "+" + (-d).String()
		}
		return "-" + d.String()
	}
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("Source: %s", map[string]string{"voice": "a voice complaint", "ui": "an admin, from a turn in the web UI"}[in.source])
	line("Hub: %s; LLM: %s; STT: %s; TTS: %s", orUnknown(f.hub), orUnknown(f.llm), orUnknown(f.stt), orUnknown(f.tts))
	line("Station: %s, platform %s, firmware %s", orUnknown(in.station), orUnknown(f.platform), orUnknown(f.firmware))
	line("")
	if len(in.turns) == 0 {
		line("No turns of this station were found in the journal.")
	} else {
		line("Turns of this station, oldest first (time relative to the report):")
	}
	for i, t := range in.turns {
		renderTurn(&b, i+1, t, rel(t.At))
	}
	if len(logs) > 0 {
		line("")
		line("Station WARN/ERROR log lines around these turns:")
		for _, l := range logs {
			line("  %s %s %s: %s", rel(l.At), l.Level, l.Process, turnlog.Truncate(l.Text, maxToolText))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderTurn(b *strings.Builder, n int, t turnlog.Turn, at string) {
	line := func(format string, args ...any) { fmt.Fprintf(b, format+"\n", args...) }
	line("[%d] %s start=%s route=%s outcome=%s%s total=%.0fms (stt %.0f, agent %.0f, first audio %.0f)",
		n, at, orUnknown(t.Start), t.Route, t.Outcome, ifSet(" cancel="+t.CancelReason, t.CancelReason),
		t.Timing.TotalMS, t.Timing.STTMS, t.Timing.AgentMS, t.Timing.FirstAudioMS)
	if t.Model != "" {
		line("    model: %s", t.Model)
	}
	if t.Text != "" {
		line("    heard: «%s»", t.Text)
	}
	if t.STTText != "" && t.STTText != t.Text {
		line("    raw STT: «%s»", t.STTText)
	}
	for _, c := range t.Tools {
		args := ""
		if len(c.Args) > 0 {
			args = " args=" + turnlog.Truncate(string(c.Args), maxToolText)
		}
		line("    tool %s %.0fms%s", c.Name, c.MS, args)
		if c.Error != "" {
			line("      error: %s", turnlog.Truncate(c.Error, maxToolText))
		} else if c.Result != "" {
			line("      result: %s", turnlog.Truncate(c.Result, maxToolText))
		}
	}
	if t.Answer != "" {
		line("    answer: «%s»", t.Answer)
	}
	if t.Error != "" {
		line("    error: %s", t.Error)
	}
	if t.Fallback != "" {
		line("    synthesis failed, played: %s", t.Fallback)
	}
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return s
}

func ifSet(s, v string) string {
	if v == "" {
		return ""
	}
	return s
}
