package usage

import (
	"math"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

func withMachine(t *testing.T, m MachineStatus) {
	t.Helper()
	old := machine
	machine = func() (MachineStatus, error) { return m, nil }
	t.Cleanup(func() { machine = old })
}

func TestLocalFull(t *testing.T) {
	g := config.Global{
		Full:     config.Thresholds{Memory: 80, Disk: 80, CPU: 80},
		Headroom: config.HeadroomCfg{MemoryGB: 4},
	}
	cases := []struct {
		name string
		m    MachineStatus
		full bool
		why  string
	}{
		{"memory", MachineStatus{MemPct: 85, DiskPct: 50, CPUPct: 50, MemAvailGB: 10}, true, "memory 85% ≥ 80%"},
		{"disk", MachineStatus{MemPct: 50, DiskPct: 91, CPUPct: 50, MemAvailGB: 10}, true, "disk 91% ≥ 80%"},
		{"cpu", MachineStatus{MemPct: 50, DiskPct: 50, CPUPct: 80, MemAvailGB: 10}, true, "cpu 80% ≥ 80%"},
		{"fine", MachineStatus{MemPct: 50, DiskPct: 50, CPUPct: 50, MemAvailGB: 10}, false, ""},
		{"headroom", MachineStatus{MemPct: 50, DiskPct: 50, CPUPct: 50, MemAvailGB: 3}, true, "free memory 3.0 GB < 4 GB headroom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withMachine(t, c.m)
			full, why := LocalFull(g)
			if full != c.full || why != c.why {
				t.Fatalf("got %v %q, want %v %q", full, why, c.full, c.why)
			}
		})
	}
}

func TestAgentUsageSumsChildren(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30 & sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	time.Sleep(300 * time.Millisecond) // let sh fork

	u, err := Agent(cmd.Process.Pid, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if u.MemMB <= 0 || u.Procs < 2 {
		t.Fatalf("usage = %+v, want MemMB > 0 and 2+ processes", u)
	}
}

func TestDiskCached(t *testing.T) {
	dir := t.TempDir()
	if err := writeBytes(dir+"/a", 2<<20); err != nil {
		t.Fatal(err)
	}
	a, _ := Agent(0, dir)
	if a.DiskMB != 2 {
		t.Fatalf("DiskMB = %d, want 2", a.DiskMB)
	}
	if err := writeBytes(dir+"/b", 2<<20); err != nil {
		t.Fatal(err)
	}
	if b, _ := Agent(0, dir); b.DiskMB != 2 {
		t.Fatalf("cached DiskMB = %d, want 2 (30s cache)", b.DiskMB)
	}
}

func writeBytes(path string, n int) error {
	return os.WriteFile(path, make([]byte, n), 0o644)
}

func TestAgentCPUIsCurrent(t *testing.T) {
	pid := os.Getpid()
	cpuSecs := func() float64 {
		var r syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &r)
		return float64(r.Utime.Nano()+r.Stime.Nano()) / 1e9
	}
	if _, err := Agent(pid, ""); err != nil {
		t.Fatal(err)
	}
	c0, t0 := cpuSecs(), time.Now()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); {
	}
	busy, _ := Agent(pid, "")
	want := (cpuSecs() - c0) / time.Since(t0).Seconds() * 100 / float64(runtime.NumCPU())
	// Within 30%, or 1.5 points when a loaded machine leaves the loop little CPU.
	if d := math.Abs(busy.CPUPct - want); d > math.Max(want*0.3, 1.5) {
		t.Fatalf("busy %.0f%%, want about %.0f%% (this process's use over the last half second)", busy.CPUPct, want)
	}
}

func TestMachineCPUIsAShare(t *testing.T) {
	for i := 0; i < 2; i++ {
		m, err := Machine()
		if err != nil {
			t.Fatal(err)
		}
		if m.CPUPct < 0 || m.CPUPct > 100 {
			t.Fatalf("cpu %.0f%%: want 0-100", m.CPUPct)
		}
	}
}
