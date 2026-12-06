package calc

// units.go converts units: length, mass, volume (with kitchen measures), speed, area,
// time and temperature. Each unit is a factor to its quantity's base unit;
// temperature is separate, it has a zero offset. Names are short Latin codes (what the model
// passes) and everyday Russian words in case it did not translate them.

import (
	"fmt"
	"sort"
	"strings"
)

// unit is a unit: the quantity, the factor to the base and how to name it in the answer.
type unit struct {
	kind   string
	factor float64
	name   string
}

// Quantities. The names go to the model in errors, hence Russian.
const (
	kindLength = "длина"
	kindMass   = "масса"
	kindVolume = "объём"
	kindSpeed  = "скорость"
	kindArea   = "площадь"
	kindTime   = "время"
	kindTemp   = "температура"
)

// units are keyed by code. Kitchen measures follow Russian cookbooks: a glass is 250 ml (a tea glass),
// a tablespoon 15 ml, a teaspoon 5 ml; cup is the American cup, 236.6 ml.
var units = map[string]unit{
	// length, base: metre
	"m": {kindLength, 1, "м"}, "km": {kindLength, 1000, "км"}, "dm": {kindLength, 0.1, "дм"},
	"cm": {kindLength, 0.01, "см"}, "mm": {kindLength, 0.001, "мм"},
	"mi": {kindLength, 1609.344, "миль"}, "yd": {kindLength, 0.9144, "ярдов"},
	"ft": {kindLength, 0.3048, "футов"}, "in": {kindLength, 0.0254, "дюймов"},
	"nmi": {kindLength, 1852, "морских миль"},
	// mass, base: kilogram
	"kg": {kindMass, 1, "кг"}, "g": {kindMass, 0.001, "г"}, "mg": {kindMass, 1e-6, "мг"},
	"t": {kindMass, 1000, "т"}, "lb": {kindMass, 0.45359237, "фунтов"},
	"oz": {kindMass, 0.028349523125, "унций"}, "ct": {kindMass, 0.0002, "карат"},
	// volume, base: litre
	"l": {kindVolume, 1, "л"}, "ml": {kindVolume, 0.001, "мл"}, "dl": {kindVolume, 0.1, "дл"},
	"cl": {kindVolume, 0.01, "сл"}, "m3": {kindVolume, 1000, "куб. м"},
	"gal": {kindVolume, 3.785411784, "галлонов"}, "qt": {kindVolume, 0.946352946, "кварт"},
	"pt": {kindVolume, 0.473176473, "пинт"}, "cup": {kindVolume, 0.2365882365, "чашек"},
	"floz":  {kindVolume, 0.0295735295625, "жидких унций"},
	"glass": {kindVolume, 0.25, "стаканов"}, "tbsp": {kindVolume, 0.015, "столовых ложек"},
	"tsp": {kindVolume, 0.005, "чайных ложек"},
	// speed, base: metre per second
	"m/s": {kindSpeed, 1, "м/с"}, "km/h": {kindSpeed, 1 / 3.6, "км/ч"},
	"mph": {kindSpeed, 0.44704, "миль в час"}, "kn": {kindSpeed, 1852.0 / 3600, "узлов"},
	// area, base: square metre
	"m2": {kindArea, 1, "кв. м"}, "km2": {kindArea, 1e6, "кв. км"}, "cm2": {kindArea, 1e-4, "кв. см"},
	"ha": {kindArea, 1e4, "га"}, "are": {kindArea, 100, "соток"},
	"acre": {kindArea, 4046.8564224, "акров"}, "ft2": {kindArea, 0.09290304, "кв. футов"},
	// time, base: second
	"s": {kindTime, 1, "с"}, "ms": {kindTime, 0.001, "мс"}, "min": {kindTime, 60, "мин"},
	"h": {kindTime, 3600, "ч"}, "day": {kindTime, 86400, "суток"}, "week": {kindTime, 604800, "недель"},
	// temperature: no factor, see toKelvin
	"c": {kindTemp, 0, "°C"}, "f": {kindTemp, 0, "°F"}, "k": {kindTemp, 0, "K"},
}

// aliases are other Latin spellings of the codes.
var aliases = map[string]string{
	"meter": "m", "metre": "m", "kilometer": "km", "mile": "mi", "miles": "mi", "foot": "ft", "feet": "ft",
	"inch": "in", "inches": "in", "yard": "yd", "kmh": "km/h", "kph": "km/h", "km/hr": "km/h", "mps": "m/s",
	"knot": "kn", "knots": "kn", "kt": "kn", "lbs": "lb", "pound": "lb", "pounds": "lb", "ounce": "oz",
	"gram": "g", "kilogram": "kg", "tonne": "t", "ton": "t", "liter": "l", "litre": "l", "ltr": "l",
	"gallon": "gal", "pint": "pt", "quart": "qt", "cups": "cup", "fl oz": "floz", "fl_oz": "floz",
	"tablespoon": "tbsp", "teaspoon": "tsp", "sec": "s", "second": "s", "minute": "min", "hr": "h",
	"hour": "h", "hours": "h", "days": "day", "weeks": "week", "celsius": "c", "°c": "c",
	"fahrenheit": "f", "°f": "f", "kelvin": "k", "м²": "m2", "sq m": "m2", "sqm": "m2", "m^2": "m2",
	"km^2": "km2", "m^3": "m3", "сотка": "are", "сотки": "are", "соток": "are",
}

