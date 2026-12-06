package main

// hubconfig.go — checks of settings the hub does not read itself but hub.ConfigFrom must
// reject: providers (providers.go), built-in MCP servers and the registry of external ones (a
// file of the MCP branch, docs/architecture.md §5; tools.go builds the registry itself) and Home
// Assistant. A bad value stops the start with the key's name and rejects the settings edit in
// admin (checkHubConfig), like any other hub setting.

import (
	"errors"
	"fmt"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// hubChecks — checks for hub.ConfigFrom, in the order their errors appear in
// "bad hub configuration": the same as when the hub parsed integrations and HA itself.
var hubChecks = []func(settings.Source) error{checkProviders, checkIntegrations, checkHass}

// integrationKeys — switches of built-in servers and stdio from the UI (internal/settings/keys_integrations.go).
var integrationKeys = []string{"CHESHIRE_MCP_CALC", "CHESHIRE_MCP_UI_STDIO"}

// checkIntegrations — whether the switches of built-in tools and the registry of external MCP
// servers are valid.
func checkIntegrations(src settings.Source) error {
	var errs []error
	for _, key := range integrationKeys {
		_, err := settings.Bool(src, key, false)
		errs = append(errs, err)
	}
	if _, err := mcpreg.ParseList(settings.Raw(src, "CHESHIRE_MCP_SERVERS"), mcpreg.OriginEnv); err != nil {
		errs = append(errs, fmt.Errorf("CHESHIRE_MCP_SERVERS: %w", err))
	}
	return errors.Join(errs...)
}

// checkHass — a Home Assistant token without an address.
func checkHass(src settings.Source) error {
	if _, err := hass.ConfigFrom(src); err != nil {
		return fmt.Errorf("%s: required when %s is set", settings.HassURL, settings.HassToken)
	}
	return nil
}
