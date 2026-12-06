// service.go — HubService for HA and people: Announce (say something) and ListStations.
package hub

import (
	"context"
	"errors"

	hubv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Service — the HubService implementation over the same Hub.
type Service struct {
	hub *Hub
}

func NewService(h *Hub) *Service { return &Service{hub: h} }

func (s *Service) Announce(ctx context.Context, req *hubv1.AnnounceRequest) (*hubv1.AnnounceResponse, error) {
	var targets []*stationSession
	for _, sess := range s.hub.c.onlineInOrder() {
		if match(req.Target, sess.st, sess.st.DeviceID) {
			targets = append(targets, sess)
		}
	}
	if len(targets) == 0 {
		return nil, connect.NewError(connect.CodeNotFound, "no matching stations online")
	}
	names, errs := s.hub.say.announceAll(ctx, targets, "announce",
		announcement{text: req.Text, chime: req.Chime, expectReply: req.ExpectReply})
	if len(names) == 0 {
		err := errors.Join(errs...)
		if allDND(errs) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		return nil, connect.NewError(connect.CodeInternal, err.Error())
	}
	return &hubv1.AnnounceResponse{Stations: names}, nil
}

// allDND — no station spoke because of do-not-disturb.
func allDND(errs []error) bool {
	for _, err := range errs {
		if !errors.Is(err, errDND) {
			return false
		}
	}
	return len(errs) > 0
}

func match(t *hubv1.Target, st *stations.Station, id string) bool {
	switch to := t.GetTo().(type) {
	case *hubv1.Target_Station:
		return to.Station == id || to.Station == st.Name
	case *hubv1.Target_Room:
		return to.Room == st.Room
	case *hubv1.Target_All:
		return to.All
	default:
		return false
	}
}

// ListStations — stations in registry order.
func (s *Service) ListStations(ctx context.Context, req *hubv1.ListStationsRequest) (*hubv1.ListStationsResponse, error) {
	out := &hubv1.ListStationsResponse{}
	h := s.hub
	for _, st := range h.c.reg.List() {
		row := &hubv1.Station{DeviceId: st.DeviceID, Name: st.Name, Room: st.Room}
		sess, last := h.c.lastTurnOf(st.DeviceID)
		if sess != nil {
			row.Online = true
			row.FirmwareVersion = sess.fw
			row.ConnectedSince = timestamppb.New(sess.since)
		}
		if last > 0 {
			row.LastTurnLatency = durationpb.New(msDuration(last))
		}
		out.Stations = append(out.Stations, row)
	}
	return out, nil
}

// lastTurnOf — the station's live session (nil if offline) and the duration of its last turn in ms
// (0 if there was none), under one lock.
func (c *core) lastTurnOf(deviceID string) (*stationSession, float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var last float64
	if v := c.views[deviceID]; v != nil && v.lastTurn != nil {
		last = v.lastTurn.TotalMS
	}
	return c.sessions[deviceID], last
}
