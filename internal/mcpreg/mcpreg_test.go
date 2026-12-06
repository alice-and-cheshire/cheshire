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
