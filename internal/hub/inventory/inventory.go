// inventory.go — the smart home snapshot for the prompt: every 30 seconds the hub pulls HA's states
// and registries and keeps a compact device list (name, entity_id, room, state). The agent gets it
// in the system prompt, so the LLM sees «лампа в спальне» before calling tools and does not guess
// from English names (found on 2026-10-25: rooms in HA are in English, device names are technical,
// and the GetLiveContext tool did not prevent misses). The list itself is in Russian: it is part of
// the prompt.
//
// The registries (area/entity registry) are in HA's REST since 2023.x; on an older HA they cannot
// be read, and the list then has no rooms but works.
//
// The hub sees the snapshot through its port (hub.Devices): main builds and starts it
// (cmd/cheshire-hub), so the hub does not import the HA client.
package inventory

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Period — how often states are taken. 30 s (the owner's decision, 2026-10-25): longer and the
// prompt lies about a light that was turned off, shorter and HA gets needless load.
const Period = 30 * time.Second

// Domains controlled by voice: the rest (automations, updates, configs) is noise for the prompt.
var actionable = map[string]bool{
	"light": true, "switch": true, "media_player": true, "climate": true,
	"fan": true, "cover": true, "humidifier": true, "scene": true,
	"script": true, "vacuum": true, "lock": true, "input_boolean": true,
}

// Sensors people ask about by voice; energy, diagnostics and other telemetry are not shown.
var usefulSensors = map[string]bool{
	"temperature": true, "humidity": true, "carbon_dioxide": true,
	"illuminance": true, "pressure": true, "battery": true,
}

// roomRu — Russian names of typical rooms: in HA they are English, and people say «в спальне».
// Full names from the area registry take precedence (the user's aliases); this is the fallback.
var roomRu = map[string]string{
	"bedroom": "Спальня", "living_room": "Гостиная", "living room": "Гостиная",
	"kitchen": "Кухня", "bathroom": "Ванная", "hallway": "Прихожая",
	"kids_room": "Детская", "nursery": "Детская", "office": "Кабинет",
	"balcony": "Балкон", "corridor": "Коридор", "toilet": "Туалет",
}

// Inventory — the cache of HA devices and its refresh.
type Inventory struct {
	home *hass.Client
	log  *slog.Logger
	// observe — the start of a snapshot, returns its outcome (span, metrics); nil means none.
	observe func(ctx context.Context) (context.Context, func(ok bool))

	mu    sync.RWMutex
	text  string          // the list ready for the prompt; "" means not built yet
	known map[string]bool // entity_ids from this list that HA confirmed as exposed
	// warned — we already said that HA did not return the list of exposed entities.
	warned bool
	// okAt and entities — the last successful snapshot (UI: ha_connected, inventory_at).
	okAt     time.Time
	entities int
	failing  bool
	// vocab — every entity's id and names and the area names of the last snapshot (Vocabulary).
	vocab Vocabulary
	// places — every entity's spoken name and room of the last snapshot (describe.go).
	places map[string]place
	// homePlace — zone.home's coordinates, read at homeAt (home.go); zero homeAt means not yet.
	homePlace hass.Place
	homeAt    time.Time
}

// Vocabulary — what the home calls its devices and rooms: problem reports replace these words
// before anything leaves the hub (internal/hub/reporting, internal/redact). All entities, not only
// the ones the prompt shows: a tool error may name any of them.
type Vocabulary struct {
	Entities []Entity
	Areas    []string
	// Home — zone.home's coordinates (home.go); nil before they are read.
	Home *hass.Place
}

// Entity — an entity id with its friendly name and aliases.
type Entity struct {
	ID    string
	Names []string
}

// New — the snapshot of HA home; observe — the start of a snapshot and its outcome (Observer), nil
// means none. Without HA (home nil, no HASS_TOKEN) there is no snapshot: nil, and all methods give
// empty answers; the agent works with tools as before.
func New(home *hass.Client, log *slog.Logger, observe func(context.Context) (context.Context, func(ok bool))) *Inventory {
	if home == nil {
		return nil
	}
	return &Inventory{home: home, log: log, observe: observe}
}

// Start — snapshots in the background: right away and then every Period while ctx is alive.
func (inv *Inventory) Start(ctx context.Context) {
	if inv == nil {
		return
	}
	go func() {
		// The first snapshot is in the background too: an HA that takes its time does not hold up
		// the hub's start. A turn before it goes without the device list, through tools, as when HA is down.
		inv.refresh(ctx)
		t := time.NewTicker(Period)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				inv.refresh(ctx)
			}
		}
	}()
}

