package calc

// tool.go is the calc tool: one name for all computation, the model picks the action.

import (
	"context"
	"math"
	"time"
)

// ToolName is the name the model sees; the agent's prompt calls it by name.
const ToolName = "calc"

// Calculator is calc with the home clock.
type Calculator struct {
	// Now is the home clock (in the hub, now in the HOME_TIMEZONE zone, cmd/cheshire-hub); nil means the
	// process clock.
	Now func() time.Time
}

// Args is the model's request.
type Args struct {
	Action  string  `json:"action" jsonschema:"eval — выражение; convert — единицы измерения; until — сколько осталось до времени или даты; add — время плюс минуты."`
	Expr    string  `json:"expr,omitempty" jsonschema:"eval: выражение цифрами, десятичная точка: 17*23, 3.5*60, 200*15% (процент от числа), 1200-15% (минус пятнадцать процентов), (2+3)^2, sqrt(2), min(3, 4)."`
	Value   float64 `json:"value,omitempty" jsonschema:"convert: сколько переводить."`
	From    string  `json:"from,omitempty" jsonschema:"convert: из чего — код единицы (km, m, cm, mm, mi, ft, in, kg, g, lb, oz, l, ml, cup, glass (стакан 250 мл), tbsp, tsp, km/h, m/s, mph, kn, m2, ha, are (сотка), s, min, h, day, week, c, f, k). Валюты — не сюда, а в инструменты курсов валют."`
	To      string  `json:"to,omitempty" jsonschema:"convert: во что, коды те же."`
	At      string  `json:"at,omitempty" jsonschema:"until: цель — «07:00», «2027-01-01» или «2026-12-24 18:00»; время без даты — ближайшее такое впереди."`
	Base    string  `json:"base,omitempty" jsonschema:"until и add: от какого момента считать (те же форматы); пусто — сейчас."`
	Minutes int     `json:"minutes,omitempty" jsonschema:"add: сколько минут прибавить (отрицательное — отнять): 3 часа 45 минут — 225."`
}

// Result is the answer to the model: a number in digits, the model will say it itself.
type Result struct {
	Ok     bool    `json:"ok"`
	Result float64 `json:"result,omitempty"`
	// Text is the result as it should be read (without binary arithmetic tails).
	Text string `json:"text,omitempty"`
	Unit string `json:"unit,omitempty"`
	// until
	Days         *int   `json:"days,omitempty"`
	Hours        *int   `json:"hours,omitempty"`
	Minutes      *int   `json:"minutes,omitempty"`
	TotalMinutes *int   `json:"total_minutes,omitempty"`
	At           string `json:"at,omitempty"`
	When         string `json:"when,omitempty"`
	Past         bool   `json:"past,omitempty"`
	Note         string `json:"note,omitempty"`
	Error        string `json:"error,omitempty"`
}

// Description is what the model reads about the ToolName tool (the schemas come from Args and Result): a contract with
// the model, which internal/mcpserver serves as is from the built-in MCP server.
const Description = "Точный счёт — не считай в уме. action=eval: арифметика и проценты (expr цифрами); " +
	"action=convert: единицы (длина, масса, объём и кухонные меры, скорость, площадь, время, температура) " +
	"(value, from, to; валюты — инструменты курсов валют, если подключены); action=until: сколько времени до часа или даты (at); " +
	"action=add: какое будет время через minutes минут (base, minutes). Переведи речь в выражение сам: " +
	"«семнадцать умножить на двадцать три» → expr «17*23», «сколько минут в трёх с половиной часах» → " +
	"convert 3.5 h→min, «через сколько будет семь утра» → until at «07:00»."

func (c *Calculator) clock() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Run executes the model's request.
func (c *Calculator) Run(_ context.Context, args Args) Result {
	switch args.Action {
	case "eval", "":
		if args.Expr == "" {
			return Result{Error: "нужен expr"}
		}
		v, err := Eval(args.Expr)
		if err != nil {
			return Result{Error: err.Error()}
		}
		return Result{Ok: true, Result: v, Text: Format(v)}
	case "convert":
		return c.convert(args)
	case "until":
		s, err := Until(args.At, args.Base, c.clock())
		if err != nil {
			return Result{Error: err.Error()}
		}
		total := s.TotalMinutes
		if s.Past {
			total = -total
		}
		r := Result{Ok: true, Days: &s.Days, Hours: &s.Hours, Minutes: &s.Minutes, TotalMinutes: &total,
			At: s.To.Format("2006-01-02 15:04"), When: dayWord(s.To, c.clock()), Past: s.Past}
		return r
	case "add":
		t, err := AddMinutes(args.Base, args.Minutes, c.clock())
		if err != nil {
			return Result{Error: err.Error()}
		}
		return Result{Ok: true, Text: t.Format("15:04"), At: t.Format("2006-01-02 15:04"), When: dayWord(t, c.clock())}
	}
	return Result{Error: "action: eval|convert|until|add"}
}

func (c *Calculator) convert(args Args) Result {
	if math.IsNaN(args.Value) || math.IsInf(args.Value, 0) {
		return Result{Error: "value — число"}
	}
	conv, err := ConvertUnits(args.Value, args.From, args.To)
	if err != nil {
		return Result{Error: err.Error() + "; курсы валют — у инструментов курсов, не у калькулятора"}
	}
	return Result{Ok: true, Result: conv.Result, Text: Format(conv.Result), Unit: conv.To, Note: conv.Note}
}
