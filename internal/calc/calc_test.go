package calc

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestEval(t *testing.T) {
	for expr, want := range map[string]float64{
		"17*23":            391,
		"17 x 23":          391,
		"17 х 23":          391, // Cyrillic «х»
		"17×23":            391,
		"2+3*4":            14,
		"(2+3)*4":          20,
		"2^10":             1024,
		"2**3":             8,
		"2^3^2":            512,
		"-2^2":             -4,
		"10/4":             2.5,
		"3,5*60":           210,
		"3.5*60":           210,
		"200*15%":          30,
		"200+15%":          230,
		"1200-15%":         1020,
		"200*(1+15%)":      230,
		"50%":              0.5,
		"5!":               120,
		"sqrt(16)+abs(-2)": 6,
		"min(3, 4, 1)":     1,
		"max(3; 4)":        4,
		"pow(2, 5)":        32,
		"round(2.5)":       3,
		"2*pi":             2 * math.Pi,
		"1e3+1":            1001,
		"−5+2":             -3,
		"  7 ":             7,
	} {
		got, err := Eval(expr)
		if err != nil {
			t.Errorf("%q: %v", expr, err)
			continue
		}
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%q = %v, want %v", expr, got, want)
		}
	}
}

func TestEvalErrors(t *testing.T) {
	for _, expr := range []string{
		"", "1/0", "2+", "(2+3", "2+3)", "foo(1)", "sqrt 4", "os.Exit(1)", "1; rm -rf /",
		"3.5!", "171!", "sqrt(-1)", strings.Repeat("(", 60) + "1" + strings.Repeat(")", 60),
		strings.Repeat("1+", 200) + "1", "pow(2)", "10^400",
	} {
		if v, err := Eval(expr); err == nil {
			t.Errorf("%q: want an error, got %v", expr, v)
		}
	}
}

func TestFormat(t *testing.T) {
	for v, want := range map[float64]string{
		391:          "391",
		0.1 + 0.2:    "0.3",
		2.5:          "2.5",
		1.0 / 3:      "0.333333",
		123.456789:   "123.457",
		-4:           "-4",
		0.000123456:  "0.000123456",
		1234567.891:  "1234567.89",
		3.0000000001: "3",
	} {
		if got := Format(v); got != want {
			t.Errorf("Format(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestConvertUnits(t *testing.T) {
	for _, c := range []struct {
		v        float64
		from, to string
		want     float64
	}{
		{3.5, "h", "min", 210},
		{3.5, "часа", "минут", 210},
		{10, "km", "mi", 6.21371192},
		{5, "километров", "метров", 5000},
		{1, "lb", "g", 453.59237},
		{100, "c", "f", 212},
		{-40, "f", "c", -40},
		{0, "c", "k", 273.15},
		{1, "glass", "ml", 250},
		{2, "стакана", "мл", 500},
		{3, "tbsp", "tsp", 9},
		{1, "cup", "ml", 236.5882365},
		{100, "km/h", "m/s", 27.7777778},
		{60, "километров в час", "mph", 37.2822715},
		{6, "соток", "m2", 600},
		{1, "ha", "are", 100},
		{2, "миллилитра", "l", 0.002},
		{1, "mile", "km", 1.609344},
	} {
		got, err := ConvertUnits(c.v, c.from, c.to)
		if err != nil {
			t.Errorf("%v %s→%s: %v", c.v, c.from, c.to, err)
			continue
		}
		if math.Abs(got.Result-c.want) > 1e-6 {
			t.Errorf("%v %s→%s = %v, want %v", c.v, c.from, c.to, got.Result, c.want)
		}
	}
	if _, err := ConvertUnits(1, "kg", "m"); err == nil {
		t.Error("mass to length must fail")
	}
	if _, err := ConvertUnits(1, "parsec", "m"); err == nil {
		t.Error("unknown unit must fail")
	}
	if c, _ := ConvertUnits(1, "glass", "ml"); c.Note == "" {
		t.Error("a glass needs a note about its size")
	}
}

func TestConvertCurrencyIsAnotherTool(t *testing.T) {
	res := (&Calculator{}).Run(context.Background(), Args{Action: "convert", Value: 1, From: "EUR", To: "USD"})
	if res.Ok || !strings.Contains(res.Error, "курсов") {
		t.Fatalf("currency belongs to the currency rates tools: %+v", res)
	}
}

func TestUntil(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 23, 10, 0, 0, berlin)
	c := &Calculator{Now: func() time.Time { return now }}

	res := c.Run(context.Background(), Args{Action: "until", At: "07:00"})
	if !res.Ok || *res.Hours != 7 || *res.Minutes != 50 || *res.Days != 0 || *res.TotalMinutes != 470 || res.When != "завтра" {
		t.Fatalf("until 07:00 at 23:10: %+v", res)
	}
	res = c.Run(context.Background(), Args{Action: "until", At: "2027-01-01"})
	if !res.Ok || *res.Days != 33 {
		t.Fatalf("days to New Year: %+v", res)
	}
	res = c.Run(context.Background(), Args{Action: "until", At: "17:40", Base: "09:15"})
	if !res.Ok || *res.Hours != 8 || *res.Minutes != 25 {
		t.Fatalf("between two times: %+v", res)
	}
	res = c.Run(context.Background(), Args{Action: "until", At: "2026-11-01"})
	if !res.Ok || !res.Past || *res.Days != 28 {
		t.Fatalf("a past date: %+v", res)
	}
	if res := c.Run(context.Background(), Args{Action: "until", At: "завтра"}); res.Ok {
		t.Fatal("words are the model's job")
	}

	// The clock-change night (25.10.2026, 03:00 → 02:00): evening to morning is an hour longer.
	dst := &Calculator{Now: func() time.Time { return time.Date(2026, 10, 24, 23, 0, 0, 0, berlin) }}
	res = dst.Run(context.Background(), Args{Action: "until", At: "07:00"})
	if !res.Ok || *res.Hours != 9 || *res.TotalMinutes != 540 {
		t.Fatalf("DST night: %+v", res)
	}
}

func TestAdd(t *testing.T) {
	now := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)
	c := &Calculator{Now: func() time.Time { return now }}
	res := c.Run(context.Background(), Args{Action: "add", Base: "14:30", Minutes: 225})
	if !res.Ok || res.Text != "18:15" || res.When != "сегодня" {
		t.Fatalf("14:30 + 3h45: %+v", res)
	}
	res = c.Run(context.Background(), Args{Action: "add", Minutes: 150})
	if !res.Ok || res.Text != "00:30" || res.When != "завтра" {
		t.Fatalf("now + 2h30 crosses midnight: %+v", res)
	}
	if res := c.Run(context.Background(), Args{Action: "explode"}); res.Ok {
		t.Fatal("unknown action")
	}
}

func TestSquareUnitsInRussian(t *testing.T) {
	for in, want := range map[string]string{"квадратных метров": "m2", "квадратный километр": "km2", "квадратных футов": "ft2"} {
		if code, _, ok := lookupUnit(in); !ok || code != want {
			t.Errorf("%q: %q %v", in, code, ok)
		}
	}
}
