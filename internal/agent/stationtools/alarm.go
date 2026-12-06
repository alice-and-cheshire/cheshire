// alarm.go holds alarms and reminders: the agent's tools build SetTimer with
// kind=alarm/reminder and an absolute time in the home zone, the station keeps
// them persistent and sends TimersListed, so the hub answers
// «какие будильники?» from a fresh list.
package stationtools

import (
	"context"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// AlarmCommander delivers alarms: commands to the current turn's station
// and the list of its active schedules.
type AlarmCommander struct {
	Send func(ctx context.Context, cmd *stationv1.Command) error
	List func(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error)
	// Control is "stop" and "snooze" for a ringing alarm (AlarmControl); nil means the tool
	// says this is unavailable.
	Control func(ctx context.Context, timerID string, action stationv1.AlarmAction, snooze time.Duration) error
	// Location is the zone the model names times in; nil means the process zone.
	Location *time.Location
	// People tells who is speaking and whose alarms these are («мои будильники»).
	People People
	// now is the clock; tests replace it.
	now func() time.Time
}

// alarmArgs is the model's request.
type alarmArgs struct {
	// set | cancel | list | stop | snooze
	Action string `json:"action"`
	// set: local time "HH:MM" (24-hour).
	HHMM string `json:"hhmm,omitempty"`
	// set: date "YYYY-MM-DD" (from the prompt; today or tomorrow).
	Date string `json:"date,omitempty"`
	// set: repeat on weekdays.
	Weekdays []int `json:"weekdays,omitempty" jsonschema:"Повтор по дням недели, ISO: 1 — понедельник … 7 — воскресенье. По будням [1,2,3,4,5], по выходным [6,7], каждую субботу [6], каждый день — все семь. Пусто — однократный (тогда нужна date)."`
	// The alarm's label («на работу»), spoken when it rings.
	Label string `json:"label,omitempty"`
	// cancel, stop, snooze: alarm id from list.
	Id string `json:"id,omitempty"`
	// cancel: remove all alarms (timers and reminders stay).
	All bool `json:"all,omitempty"`
	// list: only the speaker's alarms («мои будильники»).
	Mine bool `json:"mine,omitempty"`
	// snooze: how many minutes to snooze.
	SnoozeMinutes int `json:"snooze_minutes,omitempty" jsonschema:"snooze: на сколько минут отложить звонок (1..60); не сказано — 0, колонка отложит на девять минут."`
}

// cancelDescription is how to cancel: the same for every kind of schedule.
const cancelDescription = "action=cancel — снять: id из list; без id снимется единственный, а если их несколько — " +
	"инструмент вернёт список, переспроси какой; all=true — все этого вида (другие виды не трогает). "

// Tool registers alarm with the agent.
func (a *AlarmCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "alarm",
		Description: "Будильник: разбудит голосом в указанное время (дата нужна, чтобы не промахнуться " +
			"с «после полуночи»). action=set (hhmm «07:30» + date «YYYY-MM-DD», label — зачем будить); " +
			"повторяющийся — hhmm + weekdays («по будням в 7:30» → weekdays [1,2,3,4,5]), date тогда не нужна. " +
			cancelDescription + "action=list — какие стоят и как повторяются (mine=true — только того, кто говорит: «мои будильники»; " +
			"в списке owner — кто поставил). " +
			"Звонит прямо сейчас: action=stop — замолчать (повтор остаётся), action=snooze — отложить " +
			"(snooze_minutes). Будильники переживают перезагрузку колонки.",
	}, func(ctx adkagent.Context, args alarmArgs) (alarmResult, error) {
		return a.run(ctx, args), nil
	})
}

func (a *AlarmCommander) schedules() schedules {
	return schedules{kind: kindAlarm, send: a.Send, list: a.List, loc: homeOr(a.Location), people: a.People}
}

func (a *AlarmCommander) run(ctx context.Context, args alarmArgs) alarmResult {
	s := a.schedules()
	switch args.Action {
	case "set":
		if a.Send == nil {
			return alarmResult{Error: "станция недоступна"}
		}
		days, err := normWeekdays(args.Weekdays)
		if err != nil {
			return alarmResult{Error: err.Error()}
		}
		var at time.Time
		if days != nil {
			at, err = firstRepeat(args.HHMM, days, nowOf(a.now), s.loc)
		} else {
			at, err = parseLocal(args.Date, args.HHMM, nowOf(a.now), s.loc)
		}
		if err != nil {
			return alarmResult{Error: err.Error()}
		}
		id := "a" + nowID()
		cmd := setAt(id, args.Label, kindAlarm, at)
		cmd.GetSetTimer().Weekdays = days
		if err := a.Send(ctx, cmd); err != nil {
			return alarmResult{Error: err.Error()}
		}
		return alarmResult{Ok: true, Id: id, At: at.Format("02.01 15:04"), Repeat: describeRepeat(days)}
	case "stop", "snooze":
		action, snooze := stationv1.AlarmAction_ALARM_ACTION_STOP, time.Duration(0)
		if args.Action == "snooze" {
			action, snooze = stationv1.AlarmAction_ALARM_ACTION_SNOOZE, time.Duration(args.SnoozeMinutes)*time.Minute
		}
		out := s.ring(ctx, a.Control, strings.TrimSpace(args.Id), action, snooze)
		if out.problem != "" {
			return alarmResult{Error: out.problem, Alarms: out.choices}
		}
		return alarmResult{Ok: true, Id: out.id}
	case "cancel":
		out := s.cancel(ctx, strings.TrimSpace(args.Id), args.All)
		return alarmResult{Ok: out.problem == "", Cancelled: out.cancelled, Alarms: out.choices, Error: out.problem}
	case "list":
		list, err := s.listed(ctx, args.Mine)
		if err != nil {
			return alarmResult{Error: err.Error()}
		}
		return alarmResult{Ok: true, Alarms: list}
	}
	return alarmResult{Error: "action: set|cancel|list|stop|snooze"}
}

