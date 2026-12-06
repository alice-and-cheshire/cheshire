// cheshire-logrotated rotates logs on the speaker.
//
// Why: quasar_launcher2 writes task logs (/data/quasar/logs/*.log) and keeps
// the file open, and the stock firmware has no rotation at all. An audio engine
// failure on Mini 1 (2026-10-25) wrote ~700 KB/s of errors and filled the whole
// partition within an hour: the speaker died and self-update could not download the bundle.
//
// How: copytruncate, the same as logrotate copytruncate=True: a copy to
// *.log.1 (overwritten), then the original is truncated. The inode stays the same,
// so the launcher's open descriptor keeps writing from zero. Deleting or renaming
// an open file does not help: the launcher keeps writing to the renamed inode.
//
// Threshold: -max (4 MB by default). The copy of the previous generation is capped
// at the threshold, so a log takes at most 2×max per file. It is checked every
// -interval seconds: with hundreds of KB/s of errors the file grows between
// checks, but the order of magnitude stays megabytes.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	// /data/cheshire/logs is where the Mini's start-audiod and start-cheshired wrappers write. This
	// directory was not rotated: on 2026-11-06 it held 19 MB of an 87 MB partition.
	dirs := flag.String("dir", "/data/quasar/logs,/data/cheshire/logs", "comma-separated log directories")
	max := flag.Int64("max", 4<<20, "rotation threshold of one log, bytes")
	interval := flag.Duration("interval", 30*time.Second, "check interval")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	var rots []rotator
	for _, dir := range strings.Split(*dirs, ",") {
		rots = append(rots, rotator{dir: dir, max: *max, log: log})
	}
	log.Info("logrotated starting", "dir", *dirs, "max", *max, "interval", interval.String())
	for {
		for _, rot := range rots {
			n, err := rot.pass()
			if err != nil {
				log.Warn("rotation pass", "dir", rot.dir, "err", err)
			} else if n > 0 {
				log.Info("rotation", "dir", rot.dir, "files", n)
			}
		}
		time.Sleep(*interval)
	}
}

// rotator is one pass over a directory: logs above the threshold get rotated.
type rotator struct {
	dir string
	max int64
	log *slog.Logger
}

// pass returns the number of rotated files. A directory error is not fatal:
// the speaker lives without rotation, we try again on the next tick.
func (r rotator) pass() (int, error) {
	es, err := os.ReadDir(r.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // on this speaker the logs live only in the other directory
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range es {
		name := e.Name()
		if filepath.Ext(name) != ".log" {
			continue // .log.1 and the rest are left alone: they are already rotated
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() <= r.max {
			continue
		}
		if err := rotate(filepath.Join(r.dir, name), r.max); err != nil {
			r.log.Warn("rotation", "file", name, "err", err)
			continue
		}
		n++
	}
	return n, nil
}

// rotate is copytruncate of one file: a copy to .log.1, the original to zero.
func rotate(path string, max int64) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	// Write through tmp+rename: an interrupted copy does not leave a broken .1.
	// Only the tail of an oversized log is copied: if the file is far above the threshold
	// (a burst of failures between ticks), the fresh end matters more than the beginning.
	offset := int64(0)
	if size, _ := src.Seek(0, io.SeekEnd); size > max {
		offset = size - max
	}
	if _, err := src.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	tmp := path + ".1.tmp"
	dst, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	dst1 := path + ".1"
	if err := os.Rename(tmp, dst1); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %s: %w", dst1, err)
	}
	// Truncate the same inode: the launcher's open descriptor keeps
	// working, the file is just emptied.
	return os.Truncate(path, 0)
}
