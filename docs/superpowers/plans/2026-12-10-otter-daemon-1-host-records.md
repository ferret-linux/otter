# Otter daemon, plan 1: host records, locks, and machine identity

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans
> to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for
> tracking.

**Goal:** Move a box's lock and ephemeral policy out of in-box marker files
into a host-owned record per box, keyed by manager, mode, and full ID, under
a per-machine folder; key operation locks the same way, with nesting carried
by the context.

**Architecture:** `containermanager.BoxKey` names a box everywhere. `oplock`
keys lock files by it and carries held keys in the context instead of a
process-wide map. A new `pkg/hoststate` finds the machine ID, the machine
folder, and loads and saves `Record` JSON files atomically. Commands that
read or write the lock or the policy go through the record; the in-box lock
and ephemeral markers and their readers are deleted. The sweeper stays until
plan 3, reading records; it reads in-box markers only for the bootstrapped
marker of an ephemeral box, until plan 2.

**Tech stack:** Go, flock(2), JSON files, overlay probes in
`otter/tests/golang/check.sh`, the fake-engine CLI suite.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md`
(sections "Endpoints and machine identity", "Ephemeral state and session
accounting", "Operation ownership").

## Global constraints

- No backwards compatibility: delete the lock and ephemeral markers, their
  parsers and readers; no migration, no fallback.
- Machine ID order: `/etc/machine-id`, `/var/lib/dbus/machine-id`,
  `/var/lib/otter/machine-id`.
- Machine folder: `~/.local/share/otter/hosts/<machine-id>/`. Operation
  locks stay in the shared `~/.local/share/otter/ops`.
- A missing record means unlocked and not ephemeral. An unreadable or
  conflicting record (wrong creation token) means the lock state is unknown
  and the box is never removed by policy.
- Labels: `otter.owner_uid` and `otter.creation_token` on every box created.
- Every Go test is an overlay probe; every fix gets a probe that fails
  without it.
- Docs and help that mention the lock or ephemeral marker are updated in the
  task that changes the behaviour.

## Review focus

1. Two processes acting on the same box (lock while removing): the second
   waits; a cancelled context stops the wait. Probe in Task 1.
2. A nested operation in the same flow (a quick-start copy inside a remove)
   must not deadlock. Probe in Task 1.
3. A home shared by two machine IDs: each machine sees only its records.
   Probe in Task 2.
4. A record whose creation token doesn't match the box (same ID reused, or a
   hand-copied file) must protect the box. Probe in Task 5.
5. `otter list` on a stopped rootless nerdctl box that isn't ephemeral must
   not read markers. CLI-suite check in Task 5.

---

### Task 1: box keys and context-carried operation locks

**Files:**

- Modify: `otter/pkg/containermanager/constants.go` (add `BoxKey`)
- Modify: `otter/pkg/oplock/oplock.go`
- Modify callers in `pkg/commands`: `state`, `clone`, `ephemeral`, `remove`,
  `restart`, `modify`, `broken`, `enter`, `ephemeral_sweep`; and
  `pkg/containermanager/providers/quickstart.go`
- Test: `otter/tests/golang/check.sh` (oplock probes)

**Interfaces (produces):**

```go
// containermanager
type BoxKey struct { Manager string; Rootful bool; ID string }
func (k BoxKey) String() string // "<manager>-<rootful|rootless>-<id>"

