package pcmle

import (
	"bytes"
	"math"
	"testing"
)

func TestInt16(t *testing.T) {
	s := []int16{0, 1, -1, math.MaxInt16, math.MinInt16, 0x1234}
	b := Int16Bytes(s)
	want := []byte{0, 0, 1, 0, 0xff, 0xff, 0xff, 0x7f, 0x00, 0x80, 0x34, 0x12}
	if !bytes.Equal(b, want) {
		t.Fatalf("Int16Bytes = % x", b)
	}
	if got := DecodeInt16(append(b, 0x55)); len(got) != len(s) {
		t.Fatalf("partial sample included: %v", got)
	} else {
		for i := range s {
			if got[i] != s[i] {
				t.Fatalf("DecodeInt16[%d] = %d, want %d", i, got[i], s[i])
			}
		}
	}
	if got := AppendInt16([]byte{9}, []int16{-2}); !bytes.Equal(got, []byte{9, 0xfe, 0xff}) {
		t.Fatalf("AppendInt16 = % x", got)
	}
}

func TestFloat32(t *testing.T) {
	v := []float32{0, 1, -2.5, float32(math.Inf(1))}
	b := Float32Bytes(v)
	if len(b) != 16 || !bytes.Equal(b[4:8], []byte{0, 0, 0x80, 0x3f}) {
		t.Fatalf("Float32Bytes = % x", b)
	}
	got, err := DecodeFloat32(b)
	if err != nil {
		t.Fatal(err)
	}
	for i := range v {
		if got[i] != v[i] {
			t.Fatalf("DecodeFloat32[%d] = %v, want %v", i, got[i], v[i])
		}
	}
	if _, err := DecodeFloat32([]byte{1, 2, 3}); err == nil {
		t.Fatal("a buffer not divisible by 4 must be an error")
	}
	if got := AppendFloat32([]byte{7}, []float32{1}); !bytes.Equal(got, []byte{7, 0, 0, 0x80, 0x3f}) {
		t.Fatalf("AppendFloat32 = % x", got)
	}
}

func TestInt32Bytes(t *testing.T) {
	if got := Int32Bytes(-2); !bytes.Equal(got, []byte{0xfe, 0xff, 0xff, 0xff}) {
		t.Fatalf("Int32Bytes = % x", got)
	}
}
