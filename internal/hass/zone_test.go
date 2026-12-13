package hass

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHomeZone(t *testing.T) {
	body := `{"entity_id":"zone.home","state":"0","attributes":{"latitude":52.52001,"longitude":13.40495,"radius":100,"friendly_name":"Home"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/states/zone.home" || r.Header.Get("Authorization") != "Bearer tok" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	ha := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}
	p, err := ha.HomeZone(context.Background())
	if err != nil || p.Lat != 52.52001 || p.Lon != 13.40495 {
		t.Fatalf("%+v %v", p, err)
	}
	body = `{"entity_id":"zone.home","state":"0","attributes":{"friendly_name":"Home"}}`
	if _, err := ha.HomeZone(context.Background()); err == nil {
		t.Fatal("a zone without coordinates")
	}
	ha.Token = "other"
	if _, err := ha.HomeZone(context.Background()); err == nil {
		t.Fatal("HTTP error")
	}
}

// The home's coordinates never reach the INFO tool-call line (issue #5); other numbers do.
func TestPlaceMask(t *testing.T) {
	in := `{"query":"магазин рядом 52.520, 13.405","latitude":52.52,"longitude":13.4,"limit":10.25}`
	want := `{"query":"магазин рядом <home>, <home>","latitude":<home>,"longitude":13.4,"limit":10.25}`
	if got := (Place{Lat: 52.520008, Lon: 13.404954}).Mask(in); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
