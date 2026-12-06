//go:build !(cgo && linux && arm)

// Stub for platforms without cgo/linux/arm (dev machine, servers): the whole package
// API is present but returns ErrUnavailable, so that `go vet ./...` and
// `go test ./...` build the rest of the project (design.md §8).

package yevil

type (
	// Library: libyandex_evil.so is not loaded here.
	Library struct{}
	// VQEConfig is a VQE configuration (never created on this platform).
	VQEConfig struct{}
	// VQE is a VQE instance (never created on this platform).
	VQE struct{}
	// SpotterConf is a spotter configuration (never read on this platform).
	SpotterConf struct{}
	// MultiConf is a spotter multi-configuration (never created on this platform).
	MultiConf struct{}
	// Spotter is a spotter instance (never created on this platform).
	Spotter struct{}
)

func Open(path string) (*Library, error) { return nil, ErrUnavailable }

func (l *Library) Close() error { return nil }

func (l *Library) EventName(ev Event) string   { return ev.String() }
func (l *Library) IsHitOrSubhit(ev Event) bool { return false }

func (l *Library) NewVQEConfig(preset string) (*VQEConfig, error) { return nil, ErrUnavailable }

func (c *VQEConfig) InputChunkSize() int     { return 0 }
func (c *VQEConfig) InputSamplingRate() int  { return 0 }
func (c *VQEConfig) OutputSamplingRate() int { return 0 }
func (c *VQEConfig) MicsCount() int          { return 0 }
func (c *VQEConfig) SpeakersCount() int      { return 0 }
func (c *VQEConfig) ProcessingFrame() int    { return 0 }

func (c *VQEConfig) OutputChannelCount(t OutputChannelType) (int, error) {
	return 0, ErrUnavailable
}

func (c *VQEConfig) Close() error { return nil }

func (l *Library) NewVQE(cfg *VQEConfig, modelsDir string) (*VQE, error) {
	return nil, ErrUnavailable
}

func (v *VQE) Process(mics, spk []float32) error { return ErrUnavailable }

func (v *VQE) OutputChannel(t OutputChannelType, index int) ([]float32, error) {
	return nil, ErrUnavailable
}

func (l *Library) HasMicHealth() bool  { return false }
func (l *Library) HasDoa() bool        { return false }
func (l *Library) HasActiveZone() bool { return false }

func (v *VQE) MicHealth() ([]float32, error) { return nil, ErrUnavailable }
func (v *VQE) Doa() (float32, error)         { return 0, ErrUnavailable }
func (v *VQE) ActiveZone() (int, error)      { return 0, ErrUnavailable }

func (l *Library) HasCommunicationMode() bool        { return false }
func (v *VQE) SetCommunicationMode(m CommMode) error { return ErrUnavailable }

func (v *VQE) Close() error { return nil }

func (l *Library) ReadSpotterConf(dir string) (*SpotterConf, error) { return nil, ErrUnavailable }

func (c *SpotterConf) NativeSampleRate() (int, error) { return 0, ErrUnavailable }
func (c *SpotterConf) Close() error                   { return nil }

func (l *Library) NewMultiConf(preset string, use bool) (*MultiConf, error) {
	return nil, ErrUnavailable
}

func (m *MultiConf) Attach(conf *SpotterConf) error { return ErrUnavailable }
func (m *MultiConf) Close() error                   { return nil }

func (l *Library) NewSpotter(mc *MultiConf, sampleRate int, channels []int) (*Spotter, error) {
	return nil, ErrUnavailable
}

func (s *Spotter) SubmitRawData(pcm []int16) (bool, error) { return false, ErrUnavailable }
func (s *Spotter) NextEvent() (Event, bool, error)         { return 0, false, ErrUnavailable }
func (s *Spotter) CurrentPhraseID() (int, error)           { return -1, ErrUnavailable }
func (s *Spotter) Close() error                            { return nil }

func (l *Library) HasCounteractivation() bool                           { return false }
func (s *Spotter) CounteractivationScore(model string) (float32, error) { return 0, ErrUnavailable }
func (m *MultiConf) CounteractivationModels() ([]string, error)         { return nil, ErrUnavailable }
