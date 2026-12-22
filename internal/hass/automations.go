package hass

// automations.go is HA's config API for automations and scripts: the same REST endpoints the
// automation editor of HA's frontend uses (homeassistant/components/config/{automation,script,view}.py):
//
//	GET|POST|DELETE /api/config/automation/config/<id>   automations.yaml, one item by its id
//	GET|POST|DELETE /api/config/script/config/<key>      scripts.yaml, one script by its key (a slug)
//
// POST validates the item first (HTTP 400 with "Message malformed: …") and, once written,
// reloads it itself (automation.reload with that id, script.reload): no separate reload call.
// All of them need an admin token. A draft is checked beforehand over the WebSocket command
// validate_config (triggers, conditions, actions), which the frontend's editor uses too.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrNoConfigItem is a config item that does not exist (HTTP 404 from the config API).
var ErrNoConfigItem = errors.New("home assistant: no such config item")

// ErrValidateUnsupported is an HA without the validate_config command: the config API's own
// validation on save is all there is.
var ErrValidateUnsupported = errors.New("home assistant: validate_config is not supported")

// ErrInvalidConfig is a config HA's validation rejected; the message says what is wrong.
var ErrInvalidConfig = errors.New("home assistant: invalid config")

// ConfigKind is what the config API edits.
type ConfigKind string

const (
	// KindAutomation is automations.yaml, items by id.
	KindAutomation ConfigKind = "automation"
	// KindScript is scripts.yaml, items by key.
	KindScript ConfigKind = "script"
)

func configPath(kind ConfigKind, id string) string {
	return "/api/config/" + string(kind) + "/config/" + url.PathEscape(id)
}

// ConfigItem reads one automation or script as HA stores it; ErrNoConfigItem if there is none.
func (h *Client) ConfigItem(ctx context.Context, kind ConfigKind, id string) (map[string]any, error) {
	var out map[string]any
	err := h.call(ctx, http.MethodGet, configPath(kind, id), nil, &out)
	if se := (*StatusError)(nil); errors.As(err, &se) && se.Status == http.StatusNotFound {
		return nil, ErrNoConfigItem
	}
	return out, err
}

// SaveConfigItem creates or replaces one automation or script; HA validates and reloads it.
// A config HA rejects comes back with HA's message.
func (h *Client) SaveConfigItem(ctx context.Context, kind ConfigKind, id string, cfg map[string]any) error {
	err := h.call(ctx, http.MethodPost, configPath(kind, id), cfg, nil)
	if se := (*StatusError)(nil); errors.As(err, &se) && se.Status == http.StatusBadRequest {
		var msg struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(se.Body), &msg) == nil && msg.Message != "" {
			return fmt.Errorf("%w: %s", ErrInvalidConfig, msg.Message)
		}
	}
	return err
}

// DeleteConfigItem removes one automation or script; HA unloads it. A missing one is ErrNoConfigItem
// (the API answers 400 for that, not 404).
func (h *Client) DeleteConfigItem(ctx context.Context, kind ConfigKind, id string) error {
	err := h.call(ctx, http.MethodDelete, configPath(kind, id), nil, nil)
	if se := (*StatusError)(nil); errors.As(err, &se) && strings.Contains(se.Body, "not found") {
		return ErrNoConfigItem
	}
	return err
}

// ValidateBlocks checks triggers, conditions and actions (nil ones are skipped) with the WebSocket
// command validate_config; the error names the block and HA's message. ErrValidateUnsupported
// when HA does not know the command.
func (h *Client) ValidateBlocks(ctx context.Context, triggers, conditions, actions any) error {
	cmd := map[string]any{"type": "validate_config"}
	for key, v := range map[string]any{"triggers": triggers, "conditions": conditions, "actions": actions} {
		if v != nil {
			cmd[key] = v
		}
	}
	conn, err := h.wsDial(ctx, registryDeadline)
	if err != nil {
		return err
	}
	defer conn.close()
	res, err := conn.exchange([]map[string]any{cmd})
	if err != nil {
		return err
	}
	m := res[0]
	if !m.Success {
		if m.Error.Code == "unknown_command" {
			return ErrValidateUnsupported
		}
		return fmt.Errorf("ha ws: validate_config: %s %s", m.Error.Code, m.Error.Message)
	}
	var blocks map[string]struct {
		Valid bool   `json:"valid"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(m.Result, &blocks); err != nil {
		return fmt.Errorf("ha ws: validate_config: %w", err)
	}
	var problems []string
	for _, key := range []string{"triggers", "conditions", "actions"} {
		if b, ok := blocks[key]; ok && !b.Valid {
			problems = append(problems, key+": "+b.Error)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidConfig, strings.Join(problems, "; "))
	}
	return nil
}

// EntityState is an entity's state with the attributes the automation tool reads (id, friendly_name).
type EntityState struct {
	EntityID   string
	State      string
	Attributes map[string]any
}

// States returns every entity's state.
func (h *Client) States(ctx context.Context) ([]EntityState, error) {
	states, err := h.states(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EntityState, len(states))
	for i, s := range states {
		out[i] = EntityState{EntityID: s.EntityID, State: s.State, Attributes: s.Attributes}
	}
	return out, nil
}
