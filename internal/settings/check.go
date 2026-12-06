package settings

// check.go: does the value fit the key's type. A shared check for every page that writes to the
// storage (settings, providers, integrations) and for the move from the environment (import-env).

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxValueLen caps a value in the storage.
const MaxValueLen = 64 << 10

// Check reports whether the value v fits the key k. The error text leaves out the value: it may
// be a secret. The texts are shown verbatim in the web UI, so they stay Russian: "one of …",
// "a URL with a scheme and host is required", "not <type>", "value too long".
func Check(k Key, v string) error {
	var err error
	switch k.Type {
	case TypeInt:
		_, err = strconv.Atoi(strings.TrimSpace(v))
	case TypeFloat:
		_, err = strconv.ParseFloat(strings.TrimSpace(v), 64)
	case TypeBool:
		_, err = strconv.ParseBool(strings.TrimSpace(v))
	case TypeDuration:
		_, err = time.ParseDuration(strings.TrimSpace(v))
	case TypeEnum:
		if !slices.Contains(k.Options, strings.ToLower(strings.TrimSpace(v))) {
			return fmt.Errorf("%s: одно из %s", k.Name, strings.Join(k.Options, ", "))
		}
	case TypeURL:
		u, perr := url.Parse(strings.TrimSpace(v))
		if perr != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%s: нужен URL со схемой и хостом", k.Name)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: не %s", k.Name, k.Type)
	}
	if len(v) > MaxValueLen {
		return fmt.Errorf("%s: слишком длинное значение", k.Name)
	}
	return nil
}
