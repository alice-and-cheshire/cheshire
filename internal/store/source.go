package store

// source.go: where the hub reads settings from when there is a storage: the environment wins over
// the database (docs/architecture.md §3.1), so a k8s deployment keeps working unchanged, and the UI
// shows such a key as "set by the environment".

import (
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// Source is the environment over the database snapshot. Unlike settings.Layered, the environment
// also wins over a key's old name: SPEACHES_URL in the environment beats STT_URL from the UI,
// otherwise renaming a key would swap the sources. Bootstrap and EnvOnly keys come only from the
// environment: they cannot be in the database, and a row there would not be read.
func Source(env settings.Source, stored settings.Map) settings.Source {
	return settings.SourceFunc(func(key string) (string, bool) {
		if v, ok := fromEnv(env, key); ok {
			return v, true
		}
		k, known := settings.Get(key)
		if known && k.FromEnvOnly() {
			return "", false
		}
		if v, ok := stored[key]; ok && strings.TrimSpace(v) != "" {
			return v, true
		}
		return "", false
	})
}

// fromEnv looks up the key or one of its old names in the environment.
func fromEnv(env settings.Source, key string) (string, bool) {
	if env == nil {
		return "", false
	}
	if v, ok := env.Lookup(key); ok && strings.TrimSpace(v) != "" {
		return v, true
	}
	if k, ok := settings.Get(key); ok {
		for _, a := range k.Aliases {
			if v, ok := env.Lookup(a); ok && strings.TrimSpace(v) != "" {
				return v, true
			}
		}
	}
	return "", false
}

// EnvHas reports whether the key (or an old name) is set in the environment: it is read-only in the UI.
func EnvHas(env settings.Source, key string) bool {
	_, ok := fromEnv(env, key)
	return ok
}
