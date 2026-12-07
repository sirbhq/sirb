# sirb wave 3: Cloud Machines. Implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** When the laptop and the Owned Machines have no room, sirb runs the Agent on a Cloud Machine in the user's own Hetzner, AWS or GCP account. It creates the Machine only with consent or within a daily spend limit, reuses it, stops or deletes it when Idle without losing work, and always shows what it costs.

**Architecture:** A Cloud Machine is an Owned Machine that sirb also created: once it is up it is a `[[machines]]` entry with an ssh target, the same Machine Helper and the same wave 2 code paths (start, follow, Checkpoints, `lost`, move). On top of that come four things:

1. A **cloud adapter** per provider behind one small interface.
2. A **create path** used by Placement: create, wait for ssh, install the helper, then add the config entry.
3. **Idle handling** on the Machine itself, inside the helper's `sirb watch`:
   - AWS and GCP shut the OS down, which stops the instance.
   - Hetzner deletes itself once the laptop has every latest Checkpoint.
4. **Laptop-side follow-up**, also in `sirb watch`:
   - Agents on a stopped Machine show `stopped`, not `lost`.
   - Resume starts the Machine again.
   - A Machine stopped for 24 h is deleted once its work is fetched.
   - Running cost goes in a spend ledger.

**Tech Stack:** Go 1.26 with existing deps only.
- **Hetzner:** its REST API over `net/http`.
- **AWS and GCP:** their official CLIs (`aws` v2, `gcloud`) on the laptop, called with the user's own profile and login. sirb never stores AWS or GCP credentials (ADR-0005, Task 13), the same pattern as system `ssh` in ADR-0004.
- **Machine images:** Ubuntu 24.04 LTS, set up through cloud-init user-data.

**Spec:** `docs/design.md` (§2, §4, §7.1, §7.3, §7.7, §7.7a, §7.9, §8, §9, §10) and glossary `CONTEXT.md`. Use glossary terms exactly in identifiers, UI text and messages.

## Global Constraints

- **Providers this wave:** Hetzner, AWS and GCP. DigitalOcean and Azure follow in a later wave, before the public launch. The adapter interface must not need to change for them.
- **Never spends money on its own** (spec §2). A new Cloud Machine is created only:
  - after a yes at a prompt, or
  - when today's spend plus one hour of the new Machine stays within `[cloud] daily_limit_usd`.

  The default limit is `0`, which means always ask. Without a terminal to ask on, sirb starts nothing and says why.
- **Placement Policy** (spec §7.3), in this order:
  1. The laptop.
  2. Owned Machines.
  3. Existing Cloud Machines with room, running or stopped. A stopped one is started.
  4. A new Cloud Machine.

  `--on <machine>` still overrides. `--on hetzner|aws|gcp` means a Cloud Machine on that account: reuse one, otherwise create one (same consent rule). Placement happens only at start.
- **Idle** (spec §7.7): a Machine is Idle when it has no `working` Agent, and no `blocked` Agent that has been blocked for less than `blocked_hours` (default 2). It is stopped or deleted after `idle_minutes` (default 15) Idle. The Machine Helper decides this on the Machine, so it works with the laptop closed.
- **Per provider** (spec §7.7):
  - **AWS and GCP:** the helper commits Checkpoints, then runs `sudo shutdown -h now`. Instances are created so that an OS shutdown means *stop*. The laptop deletes a Machine after `delete_after_hours` (default 24) stopped, and only once every Agent's latest Checkpoint is on the Local Machine.
  - **Hetzner:** there is no stopped state. The helper deletes its own server through the API, and only once the laptop has acknowledged every Agent's latest Checkpoint. Otherwise it stays up, and the laptop warns when it comes back.
- **Credentials:**
  - The only cloud credential that ever reaches a Machine is the Hetzner token of a dedicated sirb-only Hetzner project. It is kept in the helper's memory only: never on disk, never in arguments, never in the tmux environment (spec §7.7, wave 2 Provider Login rules).
  - AWS and GCP Machines get no cloud credential at all.
- **Owned Machines** (those with no `cloud` key) are never stopped or deleted by sirb. Every stop or delete path checks `Machine.Cloud != ""` first.
- **No forgotten Machine** (spec §4): every instance sirb creates carries the label `sirb=<machine name>`. `sirb cloud ls` and the watcher report any labelled instance that is not in the config, with its hourly price. A failed create deletes what it made.
- **Cost:** running cost is always visible, as today's spend in the dashboard Fleet panel and in `sirb fleet`, plus a per-Machine price in `sirb cloud ls`. Amounts are shown in USD. Hetzner's EUR prices are converted at a fixed rate (Task 9).
- **SSH:** every Cloud Machine gets sirb's own key `~/.sirb/ssh/cloud_ed25519`. Its host key is generated on the laptop and set through cloud-init, so `StrictHostKeyChecking=yes` stays on and no unknown host key is ever accepted.
- **Defaults** (spec §13 leaves these to the builder), each changeable per account in config:
  - Hetzner: location `nbg1`; the cheapest shared x86 server type with ≥ 2 vCPU and ≥ 4 GB that is available there.
  - AWS: `t3.medium` with a 40 GB gp3 disk, in the profile's region.
  - GCP: `e2-medium` with a 40 GB pd-balanced disk, in the gcloud default zone.
