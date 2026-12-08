# otter ephemeral Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `otter ephemeral` (`dip`, `dp`): throwaway boxes that remove
themselves by a policy, crash- and reboot-safe, with `modify --ephemeral`
to turn a box ephemeral or normal again.

**Architecture:** A pure package `pkg/ephemeral` owns policies, the marker,
the removal decision, progress text, names and home rules. `pkg/commands`
adds a sweeper that applies the decision to real boxes under the op lock,
session-end handling inside `enter`, the `dip` command, and the modify,
list, inspect, cleanup and assemble hooks. Sessions register in
`/run/otter/sessions/<pid>` through a prefix on enter's command.

**Tech Stack:** Go (urfave/cli v3), POSIX sh (otter-init), bash e2e.

**Spec:** `docs/superpowers/specs/2026-12-08-otter-ephemeral-design.md`
(updated 2026-12-09 for foundation, clone and modify).

## Global Constraints

- Marker: `/usr/lib/otter/markers/ephemeral`, `key=value` lines; empty file
  means not ephemeral; unknown keys kept on rewrite; unparsable means never
  deleted, and reported by `list`/`sweep`.
- Policy grammar: `exit` | `stop` | `boot` | `runs:N` (N >= 1) |
  `idle:DURATION` (Go duration plus `d`, at least `1m`).
- Default policy: setting `ephemeral.default-policy`, else `exit`.
- Home: `~/.local/share/otter/ephemeral/<name>/` via `EnsureCustomHome`; a
  policy deletes a home only under `ephemeral/` and with
  `CustomHomeRemovalAllowed`.
- Never auto-remove: a locked box, a box with an open session, a box whose
  marker is missing or unparsable, a box another otter is changing, a box
  still in its first-time setup.
- Names: `<adjective>-<water-noun>`, 10 tries, then a numeric suffix.
- `dip` always `--no-entry`; failed setup removes the box after printing the
  error. Exit code is the session's.
- Sweep: before `list`, `dip` (all forms), `cleanup` over every box; before
  commands naming one box (not `remove`) over that box. Removals reported on
  stderr, never in `--json` stdout.
- Help/doc rows, flags and packages ordered by length (repo rule); no
  backwards compatibility code; no in-tree `*_test.go` (probes in
  `tests/golang/check.sh`).

## Review Focus

1. A session open in a second terminal while the first exits: `exit` must
   keep the box (open-session count is taken under the lock, after the
   marker re-read).
2. A box made ephemeral with `modify --ephemeral` whose home is the user's
   real home or a custom `--home`: removal must never delete that home.
3. The terminal closing (SIGHUP) mid-session: the session's end must still
   be counted and the policy applied.
4. Sweeps over many boxes when one box's engine `cp` fails: the others are
   still swept, the failing box is reported, nothing is removed for it.
5. `dip --clone` of a running box without `--stop`: refused before anything
   is made, as `clone` refuses it.

---

### Task 1: The ephemeral package

**Files:** Create `pkg/ephemeral/{policy,marker,decide,names,home}.go`.
Test: probes in `tests/golang/check.sh` (`TestEphemeral*Probe`).

**Interfaces (Produces):**
- `type Policy struct{ Kind string; Runs int; Idle time.Duration }`,
  kinds `KindExit|KindStop|KindBoot|KindRuns|KindIdle`;
  `ParsePolicy(string) (Policy, error)`; `(Policy) String() string`
  (`idle:2d`, `idle:1d12h`, `idle:90m`, `runs:3`).
- `type Marker struct{ Policy Policy; Created time.Time; BootID string;
  Runs int; LastSessionEnd time.Time; extra []string }`;
  `ParseMarker([]byte) (Marker, bool, error)` (ok false for empty);
  `(Marker) Bytes() []byte`; `NewMarker(Policy, now time.Time, bootID string) Marker`.
- `type Facts struct{ State string; Sessions int; SettingUp, Locked bool;
  BootID string; Now time.Time }`;
  `Decide(Marker, Facts) (remove bool, reason string)`;
  `Progress(Marker, Facts) string`.
- `GenerateName(taken func(string) bool, intn func(int) int) string`.
- `HomeDir(dataDir, name string) string`; `PolicyHome(dataDir, home string) bool`.

- [ ] Probes: `TestEphemeralPolicyProbe` (each form; `idle:1d12h` is 36h;
  `idle:59s`, `runs:0`, `idle:`, `exitx`, `idle:-1h` refused; String round
  trip), `TestEphemeralMarkerProbe` (round trip keeps `color=blue` unknown
  key; empty → ok false; `policy=bogus` → error), `TestEphemeralDecideProbe`
  (table: locked keeps; removing keeps; broken removes; sessions keep;
  setting-up keeps; exit needs runs >= 1; runs:2 at 1 keeps, at 2 removes;
  stop only when stopped, not created; boot on a new boot id; idle from
  last-session-end else created; paused keeps), `TestEphemeralNamesProbe`
  (shape `^[a-z]+-[a-z]+$`, suffix after 10 taken), `TestEphemeralHomeProbe`
  (`ephemeral/x` yes; `ephemeral` itself, the data dir, `~` no; a symlink
  into `ephemeral/` judged by its target).
- [ ] RED, implement, GREEN, lint, commit `feat(otter): ephemeral policies, marker and removal rules`.

### Task 2: Marker at create, sessions

**Files:** `pkg/containermanager/{markers,interface,helpers}.go`,
`providers/engine.go`, `pkg/commands/create.go`,
`internal/insidecontainer/assets/.../otter-init` (sessions dir),
fake engines in `tests/e2e/cli`.

