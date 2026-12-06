// bundles.go — which soloist/pulse bundles live and whose music is on a station (docs/spotify.md,
// "Several accounts").
//
// Soloist logs in to Spotify with exactly one account: the data-dir keeps it, and there is one
// session there ("expected at most 1 stored" in the binary itself), and the account can be changed
// only by a Zeroconf login from a phone on the home network. The Web API moves music only to the
// devices of its own account. Hence:
//
//   - the default account has a bundle per online station, the device is named after the station,
//     and it lives always (as it was with one account);
//   - any other account has one personal bundle «Cheshire · Имя»: it comes up on request, plays into
//     the station where it was asked for (routes), and goes down after personalIdle of silence. It is
//     paired from the phone once, not per station; at most maxPersonal live at the same time.
//
// One station, one music: the station's owner (owners) is the account whose pump sends sound into
// it. A new voice request takes the station at once (claimForPlay, the previous owner is paused),
// and another account's pump takes it only once the owner has gone quiet (a phone casting to the speaker).
package music

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

const (
	// personalIdle — a personal bundle silent this long is shut down: Soloist weighs as much as a desktop client.
	personalIdle = 20 * time.Minute
	// maxPersonal — personal bundles at the same time; beyond that the oldest quiet one is shut down.
	maxPersonal = 3
	// pairWindow — how long a personal bundle waits for pairing from the phone after «Подключить колонки».
	pairWindow = 15 * time.Minute
	// deviceWait — how long a turn waits for a personal bundle that was brought up to log in to
	// Spotify (a session from the data-dir, usually a few seconds).
	deviceWait = 20 * time.Second
	// ownerBusy — the station's owner sent sound recently: another pump does not take it.
	ownerBusy = 2 * time.Second
	// ownerReserve — the station stays with whoever just asked for music while their bundle comes up
	// and Spotify switches the track.
	ownerReserve = 30 * time.Second
)

// bundleKey — a bundle: a station and the default account, or an account's personal bundle (station "").
type bundleKey struct {
	station string
	account string
}

func (k bundleKey) personal() bool { return k.station == "" }

// runtimeName — the directory in /tmp: for the previous account, as before accounts (the station name).
func (k bundleKey) runtimeName() string {
	switch {
	case k.personal():
		return "a-" + k.account
	case k.account == musicaccounts.LegacyAccountID:
		return k.station
	}
	return k.station + "-" + k.account
}

// bundle — a live (or starting) bundle.
type bundle struct {
	key       bundleKey
	name      string // the Connect device name
	stop      context.CancelFunc
	started   time.Time
	pairUntil time.Time
}

// owner — whose music is on the station.
type owner struct {
	account  string
	lastSent time.Time // the last frame into the station
	reserved time.Time // until then the station is theirs, even without sound
}

func (o *owner) busy(now time.Time) bool {
	return now.Before(o.reserved) || now.Sub(o.lastSent) < ownerBusy
}

// keyFor — the bundle the account plays on the station with.
func keyFor(station string, acc musicaccounts.Account) bundleKey {
	if acc.Default {
		return bundleKey{station: station, account: acc.ID}
	}
	return bundleKey{account: acc.ID}
}

// bundleDir — the bundle's directory on the PVC: Soloist's data-dir (its session) and the pairing
// mark. The previous account on a station keeps the previous directory: paired speakers stay paired.
func (s *Spotify) bundleDir(k bundleKey) string {
	switch {
	case k.personal():
		return filepath.Join(s.dataDir, "accounts", k.account)
	case k.account == musicaccounts.LegacyAccountID:
		return filepath.Join(s.dataDir, k.station)
	}
	return filepath.Join(s.dataDir, k.station, "accounts", k.account)
}

// paired — the bundle has been seen in its account at least once (the watchdog or pairing sets the
// mark). The previous account's directories were paired before marks existed: Soloist's directory
// itself is enough for them.
func (s *Spotify) paired(k bundleKey) bool {
	dir := s.bundleDir(k)
	if _, err := os.Stat(filepath.Join(dir, "paired")); err == nil {
		return true
	}
	if k.account == musicaccounts.LegacyAccountID && !k.personal() {
		_, err := os.Stat(filepath.Join(dir, "soloist"))
		return err == nil
	}
	return false
}

