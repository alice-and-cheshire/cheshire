package music

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func logRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func newJSONLog(buf *bytes.Buffer, lvl slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: lvl}))
}

// Lines of a real Soloist from the hub's logs: the garbage collector must not be visible, a track
// change must; the same track only once.
func TestSoloistLogFilter(t *testing.T) {
	var buf bytes.Buffer
	log := newJSONLog(&buf, slog.LevelDebug)
	w := newProcLog(log, "soloist", newSoloistClassifier(log, "Спальня", nil))
	for _, l := range []string{
		"08:18:19.280 I [f:239                           ] ConcurrentCollector ran mark cycle for 13.586ms, total: 13.586ms.\x1b[0m",
		"08:18:28.321 I [f:81                            ] playing spotify:track:2YmCG6bWQO88azevWQI3WU \"Новые люди\" by \"Splean\" [0:40 / 3:44]\x1b[0m",
		"08:18:38.322 I [f:81                            ] playing spotify:track:2YmCG6bWQO88azevWQI3WU \"Новые люди\" by \"Splean\" [0:50 / 3:44]\x1b[0m",
		"08:18:43.245 I [f:2713                          ] Update! reason: periodic, flags: 0x00\x1b[0m",
		"08:18:44.000 W [f:1                             ] \x1b[33;1mCURL error: 42\x1b[0m",
		"08:18:45.000 W [f:1                             ] Audio underrun\x1b[0m",
		"08:18:46.000 E [f:1                             ] session lost\x1b[0m",
	} {
		_, _ = w.Write([]byte(l + "\n"))
	}
	recs := logRecords(t, &buf)
	var msgs []string
	for _, r := range recs {
		msgs = append(msgs, r["level"].(string)+":"+r["msg"].(string))
		if s, ok := r["line"].(string); ok && strings.Contains(s, "\x1b") {
			t.Errorf("ANSI in the log: %q", s)
		}
	}
	want := []string{"INFO:spotify: playing", "DEBUG:soloist", "WARN:soloist", "ERROR:soloist"}
	if strings.Join(msgs, " ") != strings.Join(want, " ") {
		t.Fatalf("records %v, want %v", msgs, want)
	}
}

// A piece of a line waits for the newline: from pulseaudio a line came split in the middle of a word.
func TestProcLogJoinsChunks(t *testing.T) {
	var buf bytes.Buffer
	w := newProcLog(newJSONLog(&buf, slog.LevelDebug), "pulseaudio", classifyPulse)
	_, _ = w.Write([]byte("E: [pulseaudio] pid.c: Daemon alre"))
	_, _ = w.Write([]byte("ady running.\nW: second\n"))
	recs := logRecords(t, &buf)
	if len(recs) != 2 || recs[0]["line"] != "E: [pulseaudio] pid.c: Daemon already running." || recs[0]["level"] != "ERROR" {
		t.Fatalf("records: %v", recs)
	}
	// exactly one msg key: before, the line landed as a second "msg" and broke JSON parsing
	if strings.Count(buf.String(), `"msg"`) != 2 {
		t.Fatalf("duplicate keys: %s", buf.String())
	}
}

func TestPulseStartupNoise(t *testing.T) {
	for _, line := range []string{
		"E: [pulseaudio] core-util.c: Failed to connect to system bus: No such file",
		"W: [pulseaudio] authkey.c: Failed to open cookie file '/tmp/x/cookie': No such file or directory",
		"W: [pulseaudio] main.c: Unable to contact D-Bus: org.freedesktop.DBus.Error.NotSupported",
	} {
		if lvl, _ := classifyPulse(line); lvl != slog.LevelDebug {
			t.Errorf("%q: level %v", line, lvl)
		}
	}
	if lvl, _ := classifyPulse("E: [pulseaudio] module.c: Failed to load module"); lvl != slog.LevelError {
		t.Fatalf("a real error: level %v", lvl)
	}
}