- Machine names for Cloud Machines are `<account>-<n>`, for example `hetzner-1`. Names follow the existing rules.
- Every new command has `--json` output, and helper-only verbs are hidden (spec §8).
- **Testable without a cloud:**
  - `SIRB_HETZNER_API` overrides the API base URL (tests use `httptest`).
  - `SIRB_AWS` and `SIRB_GCLOUD` name the CLI binaries (tests use fakes that log their argv and print canned JSON).
  - Real-cloud tests sit behind the build tag `cloud` and env vars (Task 13).

## Review Focus

1. **Laptop closed overnight after the Agents finished.** A Hetzner Machine must delete itself only when every Agent's latest Checkpoint was acknowledged. AWS and GCP must stop. No work may be lost and nothing may bill overnight. Test: Task 10 `TestIdleSelfDeleteNeedsAck`, `TestIdleStopsAWS`.
2. **A create that fails halfway** (quota, no ssh within 3 min, helper install fails). The instance must be deleted, the config left untouched, and a one-line error printed. Test: Task 7 `TestCreateFailureDeletesInstance`.
3. **Two `sirb new` at once when both need cloud.** They must not create two Machines when one has room. The daily limit must hold across sirb restarts, because the ledger is on disk. Test: Task 8 `TestConcurrentCreateOnce`, Task 9 `TestLimitSurvivesRestart`.
4. **A stopped Machine comes back on a new IP.** Resume and the delete-after-fetch must pick up the new address and keep strict host key checking. Test: Task 11 `TestResumeNewIP`.
5. **A provider CLI that isn't logged in, or a revoked token.** This must give a one-line error that names the fix (`aws sso login --profile X`, `gcloud auth login`, a new Hetzner token) and never hang. Test: Task 6 `TestCloudAddReportsLogin`, Task 3/4 timeouts.

Out of scope: DigitalOcean and Azure; the launchd/systemd background server (`sirb watch` keeps owning the laptop side, as in wave 2); Managed Machines.

---

### Task 1: Config: cloud accounts, Cloud Machine fields, cloud settings

**Files:**
- Modify: `internal/config/config.go`, `internal/config/machines.go`
- Create: `internal/config/clouds.go`
- Test: `internal/config/clouds_test.go`

**Interfaces:**
- Produces:
  - `type Cloud struct { Name, Provider, Region, Zone, Type, Profile, Project string }`. TOML keys: `name`, `provider` (`hetzner|aws|gcp`), `region` (Hetzner location or AWS region), `zone` (GCP), `type` (instance/server type, empty = default), `profile` (AWS), `project` (GCP).
  - `Global.Clouds []Cloud \`toml:"clouds"\``
  - `Global.CloudCfg CloudSettings \`toml:"cloud"\``, with `CloudSettings{ DailyLimitUSD float64 \`daily_limit_usd\`; IdleMinutes int \`idle_minutes\`; BlockedHours int \`blocked_hours\`; DeleteAfterHours int \`delete_after_hours\` }`. Defaults are 0 / 15 / 2 / 24, applied in `LoadGlobal`.
  - Machine fields: `Cloud string \`toml:"cloud,omitempty"\`` (the account name), `Instance string \`toml:"instance,omitempty"\``, `PriceUSD float64 \`toml:"price_usd,omitempty"\`` (per hour).
  - `config.AddCloud(c Cloud) error`, `config.RemoveCloud(name string) error`, `config.FindCloud(g, name) (Cloud, bool)`. Text edits keep the user's comments, like `AddMachine`.
  - `config.SetMachineSSH(name, ssh string) error`, which rewrites only that block's `ssh =` line (the IP changes on start).
  - `config.AddMachine` accepts and writes the three new fields when they are set.

- [ ] **Step 1: Write the failing tests.**
  - `TestCloudSettingsDefaults`: an empty config gives `IdleMinutes == 15`, `BlockedHours == 2`, `DeleteAfterHours == 24` and `DailyLimitUSD == 0`.
  - `TestAddCloudKeepsComments`: same shape as `TestAddMachineKeepsComments`.
  - `TestCloudMachineRoundTrip`: `AddMachine({Name:"hetzner-1", SSH:"root@1.2.3.4", Cloud:"hetzner", Instance:"42", PriceUSD:0.0083})` loads back equal.
  - `TestSetMachineSSH`: changes only `hetzner-1`'s ssh, and a second machine is untouched.
  - `TestRemoveCloudRefusesWithMachines`: errors with "hetzner-1 still runs on it".