func (s *Spotify) markPaired(k bundleKey) {
	if s.paired(k) {
		return
	}
	dir := s.bundleDir(k)
	if err := os.MkdirAll(dir, 0o700); err == nil {
		err = os.WriteFile(filepath.Join(dir, "paired"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
		if err == nil {
			s.log.Info("spotify: device paired", "account", k.account, "station", k.station)
		}
	}
}

// ensureAll — the default account's bundles for online stations; the extra ones are shut down: the
// account was unlinked, stopped being or became the default, a personal bundle has been quiet long.
func (s *Spotify) ensureAll(ctx context.Context) {
	if s.apiKey == "" || s.accounts == nil {
		return // Soloist is not configured (SOLOIST_API_KEY)
	}
	now := time.Now()
	s.mu.Lock()
	var stop []*bundle
	for key, b := range s.bundles {
		acc, ok := s.accounts.Get(key.account)
		switch {
		case !ok, key.personal() == acc.Default:
			stop = append(stop, b)
		case key.personal() && s.idleLocked(b, now):
			stop = append(stop, b)
		}
	}
	for _, b := range stop {
		delete(s.bundles, b.key)
	}
	s.mu.Unlock()
	for _, b := range stop {
		s.log.Info("spotify: bundle stopped", "device", b.name, "account", b.key.account)
		b.stop()
	}
	def, ok := s.accounts.Default()
	if !ok || ctx.Err() != nil {
		return
	}
	for _, st := range s.stations.List() {
		if s.stations.Online(st.DeviceID) != nil {
			s.startBundle(bundleKey{station: st.DeviceID, account: def.ID}, st.Name, time.Time{})
		}
	}
}

// idleLocked — a personal bundle is silent longer than personalIdle and is not waiting for pairing.
func (s *Spotify) idleLocked(b *bundle, now time.Time) bool {
	if now.Before(b.pairUntil) {
		return false
	}
	last := b.started
	if st := s.streams[b.key]; st != nil {
		if at := st.lastAudio.Load(); at > 0 && time.Unix(0, at).After(last) {
			last = time.Unix(0, at)
		}
	}
	return now.Sub(last) > personalIdle
}

// startBundle — brings a bundle up if it is not there; pairUntil extends the wait for pairing. nil
// means the loop has not started yet, or there are already maxPersonal personal bundles and all are playing.
func (s *Spotify) startBundle(key bundleKey, name string, pairUntil time.Time) *bundle {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.bundles[key]; b != nil {
		if pairUntil.After(b.pairUntil) {
			b.pairUntil = pairUntil
		}
		return b
	}
	if s.ctx == nil || s.ctx.Err() != nil || s.apiKey == "" {
		return nil
	}
	now := time.Now()
	if key.personal() && !s.makeRoomLocked(now) {
		return nil
	}
	bctx, cancel := context.WithCancel(s.ctx)
	b := &bundle{key: key, name: name, stop: cancel, started: now, pairUntil: pairUntil}
	s.bundles[key] = b
	go s.spawn(bctx, b)
	return b
}

// makeRoomLocked — room for one more personal bundle: at maxPersonal the oldest quiet one is shut
// down. If all are playing, there is no room.
func (s *Spotify) makeRoomLocked(now time.Time) bool {
	var personal []*bundle
	for _, b := range s.bundles {
		if b.key.personal() {
			personal = append(personal, b)
		}
	}
	if len(personal) < maxPersonal {
		return true
	}
	lastAudio := func(b *bundle) time.Time {
		if st := s.streams[b.key]; st != nil && st.lastAudio.Load() > 0 {
			return time.Unix(0, st.lastAudio.Load())
		}
		return b.started
	}
	var victim *bundle
	for _, b := range personal {
		if now.Before(b.pairUntil) || now.Sub(lastAudio(b)) < ownerBusy*5 {
			continue
		}
		if victim == nil || lastAudio(b).Before(lastAudio(victim)) {
			victim = b
		}
	}
	if victim == nil {
		return false
	}
	delete(s.bundles, victim.key)
	s.log.Info("spotify: personal bundle stopped to make room", "device", victim.name)
	victim.stop()
	return true
}

// route — the station of the account's personal bundle; "" — nowhere.
func (s *Spotify) route(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routes[account]
}

func (s *Spotify) setRoute(account, station string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if station == "" {
		delete(s.routes, account)
		return
	}
	s.routes[account] = station
}

// claim — the account's pump wants to sound in the station: allowed if the station is its own,
// nobody's, or its owner has gone quiet. If allowed, the frame counts for the owner.
func (s *Spotify) claim(station, account string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.owners[station]
	if o != nil && o.account != account && o.busy(now) {
		return false
	}
	if o == nil || o.account != account {
		o = &owner{account: account}
		s.owners[station] = o
	}
	o.lastSent = now
	return true
}

// claimForPlay — a voice request: the station goes to the account at once. The previous owner, if
// it is a different one, is returned: it gets paused.
func (s *Spotify) claimForPlay(station, account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := ""
	if o := s.owners[station]; o != nil && o.account != account {
		prev = o.account
	}
	s.owners[station] = &owner{account: account, reserved: time.Now().Add(ownerReserve)}
	return prev
}

// ownerOf — whose music is on the station ("" — nobody's or the account is gone).
func (s *Spotify) ownerOf(station string) string {
	s.mu.Lock()
	o := s.owners[station]
	s.mu.Unlock()
	if o == nil {
		return ""
	}
	if _, ok := s.accounts.Get(o.account); !ok {
		return ""
	}
	return o.account
}

// bundleName — the bundle's Connect device name.
func (s *Spotify) bundleName(k bundleKey) string {
	if !k.personal() {
		return s.DeviceName(k.station)
	}
	if acc, ok := s.accounts.Get(k.account); ok && acc.DeviceName != "" {
		return acc.DeviceName
	}
	return ""
}

// errNoSoloist — there is nothing to bring a personal bundle up with. Russian: the model and the UI read it.
var errNoSoloist = errors.New("Soloist не настроен: нужен SOLOIST_API_KEY")

// errBusy — maxPersonal personal bundles, all playing. Russian: the model reads it.
var errBusy = errors.New("сейчас музыка уже играет с нескольких личных аккаунтов: остановите одну и попросите снова")

// prepare — the Connect device account acc will play on in station station. It routes the personal
// bundle into the station and, if it is not up, brings it up and waits until it logs in to Spotify.
func (s *Spotify) prepare(ctx context.Context, station string, acc musicaccounts.Account) (WebAPI, string, error) {
	api := s.api(acc.ID)
	if api == nil {
		return nil, "", errNotLinked
	}
	key := keyFor(station, acc)
	if !key.personal() {
		id, err := s.findDevice(ctx, api, key)
		return api, id, err
	}
	name, err := s.accounts.ensureDeviceName(acc.ID)
	if err != nil {
		return nil, "", err
	}
	s.setRoute(acc.ID, station)
	if s.startBundle(key, name, time.Time{}) == nil {
		s.mu.Lock()
		looping := s.ctx != nil
		s.mu.Unlock()
		switch {
		case looping && s.apiKey == "":
			return nil, "", errNoSoloist
		case looping:
			return nil, "", errBusy
		}
		// without a loop (tests) someone else brings the bundle up: look for the device as is
	}
	id, err := s.waitDevice(ctx, api, key)
	return api, id, err
}

// waitDevice — the bundle's device appeared in the account (a fresh bundle logs in within a few seconds).
func (s *Spotify) waitDevice(ctx context.Context, api WebAPI, key bundleKey) (string, error) {
	deadline := time.Now().Add(deviceWait)
	for {
		id, err := s.findDevice(ctx, api, key)
		if err == nil {
			s.markPaired(key)
			return id, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(s.devicePoll):
		}
	}
}

// yieldStation — another account took the station: the previous one is paused on its device
// (otherwise Spotify would think it is playing), and its personal bundle no longer plays anywhere.
func (s *Spotify) yieldStation(ctx context.Context, station, account string) {
	acc, ok := s.accounts.Get(account)
	if !ok {
		return
	}
	key := keyFor(station, acc)
	if key.personal() {
		if s.route(account) != station {
			return // its personal bundle already plays in another station
		}
		s.setRoute(account, "")
	}
	api := s.api(account)
	if api == nil {
		return
	}
	id, err := s.findDevice(ctx, api, key)
	if err == nil {
		err = api.Control(ctx, "pause", id)
	}
	if err != nil {
		s.log.Warn("spotify: previous account not paused", "station", s.DeviceName(station), "account", account, "err", err)
	}
}

// Pairing — what to show the person pairing the account's personal device.
type Pairing struct {
	Device string
	Until  time.Time
}

// Pair — brings the account's personal bundle up for pairWindow so that it can be chosen in the
// Spotify app on a phone on the home network: Soloist logs in to this account and remembers it. A
// separate watchdog sets the pairing mark as soon as the device appears in the account. Errors are
// Russian: the UI shows them verbatim.
func (s *Spotify) Pair(accountID string) (Pairing, error) {
	acc, ok := s.accounts.Get(accountID)
	if !ok {
		return Pairing{}, errNoAccount
	}
	if acc.Default {
		return Pairing{}, errors.New("аккаунт по умолчанию играет через устройства станций: выберите в Spotify станцию по имени")
	}
	if s.apiKey == "" {
		return Pairing{}, errNoSoloist
	}
	name, err := s.accounts.ensureDeviceName(accountID)
	if err != nil {
		return Pairing{}, err
	}
	until := time.Now().Add(pairWindow)
	key := bundleKey{account: accountID}
	b := s.startBundle(key, name, until)
	if b == nil {
		return Pairing{}, errBusy
	}
	go s.watchPairing(key, name, until)
	return Pairing{Device: name, Until: until}, nil
}

// watchPairing — a frequent check during pairing: the person is waiting for an answer on the page.
func (s *Spotify) watchPairing(key bundleKey, name string, until time.Time) {
	for time.Now().Before(until) {
		time.Sleep(3 * time.Second)
		if s.paired(key) {
			return
		}
		api := s.api(key.account)
		if api == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
		devices, err := api.Devices(ctx)
		cancel()
		if err == nil && slices.ContainsFunc(devices, func(d spotify.Device) bool { return d.Name == name }) {
			s.markPaired(key)
			return
		}
	}
}

// accountNote — a note for the model on why it is not the speaker's account playing (Russian, like the prompt).
func accountNote(person musicaccounts.Account) string {
	return fmt.Sprintf("личный аккаунт Spotify «%s» ещё не подключён к колонкам (страница Spotify в хабе): играет аккаунт по умолчанию",
		strings.TrimSpace(person.Label()))
}
