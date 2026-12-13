package hass

// zone.go: where the home is. Home Assistant keeps it as the zone.home entity (Settings → System →
// General): the agent needs it for «ближайший магазин» since the hub's own weather and transport
// code, which used to carry the home coordinates, is gone (issue #5).

import (
	"context"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
)

// HomeZoneID is the entity of the home's location.
const HomeZoneID = "zone.home"

// Place is a point on the map.
type Place struct {
	Lat, Lon float64
}

// errNoCoordinates: zone.home exists but says nowhere (a fresh HA without a location).
var errNoCoordinates = errors.New("home assistant " + HomeZoneID + ": no latitude/longitude")

// HomeZone reads the coordinates of zone.home. The values are personal: callers must not log them.
func (h *Client) HomeZone(ctx context.Context) (Place, error) {
	var s state
	if err := h.call(ctx, http.MethodGet, "/api/states/"+HomeZoneID, nil, &s); err != nil {
		return Place{}, err
	}
	lat, okLat := s.Attributes["latitude"].(float64)
	lon, okLon := s.Attributes["longitude"].(float64)
	if !okLat || !okLon || (lat == 0 && lon == 0) {
		return Place{}, errNoCoordinates
	}
	return Place{Lat: lat, Lon: lon}, nil
}

// maskTolerance — a number this close to a coordinate is taken for it: about a kilometre, more than
// any rounding a model does.
const maskTolerance = 0.01

// reCoordinate — a number with two decimals or more.
var reCoordinate = regexp.MustCompile(`-?\d{1,3}\.\d{2,}`)

// Mask replaces numbers near p's coordinates in s with <home>: the agent's INFO tool-call line, where
// the model may have passed the home's place to a search or a weather tool.
func (p Place) Mask(s string) string {
	return reCoordinate.ReplaceAllStringFunc(s, func(m string) string {
		v, err := strconv.ParseFloat(m, 64)
		if err == nil && (math.Abs(v-p.Lat) <= maskTolerance || math.Abs(v-p.Lon) <= maskTolerance) {
			return "<home>"
		}
		return m
	})
}
