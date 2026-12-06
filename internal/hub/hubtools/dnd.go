package hubtools

import (
	"context"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

type dndArgs struct {
	// on | off | status
	Action string `json:"action"`
	// A room or a station; empty means this speaker.
	Where string `json:"where,omitempty"`
}

type dndResult struct {
	Ok       bool            `json:"ok"`
	Stations []string        `json:"stations,omitempty"`
	State    map[string]bool `json:"state,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func dndTool(h DND) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "do_not_disturb",
		Description: "Режим «не беспокоить» (ночной) колонки: уведомления и объявления молчат, громкость тише; " +
			"будильники и таймеры звучат. action=on|off|status; where — комната или станция, пусто — эта колонка. " +
			"«Не беспокоить» без комнаты на этой колонке хаб включает сам, тул — для другой комнаты и для вопроса о режиме.",
	}, func(ctx adkagent.Context, args dndArgs) (dndResult, error) {
		return runDND(ctx, h, args), nil
	})
}

func runDND(ctx context.Context, h DND, args dndArgs) dndResult {
	if h == nil {
		return dndResult{Error: errNoHub.Error()}
	}
	switch args.Action {
	case "on", "off":
		names, err := h.SetDND(ctx, args.Where, args.Action == "on")
		if err != nil {
			return dndResult{Error: err.Error()}
		}
		return dndResult{Ok: true, Stations: names}
	case "status":
		st, err := h.DNDStatus(ctx, args.Where)
		if err != nil {
			return dndResult{Error: err.Error()}
		}
		return dndResult{Ok: true, State: st}
	}
	return dndResult{Error: "action: on|off|status"}
}
