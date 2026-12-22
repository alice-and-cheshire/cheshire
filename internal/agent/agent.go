// Package agent is the conversational agent of design.md §5.2: an ADK agent with a
// Claude model (Messages API; Token Factory and llm-gate over OpenAI Chat Completions as
// fallbacks), tools that reach
// Home Assistant (MCP, Assist) and Tavily web search.
// It has one consumer, the Cheshire hub (Cheshire stations): Run streams finished
// sentences into the hub's TTS.
package agent

import (
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/hass"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
)

// appName is the namespace of one process's in-memory ADK sessions.
const appName = "cheshire-agent"

// stateRoom is the session state key for the room of the station the turn came from;
// the agent's instruction reads it. «Включи свет» without a named room is about this one.
const stateRoom = "room"

// stateDevices is the HA device snapshot (Request.HomeDevices): rooms,
// names, entity_id and states at the time of the turn.
const stateDevices = "home_devices"

// stateSpeaker is who speaks in this turn (Request.Speaker); "" means the voice was not
// recognised. Written every turn so the previous turn's name does not pass to the next speaker.
const stateSpeaker = "speaker"

// errEnv is a problem with ConfigFrom settings: a malformed value. The library does not kill
// the process itself: the hub exits with code 2 on a ConfigFrom error.
var errEnv = errors.New("agent: bad environment")

// Config assembles the agent: model, tools, prompt (design.md §5.2).
// Filled by hand or from settings by ConfigFrom.
type Config struct {
	// Model answers the turns; the caller sets it: providers.NewLLM builds
	// llm.Claude (or llm.Chat over Chat Completions without an Anthropic key).
	// Any model.LLM implementation will do (a fake in tests).
	Model model.LLM
	// Tools and Toolsets are what the model may call: web search, smart home.
	// May be empty.
	Tools    []tool.Tool
	Toolsets []tool.Toolset
	// Home is the HA client for local intents (Run with
	// Request.LocalIntentsFirst); nil turns them off.
	Home *hass.Client
	// Location renders the date and time in the prompt.
	Location *time.Location
	// Idle: after this much silence the conversation starts over, so an old
	// topic does not leak into a new question.
	Idle time.Duration
	// MaxSearches limits web searches per turn.
	MaxSearches int
	Log         *slog.Logger
	// Instruction renders the turn's system prompt for the moment now and the room. nil means
	// the built-in home prompt without a named city (the hub sets HomeInstruction).
	Instruction func(now time.Time, room string) string
	// HomePlace is where the home is (the hub: Home Assistant's zone.home, inventory.Home): the
	// prompt gives it for «ближайший», «рядом» questions (homePlaceInstruction). nil or false: no
	// such line, the model asks.
	HomePlace func() (hass.Place, bool)
	// DoneSound: the consumer has a short sound instead of a voice reply (station hub, done.go).
	DoneSound bool
	// Moods: the consumer has a colour ring, the model picks the answer's colour (mood.go).
	Moods bool
	// PrivateTools are tools whose arguments and answers are personal (memory about a person):
	// they go to the log, spans and Response.Calls without content (privacy.go). The model sees all.
	PrivateTools []string
	// MemoryTool is the name of the personal memory tool among Tools (hub: hubtools.MemoryTool); the
	// prompt mentions it only when a tool with this name is registered. "" means no memory.
	MemoryTool string
	// TraceContent puts the turn's texts into the trace: input and output of each model request and
	// tool arguments with answers (genai.go). Only for non-personal turns and without the system prompt.
	// The hub sets it from OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT (tracing.CaptureContent).
	TraceContent bool
}

// New assembles the ADK agent and the in-memory session service. Run serves the turns.
func New(cfg Config) (*Agent, error) {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	instruction := instructionOf(cfg)
	limit := &searchLimit{max: cfg.MaxSearches, seen: map[string]*searchCount{}}
	a, err := llmagent.New(llmagent.Config{
		Name:        "cheshire_agent",
		Description: "Голосовой помощник умного дома с поиском в интернете.",
		Model:       cfg.Model,
		// A provider rather than Instruction: the date changes, and ADK would
		// treat any {braces} in a plain Instruction as state placeholders.
		InstructionProvider: instructionProvider(cfg, instruction, memoryToolOf(cfg)),
		Tools:               slices.Clip(cfg.Tools),
		Toolsets:            cfg.Toolsets,
		// beforeTool goes first: the journal also sees calls that the limit replaces with an answer.
		BeforeToolCallbacks: []llmagent.BeforeToolCallback{beforeTool, childGuard, limit.before},
		AfterToolCallbacks:  []llmagent.AfterToolCallback{afterTool, commandNudge},
		AfterModelCallbacks: []llmagent.AfterModelCallback{stationtools.NoteDrawAnswer},
		GenerateContentConfig: &genai.GenerateContentConfig{
			Temperature: genai.Ptr[float32](0.3),
			// Reasoning models spend part of this on thinking.
			MaxOutputTokens: 2048,
		},
	})
	if err != nil {
		return nil, err
	}
	sessions := session.InMemoryService()
	r, err := runner.New(runner.Config{
		AppName:           appName,
		Agent:             a,
		SessionService:    sessions,
		AutoCreateSession: true,
	})
	if err != nil {
		return nil, err
	}
	return newAgent(cfg, r, sessions), nil
}

