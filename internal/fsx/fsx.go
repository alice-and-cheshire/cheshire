// Package fsx writes files for the hub (phrase cache), internal/people (profiles, memory,
// schedule marks in CHESHIRE_VOICE_DIR) and the station (token, alarms, update mark).
package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// WriteFileAtomic writes the whole file or nothing: a temp file next to it (0600), fsync,
// rename and fsync of the directory. Without the fsyncs a rename survives only a process crash:
// stations get unplugged, and after that ext4 left an empty file in place of the old one
// (library audit, libraries.md §3.5). For the station token that means losing the hub, for an
// alarm it means oversleeping.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(dir)
}

// syncDir flushes the directory entry (the rename itself) to disk. File systems that cannot
// fsync a directory answer EINVAL or ENOTSUP: there the rename is all that can be done.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	cerr := d.Close()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		err = nil
	}
	return errors.Join(err, cerr)
}