**Interfaces (Produces):**
- `containermanager.MarkerEphemeral = "ephemeral"`.
- `CreateOptions.Ephemeral []byte`: create writes it as the marker (empty
  when nil), with the lock marker.
- `ContainerManager.OpenSessions(ctx, name) (int, error)`: exec as root;
  counts `/run/otter/sessions/*` whose pid is alive, deletes the rest.
- `BuildCommandArgs` prefixes `sh -c 'echo > /run/otter/sessions/$$ ...; exec "$@"'`
  (best effort: a missing folder never blocks a session).
- otter-init: `install -d -m 1777 /run/otter/sessions` on every boot.

- [ ] Probes: `TestBuildCommandArgsSessionProbe` (prefix present, user
  command and su wrapping intact), `TestOpenSessionsScriptProbe` (runs the
  script with `sh` against a temp dir: live pid counted, dead pid deleted),
  create writes an empty `ephemeral` marker by default and the given bytes
  otherwise. Shellcheck clean. Commit `feat(otter): sessions and the ephemeral marker`.

### Task 3: Sweep, removal and session end

**Files:** Create `pkg/commands/ephemeral_sweep.go`; modify `enter.go`,
`list.go`, `cleanup.go`, `internal/cli/root.go` (sweep option on name
commands).

**Interfaces (Produces):**
- `type Sweeper struct{...}`; `NewSweeper(cfg, cm) *Sweeper` with seams
  `now`, `bootID`; `(s) One(ctx, name) (removed bool, err error)`;
  `(s) All(ctx, apply bool) ([]SweepRow, error)`;
  `SweepRow{Name, Policy, Progress, Action, Reason, Error string}`.
- `(s) SessionEnded(ctx, name) error`: under the op lock re-read marker,
  `runs++`, `last-session-end=now`, write, then decide with a fresh session
  count (exit/runs only).
- Removal: op lock state `removing`; re-check; stop; remove as
  `remove --force --prune`; delete the home only when `PolicyHome` and
  `CustomHomeRemovalAllowed`; stderr `'<name>' removed: <reason>`.

- [ ] Probes (fake ContainerManager): exit after last session removes;
  open second session keeps; locked keeps; unparsable marker reported, kept;
  home outside `ephemeral/` kept with a note; cp failure on one box doesn't
  stop the sweep of the next; `enter` on an expired box removes and errors
  `'<name>' was removed: <reason>`.
- [ ] Enter: on an ephemeral box, catch SIGHUP/SIGTERM during the session,
  then `SessionEnded` with `context.WithoutCancel`.
- [ ] Commit `feat(otter): ephemeral boxes remove themselves`.

### Task 4: `otter dip`

**Files:** Create `pkg/commands/ephemeral.go`, `internal/cli/ephemeral.go`,
help files `otter_ephemeral.help`, `otter_ephemeral_list.help`,
`otter_ephemeral_sweep.help`, `otter.help` row, doc
`03.Commands/NN.ephemeral.md`, Concepts page, settings
(`ephemeral.default-policy`), `config` section, CLI e2e cases.

**Interfaces:** `DipOptions{Name, Policy, Clone string; Create CreateOptions;
CloneStop, CloneFromImage bool; Command []string}`;
`NewDipCommand(cfg, cm).Execute(ctx, DipOptions) (exitCode int, err error)`.

- [ ] Flags: every create flag, plus `--name`(`-n`), `--rm-policy`(`-rp`),
  `--clone`, and clone's `--from`, `--stop`, `--duplicate-home`.
- [ ] Bare `otter dip <word>`: error pointing to `--name`.
- [ ] CLI e2e: `dip -- true` removes; exit code passes through; `--name`;
  `dip list`, `dip sweep --no-apply`; unknown word refused; bad policy
  refused before anything is created.
- [ ] Commit `feat(otter): otter dip makes throwaway boxes`.

### Task 5: modify, list, inspect, cleanup, manifests

**Files:** `pkg/commands/{modify,list,inspect,cleanup,assemble}.go`,
`pkg/manifest/{types,resolve}.go`, `internal/cli/modify.go`, help and docs.

- [ ] `modify --ephemeral <policy>` (`-ep`) / `--no-ephemeral` (`-ne`):
  change `ephemeral` From/To, applies `now`; keeps counters on a policy
  change; refused together.
- [ ] `list` marks ephemeral boxes; JSON `ephemeral` null or
  `{policy, created, runs, last_session_end, locked_pause}`.
- [ ] `inspect` Ephemeral section with progress.
- [ ] `cleanup` deletes orphaned homes under `ephemeral/` (honours
  `--no-apply`).
- [ ] Manifest item key `ephemeral = "<policy>"`, inherited by `include`;
  the box gets its own home under `ephemeral/` unless `home` is set, and
  no entry.
- [ ] Probes for each; commit `feat(otter): ephemeral in modify, list, inspect, cleanup and manifests`.

### Task 6: Real-engine checks

**Files:** `tests/e2e/ci/ephemeral.sh`, CI workflows (alpine job, every
mode), `tests/scripts/check.sh` needles, `tests/README.md`.

- [ ] Steps: `dip -- true` removes box and home; `runs:2`; `stop` after
  `otter stop` then `list`; `boot` by rewriting `boot-id`; `idle` by
  rewriting `last-session-end`; `modify --ephemeral`/`--no-ephemeral`;
  locked kept; a real `--home` kept; orphan home cleaned by `cleanup`.
- [ ] Run on podman alone, then rootless nerdctl alone; commit
  `test(otter): real-engine ephemeral checks`.
