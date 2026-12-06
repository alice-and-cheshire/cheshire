package settings

import (
	"strings"
	"testing"
	"time"
)

func TestReaders(t *testing.T) {
	src := Map{"S": "  value ", "BLANK": "   ", "D": "750ms", "N": " 42 ", "F": "52.52", "B": "true", "P": " pass "}
	if got := String(src, "S", "def"); got != "value" {
		t.Fatalf("String: %q", got)
	}
	if got := String(src, "BLANK", "def"); got != "def" {
		t.Fatalf("spaces are not a value: %q", got)
	}
	if got := Raw(src, "P"); got != " pass " {
		t.Fatalf("Raw trimmed: %q", got)
	}
	if d, err := Duration(src, "D", time.Second); err != nil || d != 750*time.Millisecond {
		t.Fatalf("Duration: %v %v", d, err)
	}
	if d, err := Duration(src, "NONE", time.Second); err != nil || d != time.Second {
		t.Fatalf("Duration default: %v %v", d, err)
	}
	if n, err := Int(src, "N", 1); err != nil || n != 42 {
		t.Fatalf("Int: %v %v", n, err)
	}
	if f, err := Float(src, "F", 0); err != nil || f != 52.52 {
		t.Fatalf("Float: %v %v", f, err)
	}
	if b, err := Bool(src, "B", false); err != nil || !b {
		t.Fatalf("Bool: %v %v", b, err)
	}
	for _, c := range []struct {
		key string
		fn  func() error
	}{
		{"D", func() error { _, err := Duration(Map{"D": "soon"}, "D", 0); return err }},
		{"N", func() error { _, err := Int(Map{"N": "x"}, "N", 0); return err }},
		{"F", func() error { _, err := Float(Map{"F": "north"}, "F", 0); return err }},
		{"B", func() error { _, err := Bool(Map{"B": "maybe"}, "B", false); return err }},
	} {
		if err := c.fn(); err == nil || !strings.HasPrefix(err.Error(), c.key+"=") {
			t.Fatalf("%s: error without the key name: %v", c.key, err)
		}
	}
}

func TestLayered(t *testing.T) {
	env := Map{"A": "env", "B": "", "C": "  "}
	store := Map{"A": "store", "B": "store-b", "C": "store-c", "D": "store-d"}
	src := Layered(env, nil, store)
	for key, want := range map[string]string{"A": "env", "B": "store-b", "C": "store-c", "D": "store-d", "E": "def"} {
		if got := String(src, key, "def"); got != want {
			t.Fatalf("%s: %q, want %q", key, got, want)
		}
	}
	if !Has(src, "D") || Has(src, "E") {
		t.Fatal("Has")
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("SETTINGS_TEST_KEY", " x ")
	if got := String(Env, "SETTINGS_TEST_KEY", ""); got != "x" {
		t.Fatalf("Env: %q", got)
	}
}

func TestAliases(t *testing.T) {
	Register(Key{Name: "SETTINGS_TEST_NEW", Aliases: []string{"SETTINGS_TEST_OLD"}})
	if got := String(Map{"SETTINGS_TEST_OLD": "old"}, "SETTINGS_TEST_NEW", ""); got != "old" {
		t.Fatalf("old name not read: %q", got)
	}
	if got := String(Map{"SETTINGS_TEST_OLD": "old", "SETTINGS_TEST_NEW": "new"}, "SETTINGS_TEST_NEW", ""); got != "new" {
		t.Fatalf("new name does not win: %q", got)
	}
	// An old name in the environment beats a new one in the storage: source order matters more than the name.
	env, store := Map{"SETTINGS_TEST_OLD": "env"}, Map{"SETTINGS_TEST_NEW": "store"}
	if got := String(Layered(env, store), "SETTINGS_TEST_NEW", ""); got != "env" {
		t.Fatalf("storage overrode the environment with the old name: %q", got)
	}
	if got := String(Layered(Map{}, store), "SETTINGS_TEST_NEW", ""); got != "store" {
		t.Fatalf("without the environment, the storage: %q", got)
	}
	mustPanic(t, func() { Register(Key{Name: "SETTINGS_TEST_NEW"}) })
	mustPanic(t, func() { Register(Key{Name: "SETTINGS_TEST_OLD"}) })
	mustPanic(t, func() { Register(Key{Name: "SETTINGS_TEST_OTHER", Aliases: []string{"SETTINGS_TEST_OLD"}}) })
	mustPanic(t, func() { Register(Key{Name: " SPACE"}) })
}

func mustPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic")
		}
	}()
	fn()
}