// oplock
func Hold(ctx context.Context, key containermanager.BoxKey, op string) (context.Context, func(), error)
func Wait(ctx context.Context, key containermanager.BoxKey) error
func Current(key containermanager.BoxKey) (string, bool)
```

`Hold` returns a context carrying the key; a `Hold` or `Wait` on a context
already carrying the key returns at once. Acquisition polls `LOCK_NB` until
it succeeds or the context ends. The process-wide `held` map is deleted.
Callers build the key from `cm.Name()`, `inspect.Rootful`, and the full ID.

- [ ] Rewrite the oplock probes for the new API, and add: a second `Hold` on
  a fresh context blocks until the first releases; with a cancelled context
  it returns `context.Canceled`; a `Hold` on the returned context is nested.
- [ ] Run them; they fail to compile against the old API.
- [ ] Implement, update every caller to pass the returned context on.
- [ ] Run `tests/golang/check.sh` and the CLI suite; commit.

### Task 2: machine ID and machine folder

**Files:** Create `otter/pkg/hoststate/hoststate.go`; test in `check.sh`.

**Interfaces (produces):**

```go
func MachineID() (string, error)                 // the fixed order above
func machineIDFrom(paths []string) (string, error) // the first readable, 32 hex chars
func Dir(home, machineID string) string          // OtterDataDir(home)/hosts/<id>
```

- [ ] Probe: first readable valid file wins; an invalid one (not 32 lower
  hex) is skipped; none is an error naming `otter daemon install`. `Dir`
  for two IDs over one home gives two folders.
- [ ] Implement; run; commit.

### Task 3: one atomic file writer

**Files:** Create `otter/pkg/atomicfile/atomicfile.go`; modify
`pkg/commands/index.go` to use it and delete `writeFileAtomic`.

**Interfaces (produces):** `func Write(path string, data []byte, mode os.FileMode) error`
(temp file in the same folder, sync, chmod, rename; folders 0o750).

- [ ] Probe: writes the content and mode; leaves no temp file; a failed
  rename leaves the old file intact.
- [ ] Move the code, keep the export wording at the caller; run; commit.

### Task 4: the box record store

**Files:** Modify `otter/pkg/hoststate/`; modify `pkg/ephemeral/marker.go`
(rename to `state.go`).

**Interfaces (produces):**

```go
// ephemeral: Marker becomes State, JSON-encoded; ParseMarker and Bytes go.
type State struct {
    Policy         Policy    `json:"policy"`
    Created        time.Time `json:"created"`
    BootID         string    `json:"boot_id"`
    Runs           int       `json:"runs"`
    LastSessionEnd time.Time `json:"last_session_end,omitzero"`
}
// hoststate
type Record struct {
    CreationToken string           `json:"creation_token"`
    Locked        bool             `json:"locked"`
    Ephemeral     *ephemeral.State `json:"ephemeral,omitempty"`
}
func Load(dir string, key containermanager.BoxKey) (Record, bool, error)
func Save(dir string, key containermanager.BoxKey, r Record) error
func Delete(dir string, key containermanager.BoxKey) error
```

Records live in `<dir>/boxes/<key>.json`. `Policy` gets `MarshalText` and
`UnmarshalText` over its existing `String` and `ParsePolicy`. Callers hold
the box's operation lock around a load and save.

- [ ] Probe: save then load round-trips; a missing file is `ok == false`
  with no error; malformed JSON and an invalid policy are errors; a
  symlinked record file is refused; delete of a missing record succeeds.
- [ ] Implement; delete the marker codec and its probes; run; commit.

### Task 5: labels, and the lock in the record

**Files:** `providers/engine.go` (labels, inspect), `containermanager/types.go`
(`InspectResult.OwnerUID`), `commands/create.go` (token on every create;
no record until there is state to keep), and in `commands`: `lock`, `unlock`, `remove`,
`upgrade`, `assemble`, `restore`, `backup`, `inspect`, `plan_reader`,
`ephemeral_view`;
`containermanager/markers.go` (delete `MarkerLock`, `LockMarker`,
`Locked`), docs (`02.lock.md`, `15.unlock.md`, FAQ, How Otter Works).

**Interfaces (produces):**

```go
// commands
func readBoxRecord(ctx context.Context, cm containermanager.ContainerManager,
    inspect *containermanager.InspectResult) (hoststate.Record, error)
func updateBoxRecord(ctx context.Context, cm containermanager.ContainerManager,
    inspect *containermanager.InspectResult, change func(*hoststate.Record)) error
func deleteBoxRecord(ctx context.Context, key containermanager.BoxKey) error
```

`readBoxRecord` returns the zero record for a missing file and an error for
an unreadable one or a token mismatch (`errRecordOfAnotherBox`).
`updateBoxRecord` holds the box's operation lock with an empty operation, so
`list` keeps showing the engine state. `remove` deletes the record after the
engine removes the box; clone and restore write a fresh one (restore with
the archive's lock).

- [ ] Probes: lock then unlock writes and clears `locked` in the record
  without `WriteMarkers`; a token mismatch reports `lock_state_unknown`;
  removing a box deletes its record; the create argv carries both labels.
- [ ] CLI suite: lock/unlock on a stopped fake rootless nerdctl box and
  `list` never call the engine's `cp`.
- [ ] Implement; update docs; run everything; commit.

### Task 6: the ephemeral policy in the record

**Files:** in `commands`: `ephemeral`, `ephemeral_sweep`, `ephemeral_view`,
`modify`, `list`, `inspect`, `assemble`, `clone`;
`containermanager/markers.go` (delete `MarkerEphemeral`); docs
(`30.ephemeral.md`, `18.modify.md`, `16.Ephemeral Containers.md`).

The sweeper loads the record first and reads in-box markers only for an
ephemeral box (for the bootstrapped marker). `SessionEnded` updates the
record under the box lock.

- [ ] Probes: dip writes the policy into the record; `modify --ephemeral`
  and `--no-ephemeral` change it keeping counters; a session end counts in
  the record; a box without a record is not ephemeral and its markers are
  never read by list; an unreadable record is reported `unreadable` and
  kept.
- [ ] Implement; update docs; run everything; commit.

### Task 7: real engines

- [ ] Build, then run `tests/e2e/ci` suites touching lock, ephemeral,
  clone and restore one mode at a time across all six modes, with scratch
  config and home; fix what they find, each fix its own commit.
