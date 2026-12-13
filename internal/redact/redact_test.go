package redact

import (
	"strings"
	"sync"
	"testing"
)

// home is a made-up household: names, stations, rooms and devices as the hub's store and Home
// Assistant would give them.
func home() Dictionary {
	return Dictionary{
		Groups: []Group{
			{Kind: KindPerson, Words: []string{"Маша", "Мария"}},
			{Kind: KindPerson, Words: []string{"Пётр"}},
			{Kind: KindPerson, Words: []string{"Юлия"}},
			{Kind: KindPerson, Words: []string{"Глаша"}},
			{Kind: KindPerson, Words: []string{"admin-anna", "Анна Петровна"}},
			{Kind: KindStation, Words: []string{"Кухонная колонка", "STATION-7F3A"}},
			{Kind: KindStation, Words: []string{"Спальня"}},
			{Kind: KindRoom, Words: []string{"ванная"}},
			{Kind: KindRoom, Words: []string{"кухня"}},
			{Kind: KindRoom, Words: []string{"детская"}},
			{Kind: KindEntity, EntityID: "light.bathroom_ceiling", Words: []string{"Лампа в ванной", "потолок ванной"}},
			{Kind: KindEntity, EntityID: "switch.kettle", Words: []string{"Чайник"}},
		},
		Keep: []string{"claude-haiku-5-5", "Qwen3-235B-A22B-Instruct-2507", "20261212-1"},
	}
}

// mustNot fails if any of the needles (case-insensitive) survived in out.
func mustNot(t *testing.T, out string, needles ...string) {
	t.Helper()
	low := strings.ToLower(out)
	for _, n := range needles {
		if strings.Contains(low, strings.ToLower(n)) {
			t.Errorf("%q survived in:\n%s", n, out)
		}
	}
}

func mustHave(t *testing.T, out string, needles ...string) {
	t.Helper()
	for _, n := range needles {
		if !strings.Contains(out, n) {
			t.Errorf("%q missing in:\n%s", n, out)
		}
	}
}

func TestNamesInAllCases(t *testing.T) {
	s := New(home())
	in := "Маша попросила, а Машу не услышали. Скажи Маше и Машеньке; с Машей всё хорошо. " +
		"Петра нет, Петру звонили, о Петре ни слова. Юлию и Юлии тоже. Глашу будить. Анну Петровну позови."
	out := s.Scrub(in)
	mustNot(t, out, "маш", "петр", "юли", "глаш", "анн")
	mustHave(t, out, "person-1", "person-2", "person-3", "person-4", "person-5")
	if strings.Count(out, "person-1") != 5 {
		t.Errorf("one person, one placeholder:\n%s", out)
	}
}

func TestTransliteratedNames(t *testing.T) {
	s := New(home())
	out := s.Scrub("Masha asked twice, Yuliya and Yulia were asleep, Pyotr? Petr! Glasha left.")
	mustNot(t, out, "masha", "yuliya", "yulia", "glasha")
	// «Пётр» → pyotr is not in the table (ё → e): petr is, which is what the model writes most.
	mustNot(t, out, "petr")
}

func TestRoomsStationsAndEntities(t *testing.T) {
	s := New(home())
	in := "Алиса, ты не включила лампу в ванной! В ванной темно. Колонка «Кухонная колонка» (STATION-7F3A) в кухне, " +
		"вызов home_control {\"entity_id\": \"light.bathroom_ceiling\"} вернул ошибку, а switch.kettle и Чайник работают; " +
		"неизвестный light.guest_room_lamp тоже. Спальня молчит, в детской тихо."
	out := s.Scrub(in)
	mustNot(t, out, "ванн", "кухон", "кухне", "7f3a", "bathroom", "kettle", "чайник", "guest_room", "спальн", "детск")
	// The entity's id and its name share one placeholder that keeps the domain.
	if strings.Count(out, "light.entity-1") != 2 {
		t.Errorf("lamp placeholder:\n%s", out)
	}
	mustHave(t, out, "switch.entity-2", "light.entity-3", "station-1", "station-2", "room-1", "room-2", "room-3")
	// Ordinary words stay: the developer must still read the complaint.
	mustHave(t, out, "ты не включила", "темно", "работают")
}

