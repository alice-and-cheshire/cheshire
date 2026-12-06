package mcpreg

import (
	"context"
	"slices"
	"sync"
)

// MemStore is a Store in memory, for tests and for a hub without storage in UI tests. The order
// is the order of the first save, like position in the storage.
type MemStore struct {
	mu   sync.Mutex
	list []Server
}

func (m *MemStore) ListMCPServers(context.Context) ([]Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Server, len(m.list))
	for i, s := range m.list {
		out[i] = s.Clone()
		out[i].Origin = OriginStore
	}
	return out, nil
}

func (m *MemStore) PutMCPServer(_ context.Context, s Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s = s.Clone()
	s.Origin = ""
	if i := slices.IndexFunc(m.list, func(x Server) bool { return x.ID == s.ID }); i >= 0 {
		m.list[i] = s
		return nil
	}
	m.list = append(m.list, s)
	return nil
}

func (m *MemStore) DeleteMCPServer(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.list, func(x Server) bool { return x.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	m.list = slices.Delete(m.list, i, i+1)
	return nil
}

// MemToolSwitches is ToolSwitches in memory for tests.
type MemToolSwitches struct {
	mu  sync.Mutex
	off map[string][]string
}

func (m *MemToolSwitches) MCPToolsOff(context.Context) (map[string][]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]string, len(m.off))
	for id, list := range m.off {
		out[id] = slices.Clone(list)
	}
	return out, nil
}

func (m *MemToolSwitches) SetMCPToolsOff(_ context.Context, id string, tools []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.off == nil {
		m.off = map[string][]string{}
	}
	if len(tools) == 0 {
		delete(m.off, id)
		return nil
	}
	m.off[id] = slices.Clone(tools)
	return nil
}
