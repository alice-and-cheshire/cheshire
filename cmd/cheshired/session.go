// session.go starts the session with the hub: a connect-go client with the gRPC protocol
// (like nginx-private in production, design §5.1), reconnects inside session.Run.
package main

import (
	"context"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/platform"
	"github.com/alice-and-cheshire/cheshire/internal/station/session"
)

// sessionParams is who we are for the hub and where it is.
type sessionParams struct {
	hubURL, token, bootID, deviceID string
	plat                            platform.Platform
	model                           string // the board model (device tree), for the pairing list
}

func runSession(ctx context.Context, p sessionParams, d *daemon) error {
	cl, err := session.Connect(ctx, session.Config{
		BaseURL:   p.hubURL,
		Token:     p.token,
		HelloFunc: func() *stationv1.Hello { return d.hello(p) },
		Pairing:   d, // without a token: the pairing code on the clock and by voice (pairing.go)
		// the hub's clock of every Welcome, pulses included: the clock face follows it (hubtime.go)
		ServerTime: d.serverTime,
	}, d, d.log)
	if err != nil {
		return err
	}
	d.SetSession(cl)
	d.log.Info("hub session started", "hub", p.hubURL)
	return cl.Run(ctx)
}

// hello is how the station introduces itself on every connection attempt: the words
// audiod listens for are known only after its Ready, and the next reconnect carries them.
func (d *daemon) hello(p sessionParams) *stationv1.Hello {
	return &stationv1.Hello{
		DeviceId:        p.deviceID,
		Platform:        envOr("CHESHIRE_PLATFORM", p.plat.Name),
		FirmwareVersion: envOr("CHESHIRE_VERSION", version), // -ldflags -X main.version
		RootfsVersion:   envOr("CHESHIRE_ROOTFS", "stock.50"),
		BootId:          p.bootID,
		Model:           p.model,
		Capabilities: &stationv1.Capabilities{
			UplinkCodecs:   []stationv1.Codec{stationv1.Codec_CODEC_OPUS},
			DownlinkCodecs: []stationv1.Codec{stationv1.Codec_CODEC_PCM_S16LE},
			WakeWords:      d.wakeWords(),
			ClockDisplay:   p.plat.ClockDisplay, // decides whether the hub offers the models drawing
		},
	}
}
