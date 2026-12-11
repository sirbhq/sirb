package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/remote"
)

// The laptop side of Cloud Machines: telling stopped and gone from lost,
// acking fetched Checkpoints, re-arming Hetzner helpers, and CloudSweep's
// deletes and orphan notices.

// Tests replace these.
var (
	// cloudAskEvery: the Follower asks a provider about a Machine at most
	// this often.
	cloudAskEvery = time.Minute
	// sweepFetch fetches an Agent's results before its Machine is deleted.
	sweepFetch = fetchSSH
	// orphansListed is when CloudSweep last listed each account's instances.
	orphansListed time.Time
)

const (
	// orphanListEvery: provider List calls are slow (AWS, GCP CLIs).
	orphanListEvery = time.Hour
	// noteEvery: an orphan instance, or a Machine the sweep could not
	// delete, is announced once a day.
	noteEvery = 24 * time.Hour
	// idleGrace is how long past idle_minutes a Hetzner Machine may stay up
	// before the laptop deletes it itself.
	idleGrace = 5 * time.Minute
)

// errGone: an Agent's Cloud Machine no longer exists.
var errGone = errors.New("the Cloud Machine is gone")

// cloudGet asks m's provider for m's instance.
func cloudGet(ctx context.Context, g config.Global, m config.Machine) (cloud.Instance, error) {
	acct, ok := config.FindCloud(g, m.Cloud)
	if !ok {
		return cloud.Instance{}, fmt.Errorf("%s: no cloud account named %q; see: sirb cloud ls", m.Name, m.Cloud)
	}
	p, err := providerFor(machineAcct(acct, m))
	if err != nil {
		return cloud.Instance{}, err
	}
	return p.Get(ctx, m.Instance)
}

// cloudGone reports whether name was a Cloud Machine that is gone: no longer
// in the config, and gone last in the spend ledger.
func cloudGone(name string) bool {
	if g, err := config.LoadGlobal(); err != nil {
		return false
	} else if _, ok := config.FindMachine(g, name); ok {
		return false
	}
	s, _, ok := cloud.Last(name)
	return ok && s == cloud.Gone
}

// startIfStopped starts the Cloud Machine an Agent is on when it is not
// running (stopped by its helper when Idle). errGone: it no longer exists
// (it is forgotten here if the Follower has not yet).
func startIfStopped(name string, note func(string)) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	m, ok := config.FindMachine(g, name)
	if !ok {
		if cloudGone(name) {
			return fmt.Errorf("%s: %w", name, errGone)
		}
		return fmt.Errorf("no machine named %q; see: sirb machine ls", name)
	}
	if m.Cloud == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	in, err := cloudGet(ctx, g, m)
	switch {
	case err != nil:
		return nil // the provider can't say: let ssh tell
	case in.State == cloud.Running:
		return nil
	}
	if goneConfirmed(ctx, g, m, in.State, time.Now()) {
		if err := withCloudLock(func() error {
			if cur, ok := current(name); ok {
				return forgetCloud(cur, time.Now())
			}
			return nil
		}); err != nil {
			return err
		}
		return fmt.Errorf("%s: %w", name, errGone)
	}
	if in.State == cloud.Gone {
		// Not confirmed yet (a provider can say gone by mistake): unreachable.
		return fmt.Errorf("%s is unreachable: its provider does not find the instance; try again in a minute", name)
	}
	_, err = StartCloud(ctx, m, note)
	return err
}

func gonePath(name string) string { return filepath.Join(config.Home(), "machines", name+".gone") }

