package mcpreg

// registry.go: the registry from three places (docs/architecture.md §5.5): the hub's built-in
// records, CHESHIRE_MCP_SERVERS from the environment and the records in the storage. The same id
// is one record, and the higher place wins: built-in, then environment, then storage.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ParseList parses a JSON array of records (CHESHIRE_MCP_SERVERS). Each is validated, and a
// repeated id is an error: a person writes the environment, and silently picking one of two
// records would confuse them.
func ParseList(raw string, origin Origin) ([]Server, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var list []Server
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("mcp servers: %w", err)
	}
	seen := map[string]bool{}
	var errs []error
	for i := range list {
		list[i].Origin = origin
		if err := list[i].Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[list[i].ID] {
			errs = append(errs, fmt.Errorf("mcp server %s: duplicate id", list[i].ID))
		}
		seen[list[i].ID] = true
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return list, nil
}

// Merge builds the registry in order of precedence: the lists go from highest to lowest, a lower
// record whose id is already taken is dropped into shadowed (the UI shows that it has no effect).
// The record order is the registry order: on a tool name clash the first server keeps the name.
func Merge(lists ...[]Server) (merged, shadowed []Server) {
	seen := map[string]bool{}
	for _, list := range lists {
		for _, s := range list {
			if seen[s.ID] {
				shadowed = append(shadowed, s)
				continue
			}
			seen[s.ID] = true
			merged = append(merged, s)
		}
	}
	return merged, shadowed
}

// Clone copies a record: its own maps and slices, so editing the copy does not touch the registry.
func (s Server) Clone() Server {
	s.Args = append([]string(nil), s.Args...)
	s.Tools = append([]string(nil), s.Tools...)
	s.PrivateTools = append([]string(nil), s.PrivateTools...)
	s.DisabledTools = append([]string(nil), s.DisabledTools...)
	s.Env = maps.Clone(s.Env)
	s.Headers = maps.Clone(s.Headers)
	if s.ArgDefaults != nil {
		d := make(map[string]map[string]any, len(s.ArgDefaults))
		for tool, args := range s.ArgDefaults {
			d[tool] = maps.Clone(args)
		}
		s.ArgDefaults = d
	}
	return s
}

// Equal reports the same record for connecting: a change of any field except Origin and Title
// needs a reconnect.
func (s Server) Equal(o Server) bool {
	s.Origin, o.Origin, s.Title, o.Title = "", "", "", ""
	a, errA := json.Marshal(s)
	b, errB := json.Marshal(o)
	return errA == nil && errB == nil && string(a) == string(b)
}

// KeepSecrets handles a record from the UI, where secrets were not shown: an empty header or
// environment variable value means "keep the previous one" (from old), if there was one. A
// missing key means the value was removed.
//
// The previous value stays only while it goes where it went before: headers to the same address
// (transport and URL), env to the same command (transport, command and arguments). Otherwise the
// empty value stays empty and the secret has to be entered again: a saved token does not go to
// a new address, just like a key on the providers page.
func (s Server) KeepSecrets(old Server) Server {
	keep := func(cur, prev map[string]string) {
		for k, v := range cur {
			if v == "" {
				if p, ok := prev[k]; ok {
					cur[k] = p
				}
			}
		}
	}
	s = s.Clone()
	if s.Transport == old.Transport && s.URL == old.URL {
		keep(s.Headers, old.Headers)
	}
	if s.Transport == old.Transport && s.Command == old.Command && slices.Equal(s.Args, old.Args) {
		keep(s.Env, old.Env)
	}
	return s
}
