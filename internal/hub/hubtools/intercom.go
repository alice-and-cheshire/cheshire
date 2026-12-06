package hubtools

import (
	"context"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

type intercomArgs struct {
	// Where: rooms or stations («спальня», «кабинет»); ["всем"] means all stations.
	Where []string `json:"where"`
	// What to say, in the third person and in full: «Ужин готов, идите есть».
	Text string `json:"text"`
}

type intercomResult struct {
	Ok      bool     `json:"ok"`
	Spoken  []string `json:"spoken,omitempty"`
	Offline []string `json:"offline,omitempty"`
	DND     []string `json:"do_not_disturb,omitempty"`
	Missing []string `json:"no_station_in,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func intercomTool(h Intercom) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "announce",
		Description: "Сказать фразу на ДРУГИХ колонках дома (интерком): «скажи в спальне, что ужин готов», " +
			"«скажи всем, что выходим». where — комнаты или станции; [\"всем\"] — на всех, кроме этой. " +
			"text — что сказать, целиком и от третьего лица. В ответе: где прозвучит (spoken), какие колонки " +
			"не на связи (offline), где «не беспокоить» (do_not_disturb) и где колонки нет (no_station_in) — " +
			"скажи человеку, если где-то не вышло.",
	}, func(ctx adkagent.Context, args intercomArgs) (intercomResult, error) {
		return runIntercom(ctx, h, args), nil
	})
}

func runIntercom(ctx context.Context, h Intercom, args intercomArgs) intercomResult {
	if h == nil {
		return intercomResult{Error: errNoHub.Error()}
	}
	text := strings.TrimSpace(args.Text)
	if text == "" || len(args.Where) == 0 {
		return intercomResult{Error: "нужны where и text"}
	}
	r, err := h.Intercom(ctx, args.Where, text)
	if err != nil {
		return intercomResult{Error: err.Error()}
	}
	return intercomResult{Ok: len(r.Spoken) > 0, Spoken: r.Spoken, Offline: r.Offline, DND: r.DND, Missing: r.Missing}
}
