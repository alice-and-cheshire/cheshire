package output

import (
	"encoding/json"
	"os"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// DefaultVolume is the volume when none is saved: moderate is better than silence.
const DefaultVolume = 50

// VolumeStore keeps the volume between runs in a JSON file (on the station
// /data/cheshire/volume.json). An empty Path turns persistence off.
type VolumeStore struct{ Path string }

// Load returns the volume of the previous run; no file or garbage gives DefaultVolume.
func (s VolumeStore) Load() int64 {
	if s.Path == "" {
		return DefaultVolume
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return DefaultVolume
	}
	var v struct {
		Level int64 `json:"level"`
	}
	if json.Unmarshal(b, &v) != nil || v.Level < 0 || v.Level > 100 {
		return DefaultVolume
	}
	return v.Level
}

// Save stores it; errors are silent: a dev machine without /data is fine, and the volume
// is applied anyway.
func (s VolumeStore) Save(level int64) {
	if s.Path == "" {
		return
	}
	b, _ := json.Marshal(map[string]int64{"level": level})
	_ = os.WriteFile(s.Path, b, 0o644)
}

// Volume is the current volume 0..100.
func (p *Player) Volume() uint32 { return uint32(p.volume.Load()) }

// SetVolume sets 0..100. audiod is the source of truth for the volume: every
// change emits VolumeChanged (display, HA).
func (p *Player) SetVolume(level uint32) {
	p.setVolumeEmit(min(level, 100))
}

// VolStep is a volume step 0..100 for the local remote («громче»/«тише») and the buttons.
func (p *Player) VolStep(delta int) {
	nv := min(max(p.volume.Load()+int64(delta), 0), 100)
	p.setVolumeEmit(uint32(nv))
}

// setVolumeEmit applies a level, saves it and announces the change.
func (p *Player) setVolumeEmit(level uint32) {
	p.volume.Store(int64(level))
	p.store.Save(int64(level)) // survive a restart: Welcome no longer resets it
	p.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_VolumeChanged{VolumeChanged: &stationv1.VolumeChanged{
		Level: level,
	}}})
}
