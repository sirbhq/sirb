package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
)

// HelperVersion is the Machine Helper version CreateCloud installs: this
// sirb's version. The cli package sets it.
var HelperVersion = "dev"

// Tests replace these.
var (
	providerFor = cloud.For
	// helperPath is the Machine Helper binary to install ("" picks one).
	helperPath = ""
	// cliInstall is the command that installs an Agent CLI on a Cloud Machine.
	cliInstall = adapter.Adapter.Install
	// cloudPoll is how often a new instance is asked whether it runs.
	cloudPoll = 5 * time.Second
	// cloudSSHWait is how long a running instance gets to answer ssh.
	cloudSSHWait = 3 * time.Minute
	// cloudGoneGrace is how long after Create an instance may read as gone:
	// AWS reports a new instance NotFound for a while (eventual consistency).
	cloudGoneGrace = 60 * time.Second
	// cloudRunWait is how long a new instance gets to reach running.
	cloudRunWait = 10 * time.Minute
	// cloudToken reads a cloud account's token from the keychain.
	cloudToken = cloud.Token
	// cloudInitWait is how long a new instance's cloud-init gets to finish
	// before sirb sets it up.
	cloudInitWait = 5 * time.Minute
)

// withCloudLock runs fn while holding an exclusive flock on
// $SIRB_HOME/cloud.lock, so two creates never pick the same name. flock is
// per open file: fn must not take it again.
func withCloudLock(fn func() error) error {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(config.Home(), "cloud.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

// CreateCloud creates a Cloud Machine in acct, sets it up like `machine add`
// does and adds it to the config. note gets progress lines. On any failure
// after the instance exists, the instance is deleted again.
func CreateCloud(ctx context.Context, acct config.Cloud, note func(string)) (config.Machine, error) {
	var m config.Machine
	err := withCloudLock(func() error {
		var err error
		m, err = createCloudLocked(ctx, acct, note)
		return err
	})
	return m, err
}

// nextCloudName is the first free <account>-<n>: not in the config, not
// the Machine of any Agent record (a forgotten Machine's Agents still name
// it; a new Machine of that name would take their place), and not the name
// or label of an instance the provider listed (an orphan, another laptop's).
func nextCloudName(g config.Global, acct string, listed []cloud.Instance) (string, error) {
	recs, err := List()
	if err != nil {
		return "", err
	}
	used := map[string]bool{}
	for _, in := range listed {
		used[in.Name], used[in.Label] = true, true
	}
	for _, r := range recs {
		used[r.Machine] = true
		for _, a := range r.Abandoned {
			used[a] = true
		}
	}
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s-%d", acct, n)
		if _, ok := config.FindMachine(g, name); !ok && !used[name] {
			return name, nil
		}
	}
}

// createCloudLocked is CreateCloud for a caller already holding cloud.lock.
func createCloudLocked(ctx context.Context, acct config.Cloud, note func(string)) (config.Machine, error) {
	if note == nil {
		note = func(string) {}
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return config.Machine{}, err
	}
	p, err := providerFor(acct)
	if err != nil {
		return config.Machine{}, err
	}
	// What exists before Create: its names are taken, and a failed Create
	// reaps only what is not in it. Unlisted, nothing is created.
	before, err := p.List(ctx)
	if err != nil {
		return config.Machine{}, fmt.Errorf("listing %s's instances before creating one failed (%s)", acct.Name, firstLine(err))
	}
	name, err := nextCloudName(g, acct.Name, before)
	if err != nil {
		return config.Machine{}, err
	}
	clientPub, err := cloud.ClientKey()
	if err != nil {
		return config.Machine{}, err
	}
	hostPriv, hostPub, err := cloud.HostKey(name)
	if err != nil {
		return config.Machine{}, err
	}
	user := cloud.User(acct.Provider)
	price, _ := p.Price(ctx) // only for the note; the instance's own price goes in config
	note(fmt.Sprintf("creating %s (%s)…", name, describe(acct, price)))
	in, err := p.Create(ctx, cloud.CreateReq{Name: name, UserData: cloud.UserData(hostPriv, hostPub, user), PubKey: clientPub})
	if err != nil {
		return config.Machine{}, reapFailedCreate(p, name, price, before, err)
	}
	// Billing starts at Create, not when the Machine is set up: count the
	// provisioning minutes too.
	if in.PriceUSD > 0 {
		price = in.PriceUSD
	}
	record := func(st cloud.State) {
		if err := cloud.Record(name, st, price, time.Now()); err != nil {
			note("could not write the spend ledger: " + err.Error())
		}
	}
	record(cloud.Running)
	m, err := finishCloud(ctx, p, acct, name, user, hostPub, in, note)
	if err != nil {
		return config.Machine{}, cleanupCloud(p, name, in.ID, err, func() { record(cloud.Gone) })
	}
	return m, nil
}

// reapFailedCreate deletes any new instance labelled name after a Create
// that failed: the provider may have accepted it before the error (a
// timeout, a cancel). Only instances not in before (listed just before
// Create, under the same cloud.lock hold) are this create's.
func reapFailedCreate(p cloud.Provider, name string, price float64, before []cloud.Instance, cause error) error {
	had := map[string]bool{}
	for _, in := range before {
		had[in.ID] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	msg := fmt.Sprintf("creating %s failed (%s)", name, firstLine(cause))
	ins, err := p.List(ctx)
	if err != nil {
		return fmt.Errorf("%s; sirb could not check that no server %s was left (%s): check your cloud console", msg, name, firstLine(err))
	}
	for _, in := range ins {
		if in.Label != name || in.State == cloud.Gone || had[in.ID] {
			continue
		}
		if err := p.Delete(ctx, in.ID); err != nil {
			return fmt.Errorf("%s; deleting its server %s also failed (%s): delete it in your cloud console", msg, in.ID, firstLine(err))
		}
		cloud.Record(name, cloud.Gone, price, time.Now())
		msg += "; the server was deleted"
	}
	return errors.New(msg)
}

// region is where acct creates Machines: the AWS region or Hetzner
// location, the GCP zone.
func region(acct config.Cloud) string {
	switch {
	case acct.Provider == "gcp":
		return acct.Zone
	case acct.Provider == "hetzner" && acct.Region == "":
		return "nbg1" // the Hetzner adapter's default
	}
	// ponytail: an AWS account without a region uses its profile's; a
	// Machine of it then follows the profile.
	return acct.Region
}

// machineAcct is m's account with the region or zone m was created in, so a
// later edit of the account never loses track of m.
func machineAcct(acct config.Cloud, m config.Machine) config.Cloud {
	switch {
	case m.Region == "":
	case acct.Provider == "gcp":
		acct.Zone = m.Region
	default:
		acct.Region = m.Region
	}
	return acct
}

// describe is "cx22, nbg1, $0.0083/h", leaving out what is unknown.
func describe(acct config.Cloud, price float64) string {
	var parts []string
	for _, s := range []string{acct.Type, acct.Region, acct.Zone} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if price > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f/h", price))
	}
	return strings.Join(parts, ", ")
}

// finishCloud does steps 3 to 7: wait for running and ssh, set the Machine
// up and add it to config.
func finishCloud(ctx context.Context, p cloud.Provider, acct config.Cloud, name, user, hostPub string, in cloud.Instance, note func(string)) (config.Machine, error) {
	in, err := waitRunning(ctx, p, in.ID)
	if err != nil {
		return config.Machine{}, err
	}
	if err := cloud.TrustHost(name, in.IP, hostPub); err != nil {
		return config.Machine{}, err
	}
	m := config.Machine{Name: name, SSH: user + "@" + in.IP, Cloud: acct.Name, Instance: in.ID, PriceUSD: in.PriceUSD, Region: region(acct)}
	if m.PriceUSD == 0 {
		m.PriceUSD, _ = p.Price(ctx)
	}
	note("waiting for ssh…")
	if err := waitSSH(ctx, remote.Dial(m)); err != nil {
		return config.Machine{}, err
	}
	// cloud-init may still be installing packages (apt locks): wait for it.
	// 2 is "done, with recoverable errors"; no cloud-init is nothing to wait for.
	if _, err := remote.Dial(m).RunTimeout(cloudInitWait, nil, "sh", "-c",
		`command -v cloud-init >/dev/null || exit 0; cloud-init status --wait >/dev/null; s=$?; [ $s -eq 2 ] && exit 0; exit $s`); err != nil {
		return config.Machine{}, fmt.Errorf("cloud-init did not finish: %w", err)
	}
	note("installing the Machine Helper…")
	if _, err := SetupMachine(m, SetupOpts{Version: HelperVersion, Helper: helperPath, Note: note, Install: cliInstall}); err != nil {
		return config.Machine{}, err
	}
	note("arming idle stop…")
	if err := armCloud(remote.Dial(m), acct, m); err != nil {
		return config.Machine{}, err
	}
	if err := ctx.Err(); err != nil { // interrupted: clean up, don't keep it
		return config.Machine{}, err
	}
	if err := config.AddMachine(m); err != nil {
		return config.Machine{}, err
	}
	return m, nil
}

// cloudInfo is ~/.sirb/cloud.json on a Cloud Machine (helper.CloudInfo).
type cloudInfo struct {
	Machine      string `json:"machine"`
	Provider     string `json:"provider"`
	Instance     string `json:"instance"`
	IdleMinutes  int    `json:"idle_minutes"`
	BlockedHours int    `json:"blocked_hours"`
}

// armCloud writes ~/.sirb/cloud.json on the new Machine, so its helper stops
// or deletes it when Idle, and on Hetzner hands the helper's watch the token
// it deletes the server with, on ssh stdin. A failure fails the create: a
// Hetzner server that can never delete itself bills overnight.
func armCloud(c remote.Conn, acct config.Cloud, m config.Machine) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	b, err := json.Marshal(cloudInfo{Machine: m.Name, Provider: acct.Provider, Instance: m.Instance,
		IdleMinutes: g.CloudCfg.IdleMinutes, BlockedHours: g.CloudCfg.BlockedHours})
	if err != nil {
		return err
	}
	if _, err := c.Run(bytes.NewReader(b), "sh", "-c", "umask 077 && mkdir -p ~/.sirb && cat > ~/.sirb/cloud.json"); err != nil {
		return fmt.Errorf("write cloud.json: %w", err)
	}
	if acct.Provider != "hetzner" {
		return nil
	}
	return armHetzner(c, acct)
}

