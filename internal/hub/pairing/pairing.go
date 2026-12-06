// Package pairing is pairing a station from the UI, on the stream side: a station without a valid
// token that can pair (Hello.pairing) gets a six-digit code from the hub (the clock shows it, the
// hub's voice reads it out), waits for an admin to enter it in the UI, and gets its token over the
// same stream. Requests, codes and limits are in internal/stations (Pairings); the hub hands the
// stream here after the handshake (hub.Pairing). The registry page approves the request
// (internal/hub/stationsui).
package pairing

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/netx"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	// voiceTimeout — how long to wait for the code's synthesis: the code goes to the clock at once, the voice when ready.
	voiceTimeout = 20 * time.Second
	// maxVoice — the ceiling of the code's sound (~20 s): beyond that it is no longer a code but a synthesis failure.
	maxVoice = 20 * speech.SynthSampleRate * 2
	// keepalivePeriod — the code once more, without the voice: the station drops a stream silent for
	// more than 100 s (session.Config.SilenceLimit), and pairing has no session pulse (Welcome).
	keepalivePeriod = 30 * time.Second
	// maxSynth — code syntheses at once: requests without a login must not occupy the TTS shared by all stations.
	maxSynth = 2
	// maxHelloField — the ceiling for the model, platform and firmware from Hello (in runes): anyone
	// can write them without a token, and the hub keeps them in memory, logs them and shows them to the admin.
	maxHelloField = 64
)

// Requests — pairing requests (stations.Pairings): a station's code and its wait for approval.
type Requests interface {
	Request(stations.Applicant) (*stations.Ticket, error)
}

// Server — streams of stations waiting for pairing.
type Server struct {
	log   *slog.Logger
	pairs Requests
	// tts — the code's voice; nil means the clock only (on a Mini without a display the code then
	// cannot be learned other than from the speaker's log).
	tts speech.Synthesizer
	// proxies — reverse proxies whose X-Forwarded-For is trusted for the station's address
	// (CHESHIRE_TRUSTED_PROXIES, as for the login attempt limit): the limit on new codes is counted
	// per address.
	proxies []netip.Prefix
	// keepalive — the code repeat period (a field for the tests).
	keepalive time.Duration
	// synth — code syntheses in progress (at most maxSynth); the rest wait up to voiceTimeout.
	synth chan struct{}
}

// New — pairing over the requests pairs (stations.NewPairings) with the voice tts (nil — no voice);
// proxies — trusted proxies in front of the hub.
func New(log *slog.Logger, pairs Requests, tts speech.Synthesizer, proxies []netip.Prefix) *Server {
	return &Server{log: log, pairs: pairs, tts: tts, proxies: proxies, keepalive: keepalivePeriod,
		synth: make(chan struct{}, maxSynth)}
}

// Serve — the stream of a station without a valid token (hub.Pairing): the code at once, the code
// with the voice when synthesis is ready, the token when the admin approves. If the code expired,
// the request was removed or the station left, the stream ends; the station will come again.
func (s *Server) Serve(ctx context.Context, send func(*stationv1.Downlink) error, hello *stationv1.Hello) error {
	a := stations.Applicant{DeviceID: hello.GetDeviceId(), Model: clip(hello.GetModel()), Platform: clip(hello.GetPlatform()),
		Firmware: clip(hello.GetFirmwareVersion()), Peer: peerAddr(ctx, s.proxies)}
	tk, err := s.pairs.Request(a)
	switch {
	case errors.Is(err, stations.ErrPairingBusy):
		return connect.NewError(connect.CodeResourceExhausted, err.Error())
	case err != nil:
		return connect.NewError(connect.CodeUnauthenticated, err.Error())
	}
	defer tk.Close()
	s.log.Info("station waits for pairing in the web UI", "device", a.DeviceID, "peer", a.Peer,
		"platform", a.Platform, "fw", a.Firmware, "expires", tk.Expires.Format(time.RFC3339))
	if err := send(codeMessage(tk, nil)); err != nil {
		return err
	}
	g, err := s.await(ctx, send, tk)
	if err != nil {
		return err
	}
	s.log.Info("station paired in the web UI", "device", a.DeviceID, "name", g.Name, "room", g.Room)
	return send(tokenMessage(g.Token, g.Name, g.Room))
}

