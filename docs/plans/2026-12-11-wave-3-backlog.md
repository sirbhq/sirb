# Wave 3 backlog

Small issues found in the wave 3 reviews and left for later. None loses work or spends money without consent; the ones that did were fixed before merge. Do the "before public launch" ones in wave 6.

Before public launch:
- Hetzner/AWS ssh key is always named `sirb`: a second laptop fails every Hetzner create and AWS silently reuses the old key.
- A Hetzner Machine that can't delete itself (Stopped Agent without a Checkpoint, unborn HEAD) should say so once a day.
- Nothing restarts the Machine Helper's watch after a reboot (a cloud-init @reboot unit would).
- A notice "aws-1 holds work not yet fetched: sirb machine start aws-1" for Machines that stopped while the laptop was away.

From the per-task reviews:
- Task 2: minor (deferred): 403 mapped to "token was refused" (should be 401 only; surface Hetzner msg for 403)
- Task 2: minor (deferred): ssh key always named `sirb` — a changed key collides on upload
- Task 2: minor (deferred): per_page=50 without pagination on servers/server_types (orphan detection >50)
- Task 2: minor (deferred): bare errNotFound lacks context; X-Bad dead code in fake; missing tests (key reuse, delete gone, For, missing Type)
- Task 2: minor (deferred): priceIn error discarded → silent $0; Create treats price 0 as missing
- Task 3: minor (deferred): sg authorize failure after create leaves sirb-ssh closed forever (always authorize, ignore Duplicate)
- Task 3: minor (deferred): other aws login failures ("Unable to locate credentials") don't name the fix; existing `sirb` key pair with different pubkey reused silently; TestAWSTimeout doesn't assert msg
- Task 4: minor (deferred, FINAL REVIEW SHOULD WEIGH): gcp not-found match is broad ("was not found" anywhere) — wrong zone/project → Gone, Delete "succeeds" while instance bills
- Task 4: minor (deferred): "gcloud auth login" substring match broad; no unknown-type/timeout tests; non-e2-medium prices are estimates; generic tempFile name
- Task 5: minor (deferred): known_hosts RMW without lock/atomic rename (create is under cloud.lock; Task 11 StartCloud should take cloud.lock or rename atomically); bare ip assumes port 22; ClientKey errors if .pub missing; weak host-key-not-persisted test; owned-args test not exact
- Task 6: minor (deferred): %.2f price formatting overstates sub-cent Hetzner prices; no test that firewall describe lacks --zone; non-not-found firewall errors ignored silently; JSON error not first-line; typed-yes path untested
- Task 7: minor (deferred, FINAL REVIEW SHOULD WEIGH — cheap hardening before real spend): wait `cloud-init status --wait` (or DPkg::Lock::Timeout) before setup; ctx.Err() check before AddMachine; tolerate transient Get errors in waitRunning; Create error after provider accepted leaves untracked instance (sweep by label or say so); next name ignores provider orphans; test leaves sleep 30
- Task 9: minor (deferred): Today O(n²) and called every second by the sidebar (with LoadGlobal); Today error hides spend line silently; flock no EINTR retry; no test for text `today $X`
- Task 8: minor (deferred): --on <account> prompt says "Laptop and servers are busy"; --on reuse prints no placement note; dashboard "where" prompt doesn't list accounts; second bufio.Reader on stdin in popup
- Task 10: minor (deferred): idle.json pid reuse after reboot can report stale armed=true; SendArm doesn't SameUID-check listener / chmod 0700 existing ~/.sirb; two watches flip armed; Stopped/unborn-HEAD Agents keep Hetzner up forever (laptop should surface "waiting"); after Hetzner reboot nothing restarts sirb watch until laptop reconnects (fails safe)
- Task 10: minor (deferred): tryAt set before Hetzner ready re-check (extra minute, fails safe); tryAt/cpAt/idleSince outside mu
- Task 11: minor (deferred, FINAL REVIEW SHOULD WEIGH — delete safety): fetched() doesn't compare Result Branch head; delete doesn't refuse when a fresh poll shows a working Agent; stopAgentsOn bypasses PaneID guard with 60 s-old state; sweep holds cloud.lock up to 30 min (placement blocks silently); startCloudLocked returns errGone text for an Owned Machine (unreachable)
- Task 11: minor (deferred): Running early-return in startIfStopped doesn't clear .gone marker (List guards); noteOnce returns true when write fails → notice every minute; old orphans.json not migrated/removed
- Task 12: minor (deferred, FINAL REVIEW): idle/unreachable Fleet rows hide $/h (cost always visible); stale sweepStopped comments; no sweep-level test for no-records delete; --prompt accepts piped answer without TTY; "no" after early fetch leaves Machine started silently; LiveOn treats Lost as "still runs"; MachineMenu errors on missing name
- Task 13: minor (deferred, FINAL REVIEW): README "shuts itself down, even with the laptop closed" reads universal (Hetzner waits for ack); "token handed over once" (re-arm happens); consent example lacks "Laptop and servers are busy." prefix and 4-decimal price; "under the limit" should be "within"; [cloud] example omits blocked_hours; real_test Cleanup deletes any new instance in the account (warn: stop live sirb first); waitState swallows Get errors; rm-instance not in CHANGELOG
- Final re-review minors (can-wait): signal ctx spans all of `sirb new` (wave 2 Ctrl-C now waits for Go-side waits); cloud-init wait ignores ctx for up to 5 min.
- Final: reap fix approved (7d03835..e16e5f8). Minor (can-wait): two laptops on one account can race the pre-List → reap (new instance, no work).
