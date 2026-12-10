# Otter daemon plan 3: user daemon and CLI

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** an account's user daemon (`otter daemon run`) keeps a live view of
the account's rootless boxes on every installed engine, serves it to
`otter daemon watch` and `otter daemon status`, and alone applies ephemeral
policies; ordinary commands stop sweeping.

**Architecture:** `pkg/daemon` holds what has no Otter command logic: the
endpoint (lock, socket, published address), the build ID and executable
watch, the line protocol, and the row store with its subscriber hub. The
server lives in `pkg/commands` (`daemon_*.go`), because the scheduler reuses
the `Sweeper`'s read and locked removal and the rows reuse `list`'s reads.
Each rootless scope (an installed engine) has one engine event stream; an
event refreshes one box, a lost stream or the periodic check rereads the
scope. A scheduler pass runs the sweeper over a scope; the next idle
deadline arms a timer.

**Tech Stack:** Go standard library (`net` Unix sockets, `SO_PEERCRED`,
`flock`), the engines' JSON event streams.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md` ("CLI",
"The two daemons", "Scheduler and removal", "Live updates").

## Global Constraints

- The daemons cover every installed engine; daemon commands reject
  `--container-manager` and there is no engine, mode or job option.
- Reads (`status`, `watch`) use `results`, `errors` and `scopes`; every
  error has the `ActionError` shape (`manager`, `rootful`, `status_code`,
  `detail`).
- Typed request errors: `daemon_unavailable`, `daemon_outdated`; scope
  errors: `engine_not_running`, `manager_error`.
- Socket paths go through `/proc/self/fd/<n>/daemon.sock` on an open folder
  descriptor, so a long home works.
- The user daemon accepts only its own UID and the requests `subscribe`,
  `status` and `run_pass`; requests are at most 4 KiB.
- A subscriber's queue is bounded; one that falls behind gets a fresh
  snapshot instead of its backlog.
- Rootful scopes come in plan 4; until then the user daemon covers rootless
  scopes only, and rootful ephemeral boxes wait for it.

## Review Focus

1. A session or lock appearing between the scheduler's decision and its
   removal keeps the box (the removal rereads under the box lock).
2. A daemon started twice for one account reports the running one and
   exits nonzero, leaving the first serving.
3. A client built from a different binary than the daemon gets
   `daemon_outdated` with the restart hint, never garbled data.
4. An engine that is installed but not running fails its scope only; the
   other scopes stay ready and the daemon keeps retrying it.
5. With the daemon stopped, `otter list` and ordinary commands make no
   policy reads (no marker copies, no session probes).

---

### Task 1: endpoint, build ID and `daemon run`

**Files:** `pkg/daemon/endpoint.go`, `pkg/daemon/buildid.go`,
`pkg/daemon/proto.go`, `pkg/commands/daemon_run.go`, `internal/cli/daemon.go`.

`daemon.Listen(dir)` takes `daemon.lock` (flock, non-blocking), binds
`daemon.sock` through the folder's descriptor and writes `daemon.json`
(`pid`, `build_id`) atomically; a held lock returns `ErrRunning` with the
running daemon's PID. `Close` removes the address and socket, then the
lock. `daemon.Dial(dir)` connects through the folder's descriptor. Every
connection opens with a hello in each direction carrying the build ID; a
mismatch answers `daemon_outdated`. The server reads the peer's UID with
`SO_PEERCRED` and refuses other UIDs. `daemon run` exits cleanly on
SIGINT/SIGTERM and when its executable is replaced.

- [x] Probes: second listener gets `ErrRunning` with the PID; a 200-byte
  home path binds and dials; build-ID mismatch; another UID refused (peer
  check through an injected UID); oversize request refused; shutdown clears
  the address; replaced executable detected.
- [x] Implement; `daemon` help screens and docs page; commit.

### Task 2: rows, store and hub

**Files:** `pkg/daemon/store.go`, `pkg/daemon/hub.go`.

