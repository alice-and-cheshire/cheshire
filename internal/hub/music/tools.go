// tools.go — the agent's tools: play music, control it, what is playing. The Web API goes through
// the manager (WebAPI is an interface for the tests); Spot nil means Spotify is not configured, and
// the tools tell the model so rather than crash. Descriptions, schema hints and results are in
// Russian, like the agent's prompt.
package music

import (
	"context"
	"fmt"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Tools — all three music tools.
func Tools(spot *Spotify) ([]tool.Tool, error) {
	var out []tool.Tool
	for _, mk := range []func() (tool.Tool, error){
		(&PlayTool{Spot: spot}).Tool, (&ControlTool{Spot: spot}).Tool, (&NowTool{Spot: spot}).Tool,
	} {
		t, err := mk()
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// stationByRoom — a station by the name of a room or speaker, in any case: «ванная», «в ванной»,
// «Кабинет», «на кухне». The first four letters of the words are compared: in Russian room names the
// case changes only the ending. Ambiguous or not found gives "".
func (s *Spotify) stationByRoom(room string) (string, []string) {
	stem := func(w string) string {
		r := []rune(strings.ToLower(strings.TrimSpace(w)))
		return string(r[:min(len(r), 4)])
	}
	var names []string
	for _, st := range s.stations.List() {
		names = append(names, st.Name)
	}
	found := ""
	for _, w := range strings.Fields(room) {
		if len([]rune(w)) < 4 {
			continue // the prepositions «в», «на»
		}
		for _, st := range s.stations.List() {
			if stem(w) == stem(st.Name) {
				if found != "" && found != st.DeviceID {
					return "", names
				}
				found = st.DeviceID
			}
		}
	}
	return found, names
}

// resolveTarget — the tool's speaker: the named room or the turn's station.
func (s *Spotify) resolveTarget(ctx context.Context, room string) (string, string) {
	if strings.TrimSpace(room) == "" {
		if id := s.targetDevice(ctx); id != "" {
			return id, ""
		}
		return "", "нет колонок онлайн"
	}
	id, names := s.stationByRoom(room)
	if id == "" {
		return "", fmt.Sprintf("нет колонки «%s»; колонки: %s", room, strings.Join(names, ", "))
	}
	if s.stations.Online(id) == nil {
		return "", fmt.Sprintf("колонка «%s» сейчас не на связи", s.DeviceName(id))
	}
	return id, ""
}

// targetDevice — the turn's station; outside a turn (never happens: tools are called from a turn), the first online one.
func (s *Spotify) targetDevice(ctx context.Context) string {
	if id := s.stations.TurnDevice(ctx); id != "" {
		return id
	}
	for _, st := range s.stations.List() {
		if s.stations.Online(st.DeviceID) != nil {
			return st.DeviceID
		}
	}
	return ""
}

// PlayTool — spotify_play.
type PlayTool struct {
	Spot *Spotify
}

// spotifyPlayArgs — play.
type spotifyPlayArgs struct {
	Query   string `json:"query,omitempty" jsonschema:"Только название, без слов «включи» и «музыку» и без обращения «Алиса», если не просят группу с таким именем. Пусто: любимые треки вперемешку."`
	Kind    string `json:"kind,omitempty" jsonschema:"artist (группа или исполнитель), track (песня), album или playlist. Если из фразы неясно, не указывай."`
	Shuffle bool   `json:"shuffle,omitempty" jsonschema:"Только если просят вперемешку или в случайном порядке."`
	Room    string `json:"room,omitempty" jsonschema:"Комната или колонка, если просят включить там, а не здесь («в ванной», «в спальне», «на кабинете»). Пусто: колонка, с которой говорят."`
}

// spotifyPlayResult — the result.
type spotifyPlayResult struct {
	Ok      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Playing string `json:"playing,omitempty"` // what started playing
	Station string `json:"station,omitempty"` // on which speaker
	Account string `json:"account,omitempty"` // from which Spotify account
	Note    string `json:"note,omitempty"`    // why not from the speaker's account
}

func (t *PlayTool) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "spotify_play",
		Description: "Включить музыку Spotify на этой или на другой колонке дома (room: «включи музыку в ванной»): " +
			"заиграет очередь, «дальше» переключает. Играет с аккаунта Spotify того, кто говорит, если он у него привязан, " +
			"иначе с общего. " +
			"«Включи музыку» — без query, любимые треки вперемешку. «Включи Сплин» — query «Сплин», kind artist. " +
			"«Включи песню Группа крови» — kind track, потом пойдут другие песни исполнителя. " +
			"Плейлист и альбом — kind playlist и album. Ошибка «ничего не нашлось» — попробуй проще " +
			"(только имя исполнителя или трека). В playing то, что включилось: если это не то, что просили, скажи об этом. " +
			"Есть note — коротко передай его.",
	}, func(ctx adkagent.Context, args spotifyPlayArgs) (spotifyPlayResult, error) {
		return t.Spot.play(ctx, args), nil
	})
}

