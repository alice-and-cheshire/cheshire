package speech

import (
	"encoding/binary"
	"testing"
)

func TestWAVHeader(t *testing.T) {
	wav := WAV(make([]byte, 100), 24000)
	if string(wav[:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" || len(wav) != 144 {
		t.Fatalf("header: %q", wav[:44])
	}
	if rate := binary.LittleEndian.Uint32(wav[24:28]); rate != 24000 {
		t.Fatalf("rate %d", rate)
	}
	if n := binary.LittleEndian.Uint32(wav[40:44]); n != 100 {
		t.Fatalf("%d data bytes", n)
	}
}
