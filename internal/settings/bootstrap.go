package settings

// bootstrap.go: what is needed before the storage opens and therefore lives only in the
// environment: the address, logs, where the database is and what encrypts the secrets in it. The
// directories on disk are here too: they are the layout of the deployment volume, not a setting
// changed in the UI.

import (
	"path/filepath"
	"strings"
)

const (
	defaultListenAddr = ":9090"
	defaultDataDir    = "/data/cheshire"
	// databaseFile is the default SQLite: a file in CHESHIRE_DATA_DIR.
	databaseFile = "cheshire.db"
)

func init() {
	Register(
		Key{Name: "LISTEN_ADDR", Group: GroupBootstrap, Bootstrap: true, Default: defaultListenAddr,
			Doc: "Address the hub listens on for station streams, the web UI and /metrics."},
		Key{Name: "CHESHIRE_LOG_LEVEL", Group: GroupBootstrap, Bootstrap: true, Type: TypeEnum, Default: "info",
			Options: []string{"trace", "debug", "info", "warn", "error"}, Doc: "Log level of the JSON log on stdout."},
		Key{Name: "CHESHIRE_HUB_VERSION", Group: GroupBootstrap, Bootstrap: true,
			Doc: "Overrides the version compiled into the binary (UI, service.version)."},
		Key{Name: "CHESHIRE_DATA_DIR", Group: GroupBootstrap, Bootstrap: true, Default: defaultDataDir,
			Doc: "Writable directory for the SQLite database and the generated secret key."},
		Key{Name: "CHESHIRE_DATABASE_URL", Group: GroupBootstrap, Bootstrap: true, Secret: true,
			Doc: "sqlite:///path/to/file.db or postgres://user:pass@host/db; empty means SQLite in CHESHIRE_DATA_DIR."},
		Key{Name: "CHESHIRE_SECRET_KEY", Group: GroupBootstrap, Bootstrap: true, Secret: true,
			Doc: "Base64 of 32 bytes that encrypt secrets in the database; empty means CHESHIRE_DATA_DIR/secret.key."},
		Key{Name: "CHESHIRE_PHRASE_DIR", Group: GroupBootstrap, Bootstrap: true, Default: "/data/cheshire/spotify/phrases",
			Doc: "Cache of fixed phrases played when the TTS is down; empty keeps it in memory."},
		Key{Name: "CHESHIRE_VOICE_DIR", Group: GroupBootstrap, Bootstrap: true, Default: "/data/cheshire/spotify/voices",
			Doc: "Legacy voice profiles, personal memory and schedule owners (JSON files); imported into the database once."},
		Key{Name: "SPOTIFY_DATA_DIR", Group: GroupBootstrap, Bootstrap: true, Default: "/data/cheshire/spotify",
			Doc: "Working directory of the Spotify client; its legacy tokens.json is imported into the database once."},
		Key{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Group: GroupBootstrap, Bootstrap: true,
			Doc: "OTLP endpoint for traces and the turn journal; empty turns OTLP export off."},
		Key{Name: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", Group: GroupBootstrap, Bootstrap: true,
			Doc: "OTLP endpoint for traces only (standard OpenTelemetry variable)."},
		Key{Name: "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", Group: GroupBootstrap, Bootstrap: true,
			Doc: "OTLP endpoint for the turn journal only (standard OpenTelemetry variable)."},
		Key{Name: "OTEL_EXPORTER_OTLP_PROTOCOL", Group: GroupBootstrap, Bootstrap: true, Type: TypeEnum,
			Default: "grpc", Options: []string{"grpc", "http/protobuf"},
			Doc: "OTLP transport; grpc (port 4317) unless set, unlike the OpenTelemetry default."},
		Key{Name: "OTEL_SERVICE_NAME", Group: GroupBootstrap, Bootstrap: true, Default: "cheshire-hub",
			Doc: "service.name of traces and logs (standard OpenTelemetry variable)."},
	)
}

// Bootstrap holds the settings needed before the storage.
type Bootstrap struct {
	ListenAddr string
	LogLevel   string
	Version    string
	// DataDir is the hub volume: SQLite and secret.key.
	DataDir string
	// DatabaseURL is the storage DSN; an empty CHESHIRE_DATABASE_URL means SQLite in DataDir.
	DatabaseURL string
	// SecretKey is CHESHIRE_SECRET_KEY as is (base64); "" means the file DataDir/secret.key.
	SecretKey string
	// Auth is CHESHIRE_AUTH: required or off (keys_auth.go).
	Auth string
	// AdminUser, AdminPassword: the first administrator, if there are no users yet.
	AdminUser, AdminPassword string
	// TrustedProxies is CHESHIRE_TRUSTED_PROXIES as is: the proxies whose X-Forwarded-For the
	// login attempt limit trusts (netx.ParseTrustedProxies).
	TrustedProxies string
	// PasswordLogin is CHESHIRE_PASSWORD_LOGIN as is: password login even with OIDC (emergency);
	// auth.ConfigFrom parses it.
	PasswordLogin string
	// VoiceDir, SpotifyDir: where to import the hub's files from once, from before the storage.
	VoiceDir, SpotifyDir string
}

// BootstrapFrom reads the settings needed before the storage. The source is the environment: the storage does not know them.
func BootstrapFrom(src Source) Bootstrap {
	b := Bootstrap{
		ListenAddr:     String(src, "LISTEN_ADDR", defaultListenAddr),
		LogLevel:       strings.ToLower(String(src, "CHESHIRE_LOG_LEVEL", "info")),
		Version:        String(src, "CHESHIRE_HUB_VERSION", ""),
		DataDir:        String(src, "CHESHIRE_DATA_DIR", defaultDataDir),
		DatabaseURL:    String(src, "CHESHIRE_DATABASE_URL", ""),
		SecretKey:      String(src, "CHESHIRE_SECRET_KEY", ""),
		Auth:           strings.ToLower(String(src, "CHESHIRE_AUTH", "required")),
		AdminUser:      String(src, "CHESHIRE_ADMIN_USER", ""),
		TrustedProxies: String(src, "CHESHIRE_TRUSTED_PROXIES", ""),
		PasswordLogin:  String(src, "CHESHIRE_PASSWORD_LOGIN", ""),
		// The password as is: spaces at the ends are part of it.
		AdminPassword: Raw(src, "CHESHIRE_ADMIN_PASSWORD"),
		VoiceDir:      String(src, "CHESHIRE_VOICE_DIR", "/data/cheshire/spotify/voices"),
		SpotifyDir:    String(src, "SPOTIFY_DATA_DIR", "/data/cheshire/spotify"),
	}
	if b.DatabaseURL == "" {
		b.DatabaseURL = "sqlite://" + filepath.ToSlash(filepath.Join(b.DataDir, databaseFile))
	}
	return b
}
