// alias.go is the HA device alias tool: «назови торшер в спальне
// ночником» makes the agent write the spoken name into the entity registry.
// The prompt's device list shows aliases (inventory.go), so «включи
// ночник» finds the lamp without guessing; HA's native Assist understands
// the alias too. Until the alias is in the list, the agent matches the name to an entity_id using
// the prompt's list.
package hometools

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// aliasMaxRunes: an alias is spoken, not read, and a long name cannot be repeated by voice.
// Letters are counted, not bytes: 64 bytes are only 32 Cyrillic letters.
const aliasMaxRunes = 64

// aliasRefreshWait is how long the turn waits for the device list to refresh after an edit.
// The hub's inventory snapshot takes up to ~10 s (HA, registries, aliases in a batch); a voice
// turn cannot wait for that, but it usually makes it within a second and the next utterance sees the new name.
const aliasRefreshWait = time.Second

// AliasCommander links the agent to the HA entity registry.
type AliasCommander struct {
	Home *hass.Client
	// Refresh is an out-of-turn refresh of the prompt's device list;
	// the hub sets it (inventory.Refresh): «включи ночник» in the next
	// utterance already finds the lamp. nil means skip. Runs in the background: the turn
	// waits for it no longer than aliasRefreshWait.
	Refresh func()
	// Known reports whether the entity is in the device list the model saw (hub:
	// KnownDevice). nil means checking HA registries: the entity exists and is exposed to Assist.
	// What the owner did not expose to voice cannot be renamed by voice.
	Known func(entityID string) bool

	refreshing atomic.Bool
}

// aliasArgs is what the model asks to remember or forget.
type aliasArgs struct {
	// entity_id from the prompt's device list (do not invent).
	EntityID string `json:"entity_id"`
	// Spoken name in Russian: «ночник», «торшер у дивана».
	Alias string `json:"alias"`
	// true removes the name («забудь слово ночник»).
	Remove bool `json:"remove,omitempty"`
}

// aliasResult is the result for the model: the new aliases, to confirm aloud.
type aliasResult struct {
	Ok      bool     `json:"ok"`
	Error   string   `json:"error,omitempty"`
	Aliases []string `json:"aliases"`
}

// Tool registers alias management with the agent.
func (a *AliasCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "device_alias",
		Description: "Запомнить или забыть разговорное имя устройства (алиас Home Assistant). " +
			"Пользователь: «назови торшер в спальне ночником», «буду звать эту лампу ночником», " +
			"«забудь слово ночник». entity_id бери из списка устройств; alias — новое имя по-русски, " +
			"короткое, как его произносят. Розетки и модули, в которые включены свет/подсветка, " +
			"называй по роли («подсветка комода», «ночной свет») — имя в HA техническое и по нему " +
			"устройство голосом не найти. После смены имя понимают и я, и нативный Assist HA. " +
			"Прежде чем добавлять, проверь список устройств: вдруг алиас уже есть.",
	}, func(ctx adkagent.Context, args aliasArgs) (aliasResult, error) {
		return a.run(ctx, args), nil
	})
}

func (a *AliasCommander) run(ctx context.Context, args aliasArgs) aliasResult {
	if a.Home == nil || a.Home.Token == "" {
		return aliasResult{Ok: false, Error: "умный дом не настроен"}
	}
	args.EntityID = strings.TrimSpace(args.EntityID)
	args.Alias = strings.TrimSpace(args.Alias)
	if args.EntityID == "" || args.Alias == "" {
		return aliasResult{Ok: false, Error: "нужны entity_id и alias"}
	}
	if utf8.RuneCountInString(args.Alias) > aliasMaxRunes {
		return aliasResult{Ok: false, Error: "имя слишком длинное — говори короче"}
	}
	if reason := a.unknown(ctx, args.EntityID); reason != "" {
		return aliasResult{Ok: false, Error: reason}
	}
	next := nextAliases(a.Home.EntityAliases(ctx, args.EntityID), args.Alias, args.Remove)
	if err := a.Home.SetEntityAliases(ctx, args.EntityID, next); err != nil {
		return aliasResult{Ok: false, Error: err.Error()}
	}
	a.refresh()
	return aliasResult{Ok: true, Aliases: next}
}

// nextAliases are the aliases after the edit: without alias (remove) or with it at the end if it is not there yet.
// Case-insensitive.
func nextAliases(cur []string, alias string, remove bool) []string {
	same := func(x string) bool { return strings.EqualFold(x, alias) }
	if !remove {
		next := slices.Clone(cur)
		if !slices.ContainsFunc(next, same) {
			next = append(next, alias)
		}
		return next
	}
	var next []string
	for _, x := range cur {
		if !same(x) {
			next = append(next, x)
		}
	}
	return next
}

// unknown is why this entity may not be renamed ("" means it may).
func (a *AliasCommander) unknown(ctx context.Context, entityID string) string {
	const hidden = "такого устройства нет в списке: entity_id бери из списка устройств"
	if a.Known != nil {
		if a.Known(entityID) {
			return ""
		}
		return hidden
	}
	reg, err := a.Home.Registry(ctx)
	if err != nil {
		// The registry could not be read: the write goes through it anyway and fails by itself, while
		// a "no such device" refusal would be untrue.
		return ""
	}
	if _, ok := reg.Entity[entityID]; !ok {
		return hidden
	}
	if reg.Exposed != nil && !reg.Exposed[entityID] {
		return "устройство не выставлено в Assist: голосом его не переименовать"
	}
	return ""
}

// refresh refreshes the device list in the background and waits for it no longer than aliasRefreshWait.
// A second refresh is not started on top of a running one: there is one snapshot for everyone.
func (a *AliasCommander) refresh() {
	if a.Refresh == nil || !a.refreshing.CompareAndSwap(false, true) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer a.refreshing.Store(false)
		defer close(done)
		a.Refresh()
	}()
	select {
	case <-done:
	case <-time.After(aliasRefreshWait):
	}
}
