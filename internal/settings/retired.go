package settings

// retired.go: keys the hub no longer reads as its own. They are not in the catalog (the UI does
// not show them), but an old deployment may still have them in the environment or the database.
// At startup the hub says the key was removed and what replaced it; a value from the database
// moves to the new key and is deleted (store/legacy), while one set in the environment stays as a
// fallback until it is renamed in the deployment.

import "sort"

// retiredKey says what replaces a key: the text for the log and the key the value moves to ("" for nowhere).
type retiredKey struct {
	instead string
	movedTo string
}

var retired = map[string]retiredKey{
	"SPOTIFY_AUTH_HOST": {
		instead: "set CHESHIRE_PUBLIC_URL to the same address (the Spotify callback is CHESHIRE_PUBLIC_URL + " +
			"/spotify/callback); SPOTIFY_AUTH_HOST is read only while CHESHIRE_PUBLIC_URL is empty",
		movedTo: "CHESHIRE_PUBLIC_URL",
	},
	// The built-in weather, currency rates, to-do lists, transport, events and jokes became
	// external MCP servers (docs/mcp.md): the hub no longer needs their switches and settings.
	"CHESHIRE_MCP_WEATHER":      {instead: externalServer("weather")},
	"CHESHIRE_MCP_CURRENCY":     {instead: externalServer("currency rates")},
	"CHESHIRE_MCP_ANEKDOT":      {instead: externalServer("anekdot (mcp-anekdot)")},
	"CHESHIRE_MCP_TODO":         {instead: "to-do lists come from Home Assistant's own MCP server (HassListAddItem, todo__get_items)"},
	"CHESHIRE_BERLIN_TRANSPORT": {instead: externalServer("Berlin transport (mcp-berlin-transport)")},
	"CHESHIRE_BERLIN_EVENTS":    {instead: externalServer("Berlin events (mcp-berlin-events)")},
	"BVG_STOPS":                 {instead: "configure the stops on the mcp-berlin-transport server"},
	"HOME_LAT":                  {instead: "configure home coordinates on the mcp-berlin-transport server"},
	"HOME_LON":                  {instead: "configure home coordinates on the mcp-berlin-transport server"},
	"WEATHER_LAT":               {instead: "the hub no longer answers weather itself; " + externalServer("weather")},
	"WEATHER_LON":               {instead: "the hub no longer answers weather itself; " + externalServer("weather")},
}

// externalServer says what to tell about a built-in server that became external.
func externalServer(what string) string {
	return "the built-in " + what + " server is gone; register an external MCP server instead (docs/mcp.md, Recommended external servers)"
}

// Retired returns the retired keys set in src: one message per key, sorted by name.
func Retired(src Source) []string {
	var out []string
	for key, r := range retired {
		if Has(src, key) {
			out = append(out, key+" is retired: "+r.instead)
		}
	}
	sort.Strings(out)
	return out
}

// RetiredKeys maps retired keys → the key their value moves to ("" for nowhere).
func RetiredKeys() map[string]string {
	out := make(map[string]string, len(retired))
	for key, r := range retired {
		out[key] = r.movedTo
	}
	return out
}