// speakerAccount — the speaker's account: their own if it is linked and can play (for a personal
// one, the device has connected at least once), otherwise the default account with a note.
func (s *Spotify) speakerAccount(ctx context.Context) (musicaccounts.Account, string, error) {
	note := ""
	if acc, ok := s.accounts.ForPerson(s.stations.TurnPerson(ctx)); ok && acc.RefreshToken != "" {
		if acc.Default || s.paired(keyFor("", acc)) {
			return acc, "", nil
		}
		note = accountNote(acc)
	}
	def, ok := s.accounts.Default()
	if !ok || def.RefreshToken == "" {
		return musicaccounts.Account{}, "", errNotLinked
	}
	return def, note, nil
}

// play — the body of spotify_play. The station goes to the speaker's account at once: the previous
// music on it (another account's) is paused.
func (s *Spotify) play(ctx context.Context, args spotifyPlayArgs) spotifyPlayResult {
	if s == nil || s.accounts == nil && s.webAPI == nil {
		return spotifyPlayResult{Ok: false, Error: "Spotify не настроен или не привязан"}
	}
	acc, note, err := s.speakerAccount(ctx)
	if err != nil {
		return spotifyPlayResult{Ok: false, Error: "Spotify не настроен или не привязан"}
	}
	// it plays where it was asked, unless another room was named
	deviceID, why := s.resolveTarget(ctx, args.Room)
	if deviceID == "" {
		return spotifyPlayResult{Ok: false, Error: why}
	}
	name := s.DeviceName(deviceID)
	api, devID, err := s.prepare(ctx, deviceID, acc)
	if err != nil {
		return spotifyPlayResult{Ok: false, Error: err.Error()}
	}
	if prev := s.claimForPlay(deviceID, acc.ID); prev != "" {
		s.yieldStation(ctx, deviceID, prev)
	}
	playing, err := api.Play(ctx, devID, spotify.PlayRequest{
		Query: args.Query, Kind: args.Kind, Shuffle: args.Shuffle,
	})
	if err != nil {
		s.log.Warn("spotify: playback failed", "station", name, "account", acc.ID, "query", args.Query, "kind", args.Kind, "err", err)
		return spotifyPlayResult{Ok: false, Error: err.Error()}
	}
	s.log.Info("spotify: starting playback", "station", name, "account", acc.ID, "query", args.Query, "kind", args.Kind,
		"title", playing.Title, "queue", playing.Queue)
	if playing.Warn != nil {
		s.log.Warn("spotify: playback started with warnings", "station", name, "err", playing.Warn)
	}
	return spotifyPlayResult{Ok: true, Playing: playing.Title, Station: name, Account: acc.Label(), Note: note}
}

// ControlTool — pause/next/previous/stop/like.
type ControlTool struct {
	Spot *Spotify
}

// spotifyControlArgs — control.
type spotifyControlArgs struct {
	// pause | resume | next | previous | stop | like | unlike.
	Action string `json:"action"`
	Room   string `json:"room,omitempty" jsonschema:"Комната или колонка, если просят управлять музыкой там, а не здесь. Пусто: колонка, с которой говорят."`
}

type spotifyControlResult struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Track — what was liked or removed from the favourites.
	Track string `json:"track,omitempty"`
}

