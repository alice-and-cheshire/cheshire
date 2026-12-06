package mcpserver

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/golden"
	"github.com/alice-and-cheshire/cheshire/internal/mcpserver/mcptest"
)

// The tools of the built-in servers as the model sees them: name, description, hints and both
// schemas (arguments and result), read over MCP. This is the contract with the model: moving
// code (plan step 6) does not change them, and an intended edit shows up in the testdata diff
// after a rewrite (go test ./internal/mcpserver -run TestToolsGolden -update).
func TestToolsGolden(t *testing.T) {
	d := Deps{}
	type server struct {
		Name   string          `json:"name"`
		Server json.RawMessage `json:"server_info"`
		Tools  json.RawMessage `json:"tools"`
	}
	var got []server
	for _, b := range List() {
		s, err := New(b.Name, d)
		if err != nil {
			t.Fatal(err)
		}
		cs := mcptest.Connect(t, s)
		res, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		tools, err := json.Marshal(res.Tools)
		if err != nil {
			t.Fatal(err)
		}
		info, err := json.Marshal(cs.InitializeResult().ServerInfo)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, server{Name: b.Name, Server: info, Tools: tools})
	}
	out, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, '\n')
	golden.Check(t, filepath.Join("testdata", "tools.golden.json"), out)
}
