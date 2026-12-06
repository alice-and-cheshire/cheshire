package sysinfo

import (
	"errors"
	"testing"
	"testing/fstest"
)

// Samples from live speakers (Midi 2026-11-22, Mini 1 .115 2026-11-29).
const (
	midiLink = `Connected to 02:00:00:00:5a:01 (on wlan0)
	SSID: HomeWiFi
	freq: 2417
	signal: -49 dBm
	rx bitrate: 1.0 MBit/s
	tx bitrate: 108.0 MBit/s MCS 5 40MHz
`
	midiDump = `Station 02:00:00:00:5a:01 (on wlan0)
	rx bytes:	104441843
	tx retries:	905
	tx failed:	13
`
	// Midi: /proc/net/wireless lies with zeros.
	midiProc = `Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE
 face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22
 wlan0: 0000    0.    0.    0.       0      0      0      0      0        0
`
	// Mini 1: the driver's aggregate signal is a -2 placeholder, rx bitrate is only in station dump.
	miniLink = `Connected to 02:00:00:00:5a:01 (on wlan0)
	SSID: HomeWiFi
	freq: 2417
	RX: 916462 bytes (4776 packets)
	TX: 57434 bytes (527 packets)
	signal: -2 dBm
	tx bitrate: 72.0 MBit/s
`
	miniDump = `Station 02:00:00:00:5a:01 (on wlan0)
	rx bytes:	916528
	rx packets:	4777
	tx bytes:	57720
	tx packets:	527
	tx retries:	28
	tx failed:	1
	rx drop misc:	0
	signal:  	-2 [-49, 0] dBm
	tx bitrate:	72.0 MBit/s
	rx bitrate:	72.2 MBit/s
`
	miniProc = `Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE
 face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22
 wlan0: 0000    5.  -52.  -91.       0      0      0      0      0        0
`
)

func TestWiFiMidi(t *testing.T) {
	w := parseWiFi(midiLink, midiDump, midiProc, "wlan0")
	if w.RSSIDbm != -49 || w.RxMbps != 1 || w.TxMbps != 108 || w.TxRetries != 905 || w.TxFailed != 13 {
		t.Fatalf("Midi: %+v", w)
	}
}

// Mini: the aggregate -2 dBm is rejected, the strongest antenna is taken; rx comes from station dump.
func TestWiFiMini(t *testing.T) {
	w := parseWiFi(miniLink, miniDump, miniProc, "wlan0")
	if w.RSSIDbm != -49 || w.RxMbps != 72.2 || w.TxMbps != 72 || w.TxRetries != 28 || w.TxFailed != 1 {
		t.Fatalf("Mini: %+v", w)
	}
}

// Neither iw nor antennas: the level comes from /proc/net/wireless.
func TestWiFiProcFallback(t *testing.T) {
	w := parseWiFi("signal: -2 dBm\n", "", miniProc, "wlan0")
	if w.RSSIDbm != -52 {
		t.Fatalf("from /proc/net/wireless: %+v", w)
	}
	// some drivers write the level unsigned: 216 = -40 dBm
	unsigned := " wlan0: 0000   70.  216.  0.  0 0 0 0 0 0\n"
	if w := parseWiFi("", "", unsigned, "wlan0"); w.RSSIDbm != -40 {
		t.Fatalf("unsigned level: %+v", w)
	}
}

// An implausible value is "unknown" (0), not a measurement.
func TestWiFiRejectsImplausible(t *testing.T) {
	for _, link := range []string{"signal: -2 dBm", "signal: 0 dBm", "signal: -120 dBm", "signal: -9 dBm"} {
		if w := parseWiFi(link, "", midiProc, "wlan0"); w.RSSIDbm != 0 {
			t.Errorf("%q → %d", link, w.RSSIDbm)
		}
	}
	if w := parseWiFi("signal: -10 dBm", "", "", "wlan0"); w.RSSIDbm != -10 {
		t.Fatalf("boundary: %d", w.RSSIDbm)
	}
	// fractional bitrate and broken lines
	w := parseWiFi("rx bitrate: 121.5 MBit/s\ntx bitrate: 81.0 MBit/s\nsignal: -51 dBm\nrx\nsignal:", "tx\nrx bytes:", "", "wlan0")
	if w.RxMbps != 121.5 || w.TxMbps != 81 || w.RSSIDbm != -51 {
		t.Fatalf("fractional bitrate: %+v", w)
	}
}

// Reader.WiFi: iw is looked up in several paths, the interface in /proc/net/wireless.
func TestReaderWiFi(t *testing.T) {
	var calls []string
	r := &Reader{
		FS: fstest.MapFS{"proc/net/wireless": {Data: []byte(miniProc)}},
		Run: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name)
			if name != "/usr/bin/iw" || args[1] != "wlan0" {
				return nil, errors.New("not found")
			}
			if args[2] == "link" {
				return []byte(miniLink), nil
			}
			return []byte(miniDump), nil
		},
	}
	if w := r.WiFi(""); w.RSSIDbm != -49 || w.RxMbps != 72.2 {
		t.Fatalf("WiFi: %+v (calls %v)", w, calls)
	}
	// no iw at all: /proc/net/wireless is what is left
	r.Run = func(string, ...string) ([]byte, error) { return nil, errors.New("no iw") }
	if w := r.WiFi("wlan0"); w.RSSIDbm != -52 {
		t.Fatalf("without iw: %+v", w)
	}
	if (&Reader{FS: fstest.MapFS{}}).wirelessIface() != "wlan0" {
		t.Fatal("default interface")
	}
}
