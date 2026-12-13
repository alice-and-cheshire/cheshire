package redact

// common.go: dictionary words that are ordinary words. Home Assistant names things with words every
// text uses: zone.home is "Home", a lamp is "Light" or «Свет». As free-text terms they turned every
// English "home" into zone.entity-1 («the exact zone.entity-1 address», «before the text left the
// zone.entity-2») and the adjective "light" into a lamp. Such a name tells a reader nothing about the
// home, so it is not looked for in text; the entity id itself (zone.home) still is, by the shape rule
// and the dictionary's id map. People's names are never filtered: «Вера» and «Лев» are words too, and
// they are exactly what must go.

import "unicode/utf8"

// commonWords are generic in any group but a person's: places, devices, weather, system words of
// Home Assistant, and the short glue of multi-word names. Compared by stem (stemOf), so one form
// covers the cases («лампа», «лампу», «лампы»).
var commonWords = stemSet(
	// home
	"home", "house", "haus", "zuhause", "heim", "дом", "дома", "домой", "квартира", "apartment", "flat", "wohnung",
	"room", "rooms", "комната", "zimmer", "floor", "этаж", "etage", "area", "зона", "zone",
	// light and devices
	"light", "lights", "lamp", "bulb", "licht", "lampe", "leuchte", "свет", "лампа", "лампочка", "люстра", "светильник",
	"ночник", "торшер", "подсветка", "ceiling", "потолок", "decke", "main", "основной", "верхний",
	"tv", "television", "телевизор", "fernseher", "speaker", "колонка", "станция", "station", "lautsprecher",
	"switch", "выключатель", "schalter", "plug", "socket", "розетка", "steckdose", "relay", "реле",
	"sensor", "датчик", "temperature", "температура", "humidity", "влажность", "pressure", "давление",
	"door", "дверь", "tür", "window", "окно", "fenster", "blind", "blinds", "штора", "шторы", "жалюзи",
	"thermostat", "термостат", "heating", "отопление", "heizung", "heater", "обогреватель", "кондиционер",
	"fan", "вентилятор", "ventilator", "vacuum", "пылесос", "staubsauger", "robot", "робот",
	"clock", "часы", "uhr", "phone", "телефон", "handy", "camera", "камера", "kamera", "printer", "принтер",
	"router", "роутер", "battery", "батарея", "батарейка", "power", "питание", "energy", "энергия", "strom",
	"motion", "движение", "bewegung", "presence", "присутствие", "button", "кнопка", "taste", "scene", "сцена",
	"music", "музыка", "musik", "alarm", "будильник", "wecker", "timer", "таймер", "remote", "пульт",
	// weather and sun
	"sun", "солнце", "sonne", "weather", "погода", "wetter", "forecast", "прогноз", "vorhersage",
	// Home Assistant itself
	"assistant", "ассистент", "core", "update", "обновление", "system", "система", "supervisor", "backup",
	"default", "test", "тест", "new", "новый", "all", "все", "alle", "everything", "всё",
	"on", "off", "left", "right", "левый", "правый", "links", "rechts",
	// glue
	"the", "of", "in", "at", "and", "on", "der", "die", "das", "im", "am", "und", "на", "в", "во", "и", "у", "с", "по",
)

// roomWords are rooms. A room or a station named «Спальня» is scrubbed as it was asked (KindRoom,
// KindStation); an entity whose whole name is a room («Kitchen» for a speaker) is not looked for in
// text, the room's own group already is.
var roomWords = stemSet(
	"kitchen", "кухня", "küche", "bedroom", "спальня", "schlafzimmer", "living", "гостиная", "wohnzimmer",
	"bathroom", "ванная", "bad", "badezimmer", "toilet", "туалет", "hall", "hallway", "коридор", "прихожая", "flur",
	"office", "кабинет", "büro", "nursery", "детская", "kinderzimmer", "balcony", "балкон", "garage", "гараж",
	"garden", "сад", "garten", "terrace", "терраса", "cellar", "подвал", "keller", "dining", "столовая",
)

func stemSet(words ...string) map[string]bool {
	set := make(map[string]bool, len(words))
	for _, w := range words {
		set[stemOf(normalize(w)).base] = true
	}
	return set
}

// generic reports whether a dictionary phrase of group kind is made of ordinary words only and so
// must not be a free-text term: a single generic or very short word (rooms too, for an entity),
// or a phrase of generic words only ("Home Assistant", «Основной свет»).
func generic(kind string, words []string) bool {
	if kind == KindPerson {
		return false
	}
	if len(words) == 1 {
		w := words[0]
		base := stemOf(w).base
		return utf8.RuneCountInString(w) <= 2 || commonWords[base] || (kind == KindEntity && roomWords[base])
	}
	for _, w := range words {
		if utf8.RuneCountInString(w) > 2 && !commonWords[stemOf(w).base] {
			return false
		}
	}
	return true
}