// goneConfirmed reports whether Cloud Machine m is surely gone, given that
// its provider just answered s. A single gone is not enough (GCP reads a
// broad "was not found" as gone; AWS is eventually consistent): gone must
// come on two Gets at least cloudAskEvery apart (the first is remembered in
// machines/<name>.gone), and the instance must be absent from the
// provider's List. Any other answer forgets the first gone.
func goneConfirmed(ctx context.Context, g config.Global, m config.Machine, s cloud.State, now time.Time) bool {
	if s != cloud.Gone {
		os.Remove(gonePath(m.Name))
		return false
	}
	var first time.Time
	if b, err := os.ReadFile(gonePath(m.Name)); err != nil || first.UnmarshalText(b) != nil {
		b, _ := now.MarshalText()
		writeAtomic(gonePath(m.Name), b)
		return false
	}
	if now.Sub(first) < cloudAskEvery {
		return false
	}
	acct, ok := config.FindCloud(g, m.Cloud)
	if !ok {
		return false
	}
	p, err := providerFor(machineAcct(acct, m))
	if err != nil {
		return false
	}
	ins, err := p.List(ctx)
	if err != nil {
		return false
	}
	for _, in := range ins {
		if in.ID == m.Instance {
			return false
		}
	}
	return true
}

// --- what the watcher learned, for the Fleet panel ---

type cloudStateFile struct {
	State cloud.State `json:"state"`
	At    time.Time   `json:"at"`
}

func cloudStatePath(name string) string {
	return filepath.Join(config.Home(), "machines", name+".cloud.json")
}

// CloudState is a Cloud Machine's provider state as the watcher last learned
// it ("running", "stopped", …); "" when unknown.
func CloudState(name string) string {
	var c cloudStateFile
	b, err := os.ReadFile(cloudStatePath(name))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return ""
	}
	return string(c.State)
}

// --- the Follower's part ---

func askSSH(m config.Machine) (cloud.State, error) {
	g, err := config.LoadGlobal()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in, err := cloudGet(ctx, g, m)
	return in.State, err
}

func ackSSH(m config.Machine, id, checkpoint, session string) error {
	_, err := remote.Dial(m).RunTimeout(pollTimeout, nil, remote.HelperPath, "helper", "ack", id, checkpoint, session)
	return err
}

// armSSH hands an unarmed Hetzner helper its token again.
func armSSH(m config.Machine) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	acct, ok := config.FindCloud(g, m.Cloud)
	if !ok || acct.Provider != "hetzner" {
		return nil // only a Hetzner helper holds a token
	}
	return armHetzner(remote.Dial(m), acct)
}

// down: a provider state in which a Machine answers no ssh and runs nothing.
func down(s cloud.State) bool { return s == cloud.Stopped || s == cloud.Stopping }

// setCloud notes what the provider (or a poll) said of m: for the Fleet
// panel, and in the spend ledger (stopped when first seen stopped, running
// when seen running again; Record dedups).
func (f *Follower) setCloud(m config.Machine, s cloud.State, now time.Time) error {
	if f.cloudSt[m.Name] == s {
		return nil
	}
	f.cloudSt[m.Name] = s
	b, err := json.Marshal(cloudStateFile{s, now})
	if err != nil {
		return err
	}
	err = writeAtomic(cloudStatePath(m.Name), b)
	if s == cloud.Stopped || s == cloud.Running {
		err = errors.Join(err, cloud.Record(m.Name, s, m.PriceUSD, now))
	}
	return err
}

