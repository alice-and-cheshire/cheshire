package hass

import (
	"errors"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

func TestConfigFrom(t *testing.T) {
	for name, c := range map[string]struct {
		src  settings.Map
		want Config
		err  error
	}{
		"empty":         {settings.Map{}, Config{}, nil},
		"url only":      {settings.Map{"HASS_URL": "http://ha:8123"}, Config{URL: "http://ha:8123"}, nil},
		"both, trimmed": {settings.Map{"HASS_URL": " http://ha:8123/ ", "HASS_TOKEN": " tok "}, Config{URL: "http://ha:8123", Token: "tok"}, nil},
		"token only":    {settings.Map{"HASS_TOKEN": "tok"}, Config{Token: "tok"}, ErrNoURL},
		"blank token":   {settings.Map{"HASS_TOKEN": "  "}, Config{}, nil},
	} {
		got, err := ConfigFrom(c.src)
		if got != c.want || !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
			t.Errorf("%s: %+v, %v; want %+v, %v", name, got, err, c.want, c.err)
		}
	}
	if ErrNoURL.Error() != "HASS_URL is required when HASS_TOKEN is set" {
		t.Fatalf("error text: %q", ErrNoURL)
	}
}