func (t *ControlTool) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "spotify_control",
		Description: "Управление музыкой: pause (пауза), resume (продолжить), " +
			"next (следующий), previous (предыдущий), stop (выключить), like (лайк: трек в любимые того, кто говорит), " +
			"unlike (убрать из любимых); room — на другой колонке («выключи музыку в ванной»).",
	}, func(ctx adkagent.Context, args spotifyControlArgs) (spotifyControlResult, error) {
		return t.Spot.controlTool(ctx, args), nil
	})
}

// controlTool — the body of spotify_control. It controls the music of the account it belongs to on
// the station: a pause from another person pauses what is playing. Like puts the playing track into
// the speaker's favourites (with their account), and an unknown voice likes into the music's account.
func (s *Spotify) controlTool(ctx context.Context, args spotifyControlArgs) spotifyControlResult {
	if s == nil {
		return spotifyControlResult{Ok: false, Error: "Spotify не настроен или не привязан"}
	}
	deviceID, why := s.resolveTarget(ctx, args.Room)
	if deviceID == "" {
		return spotifyControlResult{Ok: false, Error: why}
	}
	playing, ok := s.stationAccount(deviceID)
	if !ok || s.api(playing.ID) == nil {
		return spotifyControlResult{Ok: false, Error: "Spotify не настроен или не привязан"}
	}
	switch args.Action {
	case "like", "unlike":
		return s.likeTool(ctx, playing, args.Action == "like")
	}
	if err := s.controlAs(ctx, deviceID, playing, args.Action); err != nil {
		return spotifyControlResult{Ok: false, Error: err.Error()}
	}
	return spotifyControlResult{Ok: true}
}

// likeTool — likes the track playing from account playing into the speaker's library.
func (s *Spotify) likeTool(ctx context.Context, playing musicaccounts.Account, like bool) spotifyControlResult {
	np, err := s.api(playing.ID).NowPlaying(ctx)
	if err != nil || np == nil || np.Item.URI == "" {
		return spotifyControlResult{Ok: false, Error: "сейчас ничего не играет"}
	}
	into := playing
	if acc, ok := s.accounts.ForPerson(s.stations.TurnPerson(ctx)); ok && acc.RefreshToken != "" {
		into = acc
	}
	api := s.api(into.ID)
	if like {
		err = api.Like(ctx, np.Item.URI)
	} else {
		err = api.Unlike(ctx, np.Item.URI)
	}
	if err != nil {
		return spotifyControlResult{Ok: false, Error: err.Error()}
	}
	s.log.Info("spotify: like", "like", like, "account", into.ID, "track", np.TrackString())
	return spotifyControlResult{Ok: true, Track: np.TrackString()}
}

// NowTool — "what is playing".
type NowTool struct {
	Spot *Spotify
}

type spotifyNowArgs struct{}

type spotifyNowResult struct {
	Playing string `json:"playing"` // empty = not playing
	Device  string `json:"device"`
	Account string `json:"account,omitempty"`
}

func (t *NowTool) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name:        "spotify_now",
		Description: "Что сейчас играет на колонке (трек, исполнитель, с чьего аккаунта).",
	}, func(ctx adkagent.Context, args spotifyNowArgs) (spotifyNowResult, error) {
		return t.Spot.now(ctx), nil
	})
}

// now — the body of spotify_now: the account of the music on the turn's station (without it, the speaker's).
func (s *Spotify) now(ctx context.Context) spotifyNowResult {
	if s == nil {
		return spotifyNowResult{}
	}
	var acc musicaccounts.Account
	ok := false
	if id := s.ownerOf(s.targetDevice(ctx)); id != "" {
		acc, ok = s.accounts.Get(id)
	}
	if !ok {
		var err error
		if acc, _, err = s.speakerAccount(ctx); err != nil {
			return spotifyNowResult{}
		}
	}
	api := s.api(acc.ID)
	if api == nil {
		return spotifyNowResult{}
	}
	np, err := api.NowPlaying(ctx)
	if err != nil || np == nil {
		return spotifyNowResult{}
	}
	return spotifyNowResult{Playing: np.TrackString(), Device: np.Device.Name, Account: acc.Label()}
}
