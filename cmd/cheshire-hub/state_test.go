package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/providers"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// The store reaches the providers page (writes and rereads) and the MCP registry: without it,
// saving there answered 409 and 503.
func TestStateFeedsProvidersAndMCP(t *testing.T) {
	t.Setenv("CHESHIRE_AUTH", "off")
	t.Setenv("STT_URL", "")
	t.Setenv("SPEACHES_URL", "")
	boot := bootIn(t, t.TempDir())
	ctx := context.Background()
	st, err := openState(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close(ctx) }()

	w, ok := st.Settings.(providers.SettingsWriter)
	if !ok {
		t.Fatal("the providers page cannot write settings")
	}
	r, ok := st.Settings.(providers.SettingsReader)
	if !ok {
		t.Fatal("the providers page cannot reread settings")
	}
	uctx := auth.WithUser(ctx, auth.User{ID: "u1", Role: auth.RoleAdmin})
	if err := w.SetSetting(uctx, "STT_URL", "http://stt.example.lan/v1"); err != nil {
		t.Fatal(err)
	}
	cur, err := r.CurrentSettings(ctx)
	if err != nil || settings.Raw(cur, "STT_URL") != "http://stt.example.lan/v1" {
		t.Fatalf("after the write: %q %v", settings.Raw(cur, "STT_URL"), err)
	}
	if settings.Raw(st.Settings, "STT_URL") != "" {
		t.Fatal("start settings changed without a restart")
	}
	if err := w.SetSetting(uctx, "STT_URL", ""); err != nil {
		t.Fatal(err)
	}
	if cur, _ = r.CurrentSettings(ctx); settings.Has(cur, "STT_URL") {
		t.Fatal("an empty value did not delete the entry")
	}

	if st.mcp == nil {
		t.Fatal("MCP registry without the store")
	}
	if err := st.mcp.PutMCPServer(ctx, mcpreg.Server{ID: "ext", Transport: mcpreg.TransportHTTP, URL: "http://mcp.example.lan/mcp", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	list, err := st.mcp.ListMCPServers(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "ext" {
		t.Fatalf("registry: %v %v", list, err)
	}
}

// A read-only data directory (a pod with readOnlyRootFilesystem and no volume): the error names
// CHESHIRE_DATA_DIR, not a bare EACCES.
func TestOpenStoreNamesReadOnlyDataDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory without permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	boot := bootIn(t, dir)
	_, err := openStore(context.Background(), quiet(), boot)
	if err == nil || !strings.Contains(err.Error(), "CHESHIRE_DATA_DIR="+dir+" is not writable") {
		t.Fatalf("error without a hint: %v", err)
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("the cause got lost: %v", err)
	}
}

// A bad emergency login key does not let the hub start silently with the password off.
func TestOpenStateRejectsBadPasswordLogin(t *testing.T) {
	t.Setenv("CHESHIRE_PASSWORD_LOGIN", "sometimes")
	boot := bootIn(t, t.TempDir())
	if _, err := openState(context.Background(), quiet(), boot); err == nil || !strings.Contains(err.Error(), "CHESHIRE_PASSWORD_LOGIN") {
		t.Fatalf("error without the key's name: %v", err)
	}
}
