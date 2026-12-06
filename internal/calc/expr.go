// Package calc does arithmetic without the model: arithmetic, percentages, units and time
// before/after. The model computes in its head inaccurately («семнадцать на двадцать три» sometimes comes out as 381),
// and a wrong voice answer is worse than a pause, so the model turns speech into an expression and
// this package computes it. The expression is parsed by our own parser: no eval, only numbers,
// operators and a short list of functions.
package calc

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Expression limits: long formulas are not dictated by voice, and deep nesting is
// a sign of garbage input, not of a task.
const (
	maxExprLen   = 300
	maxExprDepth = 40
)

// errEmpty and the rest are for the model, in Russian.
var (
	errEmpty      = errors.New("пустое выражение")
	errTooLong    = errors.New("слишком длинное выражение")
	errDivZero    = errors.New("деление на ноль")
	errNotFinite  = errors.New("результат не число (слишком большой или не определён)")
	errTooDeep    = errors.New("слишком глубокая вложенность скобок")
	errFactorial  = errors.New("факториал — только целого от 0 до 170")
	errUnbalanced = errors.New("скобки не сходятся")
)

// Eval evaluates an expression: + - * / ^ (and **), brackets, postfix % and !,
// the functions sqrt, abs, round, floor, ceil, ln, log10, log2, exp, sin, cos, tan (radians),
// min, max, pow, the constants pi and e. The decimal separator is a dot; a comma too if it
// stands between digits outside function arguments ("3,5"). Function arguments are separated by a comma
// with a space or by a semicolon.
//
// A percentage works as on a calculator: "200*15%" is fifteen percent of two hundred (30), while
// "200+15%" and "200-15%" are two hundred increased or decreased by fifteen percent
// (230 and 170): that is how people say it.
func Eval(expr string) (float64, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return 0, errEmpty
	}
	if len(expr) > maxExprLen {
		return 0, errTooLong
	}
	p := &parser{src: []rune(normalize(expr))}
	v, err := p.expr()
	if err != nil {
		return 0, err
	}
	p.skipSpace()
	if p.pos < len(p.src) {
		if p.src[p.pos] == ')' {
			return 0, errUnbalanced
		}
		return 0, fmt.Errorf("непонятно с «%s»", string(p.src[p.pos:]))
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errNotFinite
	}
	return v, nil
}

// normalize replaces signs the model or the user take from typography: "×", "÷",
// the long minus.
func normalize(s string) string {
	return strings.NewReplacer("×", "*", "·", "*", "÷", "/", "−", "-", "–", "-", "**", "^").Replace(s)
}

type parser struct {
	src   []rune
	pos   int
	depth int
	// args is how many function calls are open now: inside them a comma separates arguments.
	args int
}

func (p *parser) skipSpace() {
	for p.pos < len(p.src) && unicode.IsSpace(p.src[p.pos]) {
		p.pos++
	}
}

func (p *parser) peek() rune {
	p.skipSpace()
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *parser) enter() error {
	p.depth++
	if p.depth > maxExprDepth {
		return errTooDeep
	}
	return nil
}

// expr := term (('+'|'-') term)*
func (p *parser) expr() (float64, error) {
	if err := p.enter(); err != nil {
		return 0, err
	}
	defer func() { p.depth-- }()
	v, _, err := p.term()
	if err != nil {
		return 0, err
	}
	for {
		op := p.peek()
		if op != '+' && op != '-' {
			return v, nil
		}
		p.pos++
		r, pct, err := p.term()
		if err != nil {
			return 0, err
		}
		if pct {
			r *= v // «плюс пятнадцать процентов» is taken from what it is added to
		}
		if op == '+' {
			v += r
		} else {
			v -= r
		}
	}
}

// term := unary (('*'|'/'|'x') unary)*. pct means a term made of a single percentage ("15%"): addition
// takes it from the left-hand side.
func (p *parser) term() (v float64, pct bool, err error) {
	v, pct, err = p.unary()
	if err != nil {
		return 0, false, err
	}
	for {
		switch p.peek() {
		case '*', 'x', 'х': // Latin and Cyrillic «х»: «17 х 23»
			p.pos++
			r, _, err := p.unary()
			if err != nil {
				return 0, false, err
			}
			v, pct = v*r, false
		case '/':
			p.pos++
			r, _, err := p.unary()
			if err != nil {
				return 0, false, err
			}
			if r == 0 {
				return 0, false, errDivZero
			}
			v, pct = v/r, false
		default:
			return v, pct, nil
		}
	}
}

// unary := ('-'|'+') unary | power. Unary minus binds weaker than the power: -2^2 = -4.
func (p *parser) unary() (float64, bool, error) {
	switch p.peek() {
	case '-':
		p.pos++
		if err := p.enter(); err != nil {
			return 0, false, err
		}
		defer func() { p.depth-- }()
		v, pct, err := p.unary()
		return -v, pct, err
	case '+':
		p.pos++
		return p.unary()
	}
	return p.power()
}

// power := postfix ('^' unary)?, right-associative: 2^3^2 = 2^9.
func (p *parser) power() (float64, bool, error) {
	base, pct, err := p.postfix()
	if err != nil {
		return 0, false, err
	}
	if p.peek() != '^' {
		return base, pct, nil
	}
	p.pos++
	if err := p.enter(); err != nil {
		return 0, false, err
	}
	defer func() { p.depth-- }()
	exp, _, err := p.unary()
	if err != nil {
		return 0, false, err
	}
	return math.Pow(base, exp), false, nil
}