// armHetzner hands the helper's watch the Hetzner token it deletes its
// server with, on ssh stdin: it never reaches the remote disk. A rebooted
// helper starts unarmed; the Follower arms it again.
func armHetzner(c remote.Conn, acct config.Cloud) error {
	tok, err := cloudToken(acct.Name)
	if err != nil {
		return fmt.Errorf("cloud %q: no Hetzner token saved: %w", acct.Name, err)
	}
	if _, err := c.Run(strings.NewReader(tok+"\n"), remote.HelperPath, "helper", "arm"); err != nil {
		return fmt.Errorf("arm the Machine Helper: %w", err)
	}
	return nil
}

// waitRunning polls until the instance runs and has an IP. Right after
// Create it may read as gone for cloudGoneGrace.
func waitRunning(ctx context.Context, p cloud.Provider, id string) (cloud.Instance, error) {
	start := time.Now()
	for {
		in, err := p.Get(ctx, id)
		if err != nil {
			return in, err
		}
		if in.State == cloud.Running && in.IP != "" {
			return in, nil
		}
		if in.State == cloud.Gone && time.Since(start) > cloudGoneGrace {
			return in, errors.New("the server disappeared while starting")
		}
		if time.Since(start) > cloudRunWait {
			return in, fmt.Errorf("the server did not start within %s", cloudRunWait)
		}
		if err := sleepCtx(ctx, cloudPoll); err != nil {
			return in, err
		}
	}
}

