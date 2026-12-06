// adapters.go: the speaker's real libraries behind the engine and output interfaces.
package main

import (
	"github.com/alice-and-cheshire/cheshire/internal/audio/alsa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/opus"
	"github.com/alice-and-cheshire/cheshire/internal/audio/output"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

type vqeAdapter struct{ v *yevil.VQE }

func (a *vqeAdapter) Process(mics, spk []float32) error { return a.v.Process(mics, spk) }
func (a *vqeAdapter) Out(t yevil.OutputChannelType, index int) ([]float32, error) {
	return a.v.OutputChannel(t, index)
}
func (a *vqeAdapter) MicHealth() ([]float32, error) { return a.v.MicHealth() }
func (a *vqeAdapter) Doa() (float32, error)         { return a.v.Doa() }
func (a *vqeAdapter) SetCommunicationMode(m yevil.CommMode) error {
	return a.v.SetCommunicationMode(m)
}

type spotterAdapter struct {
	s *yevil.Spotter
	// caCapable: the library can score counter-activation, and MultiConf was created with it;
	// caModels are its models (nil if the list is unavailable in this build).
	caCapable bool
	caModels  []string
}

func (a *spotterAdapter) Submit(pcm []int16) (bool, error) { return a.s.SubmitRawData(pcm) }
func (a *spotterAdapter) Next() (yevil.Event, bool, error) { return a.s.NextEvent() }
func (a *spotterAdapter) PhraseID() (int, error)           { return a.s.CurrentPhraseID() }
func (a *spotterAdapter) CounteractivationScore(model string) (float32, error) {
	if !a.caCapable {
		return 0, yevil.ErrUnavailable
	}
	return a.s.CounteractivationScore(model)
}

// openAuxSpotter is the common safe lifecycle of a model with its own MultiConf. MultiConf
// stays alive together with the spotter; on an error the configs are freed right away.
func openAuxSpotter(lib *yevil.Library, preset, dir string, channels []int, counteractivation bool) (spotterFace, error) {
	conf, err := lib.ReadSpotterConf(dir)
	if err != nil {
		return nil, err
	}
	attached := false
	defer func() {
		if !attached {
			_ = conf.Close()
		}
	}()
	mc, err := lib.NewMultiConf(preset, counteractivation)
	if err != nil {
		return nil, err
	}
	if err := mc.Attach(conf); err != nil {
		_ = mc.Close()
		return nil, err
	}
	attached = true
	sp, err := lib.NewSpotter(mc, 16000, channels)
	if err != nil {
		_ = mc.Close()
		return nil, err
	}
	a := &spotterAdapter{s: sp, caCapable: counteractivation && lib.HasCounteractivation()}
	if a.caCapable {
		a.caModels, _ = mc.CounteractivationModels()
	}
	return a, nil
}

type encoderAdapter struct {
	e   *opus.Encoder
	buf []byte
}

func (a *encoderAdapter) Encode(pcm []int16) ([]byte, error) {
	if cap(a.buf) < 4000 {
		a.buf = make([]byte, 4000)
	}
	n, err := a.e.Encode(pcm, a.buf[:cap(a.buf)])
	if err != nil {
		return nil, err
	}
	// a copy: the buffer is reused, while the packet lives on in the channel/ring
	out := make([]byte, n)
	copy(out, a.buf[:n])
	return out, nil
}

// decoderAdapter adapts opus.Decoder to the output interface.
type decoderAdapter struct{ d *opus.Decoder }

func (a decoderAdapter) Decode(packet []byte, pcm []int16) (int, error) {
	return a.d.Decode(packet, pcm)
}

type alsaOpenerAdapter struct {
	lib    *alsa.Library
	device string
}

func (a *alsaOpenerAdapter) Open() (output.Writer, error) {
	// A 40 ms period, a ~1 s buffer: the output is fed over the network with paced
	// frames, and an 80 ms buffer underran on jitter → stutter
	// (in order, but choppy; 2026-10-25).
	pb, err := a.lib.NewPlayback(alsa.Config{
		Device:       a.device,
		Channels:     output.Channels,
		Rate:         output.Rate,
		PeriodFrames: 2 * output.FrameSize,
		BufferFrames: output.Rate, // ~1 s
	})
	if err != nil {
		return nil, err
	}
	return pb, nil
}