// TestCatalog: every key has a group and a description, an enum has options, and defaults parse
// with their type.
func TestCatalog(t *testing.T) {
	keys := All()
	if len(keys) < 40 {
		t.Fatalf("catalog suspiciously small: %d", len(keys))
	}
	for _, k := range keys {
		if strings.HasPrefix(k.Name, "SETTINGS_TEST_") {
			continue
		}
		if k.Group == "" || k.Doc == "" {
			t.Errorf("%s: no group or description", k.Name)
		}
		if k.Type == TypeEnum && len(k.Options) == 0 {
			t.Errorf("%s: enum without options", k.Name)
		}
		if k.Default == "" {
			continue
		}
		src := Map{k.Name: k.Default}
		var err error
		switch k.Type {
		case TypeInt:
			_, err = Int(src, k.Name, 0)
		case TypeFloat:
			_, err = Float(src, k.Name, 0)
		case TypeBool:
			_, err = Bool(src, k.Name, false)
		case TypeDuration:
			_, err = Duration(src, k.Name, 0)
		}
		if err != nil {
			t.Errorf("%s: default does not parse: %v", k.Name, err)
		}
	}
	for _, name := range []string{"STT_URL", "HASS_TOKEN", "CHESHIRE_STATIONS", "LISTEN_ADDR", "CHESHIRE_MCP_CALC"} {
		if _, ok := Get(name); !ok {
			t.Errorf("%s not in the catalog", name)
		}
	}
	if k, _ := Get("HASS_TOKEN"); !k.Secret {
		t.Error("HASS_TOKEN is not secret")
	}
}

func TestBootstrap(t *testing.T) {
	b := BootstrapFrom(Map{})
	if b.ListenAddr != ":9090" || b.DataDir != "/data/cheshire" || b.DatabaseURL != "sqlite:///data/cheshire/cheshire.db" ||
		b.LogLevel != "info" || b.SecretKey != "" {
		t.Fatalf("defaults: %+v", b)
	}
	b = BootstrapFrom(Map{"CHESHIRE_DATA_DIR": "/srv/hub", "CHESHIRE_LOG_LEVEL": "DEBUG"})
	if b.DatabaseURL != "sqlite:///srv/hub/cheshire.db" || b.LogLevel != "debug" {
		t.Fatalf("data directory: %+v", b)
	}
	b = BootstrapFrom(Map{"CHESHIRE_DATABASE_URL": "postgres://u@db/cheshire"})
	if b.DatabaseURL != "postgres://u@db/cheshire" {
		t.Fatalf("DSN: %+v", b)
	}
}