- [ ] **Step 2:** Run `go test ./internal/config`. Expected: FAIL.
- [ ] **Step 3:** Implement. Account names follow the machine name rules, and `laptop` is reserved.
- [ ] **Step 4:** Run `go test ./internal/config`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: cloud accounts and Cloud Machine fields in config`.

### Task 2: Cloud adapter interface and Hetzner

**Files:**
- Create: `internal/cloud/cloud.go`, `internal/cloud/hetzner.go`
- Test: `internal/cloud/hetzner_test.go`

**Interfaces:**
- Produces:
  ```go
  type State string // "running", "stopped", "starting", "stopping", "gone"
  type Instance struct { ID, Name, IP string; State State; PriceUSD float64; Arch string; Label string }
  type CreateReq struct { Name, UserData string; PubKey string }
  type Provider interface {
      Create(ctx context.Context, r CreateReq) (Instance, error) // returns once the provider accepted it; IP may be empty
      Get(ctx context.Context, id string) (Instance, error)       // State "gone" (and nil error) when it no longer exists
      Start(ctx context.Context, id string) error                 // ErrNoStop on Hetzner
      Delete(ctx context.Context, id string) error                 // deleting a gone instance is not an error
      List(ctx context.Context) ([]Instance, error)                // only instances labelled sirb=*
      Price(ctx context.Context) (float64, error)                  // USD/hour of the account's default type
      Stops() bool                                                 // true: idle means stop (AWS, GCP); false: idle means delete (Hetzner)
  }
  var ErrNoStop = errors.New("this provider has no stopped state")
  func For(c config.Cloud) (Provider, error)
  func Token(account string) (string, error)                       // Hetzner token from the keychain (service "sirb-cloud", key = account)
  const EURtoUSD = 1.10                                            // ponytail: fixed rate, a few % off at most; fetch a daily rate if limits need precision
  ```
- Hetzner uses `https://api.hetzner.cloud/v1` (or `$SIRB_HETZNER_API`) with `Authorization: Bearer <token>`. Create posts `/servers` with `name`, `server_type`, `location`, `image: "ubuntu-24.04"`, `labels: {"sirb": name}`, `user_data` and `ssh_keys` (the key uploaded once as `sirb` via `/ssh_keys`, reused when its fingerprint matches). Price reads `/server_types` and takes the location's `price_hourly.gross`, multiplied by `EURtoUSD`. An empty `Type` picks the cheapest type with `cpu_type == "shared"`, `architecture == "x86"`, `cores >= 2`, `memory >= 4` that is offered in the location and not deprecated. Every call has a 30 s timeout.

- [ ] **Step 1: Write the failing tests** against an `httptest.Server` fake API that records requests.
  - `TestHetznerCreateLabelsAndUserData`: the POST body has `labels.sirb == "hetzner-1"`, the given `user_data` and `image == "ubuntu-24.04"`, and the result has the IP from `public_net.ipv4.ip`.
  - `TestHetznerPicksCheapestType`: the fixture has types with 1 core, deprecated, arm and two valid ones, and the cheaper valid one wins.
  - `TestHetznerGetGone`: a 404 gives `State == "gone"` and a nil error.
  - `TestHetznerBadToken`: a 401 gives an error containing "Hetzner token was refused".
  - `TestHetznerListOnlyLabelled`: the request uses `label_selector=sirb`.
- [ ] **Step 2:** Run `go test ./internal/cloud`. Expected: FAIL.
- [ ] **Step 3:** Implement `cloud.go` (types, `For`, `Token` via `go-keyring`, honouring `SIRB_KEYCHAIN_SERVICE` the way `internal/logins` does) and `hetzner.go`.
- [ ] **Step 4:** Run `go test ./internal/cloud`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: cloud adapter interface and Hetzner`.

### Task 3: AWS adapter over the `aws` CLI

**Files:**
- Create: `internal/cloud/aws.go`, `internal/cloud/fakecli_test.go` (a fake-binary helper shared with Task 4)
- Test: `internal/cloud/aws_test.go`

**Interfaces:**
- Consumes: Task 2's `Provider`.
- Calls `aws` (or `$SIRB_AWS`) with `--profile <Profile> --region <Region> --output json`, with a 60 s timeout per call:
  - **Image:** `ssm get-parameter --name /aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id`.
  - **SSH key:** `ec2 import-key-pair --key-name sirb` (skipped when `describe-key-pairs` already has `sirb`).
  - **Security group:** `ec2 create-security-group --group-name sirb-ssh` with port 22 open, created once and found again by name.
  - **Create:** `ec2 run-instances`, with:
    - `--instance-type`, default `t3.medium`.
    - `--instance-initiated-shutdown-behavior stop`.
    - `--block-device-mappings` for 40 GB gp3.
    - `--user-data`.
    - `--tag-specifications` with `sirb=<name>` and `Name=<name>`.
  - **Get:** `ec2 describe-instances --instance-ids` maps `pending→starting`, `running`, `stopping`, `stopped`, and `shutting-down|terminated` or not found to `gone`.
  - **Start:** `ec2 start-instances`. **Delete:** `ec2 terminate-instances`. **List:** `describe-instances --filters Name=tag-key,Values=sirb`.
  - **Price:** a built-in table for the default types (`t3.medium`: 0.0416). Unknown types use the table's value for the nearest size, unless the user set `price_usd` on the account. `// ponytail: static table; the AWS Pricing API when users pick many types.`
  - The SSH user is `ubuntu`, and `Stops()` is true.

