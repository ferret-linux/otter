# Otter daemon plan 5: service install and uninstall

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `otter daemon install` writes and, with `--enable-now`, registers
and starts system services for the system daemon (once per host) and an
account's user daemon on systemd, OpenRC, runit and dinit, and `otter
daemon uninstall` takes an account's service away again, so both daemons
run from boot without a login and come back whenever they exit.

**Architecture:** a new `pkg/services` package renders the services from
embedded templates, detects the active init, keeps install records in
`/var/lib/otter/services` and turns them into a plan of file, registration
and start actions. Every host path goes through a root prefix and every init
tool through a runner, so probes run whole installs in a scratch folder. The
command plans as the invoking user; to apply, a non-root invocation runs
itself again through `--sudo-command` with the account and the engine
folders it found, so one prompt covers every root write.

**Tech Stack:** Go standard library (`text/template`, `embed`, `os/user`);
the action envelope of `pkg/commands`.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md` ("CLI",
"Service installation and templates", "Rootless engines before login",
"Versions").

## Global Constraints

- Services: the system daemon `otter-daemon`; the user daemon
  `otter-daemon@<account>` on systemd and `otter-daemon.<account>`
  elsewhere. Each account's systemd unit is a file of its own,
  `otter-daemon@<account>.service`, not the spec's `otter-daemon@.service`
  template: the unit holds the account's engine folders and the otter it
  installed, which a template shared by every account can't. All restart
  whenever the daemon exits.
- Inits: `systemd`, `openrc`, `runit`, `dinit`; `--init auto` resolves the
  active one, and any other init is refused naming `otter daemon run`.
- Records: `/var/lib/otter/services/system.json` and
  `user-<account>.json`, each with the init, account, executable,
  arguments, and every generated file with its sha256.
- An installed file that differs from its record is never overwritten or
  removed. Changed contents need `--replace`; identical ones are
  unchanged. `--no-apply` makes no host writes and runs no init tool.
- The executable path is absolute and rendered as one literal argument in
  each format, spaces included.
- The user daemon runs as the account with its home and a `PATH` holding
  the engine folders found at install time.
- Output is the action envelope: one result per file, registration and
  start, with `changed`, `unchanged`, `would_change` or `failed`.

## Review Focus

1. A hand-edited service file is reported and left alone by install,
   `--replace` and uninstall.
2. A second account's install leaves the system daemon's service
   unchanged; uninstalling one of two accounts keeps the shared files.
3. An init tool failing halfway leaves earlier actions reported as done,
   and a rerun finishes registration and start without rewriting files.
4. A daemon started by hand is named before the installed one would be
   started or restarted.
5. A path with spaces or shell characters in the executable or home runs
   as one argument in every format.

---

### Task 1: render the services

**Files:** create `pkg/services/{render.go,templates/*}`; probes in
`tests/golang/check.sh` with goldens under `tests/golang/services/`.

`Render(init Init, unit Unit) ([]File, error)` with `Unit{Account, UID,
Home, Executable, Path, Env}` (empty account for the system daemon) and
`File{Path, Mode, Data}`. Per-format quoting: systemd `"..."` with `%%` and
`$$`; OpenRC `command=/usr/bin/env` with single-quoted `command_args` (it
is `eval`ed); runit a `run` script with single quotes and `chpst -u`, plus
a `log/run` through `logger`; dinit `"..."` with `run-as`, `restart =
true`, `type = process`. The non-systemd user daemon gets `HOME`, `USER`,
`LOGNAME` and `PATH` through `env`.

- [x] Golden probes for both daemons in all four formats, and one with
  spaces, quotes, `$` and `%` in the executable and home.
- [x] Implement; commit.

  `dinit-check` (dinit 0.23) accepts the quoting and
  `restart-limit-count = 0`, and refuses `description`, which dinit
  services don't have.

### Task 2: detect, record and plan

**Files:** `pkg/services/{detect.go,record.go,plan.go}`; probes.

