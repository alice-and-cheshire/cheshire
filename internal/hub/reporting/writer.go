package reporting

// writer.go: the issue itself. The model writes the prose from the scrubbed context; the template
// does when there is no model or it fails. Either way the scrubbed technical context is attached
// as is, so the facts never depend on the model, and the result is scrubbed again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/redact"
	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const (
	maxTitle     = 80
	writeTimeout = 90 * time.Second
	maxOutput    = 2048
)

// instruction — the system prompt of the issue writer.
const instruction = `You write GitHub issues for Cheshire, an open-source home voice assistant: a Go hub that serves smart
speakers in Russian (speech recognition, an LLM agent with tools, speech synthesis, Home Assistant).
A household member complained to the assistant, or an admin flagged a conversation. You get the
complaint and the technical context of the last conversation turns with that speaker.

The text is already anonymised: placeholders such as person-1, station-1, room-1, light.entity-1,
<ip>, <url>, <email>, <phone>, <address>, <secret> stand for personal data.

Rules:
- Write in English. Quote what people said in the original Russian, followed by a short English translation in brackets.
- Keep every placeholder exactly as it is and never guess what it stands for.
- Leave out anything personal even if you notice it: names, addresses, contacts, habits, health, schedules.
- Do not invent facts. Use only the complaint and the context; if something is not there, say it is unknown.
- Be specific and brief: a developer should see at once what went wrong and where to look.

Answer with one JSON object and nothing else (no Markdown fence):
{"title": "...", "what_happened": "...", "expected": "...", "context": "...", "possible_cause": "..."}
- title: at most 80 characters, says what failed ("Light in room-1 not turned on: home_control timed out").
- what_happened: what the person asked and what the assistant did, step by step.
- expected: what should have happened.
- context: the relevant turns, tool calls, errors, latencies and versions, as a short Markdown list.
- possible_cause: only when the context makes it evident, otherwise "".`

// issueText — what the model returns.
type issueText struct {
	Title         string `json:"title"`
	WhatHappened  string `json:"what_happened"`
	Expected      string `json:"expected"`
	Context       string `json:"context"`
	PossibleCause string `json:"possible_cause"`
}

// build makes the report: context, scrubbing, the model or the template, scrubbing again. how is
// "llm" or "template" (for the log and the span).
func (s *Service) build(ctx context.Context, in input) (rep reports.Report, how string) {
	ctx, span := otel.Tracer(TracerName).Start(ctx, "report.build")
	defer span.End()
	scrub := s.scrubber(ctx, in)
	tech := scrub.Scrub(render(in, s.factsOf(in), s.logLines(in)))
	complaint := scrub.Scrub(in.complaint)

	text, err := s.write(ctx, complaint, tech)
	how = "llm"
	if err != nil {
		how = "template"
		if !errors.Is(err, errNoModel) {
			s.log.Warn("problem report: the model did not write the issue, using the template", "err", err)
			span.SetStatus(codes.Error, "writer failed")
		}
		text = template(complaint, in)
	}
	text = scrubText(scrub, text)
	span.SetAttributes(attribute.String("cheshire.report.source", in.source), attribute.String("cheshire.report.writer", how),
		attribute.Int("cheshire.report.turns", len(in.turns)))

	now := s.now()
	status := reports.Draft
	return reports.Report{
		ID: turnlog.NewID(now), CreatedAt: now, UpdatedAt: now, Station: in.station, Source: in.source, TurnID: in.turnID,
		Status: status, Complaint: complaint, Title: clip(text.Title, maxTitle), Body: body(text, tech, in.source),
	}, how
}

var errNoModel = errors.New("no model")

