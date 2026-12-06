package music

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

func tasyaDevices() []spotify.Device {
	return []spotify.Device{{ID: "tasya-phone", Name: "iPhone"}, {ID: "dev-tasya", Name: "Cheshire · Тася"}}
}

// Whoever speaks, that account: their own if it is connected to the speakers; otherwise (not
// recognised, no own account, the personal device has never logged in) the default account, and the
// model learns why.
func TestSpeakerAccountSelection(t *testing.T) {
	st := &fakeStations{turn: testDevice}
	s := multiSpotify(t, st, &fakeAPI{}, &fakeAPI{})
	ctx := context.Background()
	for _, c := range []struct {
		person, want string
		note         bool
	}{
		{"", defaultAccount, false},
		{"p-fedya", defaultAccount, false},
		{"p-tasya", defaultAccount, true}, // Tasya's device is not paired yet
	} {
		st.speaker(c.person)
		acc, note, err := s.speakerAccount(ctx)
		if err != nil || acc.ID != c.want || (note != "") != c.note {
			t.Fatalf("%q: %s %q %v", c.person, acc.ID, note, err)
		}
	}
	s.markPaired(bundleKey{account: "acc-tasya"})
	st.speaker("p-tasya")
	if acc, note, _ := s.speakerAccount(ctx); acc.ID != "acc-tasya" || note != "" {
		t.Fatalf("Tasya after pairing: %s %q", acc.ID, note)
	}
	// Without a default account and without one's own: not linked.
	empty := newTestSpotify(&fakeStations{}, nil)
	if _, _, err := empty.speakerAccount(ctx); err == nil {
		t.Fatal("an account was picked with no accounts")
	}
}

// Two accounts on one station: Tasya takes the station from the shared music (which is paused), a
// stranger's voice controls what is playing, and a like goes to the speaker's library.
func TestToolsWithTwoAccounts(t *testing.T) {
	st := &fakeStations{turn: testDevice, online: &recordingStation{}}
	def := &fakeAPI{devices: soloistDevices()}
	tasya := &fakeAPI{devices: tasyaDevices()}
	s := multiSpotify(t, st, def, tasya)
	s.markPaired(bundleKey{account: "acc-tasya"})
	ctx := context.Background()

	// An unknown voice: the shared account on the station's device.
	if r := s.play(ctx, spotifyPlayArgs{Query: "Сплин"}); !r.Ok || r.Account != "Общий" {
		t.Fatalf("shared: %+v", r)
	}
	if got := def.did(); len(got) != 1 || got[0] != "play:dev-1" {
		t.Fatalf("shared: %v", got)
	}

	// Tasya: her account on her personal device; the shared one is paused.
	st.speaker("p-tasya")
	if r := s.play(ctx, spotifyPlayArgs{Query: "Земфира"}); !r.Ok || r.Account != "Тася" || r.Station != "Спальня" {
		t.Fatalf("Tasya: %+v", r)
	}
	if got := tasya.did(); len(got) != 1 || got[0] != "play:dev-tasya" {
		t.Fatalf("Tasya: %v", got)
	}
	if got := def.did(); len(got) != 2 || got[1] != "pause:dev-1" {
		t.Fatalf("the shared one was not paused: %v", got)
	}
	if s.ownerOf(testDevice) != "acc-tasya" || s.route("acc-tasya") != testDevice {
		t.Fatal("the station did not go to Tasya")
	}

	// Fedya without an account: "next" applies to Tasya's music, "what is playing" is her track.
	st.speaker("p-fedya")
	if r := s.controlTool(ctx, spotifyControlArgs{Action: "next"}); !r.Ok {
		t.Fatalf("next: %+v", r)
	}
	if got := tasya.did(); got[len(got)-1] != "next:dev-tasya" {
		t.Fatalf("next went to the wrong place: %v", got)
	}
	tasya.now = &spotify.NowPlaying{IsPlaying: true}
	tasya.now.Item.Name, tasya.now.Item.URI = "Хочешь?", "spotify:track:z"
	if r := s.now(ctx); r.Account != "Тася" || !strings.Contains(r.Playing, "Хочешь?") {
		t.Fatalf("what is playing: %+v", r)
	}
	// Fedya's like (he has no account) goes to the music's account.
	if r := s.controlTool(ctx, spotifyControlArgs{Action: "like"}); !r.Ok || len(tasya.liked) != 1 {
		t.Fatalf("like: %+v %v", r, tasya.liked)
	}

	// The shared account again; Tasya likes its track into her own library.
	st.speaker("")
	if r := s.play(ctx, spotifyPlayArgs{}); !r.Ok {
		t.Fatal(r)
	}
	if s.route("acc-tasya") != "" {
		t.Fatal("Tasya's personal bundle still plays into the station")
	}
	if got := tasya.did(); got[len(got)-1] != "pause:dev-tasya" {
		t.Fatalf("Tasya was not paused: %v", got)
	}
	def.now = &spotify.NowPlaying{IsPlaying: true}
	def.now.Item.Name, def.now.Item.URI = "Романс", "spotify:track:r"
	st.speaker("p-tasya")
	if r := s.controlTool(ctx, spotifyControlArgs{Action: "like"}); !r.Ok || r.Track == "" {
		t.Fatalf("Tasya's like: %+v", r)
	}
	if tasya.liked[len(tasya.liked)-1] != "+spotify:track:r" || len(def.liked) != 0 {
		t.Fatalf("the like went to the wrong place: Tasya %v, shared %v", tasya.liked, def.liked)
	}
	// The station's remote does not know the voice: a like goes to the music's account (the shared one again).
	s.voiceCommand(testDevice, "like")
	if len(def.liked) != 1 {
		t.Fatalf("remote like: %v", def.liked)
	}
}

