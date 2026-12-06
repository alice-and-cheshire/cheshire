package hubtools

// memory.go — memory about a person: «запомни, что я не ем мясо», «забудь это», «забудь всё обо
// мне». The person is this turn's speaker, recognised by voice; nobody can write something on their
// behalf. The hub already puts what is remembered into the prompt (agent.Request.SpeakerFacts), so
// list is only for when the model wants to check. The tool is personal: the turn journal and the
// log see it without text (agent.Config.PrivateTools = PrivateTools).

import (
	"context"
	"errors"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// MemoryTool — the name of the person memory tool. The agent learns it from agent.Config.MemoryTool,
// which the build sets (cmd/cheshire-hub): the prompt mentions the tool only when it is registered,
// and the turn journal marks such a turn as personal.
const MemoryTool = "personal_memory"

// PrivateTools — hub tools whose content is not written to the journal and the log.
var PrivateTools = []string{MemoryTool}

// ErrUnknownSpeaker — the turn's voice is not recognised: there is nobody to remember for. Russian: the model reads it.
var ErrUnknownSpeaker = errors.New("голос не узнан: запомнить можно только за того, чей голос колонка знает " +
	"(«Алиса, запомни мой голос, меня зовут …»)")

// MemoryFact — a fact about the person, for the model.
type MemoryFact struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type memoryArgs struct {
	// save | list | forget | forget_all
	Action string `json:"action"`
	// save: what to remember, briefly and in the third person («не ест мясо»).
	Text string `json:"text,omitempty"`
	// forget: the fact's id from the prompt or from the save answer.
	Id string `json:"id,omitempty"`
}

type memoryResult struct {
	Ok        bool         `json:"ok"`
	Id        string       `json:"id,omitempty"`
	Facts     []MemoryFact `json:"facts,omitempty"`
	Count     int          `json:"count,omitempty"`
	Forgotten int          `json:"forgotten,omitempty"`
	Error     string       `json:"error,omitempty"`
}

func memoryTool(h Memory) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: MemoryTool,
		Description: "Личная память о том, кто говорит (колонка узнала голос): предпочтения и факты, которые человек сам " +
			"просит запомнить о себе. action=save (text — коротко, от третьего лица: «не ест мясо», «любит джаз»); " +
			"action=list — что помню; action=forget (id) — забыть одно; action=forget_all — забыть всё о нём. " +
			"Голос не узнан — вернёт ошибку. Не для покупок и дел (это todo) и не про других людей.",
	}, func(ctx adkagent.Context, args memoryArgs) (memoryResult, error) {
		return runMemory(ctx, h, args), nil
	})
}

func runMemory(ctx context.Context, h Memory, args memoryArgs) memoryResult {
	if h == nil {
		return memoryResult{Error: errNoHub.Error()}
	}
	switch args.Action {
	case "save":
		f, err := h.Remember(ctx, args.Text)
		if err != nil {
			return memoryResult{Error: err.Error()}
		}
		return memoryResult{Ok: true, Id: f.ID}
	case "list":
		facts, err := h.Memories(ctx)
		if err != nil {
			return memoryResult{Error: err.Error()}
		}
		return memoryResult{Ok: true, Facts: facts, Count: len(facts)}
	case "forget":
		id := strings.TrimSpace(args.Id)
		if id == "" {
			return memoryResult{Error: "нужен id факта (из списка в промпте или из ответа save)"}
		}
		n, err := h.Forget(ctx, id, false)
		if err != nil {
			return memoryResult{Error: err.Error()}
		}
		return memoryResult{Ok: true, Forgotten: n}
	case "forget_all":
		n, err := h.Forget(ctx, "", true)
		if err != nil {
			return memoryResult{Error: err.Error()}
		}
		return memoryResult{Ok: true, Forgotten: n}
	}
	return memoryResult{Error: "action: save|list|forget|forget_all"}
}
