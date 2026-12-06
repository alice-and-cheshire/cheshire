package session

import (
	"net"
	"net/http"
	"testing"

	xhttp2 "golang.org/x/net/http2"
)

// newH2CServer is an h2c server with prior knowledge: connect-go streams need
// full duplex, which is not available without h2 (or EnableFullDuplex on h1).
// In production nginx with HTTP/2 provides the duplex (design §5.1).
func newH2CServer(t *testing.T, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go (&xhttp2.Server{}).ServeConn(conn, &xhttp2.ServeConnOpts{Handler: h})
		}
	}()
	return "http://" + ln.Addr().String()
}

// h2cClient is a client with h2c prior knowledge (no TLS, like the test server).
func h2cClient() *http.Client {
	proto := &http.Protocols{}
	proto.SetUnencryptedHTTP2(true)
	return &http.Client{
		Transport: &http.Transport{Protocols: proto},
	}
}