// postfix := primary ('%' | '!')*; pct means the last one was a percentage.
func (p *parser) postfix() (float64, bool, error) {
	v, err := p.primary()
	if err != nil {
		return 0, false, err
	}
	pct := false
	for {
		switch p.peek() {
		case '%':
			p.pos++
			v, pct = v/100, true
		case '!':
			p.pos++
			if v != math.Trunc(v) || v < 0 || v > 170 {
				return 0, false, errFactorial
			}
			f := 1.0
			for i := 2.0; i <= v; i++ {
				f *= i
			}
			v, pct = f, false
		default:
			return v, pct, nil
		}
	}
}

// primary := number | '(' expr ')' | name | name '(' args ')'
func (p *parser) primary() (float64, error) {
	c := p.peek()
	switch {
	case c == 0:
		return 0, errors.New("выражение оборвалось")
	case c == '(':
		p.pos++
		v, err := p.expr()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, errUnbalanced
		}
		p.pos++
		return v, nil
	case unicode.IsDigit(c) || c == '.':
		return p.number()
	case unicode.IsLetter(c):
		return p.name()
	}
	return 0, fmt.Errorf("непонятный знак «%c»", c)
}

func (p *parser) number() (float64, error) {
	start := p.pos
	var b strings.Builder
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case unicode.IsDigit(c):
			b.WriteRune(c)
		case c == '.':
			b.WriteRune('.')
		case c == ',' && p.args == 0 && p.pos+1 < len(p.src) && unicode.IsDigit(p.src[p.pos+1]) && p.pos > start:
			// "3,5" is a decimal comma: that is how it is written in Russian.
			b.WriteRune('.')
		case (c == 'e' || c == 'E') && p.pos+1 < len(p.src) && (unicode.IsDigit(p.src[p.pos+1]) || p.src[p.pos+1] == '-' || p.src[p.pos+1] == '+'):
			b.WriteRune('e')
			p.pos++
			b.WriteRune(p.src[p.pos])
		default:
			return parseNumber(b.String())
		}
		p.pos++
	}
	return parseNumber(b.String())
}

func parseNumber(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("не число: «%s»", s)
	}
	return v, nil
}

// funcs are the expression's functions: name → number of arguments and how to compute.
var funcs = map[string]struct {
	args int // -1 means any number, but at least one
	fn   func(a []float64) float64
}{
	"sqrt":  {1, func(a []float64) float64 { return math.Sqrt(a[0]) }},
	"abs":   {1, func(a []float64) float64 { return math.Abs(a[0]) }},
	"round": {1, func(a []float64) float64 { return math.Round(a[0]) }},
	"floor": {1, func(a []float64) float64 { return math.Floor(a[0]) }},
	"ceil":  {1, func(a []float64) float64 { return math.Ceil(a[0]) }},
	"ln":    {1, func(a []float64) float64 { return math.Log(a[0]) }},
	"log":   {1, func(a []float64) float64 { return math.Log10(a[0]) }},
	"log10": {1, func(a []float64) float64 { return math.Log10(a[0]) }},
	"log2":  {1, func(a []float64) float64 { return math.Log2(a[0]) }},
	"exp":   {1, func(a []float64) float64 { return math.Exp(a[0]) }},
	"sin":   {1, func(a []float64) float64 { return math.Sin(a[0]) }},
	"cos":   {1, func(a []float64) float64 { return math.Cos(a[0]) }},
	"tan":   {1, func(a []float64) float64 { return math.Tan(a[0]) }},
	"pow":   {2, func(a []float64) float64 { return math.Pow(a[0], a[1]) }},
	"min":   {-1, func(a []float64) float64 { return minOf(a) }},
	"max":   {-1, func(a []float64) float64 { return -minOf(negate(a)) }},
}

var consts = map[string]float64{"pi": math.Pi, "e": math.E}

func (p *parser) name() (float64, error) {
	start := p.pos
	for p.pos < len(p.src) && (unicode.IsLetter(p.src[p.pos]) || unicode.IsDigit(p.src[p.pos])) {
		p.pos++
	}
	name := strings.ToLower(string(p.src[start:p.pos]))
	if v, ok := consts[name]; ok {
		return v, nil
	}
	f, ok := funcs[name]
	if !ok {
		return 0, fmt.Errorf("неизвестное имя «%s»", name)
	}
	if p.peek() != '(' {
		return 0, fmt.Errorf("после %s нужны скобки", name)
	}
	p.pos++
	p.args++
	defer func() { p.args-- }()
	var args []float64
	for {
		v, err := p.expr()
		if err != nil {
			return 0, err
		}
		args = append(args, v)
		switch p.peek() {
		case ',', ';':
			p.pos++
			continue
		case ')':
			p.pos++
		default:
			return 0, errUnbalanced
		}
		break
	}
	if (f.args > 0 && len(args) != f.args) || len(args) == 0 {
		return 0, fmt.Errorf("%s: нужно аргументов: %d", name, f.args)
	}
	return f.fn(args), nil
}

func minOf(a []float64) float64 {
	m := a[0]
	for _, v := range a[1:] {
		m = math.Min(m, v)
	}
	return m
}

func negate(a []float64) []float64 {
	out := make([]float64, len(a))
	for i, v := range a {
		out[i] = -v
	}
	return out
}

// Format formats a number for the model: without the binary arithmetic tail (0.1+0.2) and without
// an exponent for ordinary magnitudes; a fraction gets up to six significant digits after the integer part.
func Format(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	abs := math.Abs(v)
	if abs >= 1e15 || abs < 1e-6 {
		return strconv.FormatFloat(v, 'g', 6, 64)
	}
	// Significant digits: 0.000123 and 123.456 need different precision.
	var decimals int
	if abs >= 1 {
		decimals = max(6-int(math.Floor(math.Log10(abs)))-1, 2)
	} else {
		decimals = 6 - int(math.Floor(math.Log10(abs))) - 1
	}
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
