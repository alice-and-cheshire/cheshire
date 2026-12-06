package main

import (
	"path/filepath"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/identity"
	"github.com/alice-and-cheshire/cheshire/internal/station/input"

	"google.golang.org/protobuf/types/known/durationpb"
)

func codeMsg(code string, voice []byte) *stationv1.PairingCode {
	pc := &stationv1.PairingCode{Code: code, ValidFor: durationpb.New(10 * time.Minute), Voice: voice}
	if voice != nil {
		pc.VoiceFormat = &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: 24000, Channels: 1}
	}
	return pc
}

// The code is on the clock as scrolling text for its whole lifetime; the voice plays once per code, the action button
// repeats it instead of starting a turn; the token goes to the file, the code leaves the clock.
func TestPairingOnStation(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	d.tokenFile = filepath.Join(t.TempDir(), "identity", "token")

	d.PairingCode(codeMsg("123456", nil))
	show := d.clock.Showing()
	if show.GetText() != "123-456" || !show.GetScroll() || show.GetDurationMs() != 600_000 {
		t.Fatalf("on the clock: %v", show)
	}
	if len(aud.plays) != 0 || d.repeatPairingCode() {
		t.Fatal("no voice yet, but it plays")
	}
	voice := make([]byte, 2*2400) // 100 ms
	d.PairingCode(codeMsg("123456", voice))
	d.PairingCode(codeMsg("123456", nil)) // the hub's pulse
	d.PairingCode(codeMsg("123456", voice))
	if len(aud.plays) != 1 || aud.plays[0].GetFormat().GetSampleRate() != 24000 || aud.plays[0].GetChannel() != stationv1.Channel_CHANNEL_ALERT {
		t.Fatalf("voice of the code: %v", aud.plays)
	}
	if aud.frames != 1 || !aud.lastEnded {
		t.Fatalf("frames of 500 ms: %d, last %v", aud.frames, aud.lastEnded)
	}
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress})
	if len(aud.plays) != 2 || len(aud.listens) != 0 {
		t.Fatalf("button: %d sounds, %d turns", len(aud.plays), len(aud.listens))
	}
	// A new code (the old one expired): the voice plays once again when it arrives.
	d.PairingCode(codeMsg("654321", nil))
	d.PairingCode(codeMsg("654321", voice))
	if len(aud.plays) != 3 || d.clock.Showing().GetText() != "654-321" {
		t.Fatalf("new code: %d sounds, %v", len(aud.plays), d.clock.Showing())
	}

	if err := d.NewToken(&stationv1.StationToken{Token: "issued-token", StationName: "Kitchen"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := identity.Load(d.tokenFile); got != "issued-token" {
		t.Fatalf("in the file %q", got)
	}
	if d.clock.Showing().GetText() != "" || d.repeatPairingCode() {
		t.Fatal("the code stayed after pairing")
	}
	d.onButton(input.Press{Button: input.ButtonAction, Gesture: input.GesturePress})
	if len(aud.listens) != 1 {
		t.Fatal("after pairing the action button does not open a turn")
	}
}

// Welcome removes the code (the hub let the speaker in some other way), and without a file the token is written nowhere.
func TestPairingEndsOnWelcome(t *testing.T) {
	d, _ := testDaemon(t)
	d.PairingCode(codeMsg("111222", []byte{1, 0}))
	d.Welcome(&stationv1.Welcome{StationName: "Kitchen"})
	if d.clock.Showing().GetText() != "" {
		t.Fatal("code on the clock after Welcome")
	}
	if err := d.NewToken(&stationv1.StationToken{Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if pairingText("12") != "12" || pcmFromBytes([]byte{1}) != nil {
		t.Fatal("short inputs")
	}
	if got := pcmFromBytes([]byte{0xFE, 0xFF, 0x01, 0x00, 0x09}); len(got) != 2 || got[0] != -2 || got[1] != 1 {
		t.Fatalf("%v", got)
	}
}

// A long voice of the code (the hub's ceiling is 20 s) goes to audiod in frames that fit into its
// non-blocking queue (256 messages), and ends with a Last frame.
func TestPairingLongVoiceFitsQueue(t *testing.T) {
	d, _, aud := testDaemonAudio(t)
	d.PairingCode(codeMsg("123456", make([]byte, 20*24000*2)))
	if len(aud.plays) != 1 || aud.frames != 40 || !aud.lastEnded {
		t.Fatalf("%d sounds, %d frames, last %v", len(aud.plays), aud.frames, aud.lastEnded)
	}
}