// ReminderCommander handles reminders: a time (absolute or "in N").
type ReminderCommander struct {
	Send func(ctx context.Context, cmd *stationv1.Command) error
	List func(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error)
	// Location is the zone the model names times in; nil means the process zone.
	Location *time.Location
	// People tells who is speaking and whose reminders these are («мои напоминания»).
	People People
	// now is the clock; tests replace it.
	now func() time.Time
}

// reminderArgs is the model's request.
type reminderArgs struct {
	// set | cancel | list
	Action string `json:"action"`
	// set: local time "HH:MM" (with date) OR in_seconds.
	HHMM      string `json:"hhmm,omitempty"`
	Date      string `json:"date,omitempty"`
	InSeconds int    `json:"in_seconds,omitempty"`
	// set: what to remind of, spoken when it fires (list and cancel go without it: a required
	// field in the schema would demand it from them too).
	Text string `json:"text,omitempty"`
	// cancel: reminder id from list.
	Id string `json:"id,omitempty"`
	// cancel: remove all reminders (timers and alarms stay).
	All bool `json:"all,omitempty"`
	// list: only the speaker's reminders («мои напоминания»).
	Mine bool `json:"mine,omitempty"`
}

// Tool registers reminder with the agent.
func (r *ReminderCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "reminder",
		Description: "Напоминание: скажет текст голосом в указанное время. action=set — либо hhmm+date " +
			"(«напомни в 18:30 позвонить маме»), либо in_seconds («через десять минут»); text обязателен. " +
			cancelDescription + "action=list — какие стоят (mine=true — только того, кто говорит: «мои напоминания»; owner — " +
			"кто поставил). Поставленное узнанным голосом при срабатывании зовёт его по имени. Переживает перезагрузку колонки.",
	}, func(ctx adkagent.Context, args reminderArgs) (reminderResult, error) {
		return r.run(ctx, args), nil
	})
}

func (r *ReminderCommander) schedules() schedules {
	return schedules{kind: kindReminder, send: r.Send, list: r.List, loc: homeOr(r.Location), people: r.People}
}

func (r *ReminderCommander) run(ctx context.Context, args reminderArgs) reminderResult {
	s := r.schedules()
	switch args.Action {
	case "set":
		if r.Send == nil {
			return reminderResult{Error: "станция недоступна"}
		}
		if strings.TrimSpace(args.Text) == "" {
			return reminderResult{Error: "нужен text"}
		}
		var at time.Time
		switch {
		case args.InSeconds > 0:
			at = nowOf(r.now).In(s.loc).Add(time.Duration(args.InSeconds) * time.Second)
		case args.HHMM != "":
			var err error
			if at, err = parseLocal(args.Date, args.HHMM, nowOf(r.now), s.loc); err != nil {
				return reminderResult{Error: err.Error()}
			}
		default:
			return reminderResult{Error: "нужен hhmm+date или in_seconds"}
		}
		id := "r" + nowID()
		if err := r.Send(ctx, setAt(id, args.Text, kindReminder, at)); err != nil {
			return reminderResult{Error: err.Error()}
		}
		return reminderResult{Ok: true, Id: id, At: at.Format("02.01 15:04")}
	case "cancel":
		out := s.cancel(ctx, strings.TrimSpace(args.Id), args.All)
		return reminderResult{Ok: out.problem == "", Cancelled: out.cancelled, Reminders: out.choices, Error: out.problem}
	case "list":
		list, err := s.listed(ctx, args.Mine)
		if err != nil {
			return reminderResult{Error: err.Error()}
		}
		return reminderResult{Ok: true, Reminders: list}
	}
	return reminderResult{Error: "action: set|cancel|list"}
}

// setAt is the command to set a schedule at moment at.
func setAt(id, label, kind string, at time.Time) *stationv1.Command {
	return &stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
		TimerId: id, Label: label, Kind: kind,
		When: &stationv1.SetTimer_At{At: timestamppb.New(at)},
	}}}
}

// nowOf is now by the commander's clock (tests replace it).
func nowOf(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

type alarmResult struct {
	Ok        bool             `json:"ok"`
	Id        string           `json:"id,omitempty"`
	At        string           `json:"at,omitempty"`
	Repeat    string           `json:"repeat,omitempty"`
	Cancelled []string         `json:"cancelled,omitempty"`
	Alarms    []map[string]any `json:"alarms,omitempty"`
	Error     string           `json:"error,omitempty"`
}

type reminderResult struct {
	Ok        bool             `json:"ok"`
	Id        string           `json:"id,omitempty"`
	At        string           `json:"at,omitempty"`
	Cancelled []string         `json:"cancelled,omitempty"`
	Reminders []map[string]any `json:"reminders,omitempty"`
	Error     string           `json:"error,omitempty"`
}
