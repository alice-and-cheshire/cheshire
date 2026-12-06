// Package sysinfo is what the speaker knows about itself: radio, temperature, memory, load,
// disk and firmware processes. Everything is read from the stock procfs/sysfs (names taken from
// hardware.md, phase 0); the file system, running tools and statfs are replaceable, so
// parsing is tested on samples from live speakers without a speaker.
package sysinfo

import (
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Reader is the source of the data. Zero fields mean the real system.
type Reader struct {
	// FS is the file system root (paths without the leading "/"); nil means os.DirFS("/").
	FS fs.FS
	// Run runs a tool and returns its stdout; nil means exec.Command.
	Run func(name string, args ...string) ([]byte, error)
	// Statfs returns free and total bytes of a partition; nil means the system statfs.
	Statfs func(path string) (free, total uint64, err error)
}

func (r *Reader) fsys() fs.FS {
	if r.FS != nil {
		return r.FS
	}
	return os.DirFS("/")
}

func (r *Reader) readFile(path string) ([]byte, error) {
	return fs.ReadFile(r.fsys(), strings.TrimPrefix(path, "/"))
}

func (r *Reader) run(name string, args ...string) ([]byte, error) {
	if r.Run != nil {
		return r.Run(name, args...)
	}
	return exec.Command(name, args...).Output()
}

// Float reads a number from a one-line sysfs file; false if there is no file or no number in it.
func (r *Reader) Float(path string) (float64, bool) {
	b, err := r.readFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	return v, err == nil
}

// TempC is the thermal zone temperature; drivers write millidegrees.
func (r *Reader) TempC(path string) float32 {
	v, _ := r.Float(path)
	if v > 1000 {
		return float32(v / 1000)
	}
	return float32(v)
}

// MemAvailable is MemAvailable from /proc/meminfo, in bytes.
func (r *Reader) MemAvailable() uint64 {
	b, err := r.readFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			if kb, ok := firstUint(v); ok {
				return kb * 1024
			}
		}
	}
	return 0
}

// LoadAvg1 is the one-minute load average.
func (r *Reader) LoadAvg1() float32 {
	b, err := r.readFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	return parseFloat32(fields[0])
}

// Uptime is the time since system boot (/proc/uptime): a reboot shows in it, unlike
// in cheshired's lifetime.
func (r *Reader) Uptime() time.Duration {
	b, err := r.readFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return time.Duration(v * float64(time.Second))
}

// Disk returns free and total bytes of the partition at path.
func (r *Reader) Disk(path string) (free, total uint64, ok bool) {
	statfs := r.Statfs
	if statfs == nil {
		statfs = systemStatfs
	}
	free, total, err := statfs(path)
	return free, total, err == nil
}

func firstUint(s string) (uint64, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseUint(fields[0], 10, 64)
	return v, err == nil
}
