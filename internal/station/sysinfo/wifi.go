// wifi.go: the state of the radio link. One source is not enough: on the Midi /proc/net/wireless
// lies with zeros, while on the Mini (kernel 4.9, another driver) iw shows an aggregate signal of
// "-2 dBm" although the per-antenna values and /proc/net/wireless are live, and the rx
// bitrate is only in station dump. So values are collected from all three and
// checked for plausibility: an honest zero ("unknown") beats a false
// excellent signal.
package sysinfo

import (
	"strconv"
	"strings"
)

// Plausible signal level: a speaker in a room never sees above -10 dBm (those are
// driver placeholders like -2), and below -110 is noise.
const (
	minSignalDbm = -110
	maxSignalDbm = -10
)

// WiFi is a snapshot of the radio link; zeros mean the value is unknown.
type WiFi struct {
	RSSIDbm   int32
	RxMbps    float32
	TxMbps    float32
	TxRetries uint64
	TxFailed  uint64
}

// plausibleSignal reports whether a level can be trusted.
func plausibleSignal(v float64) bool { return v >= minSignalDbm && v <= maxSignalDbm }

// iwCandidates is where to look for iw: launch.json tasks have no PATH, and on the Mini the tool may
// live elsewhere than on the Midi.
var iwCandidates = []string{"/usr/sbin/iw", "/usr/bin/iw", "/sbin/iw", "/bin/iw"}

// WiFi reads the link of interface iface ("" means the first one in /proc/net/wireless, else wlan0).
func (r *Reader) WiFi(iface string) WiFi {
	if iface == "" {
		iface = r.wirelessIface()
	}
	var link, dump string
	for _, iw := range iwCandidates {
		out, err := r.run(iw, "dev", iface, "link")
		if err != nil {
			continue
		}
		link = string(out)
		if out, err := r.run(iw, "dev", iface, "station", "dump"); err == nil {
			dump = string(out)
		}
		break
	}
	proc, _ := r.readFile("/proc/net/wireless")
	return parseWiFi(link, dump, string(proc), iface)
}

// wirelessIface returns the first wireless interface from /proc/net/wireless.
func (r *Reader) wirelessIface() string {
	b, err := r.readFile("/proc/net/wireless")
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if name, _, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && name != "" && !strings.ContainsAny(name, "| ") {
				return name
			}
		}
	}
	return "wlan0"
}

// parseWiFi merges three sources. Signal: the aggregate from iw link or station dump if
// plausible; otherwise the strongest non-zero antenna from "[-49, 0]" in station dump; otherwise
// the level from /proc/net/wireless. Bitrates come from link, and what is missing there from station dump.
func parseWiFi(link, dump, procWireless, iface string) WiFi {
	var w WiFi
	l := parseIWBlock(link)
	d := parseIWBlock(dump)
	w.TxRetries, w.TxFailed = d.txRetries, d.txFailed
	w.RxMbps = firstNonZero(l.rxMbps, d.rxMbps)
	w.TxMbps = firstNonZero(l.txMbps, d.txMbps)
	switch {
	case l.signalOK && plausibleSignal(l.signal):
		w.RSSIDbm = int32(l.signal)
	case d.signalOK && plausibleSignal(d.signal):
		w.RSSIDbm = int32(d.signal)
	case d.chainOK:
		w.RSSIDbm = int32(d.chain)
	default:
		if v, ok := procSignal(procWireless, iface); ok {
			w.RSSIDbm = int32(v)
		}
	}
	return w
}

func firstNonZero(a, b float32) float32 {
	if a != 0 {
		return a
	}
	return b
}

// iwBlock is what was found in the iw output.
type iwBlock struct {
	signal    float64
	signalOK  bool
	chain     float64 // the strongest plausible antenna
	chainOK   bool
	rxMbps    float32
	txMbps    float32
	txRetries uint64
	txFailed  uint64
}

// parseIWBlock parses "key: value" lines of iw dev … link / station dump.
func parseIWBlock(text string) iwBlock {
	var b iwBlock
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		switch key {
		case "signal":
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				b.signal, b.signalOK = v, true
			}
			b.chain, b.chainOK = strongestChain(value)
		case "rx bitrate":
			b.rxMbps = parseFloat32(fields[0])
		case "tx bitrate":
			b.txMbps = parseFloat32(fields[0])
		case "tx retries":
			b.txRetries, _ = strconv.ParseUint(fields[0], 10, 64)
		case "tx failed":
			b.txFailed, _ = strconv.ParseUint(fields[0], 10, 64)
		}
	}
	return b
}

// strongestChain: "-2 [-49, 0] dBm" → -49; zeros are antennas that receive nothing.
func strongestChain(value string) (float64, bool) {
	lo, hi := strings.IndexByte(value, '['), strings.IndexByte(value, ']')
	if lo < 0 || hi < lo {
		return 0, false
	}
	best, ok := 0.0, false
	for _, part := range strings.Split(value[lo+1:hi], ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || !plausibleSignal(v) {
			continue
		}
		if !ok || v > best {
			best, ok = v, true
		}
	}
	return best, ok
}

// procSignal returns the level column of the iface line in /proc/net/wireless. Some drivers write
// it unsigned (216 = -40 dBm).
func procSignal(text, iface string) (float64, bool) {
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || name != iface {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 3 {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(fields[2], "."), 64)
		if err != nil {
			return 0, false
		}
		if v > 0 && v <= 255 {
			v -= 256
		}
		return v, plausibleSignal(v)
	}
	return 0, false
}

func parseFloat32(s string) float32 {
	v, err := strconv.ParseFloat(s, 32)
	if err != nil {
		return 0
	}
	return float32(v)
}