- [ ] **Step 1: Write the failing tests.** The fake `aws` writes its argv to a log and prints a fixture chosen by the subcommand.
  - `TestAWSCreateArgs`: the log has `--instance-initiated-shutdown-behavior stop`, `sirb=aws-1` and the AMI from the SSM fixture.
  - `TestAWSStateMapping`: covers the four states plus terminated → `gone`.
  - `TestAWSNotLoggedIn`: when the fake exits 255 with `The SSO session associated with this profile has expired`, the error is `aws login expired for profile dev: run aws sso login --profile dev`.
  - `TestAWSTimeout`: a fake that sleeps 120 s, with the timeout overridden to 1 s, returns an error rather than hanging.
- [ ] **Step 2:** Run `go test ./internal/cloud -run AWS`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the tests. Expected: PASS.
- [ ] **Step 5:** Commit `feat: AWS cloud adapter over the aws CLI`.

### Task 4: GCP adapter over `gcloud`

**Files:**
- Create: `internal/cloud/gcp.go`
- Test: `internal/cloud/gcp_test.go`

**Interfaces:**
- Calls `gcloud` (or `$SIRB_GCLOUD`) with `--project <Project> --zone <Zone> --format json --quiet`, with a 60 s timeout:
  - **Create:** `compute instances create <name>` with:
    - `--machine-type`, default `e2-medium`.
    - `--image-family ubuntu-2404-lts-amd64 --image-project ubuntu-os-cloud`.
    - `--boot-disk-size 40GB --boot-disk-type pd-balanced`.
    - `--labels sirb=<name>`.
    - `--metadata-from-file user-data=<tmp>,ssh-keys=<tmp>`. The ssh-keys file holds `sirb:<pubkey>`, and the temp files are removed after the call.
  - A stopped GCE instance (OS shutdown → `TERMINATED`) bills no compute, so no extra flag is needed.
  - **Get:** `compute instances describe` maps `PROVISIONING|STAGING→starting`, `RUNNING`, `STOPPING|SUSPENDING`, `TERMINATED|SUSPENDED→stopped`, and not found → `gone`.
  - **Start:** `instances start`. **Delete:** `instances delete`. **List:** `instances list --filter labels.sirb:*`.
  - **Price:** table (`e2-medium`: 0.0335), with the same ponytail note as AWS.
  - SSH ingress uses the default network's `default-allow-ssh`. When that rule is missing, `cloud add gcp` says so (Task 6).
  - The SSH user is `sirb`, and `Stops()` is true.

- [ ] **Step 1: Write the failing tests.**
  - `TestGCPCreateArgs` covers the labels, image family and metadata keys, and asserts the temp files are gone after the call.
  - `TestGCPStateMapping`.
  - `TestGCPNotLoggedIn`: stderr containing `You do not currently have an active account selected` maps to `gcloud is not logged in: run gcloud auth login`.
- [ ] **Step 2:** Run the tests and watch them FAIL. **Step 3:** Implement. **Step 4:** Run them again. Expected: PASS.
- [ ] **Step 5:** Commit `feat: GCP cloud adapter over gcloud`.

### Task 5: sirb's cloud SSH key, preset host keys, cloud-init

**Files:**
- Create: `internal/cloud/keys.go`, `internal/cloud/userdata.go`
- Modify: `internal/remote/ssh.go` (`Conn` gets per-Machine options)
- Test: `internal/cloud/keys_test.go`, `internal/remote/ssh_test.go`

**Interfaces:**
- Produces:
  - `cloud.ClientKey() (pub string, err error)` makes `~/.sirb/ssh/cloud_ed25519` (0600) once, with `ssh-keygen -t ed25519 -N "" -C sirb`.
  - `cloud.HostKey(machine string) (priv, pub string, err error)` generates a fresh ed25519 host key per Machine.
  - `cloud.TrustHost(machine, ip, pub string) error` rewrites that Machine's line in `~/.sirb/ssh/known_hosts`. It is called after create and after every start that changes the IP. The line carries the comment `sirb:<machine>` so it can be replaced.
  - `cloud.UserData(hostPriv, hostPub, user string) string`, a `#cloud-config` that:
    - sets `ssh_keys: {ed25519_private, ed25519_public}` and `ssh_deletekeys: true`;
    - installs `git` and `tmux`;
    - for `user == "sirb"` (GCP), creates that user with passwordless sudo.
  - `remote.Conn` gains a field `Cloud bool`. `Dial` sets it from `m.Cloud != ""`. For cloud Conns, `Args` and `GitSSH` add `-i ~/.sirb/ssh/cloud_ed25519 -o IdentitiesOnly=yes -o UserKnownHostsFile=~/.sirb/ssh/known_hosts`. Owned Machines' arguments are unchanged.