// Observer — an ha.inventory span of tracer for every snapshot (an error gives status Error) and
// the snapshot's outcome into record (metric).
func Observer(tracer trace.Tracer, record func(ctx context.Context, ok bool)) func(context.Context) (context.Context, func(bool)) {
	return func(ctx context.Context) (context.Context, func(bool)) {
		ctx, span := tracer.Start(ctx, "ha.inventory")
		return ctx, func(ok bool) {
			if !ok {
				span.SetStatus(codes.Error, "refresh failed")
			}
			span.End()
			record(ctx, ok)
		}
	}
}

// Refresh — an extra snapshot (after an alias change by voice: the next utterance «включи ночник»
// already finds the lamp without waiting for the 30 s tick).
func (inv *Inventory) Refresh() {
	if inv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inv.refresh(ctx)
}

// Text — the current device list for the prompt.
func (inv *Inventory) Text() string {
	if inv == nil {
		return ""
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	return inv.text
}

// refresh — a snapshot: states + rooms.
func (inv *Inventory) refresh(ctx context.Context) {
	done := func(bool) {}
	if inv.observe != nil {
		ctx, done = inv.observe(ctx)
	}
	snap, err := inv.fetch(ctx)
	done(err == nil)
	if err != nil {
		inv.mu.Lock()
		first := !inv.failing
		inv.failing = true
		inv.mu.Unlock()
		// The first failure is Warn, after that Debug: otherwise a down HA writes a line every 30 s.
		if first {
			inv.log.Warn("HA inventory unavailable", "err", err)
		} else {
			inv.log.Debug("HA inventory still unavailable", "err", err)
		}
		return
	}
	inv.mu.Lock()
	changed := inv.text != snap.text
	inv.text = snap.text
	inv.known = snap.known
	inv.vocab = snap.vocab
	inv.places = snap.places
	inv.okAt, inv.entities, inv.failing = time.Now(), snap.lines, false
	inv.mu.Unlock()
	if changed { // states change every 30 s, so quieter: Debug
		inv.log.Debug("HA inventory updated", "bytes", len(snap.text))
	}
	inv.refreshHome(ctx)
}

// Known — the entity is in the list the model sees, and HA confirmed it is exposed to Assist. Not
// confirmed (the registry is unavailable, an old HA) gives false: home_control then refuses, and
// the model goes through the Assist tools, where HA itself holds the boundary.
func (inv *Inventory) Known(entityID string) bool {
	if inv == nil {
		return false
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	return inv.known[entityID]
}

// Status — when the last successful snapshot was and how many devices it has; zero if there was none.
func (inv *Inventory) Status() (time.Time, int) {
	if inv == nil {
		return time.Time{}, 0
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	return inv.okAt, inv.entities
}

// Vocabulary — the names of the last snapshot; empty before the first one or without HA.
func (inv *Inventory) Vocabulary() Vocabulary {
	if inv == nil {
		return Vocabulary{}
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	v := inv.vocab
	if !inv.homeAt.IsZero() {
		p := inv.homePlace
		v.Home = &p
	}
	return v
}

// snapshot is what one refresh reads: the prompt's list, the exposed entities, the line count, the
// names for reports and each entity's name and room (Describe).
type snapshot struct {
	text   string
	known  map[string]bool
	lines  int
	vocab  Vocabulary
	places map[string]place
}

func (inv *Inventory) fetch(ctx context.Context) (snapshot, error) {
	devices, err := inv.home.Devices(ctx)
	if err != nil {
		return snapshot{}, err
	}
	areas := inv.home.Areas(ctx) // may be empty, not an error
	inv.addAliases(ctx, devices)
	g := groupByArea(devices, areas)
	if len(g.known) == 0 && len(g.byArea)+len(g.noArea) > 0 {
		inv.warnNoExposure()
	}
	return snapshot{text: g.text(areas), known: g.known, lines: g.lines, vocab: vocabularyOf(devices, areas),
		places: placesOf(devices, areas)}, nil
}

func vocabularyOf(devices []hass.Device, areas map[string]string) Vocabulary {
	var v Vocabulary
	for _, d := range devices {
		e := Entity{ID: d.EntityID}
		if d.FriendlyName != "" && !strings.EqualFold(d.FriendlyName, d.EntityID) {
			e.Names = append(e.Names, d.FriendlyName)
		}
		v.Entities = append(v.Entities, Entity{ID: e.ID, Names: append(e.Names, d.Aliases...)})
	}
	for _, name := range areas {
		if name != "" {
			v.Areas = append(v.Areas, name)
		}
	}
	sort.Strings(v.Areas)
	return v
}

// addAliases — aliases of voice (filtered) entities: HA 2026.x returns them only with a
// per-entity get, so one connection for all of them.
func (inv *Inventory) addAliases(ctx context.Context, devices []hass.Device) {
	var wantIDs []string
	for _, d := range devices {
		if _, ok := deviceLine(d); ok {
			wantIDs = append(wantIDs, d.EntityID)
		}
	}
	aliases := inv.home.EntityAliasesBatch(ctx, wantIDs)
	for i := range devices {
		if al, ok := aliases[devices[i].EntityID]; ok {
			devices[i].Aliases = al
		}
	}
}

// areaGroups — the device lines for the prompt by room and without a room; known — the ones exposed
// to Assist; lines — how many lines in total.
type areaGroups struct {
	byArea map[string][]string
	noArea []string
	known  map[string]bool
	lines  int
}

func groupByArea(devices []hass.Device, areas map[string]string) areaGroups {
	g := areaGroups{byArea: map[string][]string{}, known: map[string]bool{}}
	for _, d := range devices {
		line, ok := deviceLine(d)
		if !ok {
			continue
		}
		g.lines++
		if d.Exposed {
			g.known[d.EntityID] = true
		}
		if name, ok := areas[d.AreaID]; ok && name != "" {
			g.byArea[d.AreaID] = append(g.byArea[d.AreaID], line)
		} else {
			g.noArea = append(g.noArea, line)
		}
	}
	return g
}

// text — the list for the prompt: rooms by id, then devices without a room.
func (g areaGroups) text(areas map[string]string) string {
	var b strings.Builder
	ids := make([]string, 0, len(g.byArea))
	for id := range g.byArea {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(&b, "%s: %s\n", areaTitle(areas[id]), strings.Join(g.byArea[id], ", "))
	}
	if len(g.noArea) > 0 {
		fmt.Fprintf(&b, "Без комнаты: %s\n", strings.Join(g.noArea, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (inv *Inventory) warnNoExposure() {
	inv.mu.Lock()
	first := !inv.warned
	inv.warned = true
	inv.mu.Unlock()
	if first {
		inv.log.Warn("HA did not return entities exposed to Assist: home_control will refuse, control only through Assist")
	}
}

// areaTitle — the room's name with a Russian duplicate if it is English in HA: «bedroom / Спальня»,
// so the model links «в спальне» and bedroom in one place of the list, without a dictionary in its head.
func areaTitle(name string) string {
	if ru, ok := roomRu[strings.ToLower(strings.TrimSpace(name))]; ok && ru != name {
		return name + " / " + ru
	}
	return name
}

// deviceLine — a device line for the prompt; ok=false means not for voice.
func deviceLine(d hass.Device) (string, bool) {
	parts := strings.SplitN(d.EntityID, ".", 2)
	if len(parts) != 2 {
		return "", false
	}
	domain, object := parts[0], parts[1]
	// What is not exposed to Assist is not available to voice: no reason to show it to the model.
	if d.Hidden {
		return "", false
	}
	if !actionable[domain] && (domain != "sensor" || !usefulSensors[d.DeviceClass]) {
		return "", false
	}
	// unavailable ones are not shown: a miss on a lamp that is "unplugged" is a guaranteed
	// «не нашлось»
	if d.State == "unavailable" || d.State == "unknown" {
		return "", false
	}
	// the Cheshire station itself is not a controllable object
	if strings.Contains(d.EntityID, "cheshire") {
		return "", false
	}
	name := d.FriendlyName
	if name == "" || strings.EqualFold(name, d.EntityID) {
		name = object
	}
	state := ""
	if domain != "sensor" { // sensor values go stale, so names only
		state = d.State
	}
	// aliases (colloquial names from HA): the agent finds the device by them («включи ночник»); the
	// user sets them by voice with the device_alias tool
	if len(d.Aliases) > 0 {
		name += " [" + strings.Join(d.Aliases, ", ") + "]"
	}
	if state != "" {
		return fmt.Sprintf("%s (%s, %s)", name, d.EntityID, state), true
	}
	return fmt.Sprintf("%s (%s)", name, d.EntityID), true
}
