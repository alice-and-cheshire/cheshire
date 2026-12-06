package hubtools

import (
	"context"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

type sleepArgs struct {
	// set | cancel | status
	Action string `json:"action"`
	// set: in how many minutes to turn off.
	Minutes int `json:"minutes,omitempty"`
}

type sleepResult struct {
	Ok    bool   `json:"ok"`
	At    string `json:"stops_at,omitempty"` // "23:45" by the home clock
	Error string `json:"error,omitempty"`
}

func sleepTool(h Sleep, loc *time.Location) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "sleep_timer",
		Description: "Таймер сна этой колонки: «выключи музыку через 30 минут». Последние полминуты звук " +
			"плавно затихает, потом музыка и шум останавливаются, громкость возвращается. action=set (minutes 1..480), " +
			"cancel — снять, status — когда выключится.",
	}, func(ctx adkagent.Context, args sleepArgs) (sleepResult, error) {
		return runSleep(ctx, h, loc, args), nil
	})
}

func runSleep(ctx context.Context, h Sleep, loc *time.Location, args sleepArgs) sleepResult {
	if h == nil {
		return sleepResult{Error: errNoHub.Error()}
	}
	switch args.Action {
	case "set":
		if args.Minutes < 1 || args.Minutes > 480 {
			return sleepResult{Error: "minutes 1..480"}
		}
		at, err := h.SleepTimer(ctx, time.Duration(args.Minutes)*time.Minute)
		if err != nil {
			return sleepResult{Error: err.Error()}
		}
		return sleepResult{Ok: true, At: homeClock(at, loc)}
	case "cancel":
		if _, err := h.SleepTimer(ctx, 0); err != nil {
			return sleepResult{Error: err.Error()}
		}
		return sleepResult{Ok: true}
	case "status":
		at := h.SleepTimerStatus(ctx)
		return sleepResult{Ok: true, At: homeClock(at, loc)}
	}
	return sleepResult{Error: "action: set|cancel|status"}
}

// homeClock — the time as on the home clock loc; zero gives empty.
func homeClock(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	return t.In(loc).Format("15:04")
}