- The host private key exists only in the user-data sent to the provider and in memory. It is never written to the laptop's disk.

- [ ] **Step 1: Write the failing tests.**
  - `TestUserDataSetsHostKey`: the YAML has `ssh_deletekeys: true`, both keys and `git`.
  - `TestTrustHostReplaces`: two calls with different IPs leave one line for that Machine and leave another Machine's line alone.
  - `TestCloudConnArgs`: a cloud Conn's `Args` contain `IdentitiesOnly=yes` and the sirb known_hosts, and an Owned Conn's `Args` equal today's.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: sirb cloud ssh key and preset host keys`.

### Task 6: `sirb cloud add|ls|rm`

**Files:**
- Create: `internal/cli/cloud.go`
- Test: `internal/cli/cloud_test.go`

**Interfaces:**
- Consumes: Tasks 1–4.
- Produces the commands:
  - **`sirb cloud add hetzner [--name hetzner] [--location nbg1] [--type T]`**:
    - Prints the signup link `https://console.hetzner.cloud/` and the instruction "Create a project named sirb (sirb deletes only what is in it) and a Read & Write API token".
    - Reads the token without echo, checks it with `List`, stores it in the keychain, and adds the account.
    - No referral link: the terms are unverified (spec §9).
  - **`sirb cloud add aws [--profile default] [--region R]`**:
    - Checks `aws sts get-caller-identity`. The region defaults to `aws configure get region`.
    - Errors name the fix: install the AWS CLI v2, or `aws sso login --profile X`.
  - **`sirb cloud add gcp [--project P] [--zone Z]`**:
    - Checks `gcloud auth list` for an active account. The project and zone default to `gcloud config get project|compute/zone`.
    - Warns when `default-allow-ssh` is missing.
  - **`sirb cloud ls`**:
    - Lists accounts, each Cloud Machine with its State and price/hour, and **unknown labelled instances** ("not in sirb's config: aws i-0abc (running, $0.04/h). Delete it in the AWS console or with `sirb cloud rm-instance aws i-0abc`").
    - Has `--json`.
  - **`sirb cloud rm <account>`**: refuses while Cloud Machines exist, and removes the keychain token.
  - **`sirb cloud rm-instance <account> <id>`** (hidden): deletes an orphan after a typed `yes`.
- Prompts use the existing prompt helpers in `internal/cli` (as in `machine add --prompt`). Every `add` also works with flags and `--json` with no prompt when the token comes on stdin.

- [ ] **Step 1: Write the failing tests** (fake API and fake CLIs).
  - `TestCloudAddHetznerStoresToken`: the keychain under `SIRB_KEYCHAIN_SERVICE` has the token, and it is absent from the config file.
  - `TestCloudAddReportsLogin`: a fake `aws` with an expired session gives exit ≠ 0 and the message naming `aws sso login --profile dev`.
  - `TestCloudLsShowsOrphans`.
  - `TestCloudRmRefusesWithMachines`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: sirb cloud add, ls, rm`.

### Task 7: Create a Cloud Machine

**Files:**
- Create: `internal/agent/cloudmachine.go`
- Modify: `internal/cli/machine.go` (export the non-prompting part of `checkMachine`/`InstallHelper`/`installCLIs` as `agent.SetupMachine`, or call into it from there; keep one implementation)
- Test: `internal/agent/cloudmachine_test.go`

**Interfaces:**
- Produces:
  - `agent.CreateCloud(ctx, acct config.Cloud, note func(string)) (config.Machine, error)`:
    1. Picks the name: the next free `<account>-<n>`.
    2. Generates the host key, then calls `Create`.
    3. Polls `Get` every 5 s until it has an IP and is `running`, then `TrustHost`.
    4. Waits for `ssh true` to succeed, for at most 3 min.
    5. Sets the Machine up the same way `machine add` does (helper install, Agent CLIs, Claude login offer skipped). Installs need no prompt, because sirb owns this Machine.
    6. Write `~/.sirb/cloud.json` on the Machine and, on Hetzner, `arm` the helper (Task 10). Until Task 10 lands, this step is a no-op.
    7. `config.AddMachine` with `Cloud`, `Instance` and `PriceUSD`.
    8. Records `created` in the spend ledger (Task 9).
  - **On any failure after `Create`:** `Delete` the instance, remove the known_hosts line, and return `creating hetzner-1 failed (<first line of cause>); the server was deleted`.
  - `note` gets progress lines ("creating hetzner-1 (cx22, nbg1, $0.0083/h)…", "waiting for ssh…", "installing the Machine Helper…").
  - A lock file `~/.sirb/cloud.lock` (flock) is held from choosing the name to `AddMachine`, so two creates never pick the same name.

- [ ] **Step 1: Write the failing tests** with a fake Provider (an in-memory implementation in the test) and `SIRB_SSH` pointing at the wave 2 fake ssh.
  - `TestCreateCloudAddsMachine`: the config has `hetzner-1` with its instance and price, and the helper is installed under the fake remote home.
  - `TestCreateFailureDeletesInstance`: the fake ssh never answers (wait shortened to 1 s through a package var), the fake provider saw `Delete`, and the config is unchanged.
  - `TestCreateNamesDontCollide`: two `CreateCloud` calls in parallel give `hetzner-1` and `hetzner-2`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: create a Cloud Machine`.