func TestShapes(t *testing.T) {
	s := New(Dictionary{})
	cases := []struct {
		in   string
		gone []string
		want string
	}{
		{"пиши на masha.ivanova@mail.example.ru или ivan+home@gmail.com", []string{"ivanova", "ivan+home", "gmail"}, "<email>"},
		{"звони +7 (912) 345-67-89 или 8 912 345 67 89, в Берлин +49 30 1234567", []string{"912", "345", "1234567"}, "<phone>"},
		{"хаб на 192.168.1.40:9090, колонка 10.0.0.7, сеть 172.16.0.0/16", []string{"192.168", "10.0.0.7", "172.16"}, "<ip>"},
		{"IPv6 2001:db8::1 и fe80::1%eth0 и 2a03:4000:20:21b:0:0:0:1", []string{"2001:db8", "fe80", "2a03"}, "<ip>"},
		{"MAC aa:bb:cc:dd:ee:ff и 00-1A-2B-3C-4D-5E", []string{"aa:bb", "1a-2b"}, "<mac>"},
		{"Authorization: Bearer abcDEF123456.ghi-jkl_mno", []string{"abcdef123456"}, "Bearer <secret>"},
		{"ключ sk-ant-api03-AbCdEf0123456789xyz и ghp_0123456789abcdefABCDEF0123 и chs_q1w2e3r4t5y6u7i8o9p0", []string{"sk-ant", "ghp_", "chs_"}, "<secret>"},
		{"HASS_TOKEN=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl password: hunter22", []string{"eyj", "hunter22"}, "<secret>"},
		{"see http://homeassistant.local:8123/api/states and https://hub.example.home/ui", []string{"homeassistant.local", "example.home"}, "<url>"},
		{"server hass.internal and nas.lan answered", []string{"hass.internal", "nas.lan"}, "<host>"},
		{"trace 4bf92f3577b34da6a3ce929d0e0e4736 turn 01JD5X9K2M3N4P5Q6R7S8T9V0W", []string{"4bf92f", "01jd5x"}, ""},
		{"дом на 52.5200, 13.4050 и lat: 55.7558", []string{"52.52", "13.40", "55.75"}, "<coordinate"},
		{"живём на ул. Ленина, д. 5, кв. 12; раньше — проспект Мира, дом 3", []string{"ленина", "мира", "кв. 12"}, "<address>"},
		{"wohne in der Hauptstraße 12a und 221 Baker Street", []string{"hauptstraße", "baker"}, "<address>"},
	}
	for _, c := range cases {
		out := s.Scrub(c.in)
		mustNot(t, out, c.gone...)
		if c.want != "" {
			mustHave(t, out, c.want)
		}
	}
}

func TestKeepsWhatIsNotPersonal(t *testing.T) {
	s := New(home())
	in := "Model claude-haiku-5-5, fallback Qwen3-235B-A22B-Instruct-2507, hub 20261212-1, STT 420 ms at 12:30:45. " +
		"Docs: https://github.com/alice-and-cheshire/cheshire/issues and https://api.open-meteo.com/v1/forecast; " +
		"tool calc returned 42, ratio 3:2, version 1.2.3, file turn.go."
	if out := s.Scrub(in); out != in {
		t.Fatalf("changed:\n%s\n%s", in, out)
	}
}

// TestRealisticComplaint is the whole path of a report's text: a complaint, a turn transcript and
// a tool error with everything a home leaks.
func TestRealisticComplaint(t *testing.T) {
	s := New(home())
	in := `Жалоба: «Алиса, запиши жалобу: ты не включила лампу в ванной, Маша ждала 10 минут»
Ход 1, станция Кухонная колонка (STATION-7F3A), говорил Пётр: «включи свет в ванной»
Ответ: «Не нашла такой лампы.»
Инструмент home_control {"entity_id":"light.bathroom_ceiling","action":"turn_on"} → ошибка: Post "http://192.168.1.59:8123/api/services/light/turn_on": dial tcp 192.168.1.59:8123: connect: connection refused
Лог станции: WARN wifi reconnect to AP 3c:84:6a:12:34:56 (ssid Ivanov-Home)
Пётр: «напиши Маше на maria@example.ru, позвони +7 916 000 11 22»`
	out := s.Scrub(in)
	mustNot(t, out, "маш", "мари", "петр", "ванн", "кухон", "7f3a", "bathroom", "192.168", "3c:84", "@example.ru", "916")
	mustHave(t, out, "person-1", "light.entity-1", "room-1", "station-1", "<ip>", "<mac>", "<email>", "<phone>", "<url>")
	// The same scrubber over its own output changes nothing more: the second pass is idempotent.
	if again := s.Scrub(out); again != out {
		t.Fatalf("second pass changed:\n%s\n%s", out, again)
	}
}

func TestNumberingStableAcrossPasses(t *testing.T) {
	s := New(home())
	first := s.Scrub("Глаша и Маша")
	second := s.Scrub("Masha wrote to Glasha")
	if first != "person-1 и person-2" || second != "person-2 wrote to person-1" {
		t.Fatalf("%q %q", first, second)
	}
}

func TestShortWordsMatchExactly(t *testing.T) {
	s := New(Dictionary{Groups: []Group{{Kind: KindPerson, Words: []string{"Ия"}}, {Kind: KindRoom, Words: []string{"Зал"}}}})
	if out := s.Scrub("Ия в зале, Ия в зал, Иван и залп"); out != "person-1 в зале, person-1 в room-1, Иван и залп" {
		t.Fatalf("%q", out)
	}
}

