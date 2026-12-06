package music

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

// fakePulse — a real socket and FIFO, like pulseaudio's pipe-sink. Like the real one, it fails on
// someone else's pid file, and holds the FIFO's writing end while alive.
const fakePulse = `#!/bin/sh
conf=$3
case " $* " in
*--use-pid-file=no*) ;;
*) if [ -e "$XDG_RUNTIME_DIR/pulse/pid" ]; then
     echo "E: [pulseaudio] pid.c: Daemon already running." >&2
     exit 1
   fi ;;
esac
fifo=$(sed -n 's/.*file=\([^ ]*\).*/\1/p' "$conf")
sock=$(sed -n 's/.*socket=\([^ ]*\).*/\1/p' "$conf")
[ -e "$fifo" ] && { echo "E: fifo already exists" >&2; exit 1; }
mkfifo "$fifo" || exit 1
exec 3<>"$fifo"
: > "$sock"
[ -n "$PULSE_LIFETIME" ] && { sleep "$PULSE_LIFETIME"; exit 3; }
while :; do
  dd if=/dev/zero bs=3840 count=4 2>/dev/null >&3
  sleep 0.05
done
`

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func newSpawnSpotify(t *testing.T, st *fakeStations) *Spotify {
	t.Helper()
	// On a Mac kqueue does not work with FIFOs (golang/go#24164), and a non-blocking read fails at
	// once. The hub lives on linux, so check there (make test-linux).
	if runtime.GOOS != "linux" {
		t.Skip("a FIFO on the poller works only on linux")
	}
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "pulseaudio"), fakePulse)
	writeScript(t, filepath.Join(bin, "soloist"), "#!/bin/sh\nexec sleep 300\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s := newWithStations(nil, "key", st)
	s.dataDir = t.TempDir()
	// a short path: it is limited for unix sockets and FIFOs, and TempDir on a Mac is long
	root, err := os.MkdirTemp("", "chs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	s.runtimeRoot = root
	s.soloistPath = filepath.Join(bin, "soloist")
	return s
}

// A live case on 2026-11-02: the container restarted, and /tmp (emptyDir) kept the previous pulse's
// socket, FIFO and pid file. The new pulse failed, the wait for the socket passed on the stale file,
// opening the FIFO hung forever, and Spotify was silent for 3.5 days with not a word in the log. The
// bundle must come up over such garbage.
func TestSpawnSurvivesStaleRuntime(t *testing.T) {
	st := &recordingStation{}
	stations := &fakeStations{online: st}
	s := newSpawnSpotify(t, stations)

	rt := filepath.Join(s.runtimeRoot, testDevice)
	if err := os.MkdirAll(filepath.Join(rt, "xdg", "pulse"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt, "xdg", "pulse", "pid"), []byte("15\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt, "pulse.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(rt, "audio.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	spawned := make(chan struct{})
	go func() {
		defer close(spawned)
		s.spawn(ctx, &bundle{key: bundleKey{station: testDevice, account: musicaccounts.LegacyAccountID}, name: "Спальня", stop: func() {}})
	}()
	waitFor(t, "music on the station", func() bool { return len(st.frames()) > primeFrames })
	if n := st.plays(); n != 1 {
		t.Fatalf("PlayStream MEDIA: %d", n)
	}
	cancel()
	select {
	case <-spawned:
	case <-time.After(15 * time.Second):
		t.Fatal("the bundle did not stop after the cancel")
	}
}

// Pulse died: the bundle is taken apart at once and can be brought up again. Before, nobody learned
// of its death (and it stayed a zombie).
func TestSpawnEndsWhenPulseDies(t *testing.T) {
	s := newSpawnSpotify(t, &fakeStations{})
	t.Setenv("PULSE_LIFETIME", "1")

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.spawn(context.Background(), &bundle{key: bundleKey{station: testDevice, account: musicaccounts.LegacyAccountID}, name: "Спальня", stop: func() {}})
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the bundle hangs after pulse died")
	}
	s.mu.Lock()
	running := s.bundles[bundleKey{station: testDevice, account: musicaccounts.LegacyAccountID}] != nil
	s.mu.Unlock()
	if running {
		t.Fatal("the bundle is listed as alive")
	}
}

// The speaker is missing from Spotify Connect two checks in a row: the bundle restarts; present, it lives.
func TestWatchConnectRestartsMissingStation(t *testing.T) {
	api := &fakeAPI{devices: []spotify.Device{{Name: "Кабинет"}}}
	s := newTestSpotify(&fakeStations{}, api)
	s.connectPeriod = time.Millisecond

	restarted := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := bundleKey{station: testDevice, account: musicaccounts.LegacyAccountID}
	if err := os.MkdirAll(filepath.Join(s.bundleDir(key), "soloist"), 0o700); err != nil {
		t.Fatal(err) // a speaker paired before accounts: its Soloist directory already exists
	}
	go s.watchConnect(ctx, key, "Спальня", func() { restarted <- struct{}{} })
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the missing speaker was not restarted")
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	go s.watchConnect(ctx2, key, "Кабинет", func() { restarted <- struct{}{} })
	select {
	case <-restarted:
		t.Fatal("a visible speaker was restarted")
	case <-time.After(50 * time.Millisecond):
	}
	cancel2()
}
