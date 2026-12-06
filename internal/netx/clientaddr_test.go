package netx

import "testing"

// Behind a trusted proxy the client is the first untrusted X-Forwarded-For address from the right;
// without trust the header is not read at all (anyone can set it).
func TestClientAddr(t *testing.T) {
	proxies, err := ParseTrustedProxies(" 10.20.0.0/16, 192.0.2.7 ,")
	if err != nil || len(proxies) != 2 {
		t.Fatalf("%v %v", proxies, err)
	}
	for _, c := range []struct {
		remote, xff, want string
	}{
		{"198.51.100.9:5000", "203.0.113.1", "198.51.100.9"},                 // not a proxy: header ignored
		{"10.20.2.3:5000", "203.0.113.1", "203.0.113.1"},                     // Envoy: client from the header
		{"10.20.2.3:5000", "6.6.6.6, 203.0.113.1, 192.0.2.7", "203.0.113.1"}, // left of the client is forged
		{"10.20.2.3:5000", "", "10.20.2.3"},                                  // proxy without the header
		{"10.20.2.3:5000", "garbage, 192.0.2.7", "10.20.2.3"},                // garbage in the chain
		{"[::ffff:10.20.2.3]:5000", "203.0.113.5", "203.0.113.5"},            // IPv4 in an IPv6 socket
	} {
		var xff []string
		if c.xff != "" {
			xff = []string{c.xff}
		}
		if got := ClientAddr(c.remote, xff, proxies); got != c.want {
			t.Errorf("%s / %q: %s, want %s", c.remote, c.xff, got, c.want)
		}
	}
	// Station stream: connection address without a port and X-Forwarded-For in several headers.
	if got := ClientAddr("10.20.2.3", []string{"6.6.6.6", "203.0.113.9, 192.0.2.7"}, proxies); got != "203.0.113.9" {
		t.Errorf("several headers: %s", got)
	}
	if _, err := ParseTrustedProxies("10.20.0.0/99"); err == nil {
		t.Fatal("bad CIDR accepted")
	}
	if _, err := ParseTrustedProxies("proxy.example.lan"); err == nil {
		t.Fatal("host name accepted instead of an address")
	}
}