// cloudCheck runs when Cloud Machine m does not answer ssh (or is known to
// be stopped). It asks the provider, at most once per cloudAskEvery, and
// reports handled when the answer explains the silence: stopped (its
// Agents become stopped, not lost) or gone (m is forgotten). Running, or no
// answer from the provider, leaves m to the wave 2 lost rules. busy: m has
// Agents not stopped yet.
func (f *Follower) cloudCheck(m config.Machine, now time.Time, busy bool) (handled bool, err error) {
	if last, ok := f.asked[m.Name]; !ok || now.Sub(last) >= cloudAskEvery {
		f.asked[m.Name] = now
		s, err := f.Ask(m)
		if err != nil {
			if loginErr(err) {
				_ = withCloudLock(func() error { noteProvider(m.Cloud, err, now); return nil })
			}
			return false, fmt.Errorf("%s: asking its provider: %w", m.Name, err)
		}
		g, err := config.LoadGlobal()
		if err != nil {
			return false, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		sure := goneConfirmed(ctx, g, m, s, now)
		cancel()
		if s == cloud.Gone && !sure {
			// Unconfirmed: unreachable, the wave 2 rules; stopped Agents stay.
			f.cloudSt[m.Name] = ""
			return false, nil
		}
		if err := f.setCloud(m, s, now); err != nil {
			return false, err
		}
	}
	switch s := f.cloudSt[m.Name]; {
	case down(s):
		if !busy {
			return true, nil
		}
		return true, stopAgentsOn(m.Name)
	case s == cloud.Gone: // confirmed
		delete(f.cloudSt, m.Name)
		return true, withCloudLock(func() error {
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			if cur, ok := config.FindMachine(g, m.Name); ok && cur.Cloud != "" {
				return forgetCloud(cur, now)
			}
			return nil
		})
	}
	return false, nil
}

// cloudUp is the part of an answered poll only Cloud Machines have: the
// ledger, and an unarmed Hetzner helper armed again (at most once a
// minute; AWS and GCP helpers hold no token and always say unarmed).
func (f *Follower) cloudUp(g config.Global, m config.Machine, st RemoteStatus, now time.Time) error {
	err := f.setCloud(m, cloud.Running, now)
	acct, _ := config.FindCloud(g, m.Cloud)
	if acct.Provider == "hetzner" && !st.Armed {
		if last, ok := f.armedAt[m.Name]; !ok || now.Sub(last) >= cloudAskEvery {
			f.armedAt[m.Name] = now
			err = errors.Join(err, f.Arm(m))
		}
	}
	return err
}

// ack tells m's helper which Checkpoint and saved conversation of r the
// laptop holds, so an Idle Hetzner server may delete itself. It reports
// whether it sent one.
func (f *Follower) ack(m config.Machine, r Record) (bool, error) {
	cpRef, ssRef := "refs/sirb/checkpoints/"+r.Name, "refs/sirb/sessions/"+r.Name
	local, err := gitx.Refs(r.Root, cpRef, ssRef)
	if err != nil || local[cpRef] == "" {
		return false, err
	}
	have := [2]string{local[cpRef], local[ssRef]}
	if have[1] == "" {
		have[1] = "-"
	}
	if f.acked[r.ID()] == have {
		return false, nil
	}
	if err := f.Ack(m, r.ID(), have[0], have[1]); err != nil {
		return false, err
	}
	f.acked[r.ID()] = have
	return true, nil
}

// waited announces, once per Idle spell, a Hetzner Machine that stayed up
// past idle_minutes because the laptop had not fetched names yet.
func (f *Follower) waited(g config.Global, m config.Machine, st RemoteStatus, names []string, now time.Time) {
	acct, _ := config.FindCloud(g, m.Cloud)
	if acct.Provider != "hetzner" || len(names) == 0 || st.IdleSince == nil {
		return
	}
	if now.Sub(*st.IdleSince) < time.Duration(g.CloudCfg.IdleMinutes)*time.Minute || f.waitedFor[m.Name].Equal(*st.IdleSince) {
		return
	}
	f.waitedFor[m.Name] = *st.IdleSince
	_ = send(fmt.Sprintf("%s waited for your laptop to fetch %s; it will delete itself now that it has", m.Name, strings.Join(names, ", ")), "")
}

// stopAgentsOn marks every Agent on Machine name stopped (not vanished):
// its Machine stopped or is gone.
func stopAgentsOn(name string) error {
	recs, err := List()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range recs {
		if r.Machine != name || r.State == Stopped {
			continue
		}
		errs = append(errs, update(r.ID(), func(cur *Record) func() error {
			if cur.Machine != name {
				return nil
			}
			cur.Vanished, cur.Detected = false, ""
			return transition(cur, Stopped)
		}))
	}
	return errors.Join(errs...)
}

// --- deleting ---

// DeleteCloud deletes Cloud Machine m at its provider and forgets it: its
// config entry, known_hosts line and status caches go, the ledger records
// gone and its Agents are stopped. Their Result Branches and Checkpoints on
// the laptop stay. An Owned Machine is never deleted. Callers check first
// that its work is fetched.
func DeleteCloud(ctx context.Context, m config.Machine, note func(string)) error {
	if m.Cloud == "" {
		return ownedErr(m)
	}
	return withCloudLock(func() error { return deleteCloudLocked(ctx, m, note) })
}

func ownedErr(m config.Machine) error {
	return fmt.Errorf("%s is an Owned Machine; sirb never deletes it", m.Name)
}

// deleteCloudLocked is DeleteCloud for a caller holding cloud.lock. m is
// looked up again: only what the config says is a Cloud Machine is deleted.
func deleteCloudLocked(ctx context.Context, m config.Machine, note func(string)) error {
	if m.Cloud == "" {
		return ownedErr(m)
	}
	if note == nil {
		note = func(string) {}
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	cur, ok := config.FindMachine(g, m.Name)
	if !ok {
		return fmt.Errorf("no machine named %q; see: sirb machine ls", m.Name)
	}
	if cur.Cloud == "" {
		return ownedErr(cur)
	}
	if cur.Instance == "" {
		return fmt.Errorf("%s has no instance id; delete it in your cloud console", cur.Name)
	}
	acct, ok := config.FindCloud(g, cur.Cloud)
	if !ok {
		return fmt.Errorf("%s: no cloud account named %q; see: sirb cloud ls", cur.Name, cur.Cloud)
	}
	p, err := providerFor(machineAcct(acct, cur))
	if err != nil {
		return err
	}
	note(fmt.Sprintf("deleting %s…", cur.Name))
	if err := p.Delete(ctx, cur.Instance); err != nil {
		return fmt.Errorf("deleting %s failed (%s)", cur.Name, firstLine(err))
	}
	return forgetCloud(cur, time.Now())
}

// forgetCloud drops Cloud Machine m, whose instance no longer exists, from
// the laptop: config entry, known_hosts line, caches; the ledger records
// gone and its Agents stop. Caller holds cloud.lock.
func forgetCloud(m config.Machine, at time.Time) error {
	if m.Cloud == "" {
		return ownedErr(m)
	}
	errs := []error{config.RemoveMachine(m.Name), cloud.UntrustHost(m.Name), cloud.Record(m.Name, cloud.Gone, m.PriceUSD, at)}
	os.Remove(machineCachePath(m.Name))
	os.Remove(cloudStatePath(m.Name))
	os.Remove(gonePath(m.Name))
	errs = append(errs, stopAgentsOn(m.Name))
	return errors.Join(errs...)
}

// --- the sweep ---

// CloudSweep runs once a minute from the laptop's `sirb watch`. It deletes
// AWS/GCP Machines stopped for delete_after_hours (starting one first to
// fetch work the laptop lacks), deletes Hetzner Machines Idle past
// idle_minutes + 5 that their helper didn't delete, and announces orphan
// instances. Owned Machines are never touched.
func CloudSweep(now time.Time) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	var errs []error
	for _, m := range g.Machines {
		if m.Cloud == "" {
			continue // an Owned Machine: never deleted
		}
		acct, ok := config.FindCloud(g, m.Cloud)
		if !ok {
			continue
		}
		if acct.Provider == "hetzner" {
			errs = append(errs, sweepIdle(ctx, g, m, now))
		} else {
			errs = append(errs, sweepStopped(ctx, g, m, now))
		}
	}
	errs = append(errs, sweepOrphans(ctx, now))
	return errors.Join(errs...)
}

// fetched reports whether the laptop holds the latest known Result Branch
// head, Checkpoint and saved conversation of every Agent st lists on m. With strict, an Agent on
// m that st does not list counts as not fetched (st is an old cache that
// may predate it). An Abandoned copy on m is never fetched here (the
// Follower keeps it aside when m answers). Plain tabs have nothing to lose.
func fetched(m config.Machine, st RemoteStatus, recs []Record, strict bool) bool {
	listed := map[string]RemoteAgent{}
	for _, a := range st.Agents {
		listed[a.ID] = a
	}
	for _, r := range recs {
		if slices.Contains(r.Abandoned, m.Name) {
			if _, ok := listed[r.ID()]; ok || strict {
				return false
			}
			continue
		}
		if r.Machine != m.Name || r.Plain() {
			continue
		}
		a, ok := listed[r.ID()]
		if !ok {
			if strict {
				return false
			}
			continue
		}
		// The Result Branch too: commits made after the last Checkpoint.
		brRef, cpRef, ssRef := "refs/heads/sirb/"+r.Name, "refs/sirb/checkpoints/"+r.Name, "refs/sirb/sessions/"+r.Name
		local, err := gitx.Refs(r.Root, brRef, cpRef, ssRef)
		if err != nil || a.Checkpoint == "" || local[cpRef] != a.Checkpoint || local[ssRef] != a.Session || local[brRef] != a.Head {
			return false
		}
	}
	return true
}

// current is m as the config has it now, if it is still a Cloud Machine.
func current(name string) (config.Machine, bool) {
	g, err := config.LoadGlobal()
	if err != nil {
		return config.Machine{}, false
	}
	m, ok := config.FindMachine(g, name)
	return m, ok && m.Cloud != ""
}

// sweepStopped deletes AWS/GCP Machine m once it has been stopped for
// delete_after_hours (by the ledger: since the laptop saw it stop). It
// always starts m and fetches first, and deletes only when everything is on
// the laptop; when that fails the user hears of it once a day.
func sweepStopped(ctx context.Context, g config.Global, m config.Machine, now time.Time) error {
	hours := g.CloudCfg.DeleteAfterHours
	if hours <= 0 {
		return nil
	}
	if s, since, ok := cloud.Last(m.Name); !ok || s != cloud.Stopped || now.Sub(since) < time.Duration(hours)*time.Hour {
		return nil
	}
	return withCloudLock(func() error {
		m, ok := current(m.Name)
		if !ok {
			return nil
		}
		in, err := cloudGet(ctx, g, m)
		if err != nil {
			if loginErr(err) {
				noteProvider(m.Cloud, err, now)
			}
			return fmt.Errorf("%s: %w", m.Name, err)
		}
		switch {
		case goneConfirmed(ctx, g, m, in.State, now):
			return forgetCloud(m, now)
		case in.State != cloud.Stopped:
			return nil // started since (not idle any more), or an unconfirmed gone
		}
		recs, err := List()
		if err != nil {
			return err
		}
		// Always start and fetch first: the status cache may predate work
		// the helper checkpointed while the laptop was closed.
		if err := ensureFetched(ctx, g, m, recs, nil); err != nil {
			if noteOnce("sweep/"+m.Name, now) {
				_ = send(fmt.Sprintf("%s was not deleted: sirb could not fetch its work (%s)", m.Name, firstLine(err)), "sirb tries again in a day; see: sirb cloud ls")
			}
			return err
		}
		return deleteCloudLocked(ctx, m, nil)
	})
}

// holdsWork reports whether Cloud Machine m may hold work the laptop wants:
// an Agent (not a plain tab) or an Abandoned copy there.
func holdsWork(m config.Machine, recs []Record) bool {
	for _, r := range recs {
		if slices.Contains(r.Abandoned, m.Name) || (r.Machine == m.Name && !r.Plain()) {
			return true
		}
	}
	return false
}

// ensureFetched makes sure the laptop holds every Checkpoint and saved
// conversation on Cloud Machine m before it is deleted (caller holds
// cloud.lock). Nothing to fetch: nothing is done. Running: a fresh status
// that shows everything fetched is enough. Otherwise (stopped, or work the
// laptop lacks) m is started and fetched: a stopped Machine's status cache
// may predate work its helper checkpointed while the laptop was closed.
func ensureFetched(ctx context.Context, g config.Global, m config.Machine, recs []Record, note func(string)) error {
	if !holdsWork(m, recs) {
		return nil
	}
	if in, err := cloudGet(ctx, g, m); err == nil && in.State == cloud.Running {
		if st, err := pollStatus(m); err == nil && fetched(m, st, recs, true) {
			return nil
		}
	}
	return startAndFetch(ctx, m, recs, note)
}

// LiveOn refuses while an Agent or tab on Machine name is not stopped:
// deleting the Machine would end it.
func LiveOn(name string, recs []Record) error {
	for _, r := range recs {
		if r.Machine == name && r.State != Stopped {
			return fmt.Errorf("%s still runs %s: stop it (sirb stop %s) or move it (sirb move %s --to laptop) first", name, r.Name, r.ID(), r.ID())
		}
	}
	return nil
}

// FetchCloud makes sure the laptop holds the work of the stopped Agents on
// Cloud Machine m, starting it to fetch when needed. It refuses while an
// Agent there is not stopped.
func FetchCloud(ctx context.Context, m config.Machine, note func(string)) error {
	return fetchThen(ctx, m, note, nil)
}

// FetchThenDeleteCloud is FetchCloud, then DeleteCloud, under one hold of
// cloud.lock: no Agent starts on m between the fetch and the delete. When
// the fetch fails nothing is deleted.
func FetchThenDeleteCloud(ctx context.Context, m config.Machine, note func(string)) error {
	return fetchThen(ctx, m, note, func(m config.Machine) error { return deleteCloudLocked(ctx, m, note) })
}

func fetchThen(ctx context.Context, m config.Machine, note func(string), then func(config.Machine) error) error {
	if m.Cloud == "" {
		return ownedErr(m)
	}
	return withCloudLock(func() error {
		g, err := config.LoadGlobal()
		if err != nil {
			return err
		}
		cur, ok := config.FindMachine(g, m.Name)
		if !ok {
			return fmt.Errorf("no machine named %q; see: sirb machine ls", m.Name)
		}
		if cur.Cloud == "" {
			return ownedErr(cur)
		}
		recs, err := List()
		if err != nil {
			return err
		}
		if err := LiveOn(cur.Name, recs); err != nil {
			return err
		}
		if err := ensureFetched(ctx, g, cur, recs, note); err != nil {
			return fmt.Errorf("%s was not deleted: sirb could not fetch its work (%s)", cur.Name, firstLine(err))
		}
		if then == nil {
			return nil
		}
		if cur, ok = current(cur.Name); !ok { // started: a new IP
			return fmt.Errorf("no machine named %q; see: sirb machine ls", m.Name)
		}
		return then(cur)
	})
}

// startAndFetch starts stopped Machine m (caller holds cloud.lock), fetches
// every Agent's results and keeps Abandoned copies aside, then checks on a
// fresh status that the laptop holds every Checkpoint.
func startAndFetch(ctx context.Context, m config.Machine, recs []Record, note func(string)) error {
	m, err := startCloudLocked(ctx, m, note)
	if err != nil {
		return fmt.Errorf("starting it to fetch its work failed: %w", err)
	}
	st, err := pollStatus(m)
	if err != nil {
		return fmt.Errorf("started to fetch its work, but %w", err)
	}
	var errs []error
	drop := &Follower{Keep: keepSSH, Rm: rmSSH}
	for _, r := range recs {
		if slices.Contains(r.Abandoned, m.Name) {
			errs = append(errs, drop.dropOld(m, r, st))
		} else if r.Machine == m.Name && !r.Plain() {
			errs = append(errs, sweepFetch(m, r))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if st, err = pollStatus(m); err != nil {
		return err
	}
	if recs, err = List(); err != nil {
		return err
	}
	if !fetched(m, st, recs, false) {
		return errors.New("its work changed while it was fetched")
	}
	return nil
}

// sweepIdle deletes Hetzner Machine m when it has been Idle past
// idle_minutes + 5 (its helper should have deleted it; e.g. not armed) and
// the laptop holds every Checkpoint.
func sweepIdle(ctx context.Context, g config.Global, m config.Machine, now time.Time) error {
	limit := time.Duration(g.CloudCfg.IdleMinutes)*time.Minute + idleGrace
	idleLong := func(st RemoteStatus) bool { return st.IdleSince != nil && now.Sub(*st.IdleSince) >= limit }
	if st, at, ok := MachineStatus(m.Name); !ok || now.Sub(at) > time.Minute || !idleLong(st) {
		return nil
	}
	return withCloudLock(func() error {
		m, ok := current(m.Name)
		if !ok {
			return nil
		}
		st, err := pollStatus(m) // fresh, under the lock: no Agent started since
		if err != nil || !idleLong(st) {
			return nil
		}
		recs, err := List()
		if err != nil {
			return err
		}
		if !fetched(m, st, recs, false) {
			return nil // the Follower is fetching it
		}
		return deleteCloudLocked(ctx, m, nil)
	})
}

// loginErr reports whether err is a provider refusing sirb's login: the
// user must log in again (the adapters' own messages).
func loginErr(err error) bool {
	for _, s := range []string{"aws login expired", "gcloud is not logged in", "Hetzner token was refused", "no Hetzner token saved"} {
		if strings.Contains(err.Error(), s) {
			return true
		}
	}
	return false
}

// noteProvider tells the user, once a day per account, that the watcher
// cannot reach a cloud account: idle Machines are then not checked or
// deleted. Caller holds cloud.lock.
func noteProvider(acct string, err error, now time.Time) {
	if noteOnce("provider/"+acct, now) {
		_ = send(fmt.Sprintf("cloud %s: %s", acct, firstLine(err)), "sirb cannot watch its Cloud Machines there until this is fixed")
	}
}

func noticesPath() string { return filepath.Join(config.Home(), "notices.json") }

// noteOnce reports whether the notice key may be sent now: at most once a
// day, across restarts of the watcher (~/.sirb/notices.json). Callers hold
// cloud.lock.
func noteOnce(key string, now time.Time) bool {
	noted := map[string]time.Time{}
	if b, err := os.ReadFile(noticesPath()); err == nil {
		json.Unmarshal(b, &noted)
	}
	if now.Sub(noted[key]) < noteEvery {
		return false
	}
	noted[key] = now
	for k, at := range noted {
		if now.Sub(at) > 7*24*time.Hour {
			delete(noted, k)
		}
	}
	if b, err := json.Marshal(noted); err == nil {
		writeAtomic(noticesPath(), b)
	}
	return true
}

// sweepOrphans announces, once a day each, instances labelled sirb that no
// Machine in the config is. It lists under cloud.lock, so an instance being
// created right now (not in the config yet) is not one. It only notifies:
// nothing is deleted.
func sweepOrphans(ctx context.Context, now time.Time) error {
	if !orphansListed.IsZero() && now.Sub(orphansListed) < orphanListEvery {
		return nil
	}
	orphansListed = now
	return withCloudLock(func() error {
		g, err := config.LoadGlobal()
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, m := range g.Machines {
			if m.Cloud != "" {
				known[m.Cloud+"/"+m.Instance] = true
			}
		}
		var errs []error
		for _, acct := range g.Clouds {
			p, err := providerFor(acct)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ins, err := p.List(ctx)
			if err != nil {
				noteProvider(acct.Name, err, now)
				errs = append(errs, fmt.Errorf("cloud %s: listing instances: %s", acct.Name, firstLine(err)))
				continue
			}
			for _, in := range ins {
				key := acct.Name + "/" + in.ID
				if known[key] || in.State == cloud.Gone || !noteOnce("orphan/"+key, now) {
					continue
				}
				_ = send(fmt.Sprintf("%s %s is labelled sirb but not in your config ($%.2f/h): sirb cloud ls", acct.Name, in.ID, in.PriceUSD),
					"it may hold work sirb has not fetched")
			}
		}
		return errors.Join(errs...)
	})
}
