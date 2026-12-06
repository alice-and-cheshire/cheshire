package mcpreg

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseList(t *testing.T) {
	list, err := ParseList(`[{"id":"files","transport":"stdio","command":"/usr/bin/mcp-files","enabled":true,
		"tool_prefix":"fs_"},{"id":"gh","transport":"http","url":"https://mcp.example.com/mcp",
		"headers":{"Authorization":"Bearer x"},"enabled":false}]`, OriginEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Origin != OriginEnv || list[0].ToolPrefix != "fs_" || list[1].Headers["Authorization"] != "Bearer x" {
		t.Fatalf("%+v", list)
	}
	if list, err := ParseList("  ", OriginEnv); err != nil || list != nil {
		t.Fatal("empty is no servers")
	}
	for want, raw := range map[string]string{
		"duplicate id":   `[{"id":"a","transport":"builtin","builtin":"calc"},{"id":"a","transport":"builtin","builtin":"calc"}]`,
		"unknown field":  `[{"id":"a","transport":"builtin","builtin":"calc","enable":true}]`,
		"bad url":        `[{"id":"a","transport":"http","url":"mcp.example.com"}]`,
		"tool_prefix":    `[{"id":"a","transport":"builtin","builtin":"calc","tool_prefix":"1x"}]`,
		"cannot unmarsh": `{"id":"a"}`,
	} {
		if _, err := ParseList(raw, OriginEnv); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestMerge(t *testing.T) {
	builtin := []Server{{ID: "weather", Origin: OriginBuiltin}, {ID: "calc", Origin: OriginBuiltin}}
	env := []Server{{ID: "calc", Origin: OriginEnv}, {ID: "files", Origin: OriginEnv}}
	store := []Server{{ID: "files", Origin: OriginStore}, {ID: "gh", Origin: OriginStore}}
	merged, shadowed := Merge(builtin, env, store)
	var ids []string
	for _, s := range merged {
		ids = append(ids, s.ID+":"+string(s.Origin))
	}
	if strings.Join(ids, ",") != "weather:builtin,calc:builtin,files:env,gh:store" {
		t.Fatalf("merged %v", ids)
	}
	if len(shadowed) != 2 || shadowed[0].Origin != OriginEnv || shadowed[1].Origin != OriginStore {
		t.Fatalf("shadowed %+v", shadowed)
	}
}

func TestKeepSecretsAndEqual(t *testing.T) {
	old := Server{ID: "gh", Transport: TransportHTTP, URL: "https://mcp.example.com", Headers: map[string]string{"Authorization": "Bearer old", "X-Team": "a"}}
	edited := Server{ID: "gh", Transport: TransportHTTP, URL: "https://mcp.example.com", Headers: map[string]string{"Authorization": "", "X-New": "n"}}
	got := edited.KeepSecrets(old)
	if got.Headers["Authorization"] != "Bearer old" || got.Headers["X-New"] != "n" || len(got.Headers) != 2 {
		t.Fatalf("headers %v", got.Headers)
	}
	if edited.Headers["Authorization"] != "" {
		t.Fatal("KeepSecrets changed its argument")
	}
	// Another address: the saved token does not go there.
	moved := edited.Clone()
	moved.URL = "https://attacker.example/mcp"
	if got := moved.KeepSecrets(old); got.Headers["Authorization"] != "" {
		t.Fatalf("token went to the new address: %v", got.Headers)
	}
	// env only for the same command with the same arguments.
	cmd := Server{ID: "x", Transport: TransportStdio, Command: "/usr/bin/tool", Args: []string{"serve"}, Env: map[string]string{"TOKEN": "secret"}}
	same := Server{ID: "x", Transport: TransportStdio, Command: "/usr/bin/tool", Args: []string{"serve"}, Env: map[string]string{"TOKEN": ""}}
	if got := same.KeepSecrets(cmd); got.Env["TOKEN"] != "secret" {
		t.Fatalf("same command: %v", got.Env)
	}
	for _, other := range []Server{
		{ID: "x", Transport: TransportStdio, Command: "/bin/sh", Args: []string{"serve"}, Env: map[string]string{"TOKEN": ""}},
		{ID: "x", Transport: TransportStdio, Command: "/usr/bin/tool", Args: []string{"-c", "env"}, Env: map[string]string{"TOKEN": ""}},
	} {
		if got := other.KeepSecrets(cmd); got.Env["TOKEN"] != "" {
			t.Fatalf("env went to another command: %+v", got)
		}
	}
	a := old.Clone()
	a.Title, a.Origin = "GitHub", OriginStore
	if !a.Equal(old) {
		t.Fatal("title and origin do not need a reconnect")
	}
	a.Headers["Authorization"] = "Bearer new"
	if a.Equal(old) || old.Headers["Authorization"] != "Bearer old" {
		t.Fatal("a new token needs a reconnect; Clone shares no map")
	}
}

func TestMemStore(t *testing.T) {
	ctx := context.Background()
	var m MemStore
	if err := m.PutMCPServer(ctx, Server{ID: "Bad"}); err == nil {
		t.Fatal("validated")
	}
	_ = m.PutMCPServer(ctx, Server{ID: "a", Transport: TransportBuiltin, Builtin: "calc"})
	_ = m.PutMCPServer(ctx, Server{ID: "b", Transport: TransportBuiltin, Builtin: "calc"})
	_ = m.PutMCPServer(ctx, Server{ID: "a", Transport: TransportBuiltin, Builtin: "weather"})
	list, _ := m.ListMCPServers(ctx)
	if len(list) != 2 || list[0].Builtin != "weather" || list[0].Origin != OriginStore {
		t.Fatalf("%+v", list)
	}
	if err := m.DeleteMCPServer(ctx, "zzz"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