// instructionOf is Config.Instruction, or without it the built-in home prompt without a named city.
func instructionOf(cfg Config) func(now time.Time, room string) string {
	if cfg.Instruction != nil {
		return cfg.Instruction
	}
	return HomeInstruction("")
}

// memoryToolOf is Config.MemoryTool if a tool with this name is registered; otherwise "".
func memoryToolOf(cfg Config) string {
	if cfg.MemoryTool != "" && slices.ContainsFunc(cfg.Tools, func(t tool.Tool) bool { return t.Name() == cfg.MemoryTool }) {
		return cfg.MemoryTool
	}
	return ""
}

// instructionProvider renders the turn's system prompt: the base (instruction) for the turn's room,
// who is speaking and what the memory tool remembers about them, a sound instead of an answer,
// ring colours and the HA device snapshot.
func instructionProvider(cfg Config, instruction func(time.Time, string) string, memory string) func(adkagent.ReadonlyContext) (string, error) {
	return func(ctx adkagent.ReadonlyContext) (string, error) {
		room, _ := ctx.ReadonlyState().Get(stateRoom)
		name, _ := room.(string)
		ins := instruction(time.Now().In(cfg.Location), name)
		ins += personInstruction(ctx.ReadonlyState(), memory)
		if cfg.DoneSound {
			ins += doneSoundInstruction
		}
		if cfg.Moods {
			ins += moodInstruction
		}
		if cfg.HomePlace != nil {
			if p, ok := cfg.HomePlace(); ok {
				ins += homePlaceInstruction(p)
			}
		}
		return ins + devicesOf(ctx.ReadonlyState(), cfg.Location), nil
	}
}

// devicesOf is the HA device snapshot (Request.HomeDevices) for the prompt: address by entity_id
// from the list, tools only for what is not in it. Without a snapshot, "".
func devicesOf(state session.ReadonlyState, loc *time.Location) string {
	dev, err := state.Get(stateDevices)
	if err != nil || dev == nil {
		return ""
	}
	if snapshot, ok := dev.(string); ok && snapshot != "" {
		return devicesInstruction(snapshot, time.Now().In(loc))
	}
	return ""
}

// newAgent is an Agent over a ready runner; the turn's default model comes from Config.Model.
func newAgent(cfg Config, r *runner.Runner, sessions session.Service) *Agent {
	ag := &Agent{runner: r, sessions: sessions, home: cfg.Home, idle: cfg.Idle, log: cfg.Log,
		doneSound: cfg.DoneSound, moods: cfg.Moods, convs: map[string]*conversation{}, private: map[string]bool{},
		traceContent: cfg.TraceContent, place: cfg.HomePlace}
	for _, name := range cfg.PrivateTools {
		ag.private[name] = true
	}
	if cfg.Model != nil {
		ag.model = cfg.Model.Name()
	}
	if e, ok := cfg.Model.(interface{ Effort() string }); ok {
		ag.effort = e.Effort()
	}
	return ag
}

// Agent is the ADK agent plus one session per conversation. A conversation is one
// station or one Yandex device; after Idle of silence it starts
// over, so an old topic does not leak into a new question.
type Agent struct {
	runner   *runner.Runner
	sessions session.Service
	home     *hass.Client
	idle     time.Duration
	log      *slog.Logger
	// doneSound — Config.DoneSound.
	doneSound bool
	// moods — Config.Moods.
	moods bool
	// model and effort are the turn's default model: Response.Model until the API names its own.
	model, effort string
	// private — Config.PrivateTools.
	private map[string]bool
	// traceContent — Config.TraceContent.
	traceContent bool
	// place — Config.HomePlace: its coordinates are masked in the tool-call log line (place.go).
	place func() (hass.Place, bool)

	mu    sync.Mutex
	convs map[string]*conversation
	// swept is when conversations were last cleaned up (evictIdle).
	swept time.Time
}
