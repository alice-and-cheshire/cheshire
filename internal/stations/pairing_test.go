package stations

import (
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"
)

// pairingsAt returns a registry with a storage and pairing requests with a fake clock.
func pairingsAt(t *testing.T) (*Registry, *Pairings, *time.Time) {
	t.Helper()
	reg, err := NewRegistry("", &memStations{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := NewPairings(reg)
	p.now = func() time.Time { return now }
	return reg, p, &now
}

func applicant(id, peer string) Applicant {
	return Applicant{DeviceID: id, Model: "Board X", Platform: "cucumber", Firmware: "20261206-1", Peer: peer}
}

func granted(t *testing.T, tk *Ticket) Grant {
	t.Helper()
	select {
	case g, ok := <-tk.Granted():
		if !ok {
			t.Fatal("request dropped instead of approved")
		}
		return g
	default:
		t.Fatal("approval did not reach the stream")
	}
	return Grant{}
}

func TestPairingApprove(t *testing.T) {
	reg, p, _ := pairingsAt(t)
	tk, err := p.Request(applicant("NEW-1", "192.0.2.10"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{6}$`).MatchString(tk.Code) {
		t.Fatalf("code %q", tk.Code)
	}
	list := p.List()
	if len(list) != 1 || list[0].DeviceID != "NEW-1" || list[0].Known || list[0].Model != "Board X" || list[0].Peer != "192.0.2.10" {
		t.Fatalf("requests: %+v", list)
	}
	if err := p.Approve("NEW-1", tk.Code, "Кухня", "kitchen"); err != nil {
		t.Fatal(err)
	}
	g := granted(t, tk)
	if g.Name != "Кухня" || g.Room != "kitchen" || len(g.Token) < 16 {
		t.Fatalf("grant %+v", g)
	}
	if st := reg.Auth("NEW-1", g.Token); st == nil || st.Name != "Кухня" {
		t.Fatal("paired station is not let in with its token")
	}
	if len(p.List()) != 0 {
		t.Fatal("approved request stayed in the list")
	}
	if err := p.Approve("NEW-1", tk.Code, "", ""); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("repeated approval: %v", err)
	}
}

// A revoked token: the station stays in the registry, is not let in, and pairing issues it a new one.
func TestPairingRevokedStation(t *testing.T) {
	reg, p, _ := pairingsAt(t)
	old, err := reg.PutStation("OLD-1", "Спальня", "bedroom", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.RevokeStationToken("OLD-1"); err != nil {
		t.Fatal(err)
	}
	if reg.Get("OLD-1").HasToken() || reg.Auth("OLD-1", old) != nil || reg.Auth("OLD-1", "") != nil {
		t.Fatal("revoked token lets in")
	}
	if err := reg.RevokeStationToken("NOPE"); !errors.Is(err, ErrNoStation) {
		t.Fatal(err)
	}
	// The revocation survives rereading the registry from the storage.
	again, err := NewRegistry("", &memStations{list: reg.records()})
	if err != nil || again.Get("OLD-1") == nil || again.Get("OLD-1").HasToken() {
		t.Fatal("revocation not saved", err)
	}
	// RevokedHash is stored: 32 bytes in hex, like any hash, so a hub from before pairing (an image
	// rollback) reads the registry and does not let the station in. The empty hash of the first
	// builds with pairing is a revocation too.
	if rec := reg.records()[0]; rec.TokenHash != RevokedHash || len(rec.TokenHash) != 64 {
		t.Fatalf("revoked hash %q", rec.TokenHash)
	}
	if reg.Auth("OLD-1", "") != nil || reg.Auth("OLD-1", RevokedHash) != nil {
		t.Fatal("revoked token lets in")
	}
	legacy, err := NewRegistry("", &memStations{list: []Record{{DeviceID: "OLD-1", Name: "Спальня"}}})
	if err != nil || legacy.Get("OLD-1").HasToken() {
		t.Fatal("empty hash is not a revocation", err)
	}
	tk, err := p.Request(applicant("OLD-1", "192.0.2.11"))
	if err != nil {
		t.Fatal(err)
	}
	if list := p.List(); len(list) != 1 || !list[0].Known {
		t.Fatalf("known station: %+v", list)
	}
	if err := p.Approve("OLD-1", tk.Code, "Спальня", "bedroom"); err != nil {
		t.Fatal(err)
	}
	g := granted(t, tk)
	if reg.Auth("OLD-1", g.Token) == nil || len(reg.List()) != 1 {
		t.Fatal("new token does not let in, or the station is duplicated")
	}
}

// Wrong codes: five per request drop it, ten a minute per hub stop approvals.
func TestPairingBadCodes(t *testing.T) {
	_, p, now := pairingsAt(t)
	tk, err := p.Request(applicant("S1", "192.0.2.1"))
	if err != nil {
		t.Fatal(err)
	}
	wrong := fmt.Sprintf("%06d", (mustAtoi(tk.Code)+1)%1_000_000)
	for i := range codeAttempts {
		if err := p.Approve("S1", wrong, "", ""); !errors.Is(err, ErrBadCode) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if _, ok := <-tk.Granted(); ok {
		t.Fatal("dropped request got an approval")
	}
	if err := p.Approve("S1", tk.Code, "", ""); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("after dropping: %v", err)
	}
	// Five more wrong codes on another request, and approvals stop, even with the right code.
	if _, err := p.Request(applicant("S2", "192.0.2.2")); err != nil {
		t.Fatal(err)
	}
	for range badCodesPerMinute - codeAttempts {
		_ = p.Approve("S2", "nope", "", "")
	}
	tk3, _ := p.Request(applicant("S3", "192.0.2.3"))
	if err := p.Approve("S3", tk3.Code, "", ""); !errors.Is(err, ErrTooManyCodes) {
		t.Fatalf("wrong code limit: %v", err)
	}
	*now = now.Add(time.Minute)
	if err := p.Approve("S3", tk3.Code, "", ""); err != nil {
		t.Fatalf("a minute later: %v", err)
	}
}

func mustAtoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

// Request limits: peerCodes per address within PairingTTL, maxPending in total.
func TestPairingRateLimit(t *testing.T) {
	_, p, now := pairingsAt(t)
	var first *Ticket
	for i := range peerCodes {
		tk, err := p.Request(applicant(fmt.Sprintf("P%d", i), "198.51.100.7"))
		if err != nil {
			t.Fatal(i, err)
		}
		if i == 0 {
			first = tk
		}
	}
	if _, err := p.Request(applicant("P-extra", "198.51.100.7")); !errors.Is(err, ErrPairingBusy) {
		t.Fatalf("address over the limit: %v", err)
	}
	// A repeated request with the same device_id from the same address is over the limit too, and
	// the old request is left alone.
	if _, err := p.Request(applicant("P0", "198.51.100.7")); !errors.Is(err, ErrPairingBusy) {
		t.Fatalf("repeated request over the address limit: %v", err)
	}
	select {
	case <-first.Granted():
		t.Fatal("limit refusal released the old stream")
	default:
	}
	// A repeat from another address takes no extra room in maxPending.
	if _, err := p.Request(applicant("P0", "198.51.100.8")); err != nil {
		t.Fatalf("repeated request: %v", err)
	}
	for i := range maxPending - peerCodes {
		if _, err := p.Request(applicant(fmt.Sprintf("Q%d", i), fmt.Sprintf("203.0.113.%d", i))); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := p.Request(applicant("Q-extra", "203.0.113.200")); !errors.Is(err, ErrPairingBusy) {
		t.Fatalf("requests over maxPending: %v", err)
	}
	// Codes expire after PairingTTL: requests leave the list and the limits let go.
	*now = now.Add(PairingTTL)
	if n := len(p.List()); n != 0 {
		t.Fatalf("expired requests in the list: %d", n)
	}
	if _, err := p.Request(applicant("P-extra", "198.51.100.7")); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if err := p.Approve("P0", first.Code, "", ""); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("expired code: %v", err)
	}
}

// A repeated request with the same device_id (a reconnect, or a stranger who knows the device_id):
// a new code, the old stream released, the old code no longer matches, approval only by the new
// code and only to the new stream; Close of the old one does not touch the new request.
func TestPairingReconnect(t *testing.T) {
	_, p, _ := pairingsAt(t)
	first, err := p.Request(applicant("R1", "192.0.2.5"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Request(applicant("R1", "192.0.2.6"))
	if err != nil {
		t.Fatal(err)
	}
	if second.Code == first.Code {
		t.Fatal("repeated request got the code from the first station's clock")
	}
	if _, ok := <-first.Granted(); ok {
		t.Fatal("old stream not released")
	}
	first.Close()
	if list := p.List(); len(list) != 1 || list[0].Peer != "192.0.2.6" {
		t.Fatalf("request after Close of the old stream: %+v", list)
	}
	if err := p.Approve("R1", first.Code, "", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("old code after a repeated request: %v", err)
	}
	if err := p.Approve("R1", second.Code, "", ""); err != nil {
		t.Fatal(err)
	}
	granted(t, second)
	second.Close()
}

// Wrong codes per device_id accumulate across repeated requests: a repeat does not reset codeAttempts.
func TestPairingReconnectKeepsFails(t *testing.T) {
	_, p, _ := pairingsAt(t)
	for i := range codeAttempts {
		tk, err := p.Request(applicant("F1", fmt.Sprintf("192.0.2.%d", 20+i)))
		if err != nil {
			t.Fatal(err)
		}
		wrong := fmt.Sprintf("%06d", (mustAtoi(tk.Code)+1)%1_000_000)
		if err := p.Approve("F1", wrong, "", ""); !errors.Is(err, ErrBadCode) {
			t.Fatal(i, err)
		}
	}
	if len(p.List()) != 0 {
		t.Fatal("request survived codeAttempts wrong codes through repeats")
	}
}

// A stream that left drops its request; a registry from the environment does not pair; a bad name keeps the code.
func TestPairingEdges(t *testing.T) {
	reg, p, _ := pairingsAt(t)
	tk, _ := p.Request(applicant("E1", "192.0.2.9"))
	if err := p.Approve("E1", tk.Code, "name:with colon", ""); err == nil {
		t.Fatal("name with \":\" accepted")
	}
	if len(p.List()) != 1 {
		t.Fatal("name error dropped the request")
	}
	tk.Close()
	if len(p.List()) != 0 {
		t.Fatal("request of a stream that left remains")
	}
	if _, err := p.Request(applicant("", "192.0.2.9")); err == nil {
		t.Fatal("empty device_id")
	}
	if reg.Get("E1") != nil {
		t.Fatal("station joined the registry without approval")
	}
	env, err := ParseRegistry("A:a:r:token-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPairings(env).Request(applicant("B", "192.0.2.1")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("registry from the environment: %v", err)
	}
}
