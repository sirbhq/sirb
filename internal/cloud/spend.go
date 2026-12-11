package cloud

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

// spendLine is one line of ~/.sirb/spend.jsonl: a Machine's state change.
type spendLine struct {
	Machine  string    `json:"machine"`
	State    State     `json:"state"`
	PriceUSD float64   `json:"price_usd"`
	At       time.Time `json:"at"`
}

func spendPath() string { return filepath.Join(config.Home(), "spend.jsonl") }

func readSpend() ([]spendLine, error) {
	f, err := os.Open(spendPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []spendLine
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l spendLine
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Machine != "" { // skip a torn line
			out = append(out, l)
		}
	}
	return out, sc.Err()
}

// Record appends a state change of machine to the spend ledger, and only when
// the state differs from the last line for that Machine. Safe across
// processes: the check and the append happen under a flock, and each line is
// one O_APPEND write.
func Record(machine string, state State, priceUSD float64, at time.Time) error {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(config.Home(), "spend.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)

	lines, err := readSpend()
	if err != nil {
		return err
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Machine == machine {
			if lines[i].State == state {
				return nil
			}
			break
		}
	}
	b, err := json.Marshal(spendLine{Machine: machine, State: state, PriceUSD: priceUSD, At: at.UTC()})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(spendPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Last is the ledger's last line for machine: its state and since when.
func Last(machine string) (State, time.Time, bool) {
	lines, err := readSpend()
	if err != nil {
		return "", time.Time{}, false
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Machine == machine {
			return lines[i].State, lines[i].At, true
		}
	}
	return "", time.Time{}, false
}

// Today is what Cloud Machines cost within the local calendar day of now:
// price times running time, summed over every Machine.
//
// ponytail: running time ends when sirb sees the Machine stopped or gone, so a Machine that stopped while the laptop was closed is over-counted until the laptop sees it; the limit errs toward spending less.
func Today(now time.Time) (float64, error) {
	lines, err := readSpend()
	if err != nil {
		return 0, err
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.Before(lines[j].At) })
	now = now.In(time.Local)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 0, 1)
	if now.Before(end) {
		end = now
	}
	var usd float64
	for i, l := range lines {
		if l.State != Running {
			continue
		}
		to := now // a Machine whose last record is running counts up to now
		for _, n := range lines[i+1:] {
			if n.Machine == l.Machine {
				to = n.At
				break
			}
		}
		from, to := maxTime(l.At, start), minTime(to, end)
		if to.After(from) {
			usd += l.PriceUSD * to.Sub(from).Hours()
		}
	}
	return usd, nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