// The personal bundle has not logged in to the account yet: the turn waits for it rather than
// failing at once; if it does not come, an error naming the device.
func TestPlayWaitsForPersonalDevice(t *testing.T) {
	st := &fakeStations{turn: testDevice, online: &recordingStation{}}
	tasya := &fakeAPI{}
	s := multiSpotify(t, st, &fakeAPI{devices: soloistDevices()}, tasya)
	s.markPaired(bundleKey{account: "acc-tasya"})
	st.speaker("p-tasya")
	go func() {
		time.Sleep(20 * time.Millisecond)
		tasya.mu.Lock()
		tasya.devices = tasyaDevices()
		tasya.mu.Unlock()
	}()
	if r := s.play(context.Background(), spotifyPlayArgs{}); !r.Ok {
		t.Fatalf("did not wait: %+v", r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	tasya.mu.Lock()
	tasya.devices = nil
	tasya.mu.Unlock()
	if r := s.play(ctx, spotifyPlayArgs{}); r.Ok || !strings.Contains(r.Error, "Cheshire · Тася") {
		t.Fatalf("error without the device: %+v", r)
	}
}

// Another account's pump does not interrupt the one that is sounding, but takes the station once it
// has gone quiet (a phone casting to the speaker); a voice request holds the station while the
// bundle comes up.
func TestStationOwnership(t *testing.T) {
	s := newTestSpotify(&fakeStations{}, &fakeAPI{})
	t0 := time.Unix(1000, 0)
	if !s.claim("st", "a", t0) || s.claim("st", "b", t0.Add(time.Second)) {
		t.Fatal("a sounding station was interrupted")
	}
	if !s.claim("st", "b", t0.Add(ownerBusy+time.Second)) {
		t.Fatal("a station that went quiet cannot be taken")
	}
	if prev := s.claimForPlay("st", "c"); prev != "b" {
		t.Fatalf("previous owner %q", prev)
	}
	if s.claim("st", "b", time.Now()) {
		t.Fatal("a station that was just asked for went to a silent one")
	}
}

// The previous account's directories are those where Soloist was paired before accounts: a live hub
// after an update brings up the same sessions, without pairing the speakers again.
func TestBundleDirs(t *testing.T) {
	s := newTestSpotify(&fakeStations{}, nil)
	s.dataDir = "/data/spotify"
	for key, want := range map[bundleKey]string{
		{station: "ST1", account: musicaccounts.LegacyAccountID}: "/data/spotify/ST1",
		{station: "ST1", account: "abc"}:                         "/data/spotify/ST1/accounts/abc",
		{account: "abc"}:                                         "/data/spotify/accounts/abc",
	} {
		if got := s.bundleDir(key); got != want {
			t.Errorf("%+v: %s, want %s", key, got, want)
		}
	}
	if (bundleKey{station: "ST1", account: musicaccounts.LegacyAccountID}).runtimeName() != "ST1" {
		t.Fatal("the previous account's runtime moved")
	}
	// The previous Soloist directory already exists: the bundle counts as paired without a mark.
	s.dataDir = t.TempDir()
	legacy := bundleKey{station: "ST1", account: musicaccounts.LegacyAccountID}
	if s.paired(legacy) {
		t.Fatal("paired without a directory")
	}
	if err := os.MkdirAll(filepath.Join(s.dataDir, "ST1", "soloist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !s.paired(legacy) || s.paired(bundleKey{station: "ST1", account: "abc"}) {
		t.Fatal("pairing mark")
	}
}

// ensureAll shuts down bundles that are no longer needed: the account was unlinked, stopped being the
// default, a personal bundle has been quiet for long.
func TestEnsureAllStopsStaleBundles(t *testing.T) {
	st := &fakeStations{}
	s := multiSpotify(t, st, &fakeAPI{}, &fakeAPI{})
	s.apiKey = "key"
	stopped := map[string]bool{}
	add := func(key bundleKey, started time.Time) {
		s.bundles[key] = &bundle{key: key, name: key.station + key.account, started: started,
			stop: func() { stopped[key.station+"/"+key.account] = true }}
	}
	now := time.Now()
	add(bundleKey{station: testDevice, account: defaultAccount}, now)
	add(bundleKey{station: testDevice, account: "acc-tasya"}, now) // not the default: no station bundles
	add(bundleKey{account: "acc-tasya"}, now.Add(-personalIdle-time.Minute))
	add(bundleKey{account: "gone"}, now)
	add(bundleKey{account: defaultAccount}, now) // the default account has no personal one
	s.ensureAll(context.Background())
	want := []string{testDevice + "/acc-tasya", "/acc-tasya", "/gone", "/" + defaultAccount}
	if len(stopped) != len(want) {
		t.Fatalf("shut down %v", stopped)
	}
	for _, k := range want {
		if !stopped[k] {
			t.Fatalf("not shut down %s: %v", k, stopped)
		}
	}
	if s.bundles[bundleKey{station: testDevice, account: defaultAccount}] == nil {
		t.Fatal("a needed bundle was shut down")
	}
}
