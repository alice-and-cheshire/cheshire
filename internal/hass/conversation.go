package hass

import (
	"context"
	"encoding/json"
	"net/http"
)

// ConversationResult is what HA did with the utterance in the conversation API.
type ConversationResult struct {
	// Speech is HA's answer ("" when nothing matched).
	Speech string
	// ConversationID continues the HA conversation in the next turn.
	ConversationID string
	// Handled: a local intent worked (design.md §5.2), the model is not needed.
	// Anything else (error, nothing matched) is no_intent_match.
	Handled bool
	// ResponseType and Code are how HA explained it: diagnostics of "why it missed".
	ResponseType string
	Code         string
	// Failed is how many devices the intent did not reach.
	Failed int
}

// conversationReply is the response of POST /api/conversation/process.
type conversationReply struct {
	ConversationID string `json:"conversation_id"`
	Response       struct {
		Speech struct {
			Plain speechText `json:"plain"`
		} `json:"speech"`
		// action_done / query_answer mean the intent worked; for an error or
		// "nothing matched" HA sends another value, and the turn goes to the model.
		ResponseType string `json:"response_type"`
		Data         struct {
			Code string `json:"code"`
			// Failed lists those action_done did not reach: the intent did not work on all of them.
			Failed []json.RawMessage `json:"failed"`
		} `json:"data"`
	} `json:"response"`
}

// speechText accepts both forms of speech.plain that HA sent in different
// versions: the object {"speech": "..."} and a bare string.
type speechText struct {
	text string
}

func (s *speechText) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &s.text)
	}
	var wrapped struct {
		Speech string `json:"speech"`
	}
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return err
	}
	s.text = wrapped.Speech
	return nil
}

// ConversationQuery is an utterance for the conversation API.
type ConversationQuery struct {
	Text string
	// ConversationID continues the previous HA conversation ("" means a new one).
	ConversationID string
	// Language "" means the one configured in HA.
	Language string
	// DeviceID is the HA device that heard the utterance (the station): from its area HA
	// understands «включи свет» without a named room. "" means not sent.
	DeviceID string
}

// Conversation sends an utterance to HA's conversation API, to the default agent
// with local intents: HA executes «включи свет в спальне» itself within tens of
// milliseconds. conversationID continues the previous HA conversation ("" means a new one),
// an empty language means the one configured in HA.
func (h *Client) Conversation(ctx context.Context, text, conversationID, language string) (ConversationResult, error) {
	return h.Converse(ctx, ConversationQuery{Text: text, ConversationID: conversationID, Language: language})
}

// Converse is Conversation with the full query, including the device that heard it.
func (h *Client) Converse(ctx context.Context, q ConversationQuery) (ConversationResult, error) {
	in := map[string]any{"text": q.Text, "agent_id": "conversation.home_assistant"}
	if q.ConversationID != "" {
		in["conversation_id"] = q.ConversationID
	}
	if q.Language != "" {
		in["language"] = q.Language
	}
	if q.DeviceID != "" {
		in["device_id"] = q.DeviceID
	}
	var out conversationReply
	if err := h.call(ctx, http.MethodPost, "/api/conversation/process", in, &out); err != nil {
		return ConversationResult{}, err
	}
	return ConversationResult{
		Speech:         out.Response.Speech.Plain.text,
		ConversationID: out.ConversationID,
		Handled:        out.Response.ResponseType == "action_done" || out.Response.ResponseType == "query_answer",
		ResponseType:   out.Response.ResponseType,
		Code:           out.Response.Data.Code,
		Failed:         len(out.Response.Data.Failed),
	}, nil
}