func TestNilAndEmpty(t *testing.T) {
	var s *Scrubber
	if s.Scrub("Маша") != "Маша" {
		t.Fatal("nil scrubber changed text")
	}
	if New(home()).Scrub("") != "" {
		t.Fatal("empty")
	}
}

func TestConcurrent(t *testing.T) {
	s := New(home())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if out := s.Scrub("Маша и Пётр, light.foo_bar"); strings.Contains(out, "Маша") {
				t.Error(out)
			}
		})
	}
	wg.Wait()
}

// A text that already has placeholders (an admin's edit, the model's answer) keeps them, and new
// finds are numbered after them.
func TestNumberingSkipsExistingPlaceholders(t *testing.T) {
	s := New(home())
	if out := s.Scrub("person-4 говорил с Машей, light.entity-2 мигала"); out != "person-4 говорил с person-5, light.entity-2 мигала" {
		t.Fatalf("%q", out)
	}
}

// Names that are ordinary words are not looked for in text: zone.home's "Home" made every "home" a
// placeholder, a lamp named "Light" every adjective (issue #5, #2). Their ids still go.
func TestCommonWordsAreNotTerms(t *testing.T) {
	d := home()
	d.Groups = append(d.Groups,
		Group{Kind: KindEntity, EntityID: "zone.home", Words: []string{"Home"}},
		Group{Kind: KindEntity, EntityID: "light.hall", Words: []string{"Light"}},
		Group{Kind: KindEntity, EntityID: "light.main", Words: []string{"Свет", "Основной свет"}},
		Group{Kind: KindEntity, EntityID: "media_player.kitchen", Words: []string{"Kitchen", "TV"}},
		Group{Kind: KindEntity, EntityID: "update.core", Words: []string{"Home Assistant Core Update"}},
		Group{Kind: KindRoom, Words: []string{"Спальня"}},
	)
	s := New(d)
	cases := map[string]string{
		"I don't know the exact home address":                "I don't know the exact home address",
		"Names were replaced before the text left the home.": "Names were replaced before the text left the home.",
		"e.g. light, moderate, strong wind":                  "e.g. light, moderate, strong wind",
		"включи свет, дома темно, на кухне TV":               "включи свет, дома темно, на room-1 TV",
		"Home Assistant answered":                            "Home Assistant answered",
		"zone.home and light.hall":                           "zone.entity-1 and light.entity-2",
	}
	for in, want := range cases {
		if out := s.Scrub(in); out != want {
			t.Errorf("%q → %q, want %q", in, out, want)
		}
	}
	// Rooms stay scrubbed.
	mustNot(t, s.Scrub("в спальне холодно, Спальня молчит"), "спальн")
}

// A second pass leaves placeholders whole even when a dictionary word is their domain:
// "light.entity-1" must not turn into "light.entity-2.entity-1".
func TestPlaceholdersAreNotRescrubbed(t *testing.T) {
	s := New(Dictionary{Groups: []Group{
		{Kind: KindEntity, EntityID: "switch.light_strip", Words: []string{"light strip", "Entity"}},
		{Kind: KindRoom, Words: []string{"Person"}},
	}})
	in := "light.entity-1 and person-2, room-3 blinked; the light strip too"
	if out := s.Scrub(in); out != "light.entity-1 and person-2, room-3 blinked; the switch.entity-2 too" {
		t.Fatalf("%q", out)
	}
}

// The home's coordinates go in any spelling a model may use (issue #5); other numbers stay.
func TestHomePoints(t *testing.T) {
	s := New(Dictionary{Points: []Point{{Lat: 52.520008, Lon: 13.404954}}})
	cases := map[string]string{
		"searched near 52.520, 13.405":                   "searched near <coordinates>",
		"52.52,13.40":                                    "<coordinate>,<coordinate>",
		"lat 52.52 lon 13.40":                            "lat <coordinate> lon <coordinate>",
		"широта 52,520, долгота 13,405":                  "широта <coordinate>, долгота <coordinate>",
		`web_search {"query":"магазин 52.5201 13.4049"}`: `web_search {"query":"магазин <coordinate> <coordinate>"}`,
		"total 52.10 ms, version 52.52.1, ratio 0.75":    "total 52.10 ms, version 52.52.1, ratio 0.75",
	}
	for in, want := range cases {
		if out := s.Scrub(in); out != want {
			t.Errorf("%q → %q, want %q", in, out, want)
		}
	}
	if out := New(Dictionary{}).Scrub("52.52, 13.40"); out != "52.52, 13.40" {
		t.Errorf("no points: %q", out)
	}
}
