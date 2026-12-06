package agent

// types.go is the turn contract: what the agent receives (Request) and returns (Response).
// It is read by the hub (turn journal, docs/ui-api.md: Turn.tools, model, tokens) and by the
// Alice webhook; fields are only ever added.

import (
	"encoding/json"
	"time"
)

// Request is one user turn: what was said and in what context.
type Request struct {
	// ConversationID is the conversation key: a hub station or a Yandex device.
	// After Idle of silence the conversation starts over.
	ConversationID string
	// Text is the user's utterance.
	Text string
	// Room is the room of the station that heard the turn ("" if unknown):
	// «включи свет» without a named room means this one.
	Room string
	// DeviceID is the HA device id of the speaking station ("" if unknown). It goes to the
	// conversation API as device_id: HA works out the room from it, and «включи свет» as a
	// local intent turns on the light where the station stands instead of asking where.
	DeviceID string
	// Speaker is who is speaking if the station recognised the voice («Глаша»; "" if not). It goes
	// into the prompt: «мой будильник», «мой список» and addressing by name without asking back.
	Speaker string
	// SpeakerFacts are what this person asked to remember about them (the hub's memory): they go
	// into the prompt with ids, so the model can say what it knows about them and forget one by id.
	// Not filled without Speaker.
	SpeakerFacts []Fact
	// Greet means the person has not been heard for a long time: the model may greet them by name.
	Greet bool
	// Child is a turn in child mode (a child by profile or by voice): simpler answers, no adult
	// topics in search, no purchases and no home security (childmode.go). Such a turn does not try
	// HA local intents: their callback never reaches a tool.
	Child bool
	// Unverified means the turn's voice was not recognised (no fingerprint or a stranger) and the
	// home has children: home security and purchases are for a recognised adult only (childmode.go).
	Unverified bool
	// Locale is the language for local intents ("" means the one configured in HA).
	Locale string
	// LocalIntentsFirst sends the utterance to HA before the model (design.md §5.2):
	// HA executes «включи свет в спальне» itself within tens of milliseconds, and the model
	// is called only on no_intent_match. Off means straight to the model.
	LocalIntentsFirst bool
	// Context holds facts of this turn the caller already has (weather), so the model does not
	// call a tool for what it already holds and only phrases the answer. They go into the
	// utterance itself and stay in the conversation history: see userMessage.
	Context string
	// HomeDevices is a fresh snapshot of HA devices (hub, 30 s): rooms,
	// names, entity_id, states. Empty means the agent works through tools.
	HomeDevices string
	// Private means the caller already treats the turn as personal (a request to remember, "what do
	// you know about me"): neither model request texts nor answers go to the trace (genai.go). A turn
	// that called a personal tool (Config.PrivateTools) is treated as personal by the agent itself.
	Private bool
	// Display means the turn's station has a display: only then is the model offered the display
	// tools (stationtools/draw.go); otherwise it would describe things nobody can see.
	Display bool
}

// Fact is one thing the person asked to remember about themselves.
type Fact struct {
	ID   string
	Text string
}

// Response is the result of one turn. On error Run returns it together with the error, without
// Text: tokens, calls, route and latencies up to the failure are exactly what the journal needs.
type Response struct {
	// Text is the full answer; cleaning it up for a specific TTS (Yandex, qwen) is the consumer's
	// job, here it is the model's text as is.
	Text string
	// ExpectFollowup means the answer asks the person back («Какое кино
	// включить?»), so the caller should wait for the conversation to continue.
	ExpectFollowup bool
	// Mood is the colour of this answer, a ring scene name; "" means normal (Config.Moods, mood.go).
	Mood string
	// Done means the action is done and there is nothing to say: Text is empty, a sound is enough
	// (Config.DoneSound, done.go).
	Done bool
	// Route is who answered: an HA local intent or the model.
	Route Route
	// Timing holds the turn's latencies, for the hub's metrics and dashboards.
	Timing Timing
	// Tools lists the tools the model called, in order (names of Calls; kept for
	// consumers that need nothing more).
	Tools []string
	// Calls are the tool calls in order: arguments, result, error, duration.
	Calls []ToolCall
	// Usage is the tokens of all model requests of the turn.
	Usage Usage
	// Model is the model that answered (as the API named it); "" means no model was called.
	Model string
	// Effort is the model's reasoning depth (Claude: low…max); "" if the model has none.
	Effort string
}

// ToolCall is one tool call in a turn.
type ToolCall struct {
	Name string `json:"name"`
	// Args are the arguments as the model sent them (a JSON object).
	Args json.RawMessage `json:"args"`
	// Result is the tool's answer (JSON or text), cut to callResultLimit.
	Result string `json:"result,omitempty"`
	// Error is the error: the tool's own (Go) or the one it returned to the model in an error field.
	Error string `json:"error,omitempty"`
	// Duration runs from the call to the answer; 0 means there was no answer (the turn broke off).
	Duration time.Duration `json:"-"`
}

// Usage is the turn's tokens. Cached is part of Input: how many of them came from the cache.
type Usage struct {
	Input, Cached, Output int
}

// Route is who answered the turn.
type Route string

const (
	// RouteLocalIntent: HA executed the utterance itself (conversation API), the model
	// was not called.
	RouteLocalIntent Route = "local_intent"
	// RouteLLM: the model answered (with HA tools and web search).
	RouteLLM Route = "llm"
)

// Timing of one turn.
type Timing struct {
	Total         time.Duration // the whole turn
	FirstSentence time.Duration // until the first sentence sent to onSentence (0 if none)
}
