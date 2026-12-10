package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/place"
	"github.com/sirbhq/sirb/internal/usage"
)

// laptopStatus reads the laptop's load. Tests replace it.
var laptopStatus = usage.Machine

// pollStatus asks a Machine for its status once, within 5 s. Tests replace it.
var pollStatus = func(m config.Machine) (RemoteStatus, error) { return pollWithin(m, 5*time.Second) }

// errNoConsent is why a Cloud Machine is not created without a terminal.
var errNoConsent = errors.New("no Machine has room; a Cloud Machine needs your yes (run sirb new in a terminal) or a [cloud] daily_limit_usd")

// placement is where Placement puts a new Agent.
type placement struct {
	On      string // the Machine; "" when Create is set
	Note    string
	Create  string // step 4: the cloud account to create a Cloud Machine in
	Stopped bool   // On is a stopped Cloud Machine: start it first
}

// placeNew picks the Machine for a new Agent. The laptop is measured first;
// only when Placement would skip it are the other Machines looked at (and
// polled, in parallel, so the worst case is one 5 s timeout).
func placeNew(g config.Global) (placement, error) {
	laptop, err := laptopCandidate()
	if err != nil {
		return placement{On: config.Laptop}, err
	}
	// With no other Machine Choose notes only when the laptop is skipped.
	if name, note, _ := place.Choose(g, laptop, nil, nil); note == "" {
		return placement{On: name}, nil
	}
	all, err := candidates(g, g.Machines, true)
	if err != nil {
		return placement{On: config.Laptop}, err
	}
	owned, clouds := split(all)
	name, note, create := place.Choose(g, laptop, owned, clouds)
	return placement{On: name, Note: note, Create: create, Stopped: stopped(clouds, name)}, nil
}

func laptopCandidate() (place.Candidate, error) {
	ls, err := laptopStatus()
	return place.Candidate{Name: config.Laptop, Status: ls, Reachable: true}, err
}

// split separates Owned Machines from Cloud Machines, keeping the order.
func split(all []place.Candidate) (owned, clouds []place.Candidate) {
	for _, c := range all {
		if c.Cloud == "" {
			owned = append(owned, c)
		} else {
			clouds = append(clouds, c)
		}
	}
	return owned, clouds
}

func stopped(cs []place.Candidate, name string) bool {
	i := slices.IndexFunc(cs, func(c place.Candidate) bool { return c.Name == name })
	return i >= 0 && cs[i].Stopped
}

// ownedCandidates are g's Machines, in order, as wave 2 saw them.
func ownedCandidates(g config.Global) ([]place.Candidate, error) {
	return candidates(g, g.Machines, false)
}

// candidates are ms, in order. A status is the cache when under 10 s old,
// else one poll; a Machine that doesn't answer is unreachable. With
// askCloud, a Cloud Machine that doesn't answer is looked up once at its
// provider: stopped (or stopping) makes it a stopped Candidate. Agents
// counts the local records not stopped.
func candidates(g config.Global, ms []config.Machine, askCloud bool) ([]place.Candidate, error) {
	recs, err := List()
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, r := range recs {
		if r.State != Stopped {
			count[r.Machine]++
		}
	}
	out := make([]place.Candidate, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		out[i] = place.Candidate{Name: m.Name, Agents: count[m.Name], MaxAgents: m.MaxAgents, Cloud: m.Cloud}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st, at, ok := MachineStatus(m.Name); ok && time.Since(at) < 10*time.Second {
				out[i].Status, out[i].Reachable = st.Machine, true
			} else if st, err := pollStatus(m); err == nil {
				out[i].Status, out[i].Reachable = st.Machine, true
			} else if askCloud && m.Cloud != "" {
				out[i].Stopped = cloudStopped(g, m)
			}
		}()
	}
	wg.Wait()
	return out, nil
}

// cloudStopped asks m's provider whether m is stopped. Running but
// unreachable, gone, or no answer: not stopped (and so not a Candidate).
func cloudStopped(g config.Global, m config.Machine) bool {
	acct, ok := config.FindCloud(g, m.Cloud)
	if !ok {
		return false
	}
	p, err := providerFor(machineAcct(acct, m))
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in, err := p.Get(ctx, m.Instance)
	return err == nil && (in.State == cloud.Stopped || in.State == cloud.Stopping)
}

