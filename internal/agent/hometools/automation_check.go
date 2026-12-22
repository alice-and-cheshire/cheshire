package hometools

// automation_check.go: what a draft must pass before anyone is asked «Сохранить?». HA's own
// validation (validate_config) catches a broken trigger or action; it does not know who speaks or
// what the owner exposed to voice, so the rest is here:
//   - an item has a name and the blocks of its kind;
//   - its actions reach only entities of the prompt's device list (exposed to Assist): voice must not
//     get further through an automation than it does directly, and device_id, which cannot be
//     checked, is refused;
//   - every entity it names exists in HA (a mistyped id makes an automation that never fires);
//   - locks, doors, gates and the alarm only for a recognised adult (security.go).

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
)

// blockKeys are the keys of each block, the current plural first (HA 2024.10+) and the old singular.
var blockKeys = map[string][2]string{"triggers": {"triggers", "trigger"}, "conditions": {"conditions", "condition"},
	"actions": {"actions", "action"}}

// block is the value of a block in cfg, nil if absent.
func block(cfg map[string]any, name string) any {
	for _, k := range blockKeys[name] {
		if v, ok := cfg[k]; ok {
			return v
		}
	}
	return nil
}

// check validates a draft and returns its name.
func (a *Automations) check(ctx context.Context, kind hass.ConfigKind, cfg map[string]any, person string) (string, error) {
	alias, _ := cfg["alias"].(string)
	if strings.TrimSpace(alias) == "" {
		return "", errors.New("нужно alias: короткое имя по-русски")
	}
	triggers, conditions, actions := block(cfg, "triggers"), block(cfg, "conditions"), block(cfg, "actions")
	if kind == hass.KindScript {
		triggers, conditions, actions = nil, nil, cfg["sequence"]
		if actions == nil {
			return "", errors.New("у скрипта нужен sequence")
		}
	} else if triggers == nil || actions == nil {
		return "", errors.New("у автоматизации нужны triggers и actions")
	}
	if securityIn(cfg, "") && person == "" {
		return "", errors.New("замки, двери, ворота и сигнализацию в автоматизациях настраивает только узнанный " +
			"взрослый: пусть скажет просьбу подлиннее, чтобы ты узнала голос")
	}
	if err := a.checkEntities(ctx, actions, cfg); err != nil {
		return "", err
	}
	err := a.Home.ValidateBlocks(ctx, triggers, conditions, actions)
	if errors.Is(err, hass.ErrInvalidConfig) {
		return "", fmt.Errorf("Home Assistant не принял черновик, исправь: %v", err)
	}
	// Any other error (an HA without validate_config, a socket a proxy does not pass): the config
	// API validates again on save.
	return alias, nil
}

// checkEntities: actions only on exposed entities, every named entity exists in HA.
func (a *Automations) checkEntities(ctx context.Context, actions any, cfg map[string]any) error {
	if hasKey(actions, "device_id") {
		return errors.New("в действиях используй entity_id из списка устройств, не device_id")
	}
	for _, id := range entityRefs(actions) {
		if a.Known == nil || !a.Known(id) {
			return fmt.Errorf("%s нет в списке устройств: голосом им управлять нельзя, и автоматизацией тоже", id)
		}
	}
	states, err := a.Home.States(ctx)
	if err != nil {
		return fmt.Errorf("Home Assistant не ответил: %v", err)
	}
	exists := make(map[string]bool, len(states))
	for _, s := range states {
		exists[s.EntityID] = true
	}
	for _, id := range entityRefs(cfg) {
		if !exists[id] {
			return fmt.Errorf("такого устройства нет в Home Assistant: %s", id)
		}
	}
	return nil
}

// entityRefs are the entity ids under every entity_id key at any depth: a string (maybe
// comma-separated) or a list.
func entityRefs(v any) []string {
	var out []string
	var walk func(v any)
	add := func(s string) {
		for _, id := range strings.Split(s, ",") {
			if id = strings.TrimSpace(id); id != "" && !strings.Contains(id, "{") {
				out = append(out, id)
			}
		}
	}
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if k != "entity_id" {
					walk(e)
					continue
				}
				switch ids := e.(type) {
				case string:
					add(ids)
				case []any:
					for _, id := range ids {
						if s, ok := id.(string); ok {
							add(s)
						}
					}
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// hasKey reports whether key appears in v at any depth.
func hasKey(v any, key string) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if k == key || hasKey(e, key) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasKey(e, key) {
				return true
			}
		}
	}
	return false
}

// own checks that id is an item this tool made: the prefix and the mark in its description.
func (a *Automations) own(ctx context.Context, kind hass.ConfigKind, id string) error {
	if !strings.HasPrefix(id, automationPrefix) {
		return errors.New("это не моя автоматизация: менять и удалять можно только созданные мной")
	}
	cfg, err := a.Home.ConfigItem(ctx, kind, id)
	if errors.Is(err, hass.ErrNoConfigItem) {
		return fmt.Errorf("нет такой: %s", id)
	}
	if err != nil {
		return fmt.Errorf("Home Assistant не ответил: %v", err)
	}
	if desc, _ := cfg["description"].(string); !strings.Contains(desc, automationMark) {
		return errors.New("это не моя автоматизация: менять и удалять можно только созданные мной")
	}
	return nil
}

// markedDescription is the item's description with the mark in front.
func markedDescription(v any) string {
	desc, _ := v.(string)
	switch {
	case strings.Contains(desc, automationMark):
		return desc
	case strings.TrimSpace(desc) == "":
		return automationMark
	}
	return automationMark + ". " + desc
}
