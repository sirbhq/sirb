package cloud

import (
	"encoding/json"
	"os"

	"github.com/sirbhq/sirb/internal/config"
	"math"
	"sync"
	"testing"
	"time"
)

func spendEnv(t *testing.T) *time.Location {
	t.Helper()
	t.Setenv("SIRB_HOME", t.TempDir())
	loc := time.FixedZone("test", 2*3600)
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	return loc
}

// appendRaw writes a ledger line without Record's dedup, for odd histories.
func appendRaw(m string, s State, p float64, at time.Time) error {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(spendPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(spendLine{Machine: m, State: s, PriceUSD: p, At: at.UTC()})
	_, err = f.Write(append(b, '\n'))
	return err
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestTodaySpend(t *testing.T) {
	loc := spendEnv(t)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	// a: 22:00 on the 5th to 01:00 on the 6th at $1/h: one hour counts on the 6th.
	// b: running since 10:00 on the 6th at $0.5/h, now is 12:00: 2 h.
	for _, r := range []struct {
		m  string
		s  State
		p  float64
		at time.Time
	}{
		{"a", Running, 1, at(5, 22, 0)},
		{"b", Running, 0.5, at(6, 10, 0)},
		{"a", Gone, 1, at(6, 1, 0)},
	} {
		if err := Record(r.m, r.s, r.p, r.at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Today(at(6, 12, 0))
	if err != nil || !near(got, 2.0) {
		t.Fatalf("Today = %v, %v; want 2.0", got, err)
	}
	// The 5th sees a's first two hours, and b not yet.
	if got, _ := Today(at(5, 23, 59)); !near(got, 1+59.0/60) {
		t.Fatalf("Today on the 5th = %v", got)
	}
}

func TestLimitSurvivesRestart(t *testing.T) {
	loc := spendEnv(t)
	t0 := time.Date(2026, 12, 6, 8, 0, 0, 0, loc)
	Record("a", Running, 0.42, t0)
	now := t0.Add(time.Hour)
	first, _ := Today(now)
	second, err := Today(now)
	if err != nil || !near(first, 0.42) || first != second {
		t.Fatalf("Today = %v then %v, %v", first, second, err)
	}
}

func TestRecordDedup(t *testing.T) {
	loc := spendEnv(t)
	t0 := time.Date(2026, 12, 6, 8, 0, 0, 0, loc)
	for _, s := range []State{Running, Running, Stopped, Stopped, Running} {
		if err := Record("a", s, 1, t0); err != nil {
			t.Fatal(err)
		}
	}
	Record("b", Running, 1, t0) // another Machine's state does not dedup against a
	lines, _ := readSpend()
	if len(lines) != 4 {
		t.Fatalf("%d lines, want 4: %+v", len(lines), lines)
	}
}

func TestRecordConcurrent(t *testing.T) {
	loc := spendEnv(t)
	t0 := time.Date(2026, 12, 6, 8, 0, 0, 0, loc)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); Record("a", Running, 1, t0) }()
	}
	wg.Wait()
	if lines, _ := readSpend(); len(lines) != 1 {
		t.Fatalf("%d lines, want 1", len(lines))
	}
}

// TestTodayEdgeCases pins the cases the daily limit rests on. Local zone is
// UTC+2; now is 6 Dec 12:00 local; prices are $1/h unless noted.
func TestTodayEdgeCases(t *testing.T) {
	loc := spendEnv(t)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	type rec struct {
		m  string
		s  State
		p  float64
		at time.Time
	}
	for _, c := range []struct {
		name string
		recs []rec
		want float64
	}{
		{"running since before midnight, no stop: counts from 00:00", []rec{{"a", Running, 1, at(4, 9, 0)}}, 12},
		{"running, gone, running again: both spans", []rec{
			{"a", Running, 1, at(6, 1, 0)}, {"a", Gone, 1, at(6, 3, 0)}, {"a", Running, 2, at(6, 10, 0)}}, 2 + 4},
		{"duplicate running lines count once", []rec{
			{"a", Running, 1, at(6, 10, 0)}, {"a", Running, 1, at(6, 10, 0)}}, 2},
		{"out-of-order records are ordered by time", []rec{
			{"a", Gone, 1, at(6, 3, 0)}, {"a", Running, 1, at(6, 1, 0)}}, 2},
	} {
		t.Setenv("SIRB_HOME", t.TempDir())
		for _, r := range c.recs {
			if err := appendRaw(r.m, r.s, r.p, r.at); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := Today(at(6, 12, 0)); err != nil || !near(got, c.want) {
			t.Errorf("%s: Today = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

func TestLast(t *testing.T) {
	spendEnv(t)
	if _, _, ok := Last("a"); ok {
		t.Fatal("empty ledger has a last line")
	}
	t0 := time.Unix(1_000_000, 0)
	Record("a", Running, 1, t0)
	Record("b", Running, 1, t0)
	Record("a", Stopped, 1, t0.Add(time.Hour))
	Record("a", Stopped, 1, t0.Add(2*time.Hour)) // dedup: since stays
	if st, at, ok := Last("a"); !ok || st != Stopped || !at.Equal(t0.Add(time.Hour)) {
		t.Fatal(st, at, ok)
	}
}
