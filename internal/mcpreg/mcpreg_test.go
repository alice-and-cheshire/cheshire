package mcpreg

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	for _, ok := range []Server{
		{ID: "weather", Transport: TransportBuiltin, Builtin: "weather"},
		{ID: "files", Transport: TransportStdio, Command: "/usr/bin/mcp-files", Args: []string{"--root", "/srv"}},
		{ID: "home-assistant", Transport: TransportHTTP, URL: "http://ha.example.lan:8123/api/mcp",
			SendTurnContext: true, SharePerson: true},
	} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%s: %v", ok.ID, err)
		}
	}
	for want, bad := range map[string]Server{
		"id must match":         {ID: "Weather", Transport: TransportBuiltin, Builtin: "weather"},
		"name is required":      {ID: "w", Transport: TransportBuiltin},
		"command is required":   {ID: "s", Transport: TransportStdio},
		"bad url":               {ID: "h", Transport: TransportHTTP, URL: "ftp://x"},
		"unknown transport":     {ID: "x", Transport: "sse"},
		"needs send_turn_conte": {ID: "p", Transport: TransportBuiltin, Builtin: "calc", SharePerson: true},
	} {
		if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", bad, err, want)
		}
	}
}

func TestArgDefaults(t *testing.T) {
	s := Server{ID: "open-meteo", Transport: TransportHTTP, URL: "http://open-meteo.example.lan:3000/mcp",
		ArgDefaults: map[string]map[string]any{"weather_forecast": {"wind_speed_unit": "ms"}}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"latitude": 52.5, "wind_speed_unit": nil}
	got := s.WithArgDefaults("weather_forecast", args).(map[string]any)
	if got["wind_speed_unit"] != "ms" || got["latitude"] != 52.5 || args["wind_speed_unit"] != nil {
		t.Fatalf("%v (in %v)", got, args)
	}
	if got := s.WithArgDefaults("weather_forecast", map[string]any{"wind_speed_unit": "kn"}).(map[string]any); got["wind_speed_unit"] != "kn" {
		t.Fatalf("explicit value overridden: %v", got)
	}
	if got := s.WithArgDefaults("weather_forecast", nil).(map[string]any); got["wind_speed_unit"] != "ms" {
		t.Fatalf("nil args: %v", got)
	}
	if got := s.WithArgDefaults("geocoding", map[string]any{"name": "x"}).(map[string]any); len(got) != 1 {
		t.Fatalf("other tool: %v", got)
	}
	if got := s.WithArgDefaults("weather_forecast", "raw"); got != "raw" {
		t.Fatalf("not an object: %v", got)
	}
	c := s.Clone()
	c.ArgDefaults["weather_forecast"]["wind_speed_unit"] = "kmh"
	if s.ArgDefaults["weather_forecast"]["wind_speed_unit"] != "ms" {
		t.Fatal("Clone shares ArgDefaults")
	}
	if s.Equal(c) {
		t.Fatal("a changed default must reconnect (Equal)")
	}

	for want, d := range map[string]map[string]map[string]any{
		"bad tool name":         {" ": {"a": 1}},
		"no arguments":          {"t": {}},
		"argument name must":    {"t": {"bad name": 1}},
		"null is not a default": {"t": {"a": nil}},
	} {
		bad := s
		bad.ArgDefaults = d
		if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", d, err, want)
		}
	}
}
