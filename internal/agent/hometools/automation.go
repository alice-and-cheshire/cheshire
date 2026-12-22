// automation.go: the assistant writes Home Assistant automations and scripts by voice (issue #9).
//
// The model builds the item from the request and the entity_ids of the prompt's device list; the tool
// checks it and keeps it as a draft of the turn's station; the model reads back one sentence of what
// it will do and asks «Сохранить?»; only a «да» in a later turn saves it through HA's config API
// (hass/automations.go). The tool touches only what it made itself: ids start with cheshire_, the
// description says «Создано Cheshire», and an item without both is neither edited nor deleted.
// Off unless the owner turns it on (CHESHIRE_HA_AUTOMATIONS): the toolset then offers nothing.
package hometools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

const (
	// automationToolName is the tool's name; the security guard counts it as a home tool.
	automationToolName = "ha_automation"
	// automationPrefix starts the id of every item this tool made.
	automationPrefix = "cheshire_"
	// automationMark is in the description of every item this tool made.
	automationMark = "Создано Cheshire"
	// draftTTL is how long a draft waits for «да».
	draftTTL = 5 * time.Minute
	// appearWait is how long save waits for the new entity to show up in HA's states.
	appearWait = 3 * time.Second
	// automationTimeout bounds one call: HA's config API answers in tens of milliseconds.
	automationTimeout = 8 * time.Second
)

// Automations links the agent to HA's config API.
type Automations struct {
	Home *hass.Client
	// Enabled is the owner's switch (CHESHIRE_HA_AUTOMATIONS), read on every turn; nil means off.
	Enabled func() bool
	// Turn is the turn's station (device id) and who speaks: the recognised person's id ("" when
	// the voice is not recognised) and whether the turn is in child mode.
	Turn func(ctx context.Context) (station, person string, child bool)
	// Profiles reports whether the home has voice profiles: then an unknown voice may not write
	// automations. nil means none.
	Profiles func() bool
	// Known reports whether an entity is in the device list the model saw (exposed to Assist): an
	// automation's actions reach no further than voice does.
	Known func(entityID string) bool
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time

	mu      sync.Mutex
	pending map[string]pendingChange // by station
}

// pendingChange is a draft (or a deletion) waiting for «да».
type pendingChange struct {
	kind       hass.ConfigKind
	id, alias  string
	config     map[string]any // nil for a deletion
	person     string
	invocation string
	at         time.Time
}

type automationArgs struct {
	// draft | save | list | delete
	Action string `json:"action"`
	// automation | script (draft)
	Kind string `json:"kind,omitempty"`
	// The item as a JSON object (draft).
	Config string `json:"config,omitempty"`
	// An own item's id: to replace it (draft) or remove it (delete).
	ID string `json:"id,omitempty"`
}

type automationItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state,omitempty"`
}

type automationResult struct {
	Ok    bool             `json:"ok"`
	ID    string           `json:"id,omitempty"`
	Ask   string           `json:"ask,omitempty"`
	Done  string           `json:"done,omitempty"`
	Items []automationItem `json:"items,omitempty"`
	Note  string           `json:"note,omitempty"`
	Error string           `json:"error,omitempty"`
}

const automationDescription = "Создать, показать или удалить автоматизацию или скрипт Home Assistant по просьбе " +
	"(«каждый день в семь вечера включай подсветку», «сделай сценарий «кино»: выключи свет и включи торшер»). " +
	"action=draft: kind automation|script, config — JSON-объект в формате Home Assistant: автоматизация — alias (имя " +
	"по-русски), triggers, conditions (можно без них), actions; скрипт — alias и sequence. entity_id бери только из " +
	"списка устройств, действия — сервисы вида {\"action\":\"light.turn_on\",\"target\":{\"entity_id\":[...]}}. " +
	"Инструмент проверит черновик; потом одним предложением перескажи, что и когда будет происходить, и спроси " +
	"«Сохранить?». action=save — только после «да» человека в следующей реплике: сохраняет черновик (или удаление). " +
	"action=list — автоматизации и скрипты, созданные тобой. action=delete с id из list — готовит удаление, спроси " +
	"«Удалить?». Чужие автоматизации не меняются и не удаляются. Править свою — draft с её id. " +
	"Если просят сценарий-настроение одним названием («аквадискотека», «романтический вечер», «вечеринка»), не " +
	"отказывай и не расспрашивай: если смысл неясен — сначала web_search, что это обычно значит; потом сам " +
	"придумай концепт из того, что есть в доме (цвета и эффекты ламп, яркость, подсветка, шторы, медиа-плееры HA), " +
	"с несколькими шагами (delay, смена цветов), и сделай draft: kind script, если не названо, когда запускать, " +
	"иначе automation. Перескажи концепт в одном-двух предложениях и спроси «Сохранить?»."

