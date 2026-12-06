// Package pcmle converts samples to and from little-endian: int16 (S16LE, audio between hub and
// station) and float32/int32 (station model tensors, voice prints). Shared by station and hub, it
// imports nothing from the module: there were five copies of these loops on each side
// (libraries.md §5).
package pcmle

import (
	"encoding/binary"
	"fmt"
	"math"
)

// AppendInt16 appends the samples to dst as S16LE.
func AppendInt16(dst []byte, s []int16) []byte {
	for _, v := range s {
		dst = binary.LittleEndian.AppendUint16(dst, uint16(v))
	}
	return dst
}

// Int16Bytes returns the samples in a new S16LE slice.
func Int16Bytes(s []int16) []byte {
	return AppendInt16(make([]byte, 0, 2*len(s)), s)
}

// DecodeInt16 turns S16LE into samples; an odd last byte (a partial sample) is dropped. Callers
// that treat a partial sample as an error check the parity themselves.
func DecodeInt16(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// AppendFloat32 appends the values to dst as little-endian float32.
func AppendFloat32(dst []byte, v []float32) []byte {
	for _, f := range v {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(f))
	}
	return dst
}

// Float32Bytes returns the values in a new little-endian float32 slice.
func Float32Bytes(v []float32) []byte {
	return AppendFloat32(make([]byte, 0, 4*len(v)), v)
}

// DecodeFloat32 turns little-endian float32 into values; a length not divisible by 4 is an error
// (a model tensor of another type, or truncated).
func DecodeFloat32(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("pcm: float32 buffer of %d bytes", len(b))
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out, nil
}

// Int32Bytes encodes one little-endian int32 (a scalar model input).
func Int32Bytes(v int32) []byte {
	return binary.LittleEndian.AppendUint32(make([]byte, 0, 4), uint32(v))
}
