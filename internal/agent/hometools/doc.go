// Package hometools holds the agent's Home Assistant tools that the hub registers itself:
// home_control (lights and sockets by entity_id from the prompt's device list) and device_alias
// (spoken device names in the HA registry). The device list they check entity_id against,
// and its refresh, come from hub callbacks (Known, Refresh). The agent core does not need them,
// so they live apart from it, like the station tools (internal/agent/stationtools).
package hometools
