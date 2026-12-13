package agent

// privacy.go handles personal tools (Config.PrivateTools: memory about a person). The model sees their
// arguments and answers in full, otherwise it could not answer "what do you know about me", while the turn
// journal, the log and traces get only the action, id and outcome: what a person asked to remember must not
// sit in the turn journal, traces and `kubectl logs`.

import "encoding/json"

// privateArgKeys is what remains of a personal call's arguments.
var privateArgKeys = []string{"action", "id", "all"}

// privateResultKeys is what remains of a personal call's answer. The memory tool's errors are its own
// (internal/hub/hubtools/memory.go) and never quote the text of facts.
var privateResultKeys = []string{"ok", "error", "id", "count", "forgotten"}

// redactArgs is a personal call's arguments without content: text becomes its length.
func redactArgs(args map[string]any) json.RawMessage {
	out := map[string]any{}
	for _, k := range privateArgKeys {
		if v, ok := args[k]; ok {
			out[k] = v
		}
	}
	if text, ok := args["text"].(string); ok {
		out["text_runes"] = len([]rune(text))
	}
	return marshalArgs(out)
}

// redactResult is a personal call's answer without content.
func redactResult(result map[string]any) map[string]any {
	if result == nil {
		return nil
	}
	out := map[string]any{}
	for _, k := range privateResultKeys {
		if v, ok := result[k]; ok {
			out[k] = v
		}
	}
	return out
}

// maskPlace hides the home's coordinates (Config.HomePlace) in the INFO tool-call line: the model
// may pass them to a search, and the log goes wherever logs go.
func (a *Agent) maskPlace(s string) string {
	if a.place != nil {
		if p, ok := a.place(); ok {
			return p.Mask(s)
		}
	}
	return s
}
