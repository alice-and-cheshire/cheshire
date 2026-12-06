package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

// On the Mini libtflite.so sits next to libyandex_evil.so in /data/cheshire/lib: it
// must be looked for there first, with the stock search as the fallback.
func TestTFLiteCandidatesFollowYevilLib(t *testing.T) {
	got := tfliteCandidates("/data/cheshire/lib/libyandex_evil.so")
	if !slices.Equal(got, []string{"/data/cheshire/lib/libtflite.so", ""}) {
		t.Fatalf("candidates %q", got)
	}
	if got := tfliteCandidates(""); !slices.Equal(got, []string{""}) {
		t.Fatalf("without yevil %q", got)
	}
}

func TestSharedTFLiteOpensOnceAndFallsBack(t *testing.T) {
	var tried []string
	s := &sharedTFLite{paths: []string{"/a/libtflite.so", ""}, open: func(p string) (*tflite.Library, error) {
		tried = append(tried, p)
		if p == "" {
			return &tflite.Library{}, nil
		}
		return nil, errors.New("no file")
	}}
	for range 3 {
		if lib, err := s.get(); lib == nil || err != nil {
			t.Fatalf("get: %v %v", lib, err)
		}
	}
	if !slices.Equal(tried, []string{"/a/libtflite.so", ""}) {
		t.Fatalf("opens %q", tried)
	}
	bad := &sharedTFLite{paths: []string{""}, open: func(string) (*tflite.Library, error) { return nil, tflite.ErrUnavailable }}
	if _, err := bad.get(); !errors.Is(err, tflite.ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
}

// noTFLite: there is no libtflite.so (dev machine): TFLite models end up FAILED.
func noTFLite() (*tflite.Library, error) { return nil, tflite.ErrUnavailable }
