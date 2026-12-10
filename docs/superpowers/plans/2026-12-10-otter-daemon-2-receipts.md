# Otter daemon plan 2: receipts and session accounting

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** every otter session in a box is admitted with a host-issued token and
leaves start and end receipts in a host folder the box can write, so a
session's end counts toward its box's policy even when the host CLI that
started it is gone.

**Architecture:** a box gets a receipt folder in the owner's machine folder,
keyed by its creation token and mounted into the box. `otter enter` reserves
a token in the box's host record under the box lock, then runs the session
through an in-box helper that writes a start receipt, runs the command and
writes an end receipt. The host reconciles receipts into the record: a
completion counts once, toward the policy generation it was admitted under.

**Tech Stack:** Go, POSIX `sh` and Python 3.9 inside boxes, the six engine
modes.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md`
("Ephemeral state and session accounting", "Operation ownership").

## Global Constraints

- No backwards compatibility: boxes made before this plan need not work.
- All six modes work; rootless docker and nerdctl have no keep-id, so the box
  user is a host sub-UID and the host user is root in the box.
- In-box scripts are POSIX `sh` (busybox and GNU); in-box Python is 3.9.
- Receipts are untrusted input: bounded size, strict JSON, no symlinks,
  tokens matched against reservations, guest times only hints.
- Terminal, exit status and signal behaviour of sessions are unchanged.

## Review Focus

1. A session whose host CLI is killed (terminal closed, SIGKILL) still counts
   once its receipt or a confirmed exit is seen.
2. Two sessions ending at once both count, exactly once each.
3. An engine that refuses to start the session leaves no reservation that
   blocks removal forever.
4. `modify --ephemeral` on a box with an open session: that session blocks
   removal but does not count toward the new generation.
5. A receipt written by the box for a token the host never issued is
   ignored and does not crash or block reconciliation.

---

### Task 1: prove the receipt mount and helper

Run a throwaway spike, one engine mode at a time, before changing otter:
create an `otter-test-*` box with an extra bind mount of a scratch host
folder at `/usr/lib/otter/receipts`, then, as the box user and as box root,
write a file there and read it back on the host; on rootless docker and
nerdctl first grant the box user with `otter-home-map acl` from box root.
Repeat with a custom home and with `--unshare-host-fs`. Record per mode who
owns the written file on the host and whether the host user can read and
delete it.

- [x] Spike in all six modes; record the findings in this task.
- [x] Decide the in-box path and the grant from the findings.

Findings (a 0700 host folder, alpine, `--user 1000:1000` and `--user 0`):

| Mode | Box user writes | Box root writes as | Host reads and deletes |
| --- | --- | --- | --- |
| podman rootless (keep-id) | yes, as the host user | sub-UID 100000 | yes |
| podman, docker rootful | yes, as UID 1000 | root | yes |
| nerdctl, docker rootless | only after a grant | the host user | yes, after the grant |

On rootless docker and nerdctl the box user is a sub-UID. `home-map acl` (not
recursive) from box root grants it the folder and adds default entries for
both it and box root, so the host user can read what it writes; a bare
`setfacl` for the box user alone leaves its files unreadable on the host.
The mount is at `/usr/lib/otter/receipts`: the marker copy-out reads only
`/usr/lib/otter/markers`, and `/run` is a tmpfs in docker init boxes.
otter-init grants the folder on every boot when its owner is not the box
user, which happens only on those two modes.

### Task 2: sessions in the host record

**Files:** `pkg/ephemeral/state.go`, `pkg/hoststate/sessions.go` (new),
`pkg/hoststate/record.go`, probes.

**Interfaces (produces):**

```go
// ephemeral.State gains Generation string; NewState makes a new one.
// hoststate:
type Session struct{ Generation string; Reserved, Started time.Time; PID int; StartTicks uint64; BootID string }
// Record gains Sessions map[string]Session.
type StartReceipt struct{ Token string; PID int; StartTicks uint64; BootID string; Time time.Time }
type EndReceipt struct{ Token string; Status int; Time time.Time }
type Receipts struct{ Starts map[string]StartReceipt; Ends map[string]EndReceipt; Invalid []string }
func ReceiptDir(dir, creationToken string) (string, error)
func ReadReceipts(dir string) (Receipts, error)
func RemoveReceipts(dir string, names []string) error
func (r *Record) Admit(token string, now time.Time) error
func (r *Record) Retire(token string) bool
func (r *Record) Complete(token string, end, now time.Time) bool
func (r *Record) Reconcile(receipts Receipts, now time.Time) bool
func (r *Record) Empty() bool
```

`Reconcile` moves a reserved session to started on its start receipt,
completes a session on its end receipt (counting it only when its generation
is the state's), and never counts a token twice. Guest times are clamped to
`[Reserved, now]`.

- [ ] Probes: two ends at once both count; a duplicate end counts once; an
  end for an unknown token is ignored; an old generation's end updates the
  idle time but not the run count; a guest time in the future is clamped.
- [ ] Implement; run; commit.

### Task 3: the receipt folder and mount

**Files:** `pkg/hoststate` (folder path), `providers/engine.go` (mount),
`otter-init` (grant on rootless docker and nerdctl), `commands/remove.go`
(delete the folder with the box).

- [x] Probes: the create argv mounts `<machine folder>/receipts/<token>`; a
  failed create and remove delete the folder.
- [x] Implement; docs (How Otter Works); run; commit.

### Task 4: the session helper

**Files:** `internal/insidecontainer/session.go`, `cmd/otter/main.go` (an
early dispatch: no config, no root warning), `containermanager/helpers.go`
(`withSession`), `providers/engine.go` (mount the binary for every engine, as
`/usr/libexec/otter-helper`).

The helper claims `<token>.start` exclusively (a hard link, so a host
revocation and the start can't both win), runs the command as its child in
the same process group, forwards `SIGHUP` and `SIGTERM`, catches `SIGINT`
and `SIGQUIT` so the child keeps their default handling, writes
`<token>.end` and exits with the child's status, 128 plus the signal for a
signal death, as a shell reports it. Without a token it becomes the command.
It still registers in `/run/otter/sessions` until Task 5 replaces that.

- [x] Probes: exit status and signal death pass through; a hangup reaches the
  command; a revoked token never runs; an unwritable folder still runs the
  command.
- [x] Shell regression: a box shell still gets `^C` (real-engine check).
- [x] Implement; run; commit.

### Task 5: admission and completion

**Files:** `commands/sessions.go` (new), `commands/enter.go`,
`commands/ephemeral_sweep.go`, `commands/ephemeral_view.go`,
`commands/inspect.go`, `commands/ephemeral.go`, `containermanager/helpers.go`,
`providers/engine.go`, `hoststate/record.go`.

`enter` admits a token into every box's record under the box lock (an
ephemeral box that can't admit refuses the session; a normal one runs it
uncounted), runs the session, and settles the box's sessions when it
returns. Settling applies the receipts, revokes the box's own token if it
never started (a launch the engine refused) and any admission older than
five minutes, and for a foreground session completes the started sessions
whose helper is gone. Gone means: the box is stopped or created, or its
session probe (one `exec` printing the kernel boot ID and the
`/proc/<pid>/stat` of the session PIDs) no longer shows the PID with the
start ticks and boot ID the start receipt recorded. A gone session is
completed when otter sees it gone, not when it went. The sweeper settles
each ephemeral box in memory (read only) and, when a stale admission is
all that keeps a box, removes it through the locked path, which revokes
first and decides again. Forwarded signals go to the PID and start ticks of
the session's start receipt; a session not yet started is revoked instead.
`/run/otter/sessions` and its in-box registration are gone.

- [x] Probes: launch failure, loss of the host client, conversion with an
  open session, a stopped box, a stale admission, a revocation race, a
  full record (256 sessions), dip with its session still open.
- [x] Implement; docs (30.ephemeral, 16.Ephemeral Containers); run; commit.

Found on the way: a record holding 256 started sessions is about 77 KB,
over the 64 KiB record limit, so the box's record could not be read back.
The limit is now 256 KiB.

### Task 6: real engines

- [ ] `tests/e2e/ci/ephemeral.sh` gains a killed-client case and a detached
  session case; run it in all six modes, one at a time.
