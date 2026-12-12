package redact

// shapes.go: personal data recognised by its shape, in the order the rules run. Order matters: a
// token inside a URL goes with the URL, an e-mail before its host name, a MAC before IPv6 (both are
// hex and colons). Go's \b knows only ASCII, so a rule that must not start inside a word captures
// the character before it (group 1) and replaces only its own group.

import (
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// rule replaces group `group` of every match of re with repl(match); ok=false keeps the match.
type rule struct {
	re    *regexp.Regexp
	group int
	repl  func(s *Scrubber, m string) (string, bool)
}

func fixed(p string) func(*Scrubber, string) (string, bool) {
	return func(*Scrubber, string) (string, bool) { return p, true }
}

func (r rule) apply(text string, s *Scrubber) string {
	idx := r.re.FindAllStringSubmatchIndex(text, -1)
	if idx == nil {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		start, end := m[2*r.group], m[2*r.group+1]
		if start < 0 {
			continue
		}
		out, ok := r.repl(s, text[start:end])
		if !ok {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(out)
		last = end
	}
	b.WriteString(text[last:])
	return b.String()
}

// pre is "not inside a word" before a rule's own group.
const pre = `(^|[^\p{L}\p{N}_])`

// publicHosts are services every installation talks to; naming them tells nothing about a home. A
// host is public when it is one of them or a subdomain of one.
var publicHosts = []string{
	"github.com", "githubusercontent.com", "anthropic.com", "openai.com", "open-meteo.com", "tavily.com",
	"frankfurter.app", "cbr.ru", "cbr-xml-daily.ru", "spotify.com", "huggingface.co", "googleapis.com",
	"example.com", "example.org", "example.net", "example.lan", "golang.org", "go.dev", "home-assistant.io",
	"opentelemetry.io", "nebius.com",
}

func publicHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, p := range publicHosts {
		if host == p || strings.HasSuffix(host, "."+p) {
			return true
		}
	}
	return false
}

// Home Assistant entity domains: an id like light.kitchen_ceiling names a device of the home even
// when the dictionary does not know it.
const haDomains = `light|switch|sensor|binary_sensor|media_player|climate|fan|cover|humidifier|scene|script|vacuum|lock|` +
	`input_boolean|input_number|input_select|input_text|input_datetime|input_button|automation|button|number|select|camera|` +
	`alarm_control_panel|device_tracker|person|zone|weather|todo|calendar|remote|siren|update|water_heater|valve|event|image|` +
	`text|timer|counter|conversation|assist_satellite|notify|lawn_mower|air_quality|group|tag`

// Top-level domains a host name must end with to count as one: without the list every
// "config.yaml" and "turn.go" would be a host.
const tlds = `com|net|org|io|dev|app|ai|co|me|ru|de|eu|uk|us|info|biz|xyz|cloud|lan|local|home|internal|arpa|site|online|` +
	`tech|su|ua|by|kz|fr|nl|at|ch|pl|it|es|se|fi|no|dk|cz|lv|lt|ee|tv|cc|ly|gg|sh|run|host|space|website|net|рф`

var shapeRules = []rule{
	// Secrets first: a key may contain anything the later rules look for.
	{re: regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`), repl: func(_ *Scrubber, m string) (string, bool) {
		return strings.Fields(m)[0] + " <secret>", true
	}},
	{re: regexp.MustCompile(`(?i)(?:api[_-]?key|access[_-]?key|secret|password|passwd|пароль|token)["']?\s*[:=]\s*["']?[^\s"',;]{4,}`),
		repl: func(_ *Scrubber, m string) (string, bool) {
			i := strings.IndexAny(m, ":=")
			return m[:i+1] + " <secret>", true
		}},
	{re: regexp.MustCompile(`\b(?:sk-(?:ant-)?[A-Za-z0-9_-]{12,}|sk-audio-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|` +
		`chs_[A-Za-z0-9_-]{16,}|xox[abprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|` +
		`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`), repl: fixed("<secret>")},
	{re: regexp.MustCompile(`(?i)\b(?:https?|wss?|ftp|mqtts?|rtsp|tcp|udp|ssh|sftp|smb|nfs)://[^\s<>"'` + "`" + `)\]]+`),
		repl: func(_ *Scrubber, m string) (string, bool) {
			u, err := url.Parse(m)
			if err == nil && u.User == nil && publicHost(u.Hostname()) {
				return m, false
			}
			return "<url>", true
		}},
	{re: regexp.MustCompile(`[\p{L}\p{N}._%+-]+@[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)*\.\p{L}{2,}`), repl: fixed("<email>")},
	{re: regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`), repl: fixed("<mac>")},
	{re: regexp.MustCompile(`(?i)(^|[^0-9a-z:])((?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}(?:%[0-9a-z]+)?)`), group: 2,
		repl: func(_ *Scrubber, m string) (string, bool) {
			addr := strings.SplitN(m, "%", 2)[0]
			if _, err := netip.ParseAddr(addr); err != nil || (!strings.Contains(m, "::") && strings.Count(m, ":") < 4) {
				return m, false // a time of day or a ratio, not an address
			}
			return "<ip>", true
		}},
	{re: regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?(?::\d{1,5})?\b`), repl: func(_ *Scrubber, m string) (string, bool) {
		host := strings.SplitN(strings.SplitN(m, "/", 2)[0], ":", 2)[0]
		if _, err := netip.ParseAddr(host); err != nil {
			return m, false // a version like 1.2.300.4
		}
		return "<ip>", true
	}},
	{re: regexp.MustCompile(`-?\d{1,2}\.\d{3,}\s*,\s*-?\d{1,3}\.\d{3,}`), repl: fixed("<coordinates>")},
	{re: regexp.MustCompile(`(?i)\b((?:lat|lon|lng|latitude|longitude)["']?\s*[:=]\s*)-?\d{1,3}\.\d+`), group: 0,
		repl: func(_ *Scrubber, m string) (string, bool) {
			i := strings.IndexAny(m, ":=")
			return m[:i+1] + " <coordinate>", true
		}},
	// Phones: international with a plus, Russian with 8, and bare 11-digit Russian mobiles.
	{re: regexp.MustCompile(`\+\d{1,3}[\s\-()]*\d(?:[\s\-()]*\d){6,13}`), repl: fixed("<phone>")},
	{re: regexp.MustCompile(pre + `(8[\s\-(]*\d{3}[\s\-)]*\d{3}[\s\-]*\d{2}[\s\-]*\d{2})`), group: 2, repl: fixed("<phone>")},
	// Street addresses: Russian with a house number, Russian street words with a name, German and English.
	{re: regexp.MustCompile(`(?i)` + pre + `((?:ул\.|улица|улице|улицу|пр-т|просп\.|проспект\p{L}*|пер\.|переул\p{L}*|бульвар\p{L}*|б-р|шоссе|наб\.|набережн\p{L}*|пл\.|площад\p{L}*|мкр\.?|микрорайон\p{L}*)\s*[\p{L}\p{N}.\- ]{1,40}?` +
		`(?:,?\s*(?:д\.|дом)\s*\d+[\p{L}\p{N}/]*)(?:\s*,?\s*(?:корп\.|к\.|стр\.)\s*\d+)?(?:\s*,?\s*(?:кв\.|квартира)\s*\d+)?)`), group: 2, repl: fixed("<address>")},
	{re: regexp.MustCompile(`(?i)` + pre + `((?:ул\.|улица|улице|улицу|проспект\p{L}*|переул\p{L}*|бульвар\p{L}*|набережн\p{L}*)\s+[\p{L}\-]{3,}(?:\s+\p{L}{3,})?)`), group: 2, repl: fixed("<address>")},
	{re: regexp.MustCompile(pre + `((?:д\.|дом)\s*\d+[\p{L}\p{N}/]*(?:\s*,?\s*(?:корп\.|к\.|стр\.)\s*\d+)?\s*,?\s*(?:кв\.|квартира)\s*\d+)`), group: 2, repl: fixed("<address>")},
	{re: regexp.MustCompile(`\b\p{Lu}[\p{L}\-]*(?:straße|strasse|str\.|weg|allee|platz|gasse|damm|ring|ufer|chaussee)\s*\d+\s*[a-zA-Z]?\b`), repl: fixed("<address>")},
	{re: regexp.MustCompile(`\b\d+\s+\p{Lu}\p{L}+(?:\s+\p{Lu}\p{L}+)?\s+(?:Street|St\.|Avenue|Ave\.|Road|Rd\.|Lane|Ln\.|Boulevard|Blvd\.|Drive|Dr\.)`), repl: fixed("<address>")},
	// Home Assistant entity ids, known or not: the domain stays.
	{re: regexp.MustCompile(`\b(?:` + haDomains + `)\.[a-z0-9_]+\b`), repl: func(s *Scrubber, m string) (string, bool) {
		if strings.HasSuffix(m, ".entity") {
			return m, false // our own placeholder, light.entity-1, on a second pass
		}
		return s.unknownEntity(m), true
	}},
	{re: regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:` + tlds + `)\b`), repl: func(_ *Scrubber, m string) (string, bool) {
		if publicHost(m) {
			return m, false
		}
		return "<host>", true
	}},
	{re: regexp.MustCompile(`\b[0-9a-fA-F]{16,}\b`), repl: fixed("<hex>")},
	{re: regexp.MustCompile(`[A-Za-z0-9+/_=-]{20,}`), repl: func(_ *Scrubber, m string) (string, bool) {
		if !looksLikeBlob(m) {
			return m, false
		}
		return "<blob>", true
	}},
}

// looksLikeBlob: a long run of base64/base32 characters that is not words joined by hyphens
// ("claude-sonnet-5-5", "report-problem-voice"): digits mixed with upper and lower case, or a
// ULID-like run of capitals and digits.
func looksLikeBlob(m string) bool {
	var digits, upper, lower int
	for _, r := range m {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		}
	}
	if digits == 0 {
		return false
	}
	if upper > 0 && lower > 0 && len(m) >= 24 {
		return true
	}
	return lower == 0 && upper > 0 && digits >= 4 && !strings.ContainsAny(m, "-_")
}