// write asks the model for the issue.
func (s *Service) write(ctx context.Context, complaint, tech string) (issueText, error) {
	if s.d.LLM == nil {
		return issueText{}, errNoModel
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	prompt := "Complaint (Russian, as said): «" + complaint + "»"
	if complaint == "" {
		prompt = "No complaint text: an admin flagged the last turn as a problem."
	}
	prompt += "\n\nTechnical context:\n" + tech
	req := &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(prompt, genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText(instruction, genai.RoleUser),
			MaxOutputTokens:   maxOutput,
		},
	}
	var out strings.Builder
	for resp, err := range s.d.LLM.GenerateContent(ctx, req, false) {
		if err != nil {
			return issueText{}, err
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, p := range resp.Content.Parts {
			if p != nil && !p.Thought {
				out.WriteString(p.Text)
			}
		}
	}
	return parseIssue(out.String())
}

// parseIssue takes the JSON object out of the model's answer (it may wrap it in a fence anyway).
func parseIssue(answer string) (issueText, error) {
	i, j := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if i < 0 || j <= i {
		return issueText{}, errors.New("the answer has no JSON object")
	}
	var t issueText
	if err := json.Unmarshal([]byte(answer[i:j+1]), &t); err != nil {
		return issueText{}, fmt.Errorf("the answer is not the expected JSON: %w", err)
	}
	if strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.WhatHappened) == "" {
		return issueText{}, errors.New("the answer has no title or what_happened")
	}
	return issueText{Title: unescape(t.Title), WhatHappened: unescape(t.WhatHappened), Expected: unescape(t.Expected),
		Context: unescape(t.Context), PossibleCause: unescape(t.PossibleCause)}, nil
}

// proseEscapes are escapes a model sometimes writes twice inside a JSON string ("\\n"), so they
// reach the text as a backslash and a letter: the Context list of issue #1 came out as one line of
// bullets joined by a literal \n. In prose they are never meant literally.
var proseEscapes = strings.NewReplacer(`\r\n`, "\n", `\n`, "\n", `\t`, " ", `\"`, `"`)

func unescape(s string) string { return proseEscapes.Replace(s) }

// template — the issue without a model: the complaint and the turns as they are.
func template(complaint string, in input) issueText {
	t := issueText{Expected: "Not stated: the report was built without a model, see the complaint.",
		Context: "See the technical context below."}
	switch {
	case complaint != "":
		t.Title = "Complaint: " + complaint
		t.WhatHappened = "A household member complained: «" + complaint + "»."
	case len(in.turns) > 0:
		last := in.turns[len(in.turns)-1]
		t.Title = fmt.Sprintf("Problem in a %s turn (%s)", last.Route, last.Outcome)
		t.WhatHappened = "An admin flagged this turn as a problem without a comment."
	default:
		t.Title = "Problem report"
		t.WhatHappened = "A problem was reported without details."
	}
	return t
}

func scrubText(s *redact.Scrubber, t issueText) issueText {
	return issueText{Title: s.Scrub(t.Title), WhatHappened: s.Scrub(t.WhatHappened), Expected: s.Scrub(t.Expected),
		Context: s.Scrub(t.Context), PossibleCause: s.Scrub(t.PossibleCause)}
}

// body — the issue's Markdown.
func body(t issueText, tech, source string) string {
	var b strings.Builder
	section := func(title, text string) {
		if text = strings.TrimSpace(text); text != "" {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", title, text)
		}
	}
	section("What happened", t.WhatHappened)
	section("Expected", t.Expected)
	section("Context", t.Context)
	section("Possible cause", t.PossibleCause)
	// A fence inside the context would end ours early.
	tech = strings.ReplaceAll(tech, "```", "'''")
	fmt.Fprintf(&b, "<details><summary>Technical context (anonymised)</summary>\n\n```text\n%s\n```\n\n</details>\n\n", tech)
	from := "a household member's voice complaint"
	if source == reports.SourceUI {
		from = "a conversation an admin flagged"
	}
	fmt.Fprintf(&b, "---\n_Filed by a Cheshire hub from %s. Names, rooms, devices, addresses and keys were replaced "+
		"with placeholders before the text left the home._\n", from)
	return b.String()
}

// clip cuts s to n runes on a word boundary when it can, with "…".
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:n-1]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:-") + "…"
}
