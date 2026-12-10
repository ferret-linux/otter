# Otter daemon plan 4: the system daemon

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `otter daemon run --system` runs as root once per host and serves
each account the rootful engine work on its own boxes; the account's user
daemon covers its rootful scopes through it, so rootful ephemeral boxes are
removed like rootless ones.

**Architecture:** the system daemon reuses the user daemon's scopes on
rootful managers, with no records, no scheduler and no host writes. Its rows
carry each box's owner UID and creation token; a subscriber sees only the
rows its UID owns (root sees all). Requests that touch one box (`inspect`,
`probe_sessions`, `stop`, `remove`) reread the box and act only when its
full ID, owner label and, for `stop` and `remove`, creation-token label
match. The user daemon keeps one connection to it: a rootful scope per
engine fed by that subscription, and a sweeper whose engine side goes
through the requests while locks, records, receipts, exports and ephemeral
homes stay in the user daemon.

**Tech Stack:** Go standard library; the line protocol and store of plan 3.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md` ("The
two daemons", "Requests", "Scheduler and removal", "Live updates").

## Global Constraints

- The system daemon runs as root, keeps its lock, socket and address in
  `/run/otter`, never writes in a home and never reads files a box writes
  (in-box existence checks and the structured session probe only).
- Any account may connect; every request is authorized by the peer's UID
  against the box's `otter.owner_uid` label. Root's requests cover every
  box.
- Requests: `subscribe`, `inspect`, `probe_sessions`, `stop`, `remove`;
  each names one box by full ID except `subscribe`; `stop` and `remove`
  carry the creation token.
- A stopped or unreachable system daemon fails the user daemon's rootful
  scopes with `system_daemon_unavailable`; the rootless scopes are
  unaffected, and the user daemon reconnects with backoff.
- The user daemon holds the box's operation lock across a rootful stop or
  removal; the system daemon takes no operation locks.
- `dip`, apply of ephemeral manifest items and `modify --ephemeral` on a
  rootful box also require the system daemon.

## Review Focus

1. Another account's request on a box (stop, remove, inspect, probe)
   is refused and the box is untouched; its rows never reach the
   other account's stream.
2. A box replaced under the same name (new ID) or a stale creation token
   is never stopped or removed.
3. The system daemon going away marks only the rootful scopes failed;
   the user daemon keeps serving rootless rows and recovers when it
   returns.
4. A root process running a rootful engine calls it directly, not through
   the escalator.
5. A rootful box whose setup state can't be read is kept (no marker copies
   by root).

---

### Task 1: root runs rootful engines directly

**Files:** `pkg/containermanager/providers/engine.go` (and the other
places that prefix the escalator), `cmd/otter/main.go`.

A rootful manager in a process that is already root runs the engine binary
itself: the system daemon must not depend on sudo. `main` does not warn
about root for `otter daemon`.

- [x] Probe: a rootful engine built with an effective UID of 0 runs
  `podman …`, not `sudo podman …`; with another UID, the escalator.
- [x] Implement; commit.

### Task 2: a shared endpoint and `daemon run --system`

**Files:** `pkg/daemon/endpoint.go`, `pkg/daemon/store.go`,
`pkg/commands/daemon_system.go`, `pkg/commands/daemon_scope.go`,
`internal/cli/daemon.go`.

`daemon.Listen` takes whether the endpoint is shared: a shared folder is
`0755`, its socket `0666` and its lock and address `0644`. The system
daemon refuses to run unless root, covers every installed engine rootful
with the plan 3 scopes (no records, no passes) and serves `subscribe`
filtered by the peer's UID. Rows gain `owner_uid` and `creation_token`,
sent only between the daemons. `Store.Subscribe` takes a filter applied to
the snapshot and to every change (a removed key is sent when the removed
row passed it).

- [x] Probes: a filtered subscriber's replayed changes equal its filtered
  snapshot; a row of another owner never reaches it; root sees every row;
  a non-root `daemon run --system` fails naming root.
- [x] Implement, with help and docs; commit.

### Task 3: the box requests

**Files:** `pkg/daemon/proto.go`, `pkg/commands/daemon_system.go`.

`inspect` returns the fields a sweep reads (ID, name, status, exit code,
creation token, custom home, list's resolved state). `probe_sessions`
runs `SessionProbe` on a running box. `stop` stops by full ID; `remove`
force-removes by full ID with its volumes, then the box's private image
when no other box uses it. Each request rereads the box by full ID and
refuses (`request_refused`) when it is gone, its owner label is not the
peer's UID (unless the peer is root), or, for `stop` and `remove`, its
creation-token label differs.

- [x] Probes: each request from the owner works; from another UID, with a
  wrong token, or for a replaced box (same name, new ID) is refused with
  the engine untouched; root may act on any box.
- [x] Implement; commit.

### Task 4: the user daemon's rootful scopes

**Files:** `pkg/commands/daemon_rootful.go`, `pkg/commands/daemon.go`,
`pkg/commands/daemon_scheduler.go`, `pkg/commands/ephemeral_sweep.go`,
`pkg/commands/sessions.go`.

The user daemon subscribes to the system daemon when it is installed (any
engine installed). Each system scope becomes a rootful scope of the user
daemon; its rows get their ephemeral state from the account's records and
lose the owner and token. A lost or refused connection fails the rootful
scopes with `system_daemon_unavailable` and reconnects with backoff; the
daemon's status lists the system daemon's state. Rootful passes run the
same sweeper with an engine side that goes through `inspect`,
`probe_sessions`, `stop` and `remove`, then cleans up on the host as a
local removal does (exports, record, anchor, entry, ephemeral home). The
sweep and session code take a narrow engine interface instead of the whole
manager. A rootful box's markers are never read: an unknown setup state
keeps a broken box.

- [x] Probes (fake system daemon): rootful rows reach `watch` with their
  ephemeral state; a due rootful box is stopped and removed through the
  requests and its host files cleaned; a lock or a session appearing before
  removal keeps it; losing the system daemon fails only the rootful scopes,
  which recover.
- [x] Implement; commit.

  Found on the way: a record change (a policy set, changed or cleared, a
  lock) makes no engine event, so a rootful box's row never learned it was
  ephemeral. Each pass now rereads the records of its scope's rows, which
  also catches it for rootless boxes within a minute.

### Task 5: commands, status and docs

**Files:** `pkg/commands/daemon_client.go`, `pkg/commands/{dip,modify,
assemble}.go`, help screens, `otter docs` pages.

`requireUserDaemon` also requires the system daemon's scope for a rootful
box. `daemon status` reports both daemons, including a stopped system
daemon when the user daemon is stopped. Docs and help describe the system
daemon, its requests and `sudo otter daemon run --system`.

- [x] Probes: a rootful dip without the system daemon is refused naming
  it; status lists both daemons.
- [x] Update docs and help; commit.

  Commands check that the system daemon is running (holds `/run/otter`),
  not that the user daemon's rootful scope is ready: a scope that is
  catching up still removes the box once it is.

### Task 6: real engines

- [x] `tests/e2e/ci/ephemeral.sh` runs a system daemon for rootful modes
  (root, `/run/otter`) beside the scratch user daemon; add a request from
  another account and the loss of the system daemon. Run each rootful mode
  one at a time, then rerun one rootless mode.

  Results: podman rootful 99/99, docker rootful 99/99, nerdctl rootful
  98/99, podman rootless 83/83. The nerdctl failure is the pre-existing
  `dip --clone` one (nerdctl's commit needs a running task). The runs
  found the system daemon's log naming a removed box by its ID (fixed in
  828a7d6bb). The suite refuses to run beside a system daemon it didn't
  start.
