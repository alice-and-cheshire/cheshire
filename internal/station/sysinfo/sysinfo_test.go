package sysinfo

import (
	"errors"
	"strconv"
	"testing"
	"testing/fstest"
	"time"
)

// procStatLine builds /proc/<pid>/stat with the given utime, stime, threads and start time.
func procStatLine(pid, comm string, utime, stime, threads, start int) string {
	// fields 3..22: state ppid pgrp session tty tpgid flags minflt cminflt majflt cmajflt
	// utime stime cutime cstime priority nice num_threads itrealvalue starttime
	return pid + " (" + comm + ") S 1 1 1 0 -1 4194560 100 0 0 0 " +
		itoa(utime) + " " + itoa(stime) + " 0 0 20 0 " + itoa(threads) + " 0 " + itoa(start) + " 30000000 1500 4294967295\n"
}

func itoa(v int) string { return strconv.Itoa(v) }

func TestSystemReadings(t *testing.T) {
	r := &Reader{FS: fstest.MapFS{
		"proc/meminfo": {Data: []byte("MemTotal:  2032068 kB\nMemFree:   100 kB\nMemAvailable:    1234 kB\n")},
		"proc/loadavg": {Data: []byte("0.52 0.40 0.31 2/180 1234\n")},
		"proc/uptime":  {Data: []byte("12345.67 40000.00\n")},
		"sys/temp":     {Data: []byte("48500\n")},
		"sys/lowtemp":  {Data: []byte("45\n")},
		"sys/lux":      {Data: []byte("0\n")},
		"sys/garbage":  {Data: []byte("nan?\n")},
	}, Statfs: func(path string) (uint64, uint64, error) {
		if path != "/data" {
			return 0, 0, errors.New("none")
		}
		return 10 << 20, 80 << 20, nil
	}}
	if got := r.MemAvailable(); got != 1234*1024 {
		t.Errorf("MemAvailable %d", got)
	}
	if got := r.LoadAvg1(); got != 0.52 {
		t.Errorf("LoadAvg1 %v", got)
	}
	if got := r.Uptime(); got != 12345670*time.Millisecond {
		t.Errorf("Uptime %v", got)
	}
	if r.TempC("/sys/temp") != 48.5 || r.TempC("/sys/lowtemp") != 45 || r.TempC("/sys/none") != 0 {
		t.Errorf("TempC")
	}
	// zero in a dark room is a measurement, not a missing sensor
	if v, ok := r.Float("/sys/lux"); !ok || v != 0 {
		t.Errorf("Float 0: %v %v", v, ok)
	}
	if _, ok := r.Float("/sys/garbage"); ok {
		t.Error("garbage read as a number")
	}
	if free, total, ok := r.Disk("/data"); !ok || free != 10<<20 || total != 80<<20 {
		t.Errorf("Disk %d %d %v", free, total, ok)
	}
	empty := &Reader{FS: fstest.MapFS{}}
	if empty.MemAvailable() != 0 || empty.LoadAvg1() != 0 || empty.Uptime() != 0 {
		t.Error("empty system")
	}
}

func TestSystemDisk(t *testing.T) {
	if _, total, ok := (&Reader{}).Disk("/"); !ok || total == 0 {
		t.Fatalf("statfs /: %d %v", total, ok)
	}
}

func TestParseProcStatNameWithSpaces(t *testing.T) {
	st, ok := parseProcStat(procStatLine("42", "cheshire) (x y", 30, 12, 9, 500))
	if !ok || st.ticks != 42 || st.threads != 9 || st.startTicks != 500 {
		t.Fatalf("%+v %v", st, ok)
	}
	if _, ok := parseProcStat("42 (short) S 1"); ok {
		t.Fatal("short line")
	}
}

// Processes are found by executable name, percentages are over the interval between snapshots.
func TestSamplerProcesses(t *testing.T) {
	mfs := fstest.MapFS{
		"proc/stat":         {Data: []byte("cpu  1000 0 500 8000 500 0 0 0 0 0\ncpu0 1 2 3 4\n")},
		"proc/uptime":       {Data: []byte("100.00 300.00\n")},
		"proc/10/cmdline":   {Data: []byte("/data/cheshire/bin/cheshired\x00-hub\x00x\x00")},
		"proc/10/stat":      {Data: []byte(procStatLine("10", "cheshired", 100, 50, 12, 2000))},
		"proc/10/status":    {Data: []byte("Name:\tcheshired\nVmRSS:\t   20480 kB\n")},
		"proc/11/cmdline":   {Data: []byte("/data/cheshire/bin/cheshire-audiod\x00")},
		"proc/11/stat":      {Data: []byte(procStatLine("11", "cheshire-audiod", 400, 100, 30, 5000))},
		"proc/11/status":    {Data: []byte("VmRSS:\t 61440 kB\n")},
		"proc/12/cmdline":   {Data: []byte("sh\x00-c\x00cheshire-audiod\x00")}, // an argument, not the name
		"proc/self/cmdline": {Data: []byte("x")},
	}
	r := &Reader{FS: mfs}
	if pids := r.FindPIDs("cheshire-audiod"); len(pids) != 1 || pids[0] != 11 {
		t.Fatalf("FindPIDs %v", pids)
	}
	s := NewSampler(r, "cheshired", "cheshire-audiod", "cheshire-logrotated")
	cpu, procs := s.Sample()
	if cpu != 0 || len(procs) != 2 {
		t.Fatalf("first snapshot: %v %+v", cpu, procs)
	}
	a := procs[1]
	if a.Name != "cheshire-audiod" || a.RSSBytes != 61440*1024 || a.Threads != 30 || a.Uptime != 50*time.Second || a.CPUPercent != 0 {
		t.Fatalf("audiod: %+v", a)
	}
	// +1000 ticks in total, 600 of them idle; audiod +200, cheshired +50
	mfs["proc/stat"] = &fstest.MapFile{Data: []byte("cpu  1300 0 600 8500 600 0 0 0 0 0\n")}
	mfs["proc/11/stat"] = &fstest.MapFile{Data: []byte(procStatLine("11", "cheshire-audiod", 550, 150, 30, 5000))}
	mfs["proc/10/stat"] = &fstest.MapFile{Data: []byte(procStatLine("10", "cheshired", 130, 70, 12, 2000))}
	cpu, procs = s.Sample()
	if cpu != 40 {
		t.Fatalf("cpu %v", cpu)
	}
	if procs[0].CPUPercent != 5 || procs[1].CPUPercent != 20 {
		t.Fatalf("percentages: %+v", procs)
	}
}