// waitSSH runs `ssh true` until it succeeds, for at most cloudSSHWait.
func waitSSH(ctx context.Context, c remote.Conn) error {
	deadline := time.Now().Add(cloudSSHWait)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("no ssh answer within %s", cloudSSHWait)
		}
		_, err := c.RunTimeout(min(left, 15*time.Second), nil, "true")
		if err == nil {
			return nil
		}
		if err := sleepCtx(ctx, cloudPoll); err != nil {
			return err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// cleanupCloud deletes a half-made Cloud Machine and says so in the error.
// It uses its own context: a cancelled create still cleans up.
func cleanupCloud(p cloud.Provider, name, id string, cause error, deleted func()) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cloud.UntrustHost(name)
	if err := p.Delete(ctx, id); err != nil {
		return fmt.Errorf("creating %s failed (%s); deleting its server %s also failed (%s): delete it in your cloud console", name, firstLine(cause), id, firstLine(err))
	}
	deleted()
	return fmt.Errorf("creating %s failed (%s); the server was deleted", name, firstLine(cause))
}

// StartCloud starts the stopped Cloud Machine m and waits until it answers
// ssh. A new IP goes into config and known_hosts (the host key on the server
// is unchanged). It returns m as it now is. It holds cloud.lock, so a
// CloudSweep never deletes m while it starts; a caller already holding it
// uses startCloudLocked.
func StartCloud(ctx context.Context, m config.Machine, note func(string)) (config.Machine, error) {
	err := withCloudLock(func() error {
		var err error
		m, err = startCloudLocked(ctx, m, note)
		return err
	})
	return m, err
}

