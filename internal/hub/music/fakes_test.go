package music

import (
	"context"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

const testDevice = "TESTSTATION"

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeStations — a registry of one station; online — its session or nil, person — who speaks in the
// turn, people — the known people.
type fakeStations struct {
	mu     sync.Mutex
	online Station
	turn   string
	person string
	people map[string]string
}

func (f *fakeStations) List() []StationInfo {
	return []StationInfo{{DeviceID: testDevice, Name: "Спальня"}}
}

func (f *fakeStations) Online(deviceID string) Station {
	f.mu.Lock()
	defer f.mu.Unlock()
	if deviceID != testDevice || f.online == nil {
		return nil
	}
	return f.online
}

func (f *fakeStations) TurnDevice(context.Context) string { return f.turn }

func (f *fakeStations) TurnPerson(context.Context) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.person
}

func (f *fakeStations) Person(id string) (string, bool) {
	name, ok := f.people[id]
	return name, ok
}

func (f *fakeStations) speaker(id string) {
	f.mu.Lock()
	f.person = id
	f.mu.Unlock()
}

func (f *fakeStations) set(st Station) {
	f.mu.Lock()
	f.online = st
	f.mu.Unlock()
}

// recordingStation — a session that records everything; fail — the error of every write.
type recordingStation struct {
	mu     sync.Mutex
	msgs   []*stationv1.Downlink
	fail   error
	killed int
}

func (r *recordingStation) Send(dn *stationv1.Downlink) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.msgs = append(r.msgs, dn)
	return nil
}

func (r *recordingStation) Kill(error) {
	r.mu.Lock()
	r.killed++
	r.mu.Unlock()
}

func (r *recordingStation) plays() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, m := range r.msgs {
		if m.GetCommand().GetPlay() != nil {
			n++
		}
	}
	return n
}

func (r *recordingStation) frames() []*stationv1.AudioFrame {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*stationv1.AudioFrame
	for _, m := range r.msgs {
		if a := m.GetAudio(); a != nil {
			out = append(out, a)
		}
	}
	return out
}

// fakeAPI — the Web API: devices and the recorded actions.
type fakeAPI struct {
	mu       sync.Mutex
	devices  []spotify.Device
	actions  []string
	played   []spotify.PlayRequest
	liked    []string
	now      *spotify.NowPlaying
	failWith error
}

func (a *fakeAPI) Devices(context.Context) ([]spotify.Device, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.devices, a.failWith
}

func (a *fakeAPI) Play(_ context.Context, deviceID string, req spotify.PlayRequest) (spotify.Playing, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.played = append(a.played, req)
	a.actions = append(a.actions, "play:"+deviceID)
	return spotify.Playing{Title: "Сплин — Новые люди"}, nil
}

func (a *fakeAPI) Control(_ context.Context, action, deviceID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, action+":"+deviceID)
	return nil
}

func (a *fakeAPI) NowPlaying(context.Context) (*spotify.NowPlaying, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.now, nil
}

func (a *fakeAPI) Like(_ context.Context, uri string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.liked = append(a.liked, "+"+uri)
	return nil
}

func (a *fakeAPI) Unlike(_ context.Context, uri string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.liked = append(a.liked, "-"+uri)
	return nil
}

func (a *fakeAPI) Me(context.Context) (spotify.Profile, error) {
	return spotify.Profile{ID: "me", DisplayName: "Я"}, a.failWith
}

func (a *fakeAPI) did() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.actions...)
}

// memAccounts — musicaccounts.AccountStore in memory.
type memAccounts struct {
	mu   sync.Mutex
	list []musicaccounts.Account
	fail error
}

func (m *memAccounts) LoadAccounts() ([]musicaccounts.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]musicaccounts.Account(nil), m.list...), nil
}

func (m *memAccounts) SaveAccounts(list []musicaccounts.Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.list = append([]musicaccounts.Account(nil), list...)
	return nil
}

const defaultAccount = "acc-default"

// testRoot — the directories of newTestSpotify managers (pairing marks); removed after the tests.
var testRoot string

func TestMain(m *testing.M) {
	var err error
	if testRoot, err = os.MkdirTemp("", "cheshire-music"); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(testRoot)
	os.Exit(code)
}

// newWithStations — New with stations, as after Start, but without the loop.
func newWithStations(auth *Auth, apiKey string, st Stations) *Spotify {
	s := New(auth, apiKey, discardLog(), nil)
	s.stations = st
	return s
}

// newTestSpotify — a manager over fakes: one default account with Web API api; api nil means Spotify
// is not linked.
func newTestSpotify(st *fakeStations, api *fakeAPI) *Spotify {
	s := newWithStations(nil, "", st)
	var list []musicaccounts.Account
	if api != nil {
		list = []musicaccounts.Account{{ID: defaultAccount, Default: true, RefreshToken: "tok", DisplayName: "Общий"}}
	}
	s.accounts, _ = NewAccounts(&memAccounts{list: list}, func(string, func(string)) WebAPI { return api })
	if api != nil {
		s.webAPI = func(string) WebAPI { return api }
	}
	dir, err := os.MkdirTemp(testRoot, "spot")
	if err != nil {
		panic(err)
	}
	s.dataDir = dir
	return s
}

// multiSpotify — two accounts: the default (def) and person p-tasya's personal account (tasya), each
// with its own Web API.
func multiSpotify(t *testing.T, st *fakeStations, def, tasya *fakeAPI) *Spotify {
	t.Helper()
	s := newWithStations(nil, "", st)
	s.dataDir = t.TempDir()
	s.devicePoll = time.Millisecond
	store := &memAccounts{list: []musicaccounts.Account{
		{ID: defaultAccount, Default: true, RefreshToken: "tok-def", DisplayName: "Общий", CreatedAt: time.Unix(1, 0)},
		{ID: "acc-tasya", PersonID: "p-tasya", RefreshToken: "tok-tasya", DisplayName: "Тася", DeviceName: "Cheshire · Тася", CreatedAt: time.Unix(2, 0)},
	}}
	apis := map[string]*fakeAPI{defaultAccount: def, "acc-tasya": tasya}
	s.accounts, _ = NewAccounts(store, func(string, func(string)) WebAPI { return nil })
	s.webAPI = func(id string) WebAPI {
		if a := apis[id]; a != nil {
			return a
		}
		return nil
	}
	if st.people == nil {
		st.people = map[string]string{"p-tasya": "Тася", "p-fedya": "Федя"}
	}
	return s
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting: %s", what)
}
