package settings

// keys_integrations.go: built-in MCP servers and the registry of external ones
// (docs/architecture.md §5). Weather, currency rates, to-do lists, transport, events and jokes are
// external servers (docs/mcp.md): their old keys are in retired.go.

func init() {
	Register(
		Key{Name: "CHESHIRE_MCP_CALC", Group: GroupIntegrations, Type: TypeBool, Default: "true",
			Doc: "Built-in calculator MCP server (arithmetic, units, time until)."},
		// Both are environment only: a stdio record is a command on the hub's machine, and a UI
		// administrator must not get a shell on it.
		Key{Name: "CHESHIRE_MCP_SERVERS", Group: GroupIntegrations, Type: TypeText, Secret: true, EnvOnly: true,
			Doc: "JSON array of external MCP server registrations (docs/mcp.md); environment only, read-only in the UI."},
		Key{Name: "CHESHIRE_MCP_UI_STDIO", Group: GroupIntegrations, Type: TypeBool, Default: "false", EnvOnly: true,
			Doc: "Allow adding stdio MCP servers (commands the hub runs on its own machine) in the web UI; environment only."},
	)
}