A `Row` is `id`, `name`, `state`, `image`, `manager`, `rootful` and
`ephemeral` (raw JSON, `null` for a normal box). A `Scope` is `manager`,
`rootful`, `state` (`starting`, `ready`, `failed`) and
`last_reconciled_at`. `Store.SetScope(scope, rows, err)` replaces a scope's
rows; `Store.SetRow` and `Store.DeleteRow` change one box. Each returns the
`Change` it made (changed rows in full, `removed` keys, changed scopes and
their errors), empty when nothing displayed changed. The hub fans changes
out to subscribers, each with a queue of 64; an overflowing subscriber's
queue is replaced with one fresh snapshot.

- [x] Probes: replaying every change over the first snapshot equals a fresh
  snapshot, with 1,000 boxes and random edits; a slow subscriber gets a
  snapshot and memory stays bounded; an unchanged reread emits nothing.
- [x] Implement; commit.

### Task 3: scopes and engine events

**Files:** `pkg/commands/daemon_scope.go`, `pkg/containermanager` (an
`Events` method), `pkg/containermanager/providers`.

Each installed engine is a rootless scope. A full read is `list`'s read
(list, resolved states, host records for ephemeral info; no markers, no
probes). `ContainerManager.Events(ctx)` streams box IDs from
`podman events --format json`, `docker events --format '{{json .}}'` and
`nerdctl events --format '{{json .}}'` (`ID`, `Actor.ID`, or the `id` /
`container_id` inside nerdctl's `Event`). An event rereads that box, with
bursts coalesced; a closed stream rereads the scope and reconnects with
backoff; the scope is reread every five minutes. A scope whose engine can't
be reached fails with `engine_not_running` and is retried.

- [x] Probes: event parsing for the three formats (from real samples); a
  failing scope next to a ready one; a lost stream resyncs.
- [x] Implement `daemon watch` and `daemon status` over the socket; commit.

### Task 4: the scheduler

**Files:** `pkg/commands/daemon_scheduler.go`, `pkg/ephemeral/decide.go`.

A pass runs the sweeper over one scope with removal applied. Passes run at
startup, on `run_pass` (coalesced), when an event changes an ephemeral box's
state, every minute (detached sessions end without a client), and at the
next idle deadline (`ephemeral.NextDue`). Removal goes through the sweeper's
locked path, which rereads the box.

- [x] Probes with an injected clock: idle (timer fires at the deadline, not
  before), stop, boot, exit, runs; a session admitted just before removal
  keeps the box; a lock taken just before removal keeps it.
- [x] Implement; commit.

### Task 5: cutover

**Files:** `internal/cli/root.go` (`withSweep`), `pkg/commands/{list,enter,
stop,backup,batchrun,ephemeral,cleanup_ephemeral,ephemeral_sweep,lock,
inspect,modify,start,assemble}.go`.

Remove every command-time sweep: `withSweep`, `list`'s, the stop-policy hook
in `stop`, `backup`'s, batch commands', the end-of-session removal in
`enter` (it settles its sessions and asks the daemon for a pass), and
generic `cleanup`'s ephemeral boxes. Commands read what they need
themselves. `ephemeral sweep` asks the daemon for a pass; `--no-apply`
stays a local read-only report. `dip`, `modify --ephemeral` and ephemeral
manifest items require the user daemon to be running and name
`otter daemon run` (and, after plan 5, `otter daemon install --enable-now`)
when it isn't; a dip whose session never ran is still removed by dip.

- [x] Probes: with no daemon, `list`, `inspect`, `start`, `stop` run no
  marker copy or session probe (CLI fake-engine trace); dip refuses without
  a daemon; `ephemeral sweep` asks the daemon.
- [x] Update docs and help; commit.

### Task 6: real engines

- [x] `tests/e2e/ci/ephemeral.sh` runs a scratch user daemon and waits for
  removals; add duplicate startup, signal shutdown, a long home path,
  `status` and `watch` steps. Run the rootless modes one at a time
  (rootful waits for plan 4).

  Results (83 steps each, no leftovers): podman, docker and nerdctl
  rootless all pass. The first nerdctl run found the minute passes reading
  stopped boxes' markers, a quick start under the box's lock on rootless
  nerdctl; fixed in `292783a05`, then every mode was run again.
