package people

import (
	"encoding/binary"
	"io"
	"log/slog"
	"math"
	"time"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ringStale is as in the hub (internal/hub, alarms.go): for this long a ring without AlarmStopped counts as
// ongoing, and Prune leaves its schedule's label alone.
const ringStale = 30 * time.Minute

// newVoiceStore keeps profiles in files of directory dir; an empty dir means memory only.
func newVoiceStore(dir string, log *slog.Logger) *Voices {
	return NewVoices(voiceFiles(dir, log), log)
}

// newMemoryStore keeps memory in CHESHIRE_VOICE_DIR/memory files; an empty voiceDir means memory only.
func newMemoryStore(voiceDir string, log *slog.Logger) *Memory {
	return NewMemory(memoryFiles(voiceDir, log), log)
}

// newScheduleOwners keeps labels in the file CHESHIRE_VOICE_DIR/owners/schedules.json; an empty voiceDir
// means memory only.
func newScheduleOwners(voiceDir string, log *slog.Logger) *Owners {
	return NewOwners(ownerFile(voiceDir), log)
}

// print is a normalised fingerprint from a direction: basis i with a touch of j.
func print32(i, j int, mix float64) []float32 {
	v := make([]float32, 32)
	v[i] = float32(1 - mix)
	v[j] += float32(mix)
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	for k := range v {
		v[k] /= float32(math.Sqrt(n))
	}
	return v
}

func encodePrint(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}
