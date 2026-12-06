package main

// userhub.go — HubService (Announce, ListStations) only with a UI user's API token
// (docs/architecture.md §4.6): "Authorization: Bearer chs_…", the role is the token owner's. With
// CHESHIRE_AUTH=off it is open, as before.

import (
	"context"

	hubv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1"
	hubv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1/hubv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/auth"

	"connectrpc.com/connect/v2"
)

// guardHub — HubService behind the token check.
func (s *state) guardHub(svc hubv1connect.HubServiceHandler) hubv1connect.HubServiceHandler {
	if s.auth == nil || s.auth.Mode() == auth.ModeOff {
		return svc
	}
	return hubGuard{next: svc, auth: s.auth}
}

type hubGuard struct {
	next hubv1connect.HubServiceHandler
	auth *auth.Service
}

// check — the token's user in ctx, or Unauthenticated.
func (g hubGuard) check(ctx context.Context) (context.Context, error) {
	var header string
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		header = info.RequestHeader().Get("Authorization")
	}
	tok := auth.BearerToken(header)
	if tok == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, "HubService needs an API token: Authorization: Bearer chs_…")
	}
	u, err := g.auth.TokenUser(ctx, tok)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, "invalid or expired API token")
	}
	return auth.WithUser(ctx, u), nil
}

func (g hubGuard) Announce(ctx context.Context, req *hubv1.AnnounceRequest) (*hubv1.AnnounceResponse, error) {
	ctx, err := g.check(ctx)
	if err != nil {
		return nil, err
	}
	return g.next.Announce(ctx, req)
}

func (g hubGuard) ListStations(ctx context.Context, req *hubv1.ListStationsRequest) (*hubv1.ListStationsResponse, error) {
	ctx, err := g.check(ctx)
	if err != nil {
		return nil, err
	}
	return g.next.ListStations(ctx, req)
}