### Task 8: Placement steps 3 and 4, with consent or the daily limit

**Files:**
- Modify: `internal/place/place.go`, `internal/agent/place.go`, `internal/agent/remote.go` (`machineFor`), `internal/cli/new.go`
- Test: `internal/place/place_test.go`, `internal/agent/place_test.go`, `internal/cli/new_test.go`

**Interfaces:**
- Produces:
  - `place.Candidate` gains `Cloud string` and `Stopped bool`.
  - `place.Choose(g, laptop, owned, clouds []Candidate) (name, note string, create string)`:
    - `create` is a cloud account name when step 4 is needed.
    - In step 3, a stopped Candidate counts as having room unless it is at its Agent Limit.
    - When no cloud account exists, behavior is as in wave 2 (laptop with a warning).
  - `agent.placeNew` returns a new field `Create string`. The caller (`StartOpts.Consent func(acct config.Cloud, priceUSD float64) bool`) decides on the prompt.
  - `cli new`:
    - On a terminal, asks `Laptop and servers are busy. Create a Cloud Machine on hetzner (cx22, nbg1, about $0.0083/h)? [y/N]`.
    - Without a terminal (or with `--json`), it creates only within the daily limit, otherwise exits with `no Machine has room; a Cloud Machine needs your yes (run sirb new in a terminal) or a [cloud] daily_limit_usd`.
    - Within the daily limit it creates without asking and prints `created hetzner-1 (within your daily limit: $0.40 of $2.00 spent today)`.
  - **`--on <account>`:** reuse a Cloud Machine of that account with room (start it if stopped); otherwise the create path with the same consent rule.
  - **Reuse beats create under the lock:** `CreateCloud`'s caller re-runs step 3 after taking `cloud.lock`, so a Machine that a parallel `sirb new` just created is reused.
  - The dashboard `n` popup already runs `sirb new` in a terminal, so the prompt works there unchanged.

- [ ] **Step 1: Write the failing tests.**
  - `TestChooseCloudOrder`: laptop busy and owned full gives a running cloud with room; with none of those, a stopped cloud; with nothing, `create == "hetzner"`.
  - `TestNewAsksBeforeCreate`: answering `n` creates nothing and exits ≠ 0.
  - `TestNewWithinLimitNoPrompt`.
  - `TestNoTerminalNoSpend`.
  - `TestConcurrentCreateOnce`: two placements at once with a fake provider whose Create sleeps give one `Create` call and both Agents on `hetzner-1`, which has no Agent Limit.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: Placement creates or reuses Cloud Machines`.

### Task 9: Spend ledger and today's spend

**Files:**
- Create: `internal/cloud/spend.go`
- Modify: `internal/cli/fleet.go`, `internal/tui` Fleet panel (the file that renders it)
- Test: `internal/cloud/spend_test.go`, existing fleet goldens

**Interfaces:**
- Produces:
  - `cloud.Record(machine string, state State, priceUSD float64, at time.Time) error` appends a JSON line to `~/.sirb/spend.jsonl`, and only when the state changed from the last line for that Machine.
  - `cloud.Today(now time.Time) (usd float64, err error)`:
    - Sums `price × running time` within the local calendar day.
    - A Machine whose last record is `running` counts up to `now`.
    - `// ponytail: running time ends when sirb sees the Machine stopped or gone, so a Machine that stopped while the laptop was closed is over-counted until the laptop sees it; the limit errs toward spending less.`
  - `sirb fleet` and the Fleet panel show `today $0.42`. The panel shows it only when at least one cloud account exists, and also shows each Cloud Machine's state (`stopped`, `starting`).
  - Callers: `CreateCloud` (running), the laptop watcher whenever it sees a state change (Task 11), and delete (gone).

- [ ] **Step 1: Write the failing tests.**
  - `TestTodaySpend`: two Machines, one crossing midnight, gives the exact sum.
  - `TestLimitSurvivesRestart`: records written, then `Today` from a fresh call, gives the same value.
  - `TestRecordDedup`.
  - Update the Fleet goldens to include `today $0.42` when an account exists.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: spend ledger and today's spend`.