// startCloudLocked is StartCloud for a caller holding cloud.lock. Two
// starts of one Machine both succeed: one already running or starting is
// not started again, only waited for.
func startCloudLocked(ctx context.Context, m config.Machine, note func(string)) (config.Machine, error) {
	if note == nil {
		note = func(string) {}
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return m, err
	}
	cur, ok := config.FindMachine(g, m.Name)
	if !ok || cur.Cloud == "" {
		return m, fmt.Errorf("%s: %w; run sirb resume to restart its Agents from their Checkpoints", m.Name, errGone)
	}
	m = cur
	acct, ok := config.FindCloud(g, m.Cloud)
	if !ok {
		return m, fmt.Errorf("%s: no cloud account named %q; see: sirb cloud ls", m.Name, m.Cloud)
	}
	p, err := providerFor(machineAcct(acct, m))
	if err != nil {
		return m, err
	}
	note(fmt.Sprintf("starting %s…", m.Name))
	// A stopping instance can't be started yet.
	var in cloud.Instance
	for begin := time.Now(); ; {
		in, err = p.Get(ctx, m.Instance)
		if err != nil {
			return m, err
		}
		if in.State != cloud.Stopping || time.Since(begin) > cloudRunWait {
			break
		}
		if err := sleepCtx(ctx, cloudPoll); err != nil {
			return m, err
		}
	}
	switch in.State {
	case cloud.Gone:
		// Not errGone: a single gone is not proof (see goneConfirmed).
		return m, fmt.Errorf("starting %s failed (its provider does not find instance %s)", m.Name, m.Instance)
	case cloud.Running, cloud.Starting:
		// Started already (another sirb new or resume): only wait.
	default:
		if err := p.Start(ctx, m.Instance); err != nil {
			return m, fmt.Errorf("starting %s failed (%s)", m.Name, firstLine(err))
		}
		// Billing starts with Start: count the boot minutes too.
		if err := cloud.Record(m.Name, cloud.Running, m.PriceUSD, time.Now()); err != nil {
			note("could not write the spend ledger: " + err.Error())
		}
	}
	in, err = waitRunning(ctx, p, m.Instance)
	if err != nil {
		return m, fmt.Errorf("starting %s failed (%s)", m.Name, firstLine(err))
	}
	user, host, ok := strings.Cut(m.SSH, "@")
	if !ok {
		user, host = "", m.SSH
	}
	if host != in.IP {
		pub, ok := cloud.HostPub(m.Name)
		if !ok {
			return m, fmt.Errorf("%s: no trusted host key; remove it and create a new one", m.Name)
		}
		m.SSH = in.IP
		if user != "" {
			m.SSH = user + "@" + in.IP
		}
		if err := config.SetMachineSSH(m.Name, m.SSH); err != nil {
			return m, err
		}
		if err := cloud.TrustHost(m.Name, in.IP, pub); err != nil {
			return m, err
		}
	}
	if err := waitSSH(ctx, remote.Dial(m)); err != nil {
		return m, fmt.Errorf("starting %s failed (%s)", m.Name, firstLine(err))
	}
	// Seen running (a second start skipped the Record above).
	if err := cloud.Record(m.Name, cloud.Running, m.PriceUSD, time.Now()); err != nil {
		note("could not write the spend ledger: " + err.Error())
	}
	return m, nil
}
