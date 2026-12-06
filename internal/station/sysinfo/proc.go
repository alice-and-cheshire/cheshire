// proc.go: CPU load and firmware processes from /proc. Percentages are computed over the
// interval between two snapshots (Sampler), so the first report after start is all zeros.
package sysinfo

import (
	"bytes"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// clockTicks is USER_HZ, the time unit of /proc/<pid>/stat. 100 on the speakers' ARM kernels.
const clockTicks = 100

// Process is one firmware process.
type Process struct {
	Name       string
	PID        int
	RSSBytes   uint64
	CPUPercent float32 // over the interval, all cores: 100 means the whole machine is busy
	Uptime     time.Duration
	Threads    uint32
}

// procStat is what we need from /proc/<pid>/stat and status.
type procStat struct {
	ticks      uint64 // utime + stime
	startTicks uint64
	threads    uint32
	rssBytes   uint64
}

// FindPIDs returns processes whose executable name (argv[0] without the directory) equals
// name. A substring match will not do: "cheshire-audiod" would also match the arguments of another
// process, and killAudiod would kill it.
func (r *Reader) FindPIDs(name string) []int {
	entries, err := fs.ReadDir(r.fsys(), "proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cmdline, err := r.readFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || len(cmdline) == 0 {
			continue
		}
		argv0, _, _ := bytes.Cut(cmdline, []byte{0})
		if path.Base(string(argv0)) == name {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

func (r *Reader) procStat(pid int) (procStat, bool) {
	dir := "/proc/" + strconv.Itoa(pid)
	raw, err := r.readFile(dir + "/stat")
	if err != nil {
		return procStat{}, false
	}
	st, ok := parseProcStat(string(raw))
	if !ok {
		return procStat{}, false
	}
	if status, err := r.readFile(dir + "/status"); err == nil {
		st.rssBytes = parseVmRSS(string(status))
	}
	return st, true
}

// parseProcStat reads the fields after the name in parentheses: the name may contain spaces and parentheses,
// so we cut at the last ")". Field numbers are from proc(5): 14 utime, 15 stime,
// 20 num_threads, 22 starttime.
func parseProcStat(s string) (procStat, bool) {
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return procStat{}, false
	}
	f := strings.Fields(s[i+1:]) // f[0] is field 3 (state)
	field := func(n int) (uint64, bool) {
		idx := n - 3
		if idx < 0 || idx >= len(f) {
			return 0, false
		}
		v, err := strconv.ParseUint(f[idx], 10, 64)
		return v, err == nil
	}
	utime, ok1 := field(14)
	stime, ok2 := field(15)
	threads, ok3 := field(20)
	start, ok4 := field(22)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return procStat{}, false
	}
	return procStat{ticks: utime + stime, startTicks: start, threads: uint32(threads)}, true
}

// parseVmRSS returns VmRSS from /proc/<pid>/status in bytes.
func parseVmRSS(s string) uint64 {
	for _, line := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			if kb, ok := firstUint(v); ok {
				return kb * 1024
			}
		}
	}
	return 0
}

// cpuTimes reads the "cpu" line of /proc/stat: total ticks of all cores and how many of them were idle.
func (r *Reader) cpuTimes() (total, idle uint64, ok bool) {
	b, err := r.readFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0, false
	}
	for i, s := range f[1:] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		// guest and guest_nice are already counted in user and nice
		if i < 8 {
			total += v
		}
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	return total, idle, true
}

// Sampler computes percentages over the interval between Sample calls.
type Sampler struct {
	r     *Reader
	names []string

	prevTotal, prevIdle uint64
	prevProc            map[int]uint64 // process ticks of the previous snapshot
}

// NewSampler watches processes named names.
func NewSampler(r *Reader, names ...string) *Sampler {
	return &Sampler{r: r, names: names, prevProc: map[int]uint64{}}
}

// Sample returns CPU load and processes. A process that appeared after the previous
// snapshot (a restart) gets 0 %, not all the ticks since it was born.
func (s *Sampler) Sample() (cpuPercent float32, procs []Process) {
	total, idle, ok := s.r.cpuTimes()
	var dTotal uint64
	if ok && s.prevTotal > 0 && total > s.prevTotal {
		dTotal = total - s.prevTotal
		busy := dTotal - min(idle-s.prevIdle, dTotal)
		cpuPercent = float32(busy) * 100 / float32(dTotal)
	}
	if ok {
		s.prevTotal, s.prevIdle = total, idle
	}
	uptime := s.r.Uptime()
	seen := map[int]uint64{}
	for _, name := range s.names {
		for _, pid := range s.r.FindPIDs(name) {
			st, ok := s.r.procStat(pid)
			if !ok {
				continue
			}
			p := Process{Name: name, PID: pid, RSSBytes: st.rssBytes, Threads: st.threads}
			if started := time.Duration(st.startTicks) * time.Second / clockTicks; uptime > started {
				p.Uptime = uptime - started
			}
			if prev, ok := s.prevProc[pid]; ok && dTotal > 0 && st.ticks >= prev {
				p.CPUPercent = float32(st.ticks-prev) * 100 / float32(dTotal)
			}
			seen[pid] = st.ticks
			procs = append(procs, p)
		}
	}
	s.prevProc = seen
	return cpuPercent, procs
}