// await — the request's approval; until then, the code with the voice when synthesis is ready, and
// the code as a pulse. An error ends the stream: the code expired, the request was removed, the
// station left or a write failed.
func (s *Server) await(ctx context.Context, send func(*stationv1.Downlink) error, tk *stations.Ticket) (stations.Grant, error) {
	vctx, cancel := context.WithTimeout(ctx, voiceTimeout)
	defer cancel()
	voice := make(chan []byte, 1)
	go func(out chan<- []byte) { out <- s.voice(vctx, tk.Code) }(voice)
	expire := time.NewTimer(time.Until(tk.Expires))
	defer expire.Stop()
	pulse := time.NewTicker(s.keepalive)
	defer pulse.Stop()
	for {
		next := codeMessage(tk, nil)
		select {
		case pcm := <-voice:
			voice = nil
			if len(pcm) == 0 {
				continue // no voice: the code is already on the clock
			}
			next = codeMessage(tk, pcm)
		case <-pulse.C:
		case g, ok := <-tk.Granted():
			if !ok {
				return g, connect.NewError(connect.CodeAborted, "pairing request removed: wrong codes or a new connection from the station")
			}
			return g, nil
		case <-expire.C:
			return stations.Grant{}, connect.NewError(connect.CodeDeadlineExceeded, "pairing code expired: the station will ask for a new one")
		case <-ctx.Done():
			return stations.Grant{}, ctx.Err()
		}
		if err := send(next); err != nil {
			return stations.Grant{}, err
		}
	}
}

// codeMessage — the request's PairingCode; pcm — its voice (nil — none yet).
func codeMessage(tk *stations.Ticket, pcm []byte) *stationv1.Downlink {
	pc := &stationv1.PairingCode{Code: tk.Code, ValidFor: durationpb.New(max(time.Until(tk.Expires), 0))}
	if len(pcm) > 0 {
		pc.Voice = pcm
		pc.VoiceFormat = &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: speech.SynthSampleRate, Channels: 1}
	}
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Pairing{Pairing: pc}}
}

// tokenMessage — the station's token (StationToken): the end of pairing.
func tokenMessage(token, name, room string) *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Token{Token: &stationv1.StationToken{
		Token: token, StationName: name, Room: room}}}
}

// voice — the code by voice, twice: it is written down by ear. No synthesis, a failed one, or all
// maxSynth busy until ctx ends gives nil, and the code stays on the clock.
func (s *Server) voice(ctx context.Context, code string) []byte {
	if s.tts == nil {
		return nil
	}
	select {
	case s.synth <- struct{}{}:
		defer func() { <-s.synth }()
	case <-ctx.Done():
		s.log.Warn("pairing: no voice for the code", "err", "too many codes are being synthesized")
		return nil
	}
	sess, err := s.tts.Session(ctx)
	if err != nil {
		s.log.Warn("pairing: no voice for the code", "err", err)
		return nil
	}
	defer func() { _ = sess.Close() }()
	var out []byte
	err = sess.Speak(ctx, spokenCode(code), func(pcm []byte) error {
		if len(out)+len(pcm) > maxVoice {
			return errors.New("the code's sound is too long")
		}
		out = append(out, pcm...)
		return nil
	})
	if err != nil {
		s.log.Warn("pairing: no voice for the code", "err", err)
		return nil
	}
	return out
}

var digitWords = [10]string{"ноль", "один", "два", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять"}

// spokenCode — the phrase with the code: digits in words (synthesis reads "123456" as a number), in threes.
func spokenCode(code string) string {
	words := make([]string, 0, len(code))
	for i, r := range code {
		w := string(r)
		if r >= '0' && r <= '9' {
			w = digitWords[r-'0']
		}
		if i == 2 {
			w += ","
		}
		words = append(words, w)
	}
	digits := strings.Join(words, " ")
	return "Код привязки: " + digits + ". Повторяю: " + digits + "."
}

// clip — a Hello field no longer than maxHelloField runes.
func clip(v string) string {
	if utf8.RuneCountInString(v) <= maxHelloField {
		return v
	}
	return string([]rune(v)[:maxHelloField])
}

// peerAddr — the station's address for the request list and the per-address limit: X-Forwarded-For
// only from a trusted proxy (netx.ClientAddr), otherwise the connection's address.
func peerAddr(ctx context.Context, proxies []netip.Prefix) string {
	info, _ := connect.CallInfoForServerContext(ctx)
	if info == nil {
		return ""
	}
	return netx.ClientAddr(info.PeerAddr, info.RequestHeader().Values("X-Forwarded-For"), proxies)
}
