//go:build !(cgo && linux && arm)

// Stub for everything that is not the station: the whole package API is present but
// returns ErrUnavailable, so that `go vet ./...` and `go test ./...`
// build the rest of the project (design.md §8).

package opus

type (
	// Library: libopus is not loaded here.
	Library struct{}
	// Encoder is an encoder (never created on this platform).
	Encoder struct{}
	// Decoder is a decoder (never created on this platform).
	Decoder struct{}
)

func Open(path string) (*Library, error) { return nil, ErrUnavailable }

func (l *Library) Close() error { return nil }

func (l *Library) PacketSamples(packet []byte, sampleRate int) (int, error) {
	return 0, ErrUnavailable
}

func (l *Library) PacketFrames(packet []byte) (int, error) {
	return 0, ErrUnavailable
}

func (l *Library) NewEncoder(sampleRate, channels, frameSamples int, application Application) (*Encoder, error) {
	return nil, ErrUnavailable
}

func (e *Encoder) SetBitrate(bps int) error   { return ErrUnavailable }
func (e *Encoder) SetComplexity(c int) error  { return ErrUnavailable }
func (e *Encoder) SetSignal(sig Signal) error { return ErrUnavailable }
func (e *Encoder) Encode(pcm []int16, data []byte) (int, error) {
	return 0, ErrUnavailable
}
func (e *Encoder) Close() error { return nil }

func (l *Library) NewDecoder(sampleRate, channels int) (*Decoder, error) {
	return nil, ErrUnavailable
}

func (d *Decoder) Decode(packet []byte, pcm []int16) (int, error) {
	return 0, ErrUnavailable
}

func (d *Decoder) Close() error { return nil }