// cloudCandidates are g's Cloud Machines in account acct ("" = any).
func cloudCandidates(g config.Global, acct string) ([]place.Candidate, error) {
	ms := slices.DeleteFunc(slices.Clone(g.Machines), func(m config.Machine) bool {
		return m.Cloud == "" || (acct != "" && m.Cloud != acct)
	})
	return candidates(g, ms, true)
}

// settle turns a placement into a Machine name: it starts a stopped Cloud
// Machine, or (step 4) creates one with the user's yes or within the daily
// limit.
func settle(ctx context.Context, o StartOpts, g config.Global, p placement, note func(string)) (string, error) {
	switch {
	case p.Create != "":
		return createOrReuse(ctx, o, g, p.Create, "", note)
	case p.Stopped:
		return p.On, startByName(ctx, g, p.On, note)
	}
	return p.On, nil
}

// onAccount is `--on <account>`: a Cloud Machine of acct with room (started
// if stopped), else a new one under the same consent rule as step 4.
func onAccount(ctx context.Context, o StartOpts, g config.Global, acct string, note func(string)) (string, error) {
	clouds, err := cloudCandidates(g, acct)
	if err != nil {
		return "", err
	}
	if name, _ := place.FirstCloud(g, clouds); name != "" {
		if stopped(clouds, name) {
			return name, startByName(ctx, g, name, note)
		}
		return name, nil
	}
	return createOrReuse(ctx, o, g, acct, acct, note)
}

func startByName(ctx context.Context, g config.Global, name string, note func(string)) error {
	m, ok := config.FindMachine(g, name)
	if !ok {
		return fmt.Errorf("no machine named %q; see: sirb machine ls", name)
	}
	_, err := StartCloud(ctx, m, note)
	return err
}

// withinLimit reports whether one more hour at priceUSD keeps today's spend
// within the daily limit, and today's spend. No limit, or an unreadable
// ledger, is not within it.
func withinLimit(g config.Global, priceUSD float64, now time.Time) (float64, bool) {
	limit := g.CloudCfg.DailyLimitUSD
	if limit <= 0 {
		return 0, false
	}
	spent, err := cloud.Today(now)
	if err != nil {
		return 0, false
	}
	return spent, spent+priceUSD <= limit
}

// createOrReuse is step 4 in account acct. Without the daily limit's room it
// needs o.Consent's yes (asked before taking cloud.lock, so no one waits on
// a person). Under the lock step 3 runs again, over account only ("" = any):
// a Cloud Machine a parallel `sirb new` just made is reused, not doubled.
func createOrReuse(ctx context.Context, o StartOpts, g config.Global, acct, only string, note func(string)) (string, error) {
	a, ok := config.FindCloud(g, acct)
	if !ok {
		return "", fmt.Errorf("no cloud account named %q; see: sirb cloud ls", acct)
	}
	p, err := providerFor(a)
	if err != nil {
		return "", err
	}
	price, err := p.Price(ctx)
	if err != nil {
		return "", fmt.Errorf("could not price a Cloud Machine on %s (%s)", acct, firstLine(err))
	}
	spent, within := withinLimit(g, price, time.Now())
	if !within {
		if o.Consent == nil {
			return "", errNoConsent
		}
		if !o.Consent(a, price) {
			return "", errors.New("no Cloud Machine created")
		}
	}
	var name string
	err = withCloudLock(func() error {
		g, err := config.LoadGlobal()
		if err != nil {
			return err
		}
		clouds, err := cloudCandidates(g, only)
		if err != nil {
			return err
		}
		if n, _ := place.FirstCloud(g, clouds); n != "" {
			name = n
			note("placed on " + n)
			if stopped(clouds, n) {
				m, _ := config.FindMachine(g, n)
				_, err := startCloudLocked(ctx, m, note)
				return err
			}
			return nil
		}
		if within {
			// A parallel `sirb new` may have spent since: no yes was given,
			// so the limit must still hold. Never ask while holding the lock.
			if spent, within = withinLimit(g, price, time.Now()); !within {
				if o.Consent == nil {
					return errNoConsent
				}
				return errors.New("no Machine has room and the daily limit is now used up; run sirb new again to be asked")
			}
		}
		m, err := createCloudLocked(ctx, a, note)
		if err != nil {
			return err
		}
		name = m.Name
		if within {
			note(fmt.Sprintf("created %s (within your daily limit: $%.2f of $%.2f spent today)", m.Name, spent, g.CloudCfg.DailyLimitUSD))
		}
		return nil
	})
	return name, err
}
