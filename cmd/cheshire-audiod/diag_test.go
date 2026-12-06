package main

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

type diagnosticVQE struct {
	fakeVQE
	doa    float32
	health []float32
	err    error
}

func (f *diagnosticVQE) Doa() (float32, error)         { return f.doa, f.err }
func (f *diagnosticVQE) MicHealth() ([]float32, error) { return f.health, f.err }

func TestMicHealthCopiedOnChange(t *testing.T) {
	health := []float32{1, 0.5}
	vqe := &diagnosticVQE{health: health}
	e := &engine{vqe: vqe, log: slog.New(slog.DiscardHandler)}
	e.logMicHealth()
	health[0] = 0
	if e.lastMicHealth[0] != 1 {
		t.Fatal("the health snapshot shares memory with VQE")
	}
	e.logMicHealth()
	if e.lastMicHealth[0] != 0 {
		t.Fatal("the health change was not saved")
	}
}

func TestDirectionDegrees(t *testing.T) {
	for _, tc := range []struct {
		name string
		vqe  vqeFace
		want float32
		ok   bool
	}{
		{"supported", &diagnosticVQE{doa: 127.5}, 127.5, true},
		{"old firmware", &diagnosticVQE{err: yevil.ErrUnavailable}, 0, false},
		{"ordinary fake", &fakeVQE{}, 0, false},
		{"failure", &diagnosticVQE{err: errors.New("broken")}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &engine{vqe: tc.vqe}
			e.log = slog.New(slog.DiscardHandler)
			got, ok := e.directionDegrees()
			if got != tc.want || ok != tc.ok {
				t.Fatalf("direction = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
