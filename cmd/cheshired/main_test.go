package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/identity"
	"github.com/alice-and-cheshire/cheshire/internal/station/platform"
)

func TestResolveToken(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "identity", "token")
	if got, _ := resolveToken("argv", "", identity.Load); got != "argv" {
		t.Fatalf("no file in the settings: %q", got)
	}
	// No file: the token comes from argv, without it the token is empty (the station asks to be paired).
	if got, err := resolveToken("argv", file, identity.Load); got != "argv" || err != nil {
		t.Fatalf("no file: %q %v", got, err)
	}
	if got, err := resolveToken("", file, identity.Load); got != "" || err != nil {
		t.Fatalf("neither a file nor argv: %q %v", got, err)
	}
	// The token the hub wrote to the file wins over argv.
	if err := identity.Save(file, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if got, _ := resolveToken("argv", file, identity.Load); got != "s3cret" {
		t.Fatalf("from the file: %q", got)
	}
	if err := os.WriteFile(file, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := resolveToken("argv", file, identity.Load); got != "argv" {
		t.Fatalf("empty file: %q", got)
	}
	if _, err := resolveToken("argv", dir, identity.Load); err == nil {
		t.Fatal("an unreadable file was silently replaced by the token from argv")
	}
}

func TestCheckIdentity(t *testing.T) {
	if err := checkIdentity("https://hub.example.lan", "STATION-1"); err != nil {
		t.Fatal(err)
	}
	if err := checkIdentity("", "STATION-1"); err == nil || !strings.Contains(err.Error(), "CHESHIRE_HUB") {
		t.Fatalf("without a hub: %v", err)
	}
	if err := checkIdentity("https://hub.example.lan", ""); err == nil || !strings.Contains(err.Error(), "CHESHIRE_DEVICE") {
		t.Fatalf("without device: %v", err)
	}
}

func TestLoadLocation(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if loadLocation("", log) != nil || loadLocation("Nowhere/Never", log) != nil {
		t.Fatal("empty or broken zone")
	}
	if l := loadLocation("Europe/Berlin", log); l == nil || l.String() != "Europe/Berlin" {
		t.Fatalf("%v", l)
	}
}

// Hello: the platform and the clock come from the platform, the words from audiod once it has named them.
func TestHello(t *testing.T) {
	t.Setenv("CHESHIRE_PLATFORM", "")
	d, _ := testDaemon(t)
	p := sessionParams{deviceID: "M1", bootID: "b", plat: platform.Platform{Name: platform.Mini}}
	h := d.hello(p)
	if h.Platform != "yandexmini" || h.Capabilities.ClockDisplay || len(h.Capabilities.WakeWords) != 1 {
		t.Fatalf("before Ready: %v", h)
	}
	audioEvents{d}.Ready(&devicev1.Ready{WakeWords: []string{"alisa", "yasmina"}})
	if got := d.hello(p).Capabilities.WakeWords; len(got) != 2 || got[1] != "yasmina" {
		t.Fatalf("after Ready: %v", got)
	}
}

type fakeSup struct {
	supervising bool
	restarts    uint32
}

func (f *fakeSup) Supervising() bool { return f.supervising }
func (f *fakeSup) Restarts() uint32  { return f.restarts }

type fakeDisc uint32

func (f fakeDisc) Disconnects() uint32 { return uint32(f) }

func TestAudiodRestartsSource(t *testing.T) {
	if got := audiodRestarts(nil, fakeDisc(4))(); got != 4 {
		t.Fatalf("without a supervisor: %d", got)
	}
	if got := audiodRestarts(&fakeSup{supervising: true, restarts: 2}, fakeDisc(4))(); got != 2 {
		t.Fatalf("own audiod: %d", got)
	}
	if got := audiodRestarts(&fakeSup{restarts: 2}, fakeDisc(4))(); got != 4 {
		t.Fatalf("stepped aside: %d", got)
	}
}