`Detect(host Host) (Init, error)` reads PID 1's name and the init's run
folders under the host root; runit also finds its `runsvdir` folders, and
more than one is ambiguous, naming `--runit-dir`. `Plan(host, opts)` reads
the records and installed files and returns the actions for install or
uninstall. No file is shared between services.

- [x] Probes: detection of each init and of an unsupported one; first
  install; repeat install unchanged; changed contents refused then
  replaced; hand-edited file refused even with `--replace`; second account
  shares the system service; uninstall of one of two accounts, then of the
  last; `--no-apply` leaves the host root byte for byte unchanged.
- [x] Implement; commit (with Task 3: each step carries its own action, so
  a plan and its apply are one code path).

### Task 3: apply

**Files:** `pkg/services/apply.go`; probes.

Files are staged next to their targets and renamed into place, records
last. `--enable-now` registers and starts through the init's own tool;
`--replace --enable-now` restarts a running service. Before a start or
restart, a daemon running outside the service (its folder held, the
service not active) is named and refused. Each step is a result; the
first failure stops the run with what was done reported.

- [x] Probes with a fake runner: each init's command sequence; a failing
  `enable` reported with the files written; a rerun finishes it without
  rewriting; a hand-started daemon refused; uninstall stops, disables and
  removes.
- [x] Implement; commit.

  Each file is written atomically on its own rather than all staged
  first; a failure stops the run and reports which steps were taken. A
  plan only queries the init (`is-enabled`, `is-active`, `status`). A
  daemon started by hand is refused at plan time, so `--no-apply` names
  it too.

### Task 4: the command

**Files:** `internal/cli/daemon.go`, `pkg/commands/daemon_install.go`,
help screens, `otter docs` daemon page, completions.

`install` and `uninstall` with the spec's options. A non-root apply runs
`<escalator> <otter> daemon install|uninstall --account <name> --path
<folders> ...` and passes its output and exit status on. `install` warns
when rootless docker or nerdctl would wait for the account's login
(systemd without lingering). The daemons pick up the account's runtime
folder when it appears after they start.

- [x] CLI suite: `--no-apply` output in text and JSON, an unsupported
  init, `--container-manager` refused.
- [x] Implement, help and docs; commit.

  The re-run carries a hidden `--escalated`, so an escalator that doesn't
  make otter root fails instead of running otter again and again. The
  login warning goes to stderr in text mode only: a JSON plan's stderr
  stays empty. The runtime folder fix is its own commit (3a22ddaad).

### Task 5: real inits

**Files:** `tests/e2e/ci/services.sh` (the shellcheck list globs
`tests/e2e/ci/*.sh`).

A privileged rootful podman box per init (systemd, OpenRC, runit, dinit)
with the built otter and a fake engine: install with `--enable-now`, both
daemons running, a killed daemon restarted, a second account sharing the
system daemon, uninstall of one account then the last, `--replace` of a
live service. One init at a time.

- [x] Run each init; record results here; commit.

  Images: `arch-otr` (systemd), `artix-otr:openrc`, `void-otr:glibc`
  (runit), `chimera-otr` (dinit). The fake engine answers `ps` with no
  boxes and `events` with nothing, all a daemon asks. The suite also
  checks the plan writes nothing, a daemon started by hand is named, the
  daemon's log is kept (except OpenRC's, which goes to whatever syslog the
  host runs), nothing is left after the last uninstall, and `--replace`
  moves otter into a folder named with a space and a quote. Real inits
  found four bugs, each fixed with a probe or golden that fails without
  it: the shared systemd template (now one unit per account), runit's log
  through `logger`, which Void lacks (now `svlogd`), runit uninstall
  racing the exiting runsv (now waits for it), and systemd refusing a
  quote in the executable of `ExecStart=` (now started through `env`).
  The Void box has no machine ID; the suite writes `/etc/machine-id`, and
  the daemon names the files it reads when none holds one.

  Results: systemd 34/34, OpenRC 33/33, runit 34/34, dinit 34/34, run
  one at a time with nothing left behind.