// stems are Russian words by prefix: «километров», «километра» and «километр» are the same.
// Longer ones are checked first: «миллилитр» must not become a mile.
var stems = map[string]string{
	"километр": "km", "сантиметр": "cm", "миллиметр": "mm", "дециметр": "dm", "метр": "m",
	"мил": "mi", "ярд": "yd", "фут": "ft", "дюйм": "in", "морск": "nmi",
	"килограмм": "kg", "грамм": "g", "миллиграмм": "mg", "тонн": "t", "фунт": "lb", "унци": "oz", "карат": "ct",
	"литр": "l", "миллилитр": "ml", "децилитр": "dl", "галлон": "gal", "пинт": "pt", "кварт": "qt",
	"чашк": "cup", "чашек": "cup", "стакан": "glass", "столов": "tbsp", "чайн": "tsp",
	"узл": "kn", "узел": "kn", "гектар": "ha", "акр": "acre",
	"секунд": "s", "миллисекунд": "ms", "минут": "min", "час": "h", "сут": "day", "дн": "day", "день": "day",
	"недел": "week", "цельси": "c", "фаренгейт": "f", "кельвин": "k",
}

// short are whole Russian abbreviations.
var short = map[string]string{
	"м": "m", "км": "km", "см": "cm", "мм": "mm", "дм": "dm", "кг": "kg", "г": "g", "гр": "g", "мг": "mg",
	"т": "t", "л": "l", "мл": "ml", "ч": "h", "мин": "min", "с": "s", "сек": "s", "км/ч": "km/h",
	"м/с": "m/s", "га": "ha", "кв. м": "m2", "кв м": "m2", "кв.м": "m2", "°с": "c", "град": "c",
	"ст. л.": "tbsp", "ст.л.": "tbsp", "ч. л.": "tsp", "ч.л.": "tsp",
}

var stemOrder = func() []string {
	out := make([]string, 0, len(stems))
	for s := range stems {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}()

// lookupUnit finds a unit by the model's or a person's name; ok=false means we do not know it.
func lookupUnit(name string) (string, unit, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if u, ok := units[n]; ok {
		return n, u, true
	}
	for _, table := range []map[string]string{aliases, short} {
		if code, ok := table[n]; ok {
			return code, units[code], true
		}
	}
	n = strings.TrimSuffix(n, ".")
	if code, ok := short[n]; ok {
		return code, units[code], true
	}
	// «километров в час» is a speed, not a length.
	if strings.Contains(n, "в час") || strings.HasSuffix(n, "/ч") {
		switch {
		case strings.HasPrefix(n, "кило") || strings.HasPrefix(n, "км"):
			return "km/h", units["km/h"], true
		case strings.HasPrefix(n, "мил"):
			return "mph", units["mph"], true
		}
	}
	if strings.Contains(n, "в секунду") && strings.HasPrefix(n, "метр") {
		return "m/s", units["m/s"], true
	}
	if strings.HasPrefix(n, "квадратн") {
		_, rest, _ := strings.Cut(n, " ") // «квадратных метров» → «метров»
		rest = strings.TrimSpace(rest)
		switch {
		case strings.HasPrefix(rest, "кило"):
			return "km2", units["km2"], true
		case strings.HasPrefix(rest, "санти"):
			return "cm2", units["cm2"], true
		case strings.HasPrefix(rest, "фут"):
			return "ft2", units["ft2"], true
		case strings.HasPrefix(rest, "метр"):
			return "m2", units["m2"], true
		}
	}
	for _, stem := range stemOrder {
		if strings.HasPrefix(n, stem) {
			code := stems[stem]
			return code, units[code], true
		}
	}
	return "", unit{}, false
}

// toKelvin and fromKelvin convert temperature through the absolute scale.
func toKelvin(code string, v float64) float64 {
	switch code {
	case "c":
		return v + 273.15
	case "f":
		return (v-32)*5/9 + 273.15
	}
	return v
}

func fromKelvin(code string, v float64) float64 {
	switch code {
	case "c":
		return v - 273.15
	case "f":
		return (v-273.15)*9/5 + 32
	}
	return v
}

// Conversion is the result of a unit conversion.
type Conversion struct {
	Value  float64
	From   string // how to name the source unit
	To     string // how to name the target one
	Result float64
	// Note is a caveat for the answer («стакан — 250 мл»).
	Note string
}

// ConvertUnits converts value from one unit to another of the same quantity.
func ConvertUnits(value float64, from, to string) (Conversion, error) {
	fc, fu, ok := lookupUnit(from)
	if !ok {
		return Conversion{}, fmt.Errorf("не знаю единицу «%s»", from)
	}
	tc, tu, ok := lookupUnit(to)
	if !ok {
		return Conversion{}, fmt.Errorf("не знаю единицу «%s»", to)
	}
	if fu.kind != tu.kind {
		return Conversion{}, fmt.Errorf("«%s» — %s, а «%s» — %s: друг в друга не переводятся", from, fu.kind, to, tu.kind)
	}
	c := Conversion{Value: value, From: fu.name, To: tu.name}
	if fu.kind == kindTemp {
		c.Result = fromKelvin(tc, toKelvin(fc, value))
	} else {
		c.Result = value * fu.factor / tu.factor
	}
	switch {
	case fc == "glass" || tc == "glass":
		c.Note = "стакан считается чайным, 250 мл"
	case fc == "cup" || tc == "cup":
		c.Note = "чашка — американская, 236,6 мл"
	case fc == "gal" || tc == "gal" || fc == "pt" || tc == "pt" || fc == "qt" || tc == "qt":
		c.Note = "американские меры"
	}
	return c, nil
}