### Task 10: Idle on the Machine: stop or self-delete

**Files:**
- Create: `internal/helper/idle.go`
- Modify: `internal/helper/helper.go` (verbs `ack`, `arm`), `internal/cli/helper.go`, the helper's `sirb watch` loop (`internal/cli/watch.go`, which runs `Idle.Tick` when `SIRB_HELPER=1` and `~/.sirb/cloud.json` exists)
- Test: `internal/helper/idle_test.go`

**Interfaces:**
- Produces:
  - **`~/.sirb/cloud.json` on the Machine** (not secret): `{"machine":"hetzner-1","provider":"hetzner","instance":"42","idle_minutes":15,"blocked_hours":2}`. It is written by `CreateCloud` at setup and marks this Machine as a Cloud Machine.
  - **`sirb helper ack <agent> <sha>`** writes `~/.sirb/acked/<agent>`. The laptop's Follower calls it after each successful Checkpoint fetch of a cloud Agent.
  - **`sirb helper arm`** (Hetzner only) reads the token on stdin and hands it to the running watch over the unix socket `~/.sirb/arm.sock` (0600, a one-shot read, the same pattern as wave 2's `serveLogin`). The token stays in that process's memory only. The laptop calls it after setup and whenever a poll reports `"armed": false` in `helper status`, so a rebooted helper gets armed again.
  - **`type Idle struct{ Now func() time.Time; Since time.Time; Stop func() error; Delete func(token string) error }`**. `Tick(agents []agent.Record)`:
    - Idle = no `working` Agent, and no `blocked` Agent with `UpdatedAt` newer than `blocked_hours`.
    - The `Since` clock resets on any activity.
    - When Idle for `idle_minutes`, it commits a Checkpoint for every Agent (the existing Checkpoint function), then:
      - **Stops() providers:** `Stop` = `sudo -n shutdown -h now`.
      - **Hetzner:** when every Agent's `refs/sirb/checkpoints/<agent>` sha equals `~/.sirb/acked/<agent>` and the watch is armed, `Delete` = `DELETE /v1/servers/<instance>` with the token. Otherwise it logs `waiting for the laptop to fetch <agent>` once per hour and stays up.
  - `helper status` reports `idle_since` and `armed`, so the laptop can show "stops in 6 min".

- [ ] **Step 1: Write the failing tests** with fake clocks and func fields.
  - `TestIdleStopsAWS`: a done Agent for 15 min gives `Stop` called once, after a Checkpoint.
  - `TestBlockedKeepsUpTwoHours`: a blocked Agent at 1 h59 m gives no stop; at 2 h 15 m it does.
  - `TestWorkingResetsClock`.
  - `TestIdleSelfDeleteNeedsAck`: with Hetzner and no ack, `Delete` is not called. After `ack` with the current sha, `Delete` is called with the armed token.
  - `TestArmNeverOnDisk`: after `arm`, the token is in no file under the fake remote home and not in `tmux show-environment`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: Cloud Machines stop or delete themselves when Idle`.

### Task 11: Laptop side: stopped vs lost, resume, delete after 24 h, reaper

**Files:**
- Modify: `internal/agent/follow.go`, `internal/agent/manage.go` (resume), `internal/agent/restart.go` (Machine gone → restart from Checkpoint)
- Create: `internal/agent/cloudwatch.go`
- Test: `internal/agent/cloudwatch_test.go`

**Interfaces:**
- Consumes: Tasks 2–5, 9 and 10.
- Produces:
  - **Unreachable Cloud Machine:** the Follower asks the provider's `Get`, at most once a minute per Machine.
    - `stopped`: its Agents become `Stopped` (not `lost`), and the ledger records stopped.
    - `gone`: the Machine is removed from the config and the known_hosts line dropped. Its Agents become `Stopped` with `Vanished` false, and their Result Branches and Checkpoints are already local.
    - `running` but no ssh answer: the wave 2 `lost` rules apply.
  - **`agent.StartCloud(m config.Machine) (config.Machine, error)`**:
    1. `Start`, then poll until running.
    2. If the IP changed, `SetMachineSSH` and `TrustHost` with the Machine's existing host key. The pub key is kept in known_hosts, and the host key on disk is unchanged.
    3. Wait for ssh.
    4. Record running.
  - **Resume:** `ResumeWith` on an Agent whose Cloud Machine is stopped calls `StartCloud` first, then resumes in the same Worktree (spec §7.7a). An Agent whose Machine is `gone` is restarted from its Checkpoint by `RestartOn` with Placement (the existing path).
  - **`agent.CloudSweep(now)`** runs once a minute from the laptop `sirb watch`:
    - **AWS/GCP stopped ≥ `delete_after_hours`:** if every Agent's latest known Checkpoint is fetched, `Delete`. Otherwise `StartCloud`, fetch, then `Delete`.
    - **Hetzner Idle past `idle_minutes` + 5 min** (the helper didn't delete, e.g. not armed): `Delete` when every Checkpoint is fetched.
    - **Laptop back after Hetzner waited:** notify `hetzner-1 waited for your laptop to fetch api-tests; it will delete itself now that it has`.
    - **Orphans:** notify once per instance per day: `aws i-0abc is labelled sirb but not in your config ($0.04/h): sirb cloud ls`.
  - **Delete always:** checks `m.Cloud != ""`, removes the config entry, the known_hosts line and the ledger tail (gone), and keeps Result Branches.

- [ ] **Step 1: Write the failing tests** with a fake provider and the fake ssh.
  - `TestStoppedNotLost`: ssh fails and the provider says stopped, so Agents are `stopped`, never `lost`.
  - `TestResumeNewIP`: the provider returns a new IP on start, so the config ssh, known_hosts and the Agent all end up running.
  - `TestDeleteAfter24hOnlyWhenFetched`.
  - `TestDeleteStartsToFetch`: unfetched work leads to Start → fetch → Delete, in that order.
  - `TestGoneMachineRestartsFromCheckpoint`.
  - `TestOwnedMachineNeverDeleted`: a Machine without `Cloud` is never passed to `Delete`, even if listed as an orphan by name.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: laptop follows Cloud Machines: stopped, resume, delete after 24 h`.

### Task 12: Dashboard and CLI touches

**Files:**
- Modify: `internal/cli/title.go` (Fleet right-click menu), `internal/cli/machine.go` (`machine rm` on a Cloud Machine), `internal/tui` Fleet panel
- Test: existing title/menu tests, `internal/cli/machine_test.go`

**Interfaces:**
- **Right-click on a Cloud Machine:** `Open a shell`, `Start` (when stopped), `Delete now` (runs `sirb machine rm <name>`), and no `Agent limit`/`Remove` entries meant for Owned Machines.
- **`sirb machine rm <cloud machine>`:** refuses while Agents run there. When it has stopped Agents with unfetched Checkpoints, it fetches first (starting it if needed). Then it asks `Delete hetzner-1 and its server? [y/N]` (or takes `--yes`) and runs the Task 11 delete.
- **Fleet panel rows:** `hetzner-1 mem 31% ▇▇▁▁▁ $0.01/h`, `gcp-1 stopped`, `aws-1 idle · stops in 6 min`.

- [ ] **Step 1: Write the failing tests:** `TestCloudMenuEntries`, `TestMachineRmCloudDeletes`, and a Fleet golden with a stopped and an idle Cloud Machine.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5:** Commit `feat: Cloud Machines in the dashboard`.

### Task 13: ADR, docs, real-cloud smoke tests

**Files:**
- Create: `docs/adr/0005-cloud-clis-for-aws-and-gcp.md`, `internal/cloud/real_test.go` (`//go:build cloud`)
- Modify: `README.md` (a "Cloud Machines" section), `CHANGELOG.md` (`[Unreleased]` → v0.3.0), `docs/design.md` §13 (wave 3 plan link, DigitalOcean and Azure moved to a later wave)

**Interfaces:**
- **ADR-0005:** AWS and GCP go through the user's `aws` and `gcloud` CLIs, not SDKs:
  - sirb stores no cloud credentials, and SSO, MFA and profiles keep working.
  - There are no large SDK dependencies.
  - It is testable with fake binaries.
  - Hetzner goes over REST because it has no CLI login and its API is small.
  - The cost: users install the CLI, and sirb parses its JSON.
- **Real tests:** `go test -tags cloud ./internal/cloud -run Real -v`, with `SIRB_REAL_HETZNER=<account>`, `SIRB_REAL_AWS=<profile>` or `SIRB_REAL_GCP=<project>`. Each test:
  1. Creates one Machine.
  2. Checks ssh, the host key and the helper.
  3. Runs an Agent (`sh -c 'echo hi > f; sleep 2'` through the shell adapter).
  4. Fetches the result.
  5. Forces Idle with `idle_minutes = 1` and asserts stopped (AWS, GCP) or gone (Hetzner).
  6. Deletes, and asserts `List` has no sirb instances.

  A `t.Cleanup` always deletes whatever was created. Expected cost: under $0.05 per provider run.
- **Manual end-to-end checklist** (in the plan's ledger, run by the controller with the user's accounts): laptop busy (fill `Headroom` in a scratch config), then `sirb new` prompts, says yes, the Agent runs on `hetzner-1`, the result comes back, the laptop sleeps 20 min, and `hetzner-1` is gone with nothing lost. The same for AWS with stop, then resume.

- [ ] **Step 1:** Write the ADR, README section and CHANGELOG entries.
- [ ] **Step 2:** Run the real tests for each account the user provides, and record the outputs and the per-run cost in the ledger.
- [ ] **Step 3:** Run the full suite: `go test ./...`. Expected: PASS.
- [ ] **Step 4:** Commit `docs: wave 3 Cloud Machines, ADR-0005`.