// Toolset offers ha_automation only while the owner has it on.
func (a *Automations) Toolset() (tool.Toolset, error) {
	t, err := functiontool.New(functiontool.Config{Name: automationToolName, Description: automationDescription},
		func(ctx adkagent.Context, args automationArgs) (automationResult, error) {
			return a.run(ctx, ctx.InvocationID(), args), nil
		})
	if err != nil {
		return nil, err
	}
	return automationTools{a: a, tools: []tool.Tool{t}}, nil
}

type automationTools struct {
	a     *Automations
	tools []tool.Tool
}

func (automationTools) Name() string { return "ha_automations" }

func (t automationTools) Tools(adkagent.ReadonlyContext) ([]tool.Tool, error) {
	if t.a.Home.Configured() && t.a.Enabled != nil && t.a.Enabled() {
		return t.tools, nil
	}
	return nil, nil
}

func (a *Automations) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// who is the turn's station and speaker.
func (a *Automations) who(ctx context.Context) (station, person string, child bool) {
	if a.Turn == nil {
		return "", "", false
	}
	return a.Turn(ctx)
}

// refusal is why this speaker may not write automations at all, "" when they may.
func (a *Automations) refusal(person string, child bool) string {
	switch {
	case child:
		return "Детский режим: автоматизации настраивают только взрослые. Скажи это мягко."
	case person == "" && a.Profiles != nil && a.Profiles():
		return "Голос не узнан: автоматизации настраивает только узнанный взрослый. Пусть скажет просьбу " +
			"подлиннее, чтобы ты узнала голос."
	}
	return ""
}

func (a *Automations) run(ctx context.Context, invocation string, args automationArgs) automationResult {
	if !a.Home.Configured() || a.Enabled == nil || !a.Enabled() {
		return automationResult{Error: "автоматизации голосом выключены в настройках хаба"}
	}
	station, person, child := a.who(ctx)
	if why := a.refusal(person, child); why != "" {
		return automationResult{Error: why}
	}
	ctx, cancel := context.WithTimeout(ctx, automationTimeout)
	defer cancel()
	switch args.Action {
	case "draft":
		return a.draft(ctx, station, person, invocation, args)
	case "save":
		return a.save(ctx, station, person, invocation)
	case "list":
		return a.list(ctx)
	case "delete":
		return a.prepareDelete(ctx, station, person, invocation, args.ID)
	}
	return automationResult{Error: "action: draft|save|list|delete"}
}

// draft checks the item and keeps it for «да».
func (a *Automations) draft(ctx context.Context, station, person, invocation string, args automationArgs) automationResult {
	kind := hass.KindAutomation
	if args.Kind == string(hass.KindScript) {
		kind = hass.KindScript
	} else if args.Kind != "" && args.Kind != string(hass.KindAutomation) {
		return automationResult{Error: "kind: automation|script"}
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(args.Config), &cfg); err != nil || cfg == nil {
		return automationResult{Error: "config должен быть JSON-объектом"}
	}
	id := args.ID
	if id == "" {
		id = automationPrefix + strconv.FormatInt(a.now().UnixMilli(), 36)
	} else if err := a.own(ctx, kind, id); err != nil {
		return automationResult{Error: err.Error()}
	}
	alias, err := a.check(ctx, kind, cfg, person)
	if err != nil {
		return automationResult{Error: err.Error()}
	}
	cfg["description"] = markedDescription(cfg["description"])
	a.keep(station, pendingChange{kind: kind, id: id, alias: alias, config: cfg, person: person, invocation: invocation, at: a.now()})
	return automationResult{Ok: true, ID: id, Ask: "Черновик проверен, но ещё не сохранён. Одним предложением перескажи, " +
		"что и когда он будет делать, и спроси «Сохранить?». save — только после «да» в следующей реплике."}
}

