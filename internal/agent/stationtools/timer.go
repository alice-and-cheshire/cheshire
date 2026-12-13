// timer.go holds the timer and stopwatch tools: commands go to the station
// of the current turn (the Send callback), the station counts down on its display and
// sends events that the hub speaks (TimerFired/StopwatchStopped).
package stationtools

import (
	"context"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/durationpb"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// TimerCommander delivers timer commands to the station.
type TimerCommander struct {
	// Send is a command to the station the turn comes from (not a broadcast: the timer
	// must fire where it was set).
	Send func(ctx context.Context, cmd *stationv1.Command) error
	// List returns the active timers of the current turn's station (kind=timer).
	List func(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error)
	// Control silences a ringing timer (AlarmControl STOP); nil means the tool says
	// this is unavailable.
	Control func(ctx context.Context, timerID string, action stationv1.AlarmAction, snooze time.Duration) error
	// Location is the zone the list shows times in; nil means the process zone.
	Location *time.Location
	// People tells who is speaking and whose timers these are («мои таймеры»).
	People People
	// Now is the clock of what is left on a timer (tests); nil means time.Now.
	Now func() time.Time
}

// timerArgs is what the model asks to do with a timer.
type timerArgs struct {
	// set | cancel | list | stop
	Action string `json:"action"`
	// Duration in seconds (for set).
	Seconds int `json:"seconds,omitempty"`
	// Label («паста», «перекур»), spoken when the timer fires.
	Label string `json:"label,omitempty"`
	// cancel: timer id from list.
	Id string `json:"id,omitempty"`
	// cancel: remove all timers (alarms and reminders stay).
	All bool `json:"all,omitempty"`
	// list: only the speaker's timers («мои таймеры»).
	Mine bool `json:"mine,omitempty"`
}

// Tool registers timer with the agent.
func (t *TimerCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "timer",
		Description: "Поставить, снять или перечислить таймеры. Таймер идёт на дисплее станции " +
			"(обратный отсчёт), по истечении она замигает нулями и скажет вслух. " +
			"action=set — поставить (обязательно seconds; label — что по таймеру, «таймер на пасту»); " +
			cancelDescription + "action=list — какие стоят (mine=true — только того, кто говорит: «мои таймеры»); " +
			"у каждого left — сколько осталось, уже словами: на «сколько осталось?» читай left как есть, сам не пересчитывай. action=stop — заглушить таймер, который звенит. " +
			"Будильники на время суток — не этот тул (alarm), напоминания — reminder.",
	}, func(ctx adkagent.Context, args timerArgs) (timerResult, error) {
		return t.run(ctx, args), nil
	})
}

func (t *TimerCommander) run(ctx context.Context, args timerArgs) timerResult {
	if t.Send == nil {
		return timerResult{Error: "станция недоступна"}
	}
	s := schedules{kind: kindTimer, send: t.Send, list: t.List, loc: homeOr(t.Location), people: t.People, now: t.Now}
	switch args.Action {
	case "set":
		if args.Seconds <= 0 {
			return timerResult{Error: "нужен seconds > 0"}
		}
		id := "t" + nowID()
		err := t.Send(ctx, &stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
			TimerId: id, Label: args.Label, Kind: kindTimer,
			When: &stationv1.SetTimer_After{After: durationpb.New(time.Duration(args.Seconds) * time.Second)},
		}}})
		if err != nil {
			return timerResult{Error: err.Error()}
		}
		return timerResult{Ok: true, TimerId: id, Seconds: args.Seconds}
	case "cancel":
		out := s.cancel(ctx, strings.TrimSpace(args.Id), args.All)
		return timerResult{Ok: out.problem == "", Cancelled: out.cancelled, Timers: out.choices, Error: out.problem}
	case "list":
		list, err := s.listed(ctx, args.Mine)
		if err != nil {
			return timerResult{Error: err.Error()}
		}
		return timerResult{Ok: true, Timers: list}
	case "stop":
		out := s.ring(ctx, t.Control, strings.TrimSpace(args.Id), stationv1.AlarmAction_ALARM_ACTION_STOP, 0)
		if out.problem != "" {
			return timerResult{Error: out.problem, Timers: out.choices}
		}
		return timerResult{Ok: true, TimerId: out.id}
	}
	return timerResult{Error: "action: set|cancel|list|stop"}
}

// StopwatchCommander is the stopwatch: start/stop, the hub speaks the result.
type StopwatchCommander struct {
	Send func(ctx context.Context, cmd *stationv1.Command) error
}

// stopwatchArgs is the stopwatch action.
type stopwatchArgs struct {
	// start | stop
	Action string `json:"action"`
}

// Tool registers stopwatch with the agent.
func (s *StopwatchCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "stopwatch",
		Description: "Секундомер станции: start — запустить с нуля (идёт на дисплее, прямой отсчёт), " +
			"stop — остановить; сколько набежало, скажу вслух.",
	}, func(ctx adkagent.Context, args stopwatchArgs) (stopwatchResult, error) {
		return s.run(ctx, args), nil
	})
}

func (s *StopwatchCommander) run(ctx context.Context, args stopwatchArgs) stopwatchResult {
	if s.Send == nil {
		return stopwatchResult{Error: "станция недоступна"}
	}
	var cmd *stationv1.Command
	switch args.Action {
	case "start":
		cmd = &stationv1.Command{Kind: &stationv1.Command_StartStopwatch{StartStopwatch: &stationv1.StartStopwatch{}}}
	case "stop":
		cmd = &stationv1.Command{Kind: &stationv1.Command_StopStopwatch{StopStopwatch: &stationv1.StopStopwatch{}}}
	default:
		return stopwatchResult{Error: "action: start|stop"}
	}
	if err := s.Send(ctx, cmd); err != nil {
		return stopwatchResult{Error: err.Error()}
	}
	return stopwatchResult{Ok: true}
}

type timerResult struct {
	Ok        bool             `json:"ok"`
	TimerId   string           `json:"timer_id,omitempty"`
	Seconds   int              `json:"seconds,omitempty"`
	Cancelled []string         `json:"cancelled,omitempty"`
	Timers    []map[string]any `json:"timers,omitempty"`
	Error     string           `json:"error,omitempty"`
}

type stopwatchResult struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
