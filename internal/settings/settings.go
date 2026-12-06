// Package settings holds the hub settings as "key → string" pairs, where the key is the name of an
// environment variable (SPEACHES_URL, HASS_TOKEN, …). This way the same setting comes from the
// pod environment, the storage (UI) or a test, with one way to parse and check it.
//
// A source (Source) only returns the raw string; types, defaults and errors with the key name
// belong to the readers (String, Int, Float, Bool, Duration). An empty value or only spaces means
// "not set", as it always did for the environment: a k8s manifest with `value: ""` does not
// override a setting from the storage.
//
// Layered sets the order of sources: the environment first (a k8s deployment beats the UI), then
// the storage, then the reader's defaults. The key catalog (catalog.go) says what a setting is:
// group, type, whether it is secret, whether it is environment-only (Bootstrap) and its old names
// (Aliases). The contract is docs/architecture.md §3.
package settings

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Source is where values come from. ok=false means no key; an empty string with ok=true also
// counts as "not set" for the readers.
type Source interface {
	Lookup(key string) (value string, ok bool)
}

// SourceFunc is a function as a Source (os.LookupEnv, test fakes).
type SourceFunc func(key string) (string, bool)

func (f SourceFunc) Lookup(key string) (string, bool) { return f(key) }

// Env is the process environment.
var Env Source = SourceFunc(os.LookupEnv)

// Map holds values in memory: tests and a storage snapshot.
type Map map[string]string

func (m Map) Lookup(key string) (string, bool) {
	v, ok := m[key]
	return v, ok
}

// Layered returns the first source where the key is set to something non-empty. nil sources are
// skipped. The key's old names (Key.Aliases) are looked up in each source next to the new one:
// SPEACHES_URL in the environment beats STT_URL in the storage, as the source order intends.
func Layered(sources ...Source) Source {
	return SourceFunc(func(key string) (string, bool) {
		var aliases []string
		if k, ok := Get(key); ok {
			aliases = k.Aliases
		}
		for _, s := range sources {
			if s == nil {
				continue
			}
			if v, ok := s.Lookup(key); ok && strings.TrimSpace(v) != "" {
				return v, true
			}
			for _, a := range aliases {
				if v, ok := s.Lookup(a); ok && strings.TrimSpace(v) != "" {
					return v, true
				}
			}
		}
		return "", false
	})
}

// lookup returns the value of the key or one of its old names (Key.Aliases): the new name wins.
// Empty means not set.
func lookup(src Source, key string) (string, bool) {
	if src == nil {
		return "", false
	}
	if v, ok := src.Lookup(key); ok && strings.TrimSpace(v) != "" {
		return v, true
	}
	if k, ok := Get(key); ok {
		for _, alias := range k.Aliases {
			if v, ok := src.Lookup(alias); ok && strings.TrimSpace(v) != "" {
				return v, true
			}
		}
	}
	return "", false
}

// Has reports whether the key (or an old name) is set to something non-empty.
func Has(src Source, key string) bool {
	_, ok := lookup(src, key)
	return ok
}

// String returns the value with spaces trimmed; def when not set.
func String(src Source, key, def string) string {
	if v, ok := lookup(src, key); ok {
		return strings.TrimSpace(v)
	}
	return def
}

// Raw returns the value as is, without trimming spaces (passwords); "" when not set.
func Raw(src Source, key string) string {
	v, _ := lookup(src, key)
	return v
}

// Duration parses with time.ParseDuration ("750ms", "5m"); garbage is an error with the key name.
func Duration(src Source, key string, def time.Duration) (time.Duration, error) {
	v, ok := lookup(src, key)
	if !ok {
		return def, nil
	}
	v = strings.TrimSpace(v)
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s=%q: %w", key, v, err)
	}
	return d, nil
}

// Int parses an integer; garbage is an error with the key name.
func Int(src Source, key string, def int) (int, error) {
	v, ok := lookup(src, key)
	if !ok {
		return def, nil
	}
	v = strings.TrimSpace(v)
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s=%q: %w", key, v, err)
	}
	return n, nil
}

// Float parses a decimal number; garbage is an error with the key name.
func Float(src Source, key string, def float64) (float64, error) {
	v, ok := lookup(src, key)
	if !ok {
		return def, nil
	}
	v = strings.TrimSpace(v)
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("%s=%q: %w", key, v, err)
	}
	return f, nil
}

// Bool parses with strconv.ParseBool (1/true/0/false…); garbage is an error with the key name.
func Bool(src Source, key string, def bool) (bool, error) {
	v, ok := lookup(src, key)
	if !ok {
		return def, nil
	}
	v = strings.TrimSpace(v)
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%q: %w", key, v, err)
	}
	return b, nil
}
