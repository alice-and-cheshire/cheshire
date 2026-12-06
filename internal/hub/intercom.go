// intercom.go — agent tools the hub executes (internal/hub/hubtools): intercom («скажи в спальне,
// что ужин готов») and do-not-disturb in a named room. The person names the place however they
// like: «в спальне», «Кабинет», «bedroom»; it is matched against the registry's names and rooms by
// word stem, without declensions.
package hub

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// everywhere — words meaning "at all stations".
var everywhere = wordSet("все", "всем", "всех", "везде", "всюду", "everywhere", "all", "дом", "доме")

// placePrepositions — prepositions before a place: «в спальне», «на кухне».
var placePrepositions = wordSet("в", "во", "на", "у", "по")

// placeWords — the place as words, without prepositions and punctuation.
func placeWords(place string) []string {
	var out []string
	for _, w := range strings.Fields(normPhrase(place)) {
		if !placePrepositions[w] {
			out = append(out, w)
		}
	}
	return out
}

// isEverywhere — the place means "everywhere".
func isEverywhere(place string) bool {
	words := placeWords(place)
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if !everywhere[w] && w != "станциях" && w != "колонках" && w != "комнатах" {
			return false
		}
	}
	return true
}

// sameStem — words of one stem: the common part is at least four letters long and differs from
// each word by at most the last two characters («спальне» ~ «спальня», «ванной» ~ «ванная»,
// «кабинете» ~ «кабинет»).
func sameStem(a, b string) bool {
	if a == b {
		return true
	}
	ra, rb := []rune(a), []rune(b)
	n := 0
	for n < len(ra) && n < len(rb) && ra[n] == rb[n] {
		n++
	}
	return n >= 4 && len(ra)-n <= 2 && len(rb)-n <= 2
}

// placeMatches — the place from the request names this station: every word of the place is in the
// station's name, room or device_id.
func placeMatches(place string, st *stations.Station) bool {
	words := placeWords(place)
	if len(words) == 0 {
		return false
	}
	var names []string
	for _, s := range []string{st.Name, st.Room, st.DeviceID} {
		names = append(names, strings.Fields(normPhrase(strings.ReplaceAll(s, "_", " ")))...)
	}
	for _, w := range words {
		found := false
		for _, n := range names {
			if sameStem(w, n) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// resolvePlaces — the stations of the places from the request, and the places with no station.
// "Everywhere" means all except the turn's station (unless it is the only one): the speaker hears
// themselves anyway.
func resolvePlaces(ctx context.Context, reg *stations.Registry, places []string) (out []*stations.Station, missing []string) {
	seen := map[string]bool{}
	add := func(st *stations.Station) {
		if !seen[st.DeviceID] {
			seen[st.DeviceID] = true
			out = append(out, st)
		}
	}
	here := turnStation(ctx)
	for _, place := range places {
		if isEverywhere(place) {
			for _, st := range allBut(reg, here) {
				add(st)
			}
			continue
		}
		found := placeStationsOf(reg, place)
		for _, st := range found {
			add(st)
		}
		if len(found) == 0 && utf8.RuneCountInString(strings.TrimSpace(place)) > 0 {
			missing = append(missing, strings.TrimSpace(place))
		}
	}
	return out, missing
}

// allBut — the registry's stations for "everywhere": without the turn's station here, unless it is the only one.
func allBut(reg *stations.Registry, here *stationSession) []*stations.Station {
	all := reg.List()
	out := make([]*stations.Station, 0, len(all))
	for _, st := range all {
		if here != nil && st.DeviceID == here.st.DeviceID && len(all) > 1 {
			continue
		}
		out = append(out, st)
	}
	return out
}

// placeStationsOf — the registry's stations the place names.
func placeStationsOf(reg *stations.Registry, place string) []*stations.Station {
	var out []*stations.Station
	for _, st := range reg.List() {
		if placeMatches(place, st) {
			out = append(out, st)
		}
	}
	return out
}

// Intercom — a phrase at the places from the request. It plays in the background: the model's
// answer does not wait for other stations, which may be finishing their own answer.
func (r *TurnRouter) Intercom(ctx context.Context, places []string, text string) (hubtools.IntercomResult, error) {
	targets, missing := resolvePlaces(ctx, r.c.reg, places)
	res := hubtools.IntercomResult{Missing: missing}
	bg := context.WithoutCancel(ctx)
	for _, st := range targets {
		sess := r.c.snapshotSession(st.DeviceID)
		switch {
		case sess == nil:
			res.Offline = append(res.Offline, st.Name)
		case r.quiet.DND.DNDOn(st.DeviceID):
			res.DND = append(res.DND, st.Name)
			r.metrics.Features().AddDNDDropped(ctx, st.Name, "intercom")
		default:
			res.Spoken = append(res.Spoken, st.Name)
			go func() { _ = r.say.announceOne(bg, sess, "intercom", announcement{text: text, chime: true}) }()
		}
	}
	if len(targets) == 0 && len(missing) == 0 {
		return res, errors.New("не понятно, где сказать") // Russian: the model reads it
	}
	return res, nil
}

// placeStations — the place's stations; "" means the turn's station. Errors are Russian: the
// model reads them.
func placeStations(ctx context.Context, reg *stations.Registry, place string) ([]*stations.Station, error) {
	if strings.TrimSpace(place) == "" {
		s := turnStation(ctx)
		if s == nil {
			return nil, errors.New("станция хода неизвестна")
		}
		return []*stations.Station{s.st}, nil
	}
	targets, missing := resolvePlaces(ctx, reg, []string{place})
	if len(targets) == 0 {
		return nil, errors.New("в «" + strings.Join(missing, ", ") + "» нет колонки")
	}
	return targets, nil
}

func (r *TurnRouter) SetDND(ctx context.Context, place string, on bool) ([]string, error) {
	targets, err := placeStations(ctx, r.c.reg, place)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, st := range targets {
		if err := r.quiet.DND.SetDND(ctx, st.DeviceID, on, "tool"); err != nil {
			return names, err
		}
		names = append(names, st.Name)
	}
	return names, nil
}

func (r *TurnRouter) DNDStatus(ctx context.Context, place string) (map[string]bool, error) {
	targets, err := placeStations(ctx, r.c.reg, place)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, st := range targets {
		out[st.Name] = r.quiet.DND.DNDOn(st.DeviceID)
	}
	return out, nil
}