// prepareDelete keeps a deletion of an own item for «да».
func (a *Automations) prepareDelete(ctx context.Context, station, person, invocation, id string) automationResult {
	kind := hass.KindAutomation
	if err := a.own(ctx, kind, id); err != nil {
		kind = hass.KindScript
		if err2 := a.own(ctx, kind, id); err2 != nil {
			return automationResult{Error: err.Error()}
		}
	}
	a.keep(station, pendingChange{kind: kind, id: id, person: person, invocation: invocation, at: a.now()})
	return automationResult{Ok: true, ID: id, Ask: "Ещё не удалено: спроси «Удалить?», save — только после «да»."}
}

func (a *Automations) keep(station string, p pendingChange) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = map[string]pendingChange{}
	}
	a.pending[station] = p
}

// take returns the station's pending change if the same person confirms it in a later turn.
func (a *Automations) take(station, person, invocation string) (pendingChange, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.pending[station]
	switch {
	case !ok || a.now().Sub(p.at) > draftTTL:
		delete(a.pending, station)
		return p, "нечего сохранять: черновика нет или он устарел, начни заново с draft"
	case p.invocation == invocation:
		return p, "сначала перескажи черновик и спроси «Сохранить?»: сохранять можно только после ответа человека"
	case p.person != person:
		return p, "черновик готовил другой человек: пусть подтвердит он"
	}
	delete(a.pending, station)
	return p, ""
}

// save carries out the pending change.
func (a *Automations) save(ctx context.Context, station, person, invocation string) automationResult {
	p, why := a.take(station, person, invocation)
	if why != "" {
		return automationResult{Error: why}
	}
	if p.config == nil {
		if err := a.Home.DeleteConfigItem(ctx, p.kind, p.id); err != nil && !errors.Is(err, hass.ErrNoConfigItem) {
			return automationResult{Error: fmt.Sprintf("Home Assistant не удалил: %v", err)}
		}
		return automationResult{Ok: true, ID: p.id, Done: "удалено"}
	}
	if err := a.Home.SaveConfigItem(ctx, p.kind, p.id, p.config); err != nil {
		return automationResult{Error: fmt.Sprintf("Home Assistant не сохранил: %v", err)}
	}
	res := automationResult{Ok: true, ID: p.id, Done: "сохранено: " + p.alias}
	if !a.appeared(ctx, p.kind, p.id) {
		res.Note = "сохранено, но Home Assistant ещё не показал её: если не заработает, проверь в его интерфейсе"
	}
	return res
}

// appeared waits for the saved item's entity: an automation whose attributes.id is id, a script script.<id>.
func (a *Automations) appeared(ctx context.Context, kind hass.ConfigKind, id string) bool {
	deadline := time.Now().Add(appearWait)
	for {
		if states, err := a.Home.States(ctx); err == nil {
			for _, s := range states {
				if ownEntity(kind, id, s) {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ownEntity reports whether s is the entity of item id.
func ownEntity(kind hass.ConfigKind, id string, s hass.EntityState) bool {
	if kind == hass.KindScript {
		return s.EntityID == "script."+id
	}
	cfgID, _ := s.Attributes["id"].(string)
	return strings.HasPrefix(s.EntityID, "automation.") && cfgID == id
}

// list names the automations and scripts this tool made.
func (a *Automations) list(ctx context.Context) automationResult {
	states, err := a.Home.States(ctx)
	if err != nil {
		return automationResult{Error: fmt.Sprintf("Home Assistant не ответил: %v", err)}
	}
	res := automationResult{Ok: true}
	for _, s := range states {
		domain, object, _ := strings.Cut(s.EntityID, ".")
		id, _ := s.Attributes["id"].(string)
		if domain == string(hass.KindScript) {
			id = object
		}
		if (domain != string(hass.KindAutomation) && domain != string(hass.KindScript)) || !strings.HasPrefix(id, automationPrefix) {
			continue
		}
		name, _ := s.Attributes["friendly_name"].(string)
		res.Items = append(res.Items, automationItem{ID: id, Kind: domain, Name: name, State: s.State})
	}
	if len(res.Items) == 0 {
		res.Note = "созданных тобой автоматизаций и скриптов нет"
	}
	return res
}
