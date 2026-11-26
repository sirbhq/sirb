// Package usage measures the laptop and each Agent's resource use, and
// decides when the laptop is Full.
package usage

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/sirbhq/sirb/internal/config"
)

const gb = 1 << 30

var cpuSampled atomic.Bool

// MachineStatus is the laptop's current load.
type MachineStatus struct {
	Name       string // "laptop"
	MemPct     float64
	DiskPct    float64 // of the filesystem holding $SIRB_HOME
	CPUPct     float64 // share of all cores busy, 0-100
	MemTotalGB float64
	MemAvailGB float64
}

// machine reads the laptop. Tests replace it.
var machine = Machine

// Machine reads the laptop's memory, disk and CPU.
func Machine() (MachineStatus, error) {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return MachineStatus{}, err
	}
	home := config.Home()
	if err := os.MkdirAll(home, 0o700); err != nil {
		return MachineStatus{}, err
	}
	du, err := disk.Usage(home)
	if err != nil {
		return MachineStatus{}, err
	}
	// The first reading in a process needs a short sample; later ones
	// cover the time since the previous call.
	window := time.Duration(0)
	if !cpuSampled.Swap(true) {
		window = 200 * time.Millisecond
	}
	busy, err := cpu.Percent(window, false)
	if err != nil || len(busy) == 0 {
		return MachineStatus{}, fmt.Errorf("cpu: %v", err)
	}
	return MachineStatus{
		Name:       "laptop",
		MemPct:     vm.UsedPercent,
		DiskPct:    du.UsedPercent,
		CPUPct:     busy[0],
		MemTotalGB: float64(vm.Total) / gb,
		MemAvailGB: float64(vm.Available) / gb,
	}, nil
}

// LocalFull reports whether the laptop is Full, with the reason, such as
// "memory 83% ≥ 80%". It is also Full when free memory is below the
// Headroom. A laptop that can't be measured is not Full.
func LocalFull(g config.Global) (full bool, reason string) {
	m, err := machine()
	if err != nil {
		return false, ""
	}
	if full, reason := Full(m, g); full {
		return full, reason
	}
	if m.MemAvailGB < g.Headroom.MemoryGB {
		return true, fmt.Sprintf("free memory %.1f GB < %.0f GB headroom", m.MemAvailGB, g.Headroom.MemoryGB)
	}
	return false, ""
}

// Full reports whether m is over a Full threshold, and which one.
func Full(m MachineStatus, g config.Global) (bool, string) {
	switch {
	case m.MemPct >= g.Full.Memory:
		return true, fmt.Sprintf("memory %.0f%% ≥ %.0f%%", m.MemPct, g.Full.Memory)
	case m.DiskPct >= g.Full.Disk:
		return true, fmt.Sprintf("disk %.0f%% ≥ %.0f%%", m.DiskPct, g.Full.Disk)
	case m.CPUPct >= g.Full.CPU:
		return true, fmt.Sprintf("cpu %.0f%% ≥ %.0f%%", m.CPUPct, g.Full.CPU)
	}
	return false, ""
}

// AgentUsage is what one Agent's processes and Worktree use.
type AgentUsage struct {
	CPUPct float64 // share of the whole laptop's CPU, 0-100
	MemMB  int
	DiskMB int
	Procs  int // processes counted: the pane process and its descendants
}

const diskTTL = 30 * time.Second

var disks = struct {
	sync.Mutex
	m map[string]diskEntry
}{m: map[string]diskEntry{}}

type diskEntry struct {
	mb int
	at time.Time
}

// Agent sums CPU and memory over the pane process pid and all its
// descendants, and measures the Worktree's size. A pid of 0 (no process)
// skips the process part. The Worktree size is cached for 30s per path.
func Agent(pid int, worktree string) (AgentUsage, error) {
	var u AgentUsage
	if pid > 0 {
		err := walkTree(pid, func(p *process.Process) {
			u.Procs++
			u.CPUPct += cpuPct(p)
			if mi, err := p.MemoryInfo(); err == nil && mi != nil {
				u.MemMB += int(mi.RSS >> 20)
			}
		})
		if err != nil {
			return u, err
		}
		if u.MemMB == 0 && u.Procs > 0 {
			u.MemMB = 1 // RSS under 1 MB still means running
		}
	}
	u.DiskMB = diskMB(worktree)
	return u, nil
}

type cpuSample struct {
	secs float64 // user + system CPU seconds
	at   time.Time
}

var cpuPrev = struct {
	sync.Mutex
	m map[int32]cpuSample
}{m: map[int32]cpuSample{}}

// cpuPct is p's share of the whole laptop's CPU (0-100) since the last call for it,
// or its lifetime average on the first call.
func cpuPct(p *process.Process) float64 {
	t, err := p.Times()
	if err != nil {
		return 0
	}
	secs, now := t.User+t.System, time.Now()
	cpuPrev.Lock()
	prev, ok := cpuPrev.m[p.Pid]
	if len(cpuPrev.m) > 4096 { // ponytail: drop all samples rather than track exited pids
		cpuPrev.m = map[int32]cpuSample{}
	}
	cpuPrev.m[p.Pid] = cpuSample{secs, now}
	cpuPrev.Unlock()
	if dt := now.Sub(prev.at).Seconds(); ok && dt > 0 && secs >= prev.secs {
		return (secs - prev.secs) / dt * 100 / float64(runtime.NumCPU())
	}
	c, _ := p.CPUPercent()
	return c / float64(runtime.NumCPU())
}

// walkTree calls fn on the process pid and every process below it.
func walkTree(pid int, fn func(*process.Process)) error {
	root, err := process.NewProcess(int32(pid))
	if err != nil {
		return err
	}
	kids := childPids()
	var walk func(p *process.Process)
	walk = func(p *process.Process) {
		fn(p)
		for _, k := range kids[p.Pid] {
			if c, err := process.NewProcess(k); err == nil {
				walk(c)
			}
		}
	}
	walk(root)
	return nil
}

// childPids maps each pid to its children's pids, from one `ps` run.
// gopsutil's Children reads every process's parent one by one, for every
// process in the tree: seconds on a Mac with a thousand processes.
func childPids() map[int32][]int32 {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	m := map[int32][]int32{}
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil && pid != ppid {
			m[int32(ppid)] = append(m[int32(ppid)], int32(pid))
		}
	}
	return m
}

// Proc is one process: its executable name and its argv.
type Proc struct {
	Pid     int
	Name    string
	Args    []string
	Started time.Time
}

// Procs lists the process pid and every process below it, parents first. A
// process that exits while being read is listed with what could be read.
func Procs(pid int) ([]Proc, error) {
	var out []Proc
	err := walkTree(pid, func(p *process.Process) {
		pr := Proc{Pid: int(p.Pid)}
		pr.Name, _ = p.Name()
		pr.Args, _ = p.CmdlineSlice()
		if ms, err := p.CreateTime(); err == nil {
			pr.Started = time.UnixMilli(ms)
		}
		out = append(out, pr)
	})
	return out, err
}

func diskMB(path string) int {
	disks.Lock()
	defer disks.Unlock()
	if e, ok := disks.m[path]; ok && time.Since(e.at) < diskTTL {
		return e.mb
	}
	var total int64
	filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	mb := int(total >> 20)
	disks.m[path] = diskEntry{mb, time.Now()}
	return mb
}