// Pages and the move from the environment: what is edited where and what stays in the deployment.
func TestPagesAndImportable(t *testing.T) {
	for name, want := range map[string]string{
		"LLM_API_KEY": PageProviders, "STT_URL": PageProviders, "TAVILY_API_KEY": PageProviders, "ALICE_MAX_SEARCHES": PageProviders,
		"HASS_URL": PageIntegrations, "MQTT_PASSWORD": PageIntegrations, "SPOTIFY_CLIENT_ID": PageIntegrations, "SOLOIST_API_KEY": PageIntegrations,
		"WEATHER_CITY": PageSettings, "HOME_TIMEZONE": PageSettings, "CLICKHOUSE_URL": PageSettings, "OIDC_ISSUER": PageSettings,
	} {
		if k, _ := Get(name); k.Page() != want {
			t.Errorf("%s: %s, want %s", name, k.Page(), want)
		}
	}
	for name, want := range map[string]string{
		"HASS_TOKEN": "", "CLICKHOUSE_PASSWORD": "", "CHESHIRE_MCP_CALC": "",
		"LISTEN_ADDR": "bootstrap", "OTEL_EXPORTER_OTLP_ENDPOINT": "bootstrap", "CHESHIRE_SECRET_KEY": "bootstrap",
		"CHESHIRE_MCP_SERVERS": "env-only", "OIDC_CLIENT_SECRET": "auth", "CHESHIRE_PUBLIC_URL": "auth",
		"CHESHIRE_AUTH": "bootstrap", "CHESHIRE_STATIONS": "stations",
	} {
		if k, _ := Get(name); k.Importable() != want {
			t.Errorf("%s: %q, want %q", name, k.Importable(), want)
		}
	}
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		key, v string
		ok     bool
	}{
		{"CHESHIRE_DND_VOLUME", "30", true}, {"CHESHIRE_DND_VOLUME", "loud", false},
		{"HASS_URL", "http://ha.example.lan:8123", true}, {"HASS_URL", "ha.example.lan", false},
		{"LLM_EFFORT", "HIGH", true}, {"LLM_EFFORT", "extreme", false},
		{"ALICE_CONVERSATION_IDLE", "10m", true}, {"CHESHIRE_CHILD_BY_VOICE", "maybe", false},
		{"CHESHIRE_VOICE_THRESHOLD", " 0.75 ", true},
	} {
		k, _ := Get(c.key)
		if err := Check(k, c.v); (err == nil) != c.ok {
			t.Errorf("%s=%q: %v", c.key, c.v, err)
		} else if err != nil && strings.Contains(err.Error(), c.v) {
			t.Errorf("value in the error: %v", err)
		}
	}
}

// A retired key left in the environment or the database is named, not silent.
func TestRetired(t *testing.T) {
	if got := Retired(Map{"SPOTIFY_CLIENT_ID": "x"}); len(got) != 0 {
		t.Fatal(got)
	}
	got := Retired(Map{"SPOTIFY_AUTH_HOST": "https://spotify.example.lan"})
	if len(got) != 1 || !strings.Contains(got[0], "SPOTIFY_AUTH_HOST is retired") || !strings.Contains(got[0], "CHESHIRE_PUBLIC_URL") {
		t.Fatal(got)
	}
	if RetiredKeys()["SPOTIFY_AUTH_HOST"] != "CHESHIRE_PUBLIC_URL" {
		t.Fatal(RetiredKeys())
	}
	// Keys of built-in servers that became external: the value from the database is deleted without moving anywhere.
	for _, key := range []string{"CHESHIRE_MCP_WEATHER", "CHESHIRE_MCP_CURRENCY", "CHESHIRE_MCP_ANEKDOT", "CHESHIRE_MCP_TODO",
		"CHESHIRE_BERLIN_TRANSPORT", "CHESHIRE_BERLIN_EVENTS", "BVG_STOPS", "HOME_LAT", "HOME_LON", "WEATHER_LAT", "WEATHER_LON"} {
		if moved, ok := RetiredKeys()[key]; !ok || moved != "" {
			t.Errorf("%s: retired %v, moves to %q", key, ok, moved)
		}
	}
	got = Retired(Map{"CHESHIRE_BERLIN_TRANSPORT": "true"})
	if len(got) != 1 || !strings.Contains(got[0], "docs/mcp.md") {
		t.Fatal(got)
	}
	for key := range retired {
		if _, ok := Get(key); ok {
			t.Errorf("%s is retired but still in the catalog", key)
		}
	}
}
