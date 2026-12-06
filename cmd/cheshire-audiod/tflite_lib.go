// tflite_lib.go: one libtflite.so per process for all of audiod's TFLite models.
//
// libyandex_evil.so pulls in libtflite.so from its own directory by itself (yevil.Open
// loads it first). Our models (RNNT, ECAPA, age/gender) open the same
// library by the same path: dlopen returns the handle already loaded, no extra code pages.
// Each model used to call tflite.Open(""), which looked for the library only in
// the stock directories: on the Mini it is not there (only /data/cheshire/lib, our own build
// next to the newer glibc), and voiceprints with RNNT on the Mini could only end up FAILED.
package main

import (
	"errors"
	"path/filepath"
	"sync"

	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

// tfliteCandidates are the libtflite.so paths in order: from the libyandex_evil directory,
// then the stock search (an empty path = tflite.DefaultSearchPaths).
func tfliteCandidates(yevilLib string) []string {
	if yevilLib == "" {
		return []string{""}
	}
	return []string{filepath.Join(filepath.Dir(yevilLib), "libtflite.so"), ""}
}

// sharedTFLite: the library opens with the first model that needs it and
// lives until the process ends: the Library must not be unloaded before the graphs.
type sharedTFLite struct {
	once  sync.Once
	paths []string
	open  func(path string) (*tflite.Library, error)
	lib   *tflite.Library
	err   error
}

func newSharedTFLite(yevilLib string) *sharedTFLite {
	return &sharedTFLite{paths: tfliteCandidates(yevilLib), open: tflite.Open}
}

// get returns the shared library or the first reason it is missing.
func (s *sharedTFLite) get() (*tflite.Library, error) {
	s.once.Do(func() {
		var errs []error
		for _, p := range s.paths {
			lib, err := s.open(p)
			if err == nil {
				s.lib = lib
				return
			}
			errs = append(errs, err)
		}
		s.err = errors.Join(errs...)
	})
	return s.lib, s.err
}
