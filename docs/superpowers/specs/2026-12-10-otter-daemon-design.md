# Otter daemon

Status is proposed. This document specifies the CLI, service templates, and
implementation plan for Otter and Holt.
It supersedes the marker and command-time removal sections of the earlier
ephemeral design.

## Problem

Otter applies ephemeral policies when sessions end and when commands such as
`list`, `enter`, and `cleanup` examine boxes. An idle deadline can pass while
nothing runs, and ordinary commands pay for policy checks. A stopped rootless
nerdctl box can also be briefly started by the current marker reader. Holt
refreshes after its own commands and has no native Otter stream for changes
made elsewhere.

The daemon gives time-dependent work a process that runs independently of
Otter command invocations and Holt. It owns scheduled cleanup and can serve
container updates from the same observations. The user's container manager and
init system remain responsible for their own processes.

## Decisions

- `otter daemon` is the worker. It runs in the foreground until stopped.
  Users can launch it directly or supervise it with their init system.
  Its job diagnostics go to stderr for the supervisor to collect.
- `otter daemon setup` is the separate service installer. It writes a native
  template. `--enable-now` explicitly registers and starts the service.
- The daemon owns every automatic ephemeral removal. Remove command-time
  sweeps, including the end-of-session removal path. Session commands record
  lifecycle facts. Ordinary commands retain the operation locks and checks
  their own work requires.
- The worker runs ephemeral policy handling, live updates, or both.
  Both jobs share one set of engine subscriptions and observations per scope.
  Configure engine and privilege scope once for the worker. One worker per
  owning host user prevents duplicate schedulers.
- `otter daemon list` reads the worker's latest container snapshot.
  `--watch` keeps that subscription open for further snapshots.
- Otter emits structured data through public CLI commands. Holt only invokes
  Otter and keeps its rootless scope. Provider code consumes native structured
  engine data. Human-readable output is for display.
- Podman, Docker, and nerdctl must work in rootful and rootless modes.
  Service templates cover the same named init families as Otter's in-box
  service support.

## CLI

The command is `daemon` in the Management group. It uses Otter's existing
global `--container-manager` and `--sudo-command` options before the command.
Give `daemon` and its subcommands their normal help screens and completions.

```text
otter daemon [--mode <mode>] [--all-managers] [--live-updates] [--handle-ephemeral]
otter daemon status [--json]
otter daemon list [--watch] [--root] [--all-managers] [--json]
otter daemon setup [--mode <mode>] [--all-managers] [--live-updates] [--handle-ephemeral]
                   [--init <init>] [--system --user <account>]
                   [--service-dir <path>] [--replace] [--enable-now]
                   [--no-apply] [--json]
otter daemon uninstall [--system --user <account>] [--no-apply] [--json]
```

| Worker option | Behavior |
| --- | --- |
| `--mode <mode>` | Select `rootless`, `rootful`, or `both` for each chosen engine. Default is `rootless`. |
| `--live-updates` | Maintain current container snapshots and serve them to `daemon list` clients. |
| `--all-managers` | Select every detected manager. Conflicts with explicit `--container-manager`. |
| `--handle-ephemeral` | Track session facts and policy deadlines, reconcile state, and remove eligible ephemeral boxes. |

At least one job is required for the worker and setup. Bare `otter daemon`
shows usage with examples for one and both jobs and exits with a usage error.
Both commands default to the configured manager in rootless mode. Engine
selection and mode are independent, so one worker can cover both modes for
one engine. Unattended rootful access requires explicit `--mode rootful` or
`--mode both`, even if ordinary Otter commands default to rootful. Use a
documented noninteractive escalation path with bounded engine calls
throughout the worker's lifetime, including after credentials expire.
Treat unavailable access as a scope error. An unattended service runs as
the selected non-root account and elevates only engine calls that need it.

`daemon status` reports whether the worker is running, its enabled jobs,
engine scopes, readiness, and the latest error per scope. Its JSON includes a
top-level `state` (`stopped`, `starting`, `ready`, `degraded`, or
`unreachable`), a `jobs` array containing `live-updates` and/or
`handle-ephemeral`, and a `scopes` array. Each scope has `manager`, `rootful`,
and `state`, plus `last_reconciled_at` and an error when applicable. A
confirmed stopped worker is a successful status query. An inaccessible
endpoint yields a structured error and a failing exit status. A worker with
every requested scope unavailable fails startup after a bounded attempt.
While one healthy scope remains, retry failed scopes independently.

### Listing options

| Option | Behavior |
| --- | --- |
| `--json` | Emit the documented snapshot object. With `--watch`, emit one object per line. |
| `--root` | Select rootful boxes for one manager. With `--all-managers`, include both modes. |
| `--watch` | Return the current snapshot, then stream updates. Omit it for one snapshot. |
| `--all-managers` | Request all detected engines in one subscription. Conflicts with explicit `--container-manager`. |

The default is the configured engine in rootless mode. `--root=false`
explicitly selects rootless boxes. The listing client requests a subset of
the worker's engine and mode coverage. Resolve engine names using the shared
configured-manager and installed-binary detection rules. Treat `--root` and
`--all-managers` as subscription selectors. The client uses the socket for
all container data, including rootful results. The worker owns provider
construction, engine calls, and any required privilege escalation.

```sh
otter daemon --handle-ephemeral
otter daemon --live-updates
otter daemon --all-managers --live-updates --handle-ephemeral
otter --container-manager=docker daemon --mode both --handle-ephemeral --live-updates
otter daemon status --json
otter daemon setup --init systemd --live-updates --handle-ephemeral --enable-now
otter daemon setup --init runit --system --user dev --handle-ephemeral --no-apply
otter daemon uninstall --no-apply --json
otter daemon list --json
otter daemon list --watch --all-managers --json
```

## Service setup and templates

The install record describes the generated files, their hashes, the owner,
the init family, and the arguments it installed. Setup defaults to installing
an inactive service in the detected user supervisor. System installation
targets a named account. `--mode` independently selects container privileges.
Store an absolute Otter executable path and render arguments as literal
tokens using escaping for the target format. Set the service's user and
host environment from the selected account. Use its canonical Otter state
directory for worker discovery across service and CLI environments.

Keep user installation records in the user's Otter state and system
installation records in an administrator-owned directory. System setup
validates writes against the selected native paths. The init service drops to
the target account before executing that account's Otter or engine commands.
Reject a second install in a different supervisor scope for the same user.
An install plan identifies which active loader or runlevel it will touch and
shows the exact paths and effective daemon arguments.

| Setup option | Behavior |
| --- | --- |
| `--init <init>` | Choose the active supervisor. Default is `auto`. |
| `--json` | Report the service configuration actions using Otter's JSON envelope. |
| `--user <account>` | Name the non-root owner for a system installation. Requires `--system`. |
| `--system` | Install into the host supervisor with explicit authorization and an owner. |
| `--replace` | Update a previously generated service whose installed files match the record. |
| `--no-apply` | Show the files, effective argv, registration, and start actions. Read-only. |
| `--enable-now` | Register the service for startup and start it as part of setup. |
| `--service-dir <path>` | Resolve an ambiguous runit service directory in the chosen scope. |

Reuse the worker's job and scope validation in setup. Resolve the actual
active supervisor for the chosen service scope. When the active layout is
ambiguous, the error identifies the choices and the explicit option to use.
`--service-dir` applies to runit. `--system` and `--user` are paired.
A repeat setup with identical files is idempotent. Changed files require
`--replace`. Protect hand-edited services by checking their recorded hashes.
Stage file changes and report partial outcomes if the init tool fails.
Re-running setup can finish a failed registration or start without rewriting
the installed service. `--replace --enable-now` restarts an active managed
service to apply the new arguments. With `--replace` alone, the new arguments
apply at the next service start. Setup identifies a manual worker before
trying to start or restart the installed one.

Keep template installation separate from activation, including on runit.
Install its files outside the active supervised directory. `--enable-now`
registers the service there and allows native supervision to start it.
`--service-dir` identifies the active supervisor directory.

`daemon uninstall` finds the installation through its record. It stops and
disables the recorded service using its native supervisor, then removes the
files whose recorded ownership and hashes match. `--no-apply` reports these
actions. `--system --user <account>` selects a system installation. Service
removal leaves all container and policy data available to a future worker.

| Init value | Native template and behavior |
| --- | --- |
| `systemd` | Service unit supervised in foreground, with restart on failure and normal SIGTERM shutdown. User or system unit. |
| `openrc` | `openrc-run` service script with `supervise-daemon` and explicit runlevel registration. User scope where the actual supervisor provides it. |
| `runit` | Service directory with an executable `run` script. Install inactive and use the selected `runsvdir` for registration and control. |
| `dinit` | Native `process` service using dinit's command, user scope, and restart controls. |
| `sysvinit-lsb` | LSB init script with native startup links and PID-verified start, stop, and status. A system service launches the worker as its owner. |
| `sysvinit-bsd` | Slackware-style rc script with managed startup and shutdown hooks. A system service launches the worker as its owner. |

The two SysV layouts are one init family, so this covers five named
families. Template coverage follows the named in-box service adapters.
SysV service scripts provide start and stop through their respective layouts
and report worker crashes through status. On Slackware, manage only the
recorded startup and shutdown blocks in the host rc hooks. Preserve adjacent
administrator content when adding or removing a block. Use an installed,
running user supervisor for user-scoped services. Setup reports unavailable
modes and offers the supported system invocation where appropriate. Changes
to login policy and user lingering are administered separately.

Embed templates alongside Otter's other generated assets and test every
rendered format. For processes launched at login or boot, resolve the
account's home and runtime directories consistently. Report a missing engine
socket in the relevant scope and retry that scope when another remains
healthy. Provide an explicit error for a service that cannot establish
noninteractive access. The worker's explicit scope and the user's existing
engine permissions bound every cleanup action.

## Ephemeral state and session accounting

Use a host-owned record as the authoritative source of ephemeral policy
and counters. Key it by owning user, manager, root mode, and full container
ID. Name is display data. The record contains the policy, creation and boot
identity, policy generation, completed-session count, last confirmed session
end, pending and active session tokens, and setup state. Present the policy
facts through `list`, `inspect`, and `ephemeral list` JSON. Use the same atomic
host storage conventions as existing Otter metadata. One record per box,
updated under a scope-aware operation lock, gives readers a complete old or
new record. Writes affect the one box being changed.

The current in-box ephemeral marker makes ordinary commands read container
state just to discover whether a box has a policy. The new host record gives
the daemon a set of known boxes on startup and lists a box's policy without
starting it. Reconcile against the engine using the immutable ID. A missing,
unreadable, or conflicting record prevents automatic deletion. Only a
successful, authoritative scope query can establish that a record's box
is gone. A failed query leaves it pending. The pre-v1 cutover replaces the
old marker and its readers as one change. Record the owning UID and a unique
creation token as immutable labels on Otter's engine object. Before background
removal, require the full engine ID, owner, mode, and creation token to match
the protected host record. The owner check also applies to shared rootful
engines.

Move the protection changed by `otter lock` and `otter unlock` into that
same host-owned box record. All readers of the lock, including remove
preview, backup, batch commands, and inspect, use this single authority.
Initialize it for all managed boxes. This makes the stopped-box safety
check possible on rootless nerdctl without a marker copy. The new
lock representation replaces the in-box lock marker in the same cutover.
Persist first-setup outcomes using the in-box helper's receipt channel.
An explicit first-setup failure can trigger the existing failed-creation
policy. Unknown setup state protects the box until it can be resolved.

`dip`, apply for ephemeral manifests, and `modify --ephemeral` require a
ready cleanup job covering the target scope before creating or converting a
box. A configuration or manifest preview remains read-only and can report the
required scope while the daemon is stopped. Ordinary boxes and existing
sessions work independently of daemon availability. If the worker goes
down after preflight, durable registration makes the box discoverable after
restart. If registration fails, the creating command rolls back its own
incomplete creation. The scheduler owns policy-based removal after creation.
An interrupted creation uses a durable pending record and a unique creation
token so restart recovery can match its exact engine object. The identity
token serves only as proof of identity. `modify --no-ephemeral` clears the
policy under the same lock used by cleanup. A clone gets its own identity
and session history. `dip --clone` assigns its requested policy to the clone.
A restored box gets a new identity and restores the archive's explicit lock
metadata into its host record.

Use the same admission path for every managed Otter session, including
normal boxes, exports, and Holt. Reserve a token under the box's operation
lock before asking the engine to launch the session. This protects a
conversion with `modify --ephemeral` while a session is open or starting.
A policy change on an already ephemeral box keeps its generation, run count,
and idle history. Enabling a policy starts a new generation. Completions
from sessions admitted under that generation count toward its threshold.
Older sessions still block removal while open and contribute their last
confirmed end to the idle deadline. Both foreground and detached sessions
count when they finish. The detached CLI returning only signals dispatch.

The in-box session helper emits start and end receipts independently of the
host CLI. Give each new box a narrow receipt mount separate from the
selected home, prepared even for ordinary boxes. Use the provider's supported
UID mapping to give the guest access to that one directory. The daemon socket
and authoritative policy store stay on the host. The helper preserves the
existing terminal, exit status, and signal behavior.

Write receipts atomically. Bound and validate their sizes and types, reject
symlinks, and match tokens against host-issued reservations. Associate
started sessions with the box's boot instance and the process start identity,
so PID reuse is distinguishable. Treat guest timestamps as hints bounded by
trusted host observations. Accept each completion once under the box lock.
Retire an unstarted reservation only with positive evidence, such as
cancellation before dispatch, an engine launch rejection, a changed box
boot instance, or a revoked token that the guest admission helper must reject.
A timeout triggers reconciliation. A positively confirmed exit closes a
started session whose receipt is missing. Use the first confirmed end time
when the exact end is unavailable. Report unresolved admissions or session
liveness in `ephemeral list` and leave the box protected. Use a read-only
structured session probe on running boxes for reconciliation and the final
removal check.

### Operation ownership

Serialize each box's work across daemon goroutines and CLI processes on the
same user, engine, mode, and container ID. Change `oplock` to allow nesting
through an explicit guard passed to the inner operation. The current
process-wide reentrancy would grant concurrent goroutines the same box.
Bound lock acquisition and keep it cancellable. Calls waiting on one box
leave unrelated boxes free to progress. Session admission, policy changes,
start, stop, and removal use the same lock identity. Release the admission
lock once the durable reservation protects the launching or active session.
When an operation needs both a name slot
and a box lock, acquire the name slot first, followed by the box ID lock.

## Scheduler and removal

1. Acquire the worker lock in the owning user's canonical Otter state
   directory. Open a private local Unix socket and atomically publish its
   address beside that lock. CLI clients resolve it there even when their
   runtime directory differs from the service's directory. Subscribe to
   engine events and reconcile before declaring scopes ready. Startup
   resolves events that race the first snapshot with a follow-up query.
   A second worker reports the existing one.
2. Reconcile on session or policy changes, relevant structured engine events,
   a scheduled deadline, and bounded periodic checks. The timer uses the next
   due idle deadline. Reconnect and recheck after an engine stream drops.
   Restrict reconciliation to relevant scopes or tracked IDs where possible.
3. Apply policy rules through the shared evaluator. The policy table below
   defines each trigger. Re-evaluate when a box unlocks. Use monotonic elapsed
   time for deadlines within a boot, with durable timestamps for recovery.
   If a clock change makes elapsed time uncertain, prefer a later removal.
4. For an eligible box, take the scope-aware operation lock and re-read its
   record and current identity. Check lock state, setup, and session liveness.
   Protect active sessions and any removal-blocking operation. Fail closed
   on unknown ownership, scope failures, or unreadable state. Read
   stopped-box safety facts through host and provider data.
5. Before stopping anything, durably record a removal intent and the
   expected ownership of its host integrations. Target the graceful stop
   and engine removal by full ID. Serialize cleanup of name-keyed host
   resources with creation and ownership changes for the same name. A retry
   may remove only artifacts whose recorded ownership still matches that
   retiring box. A same-name replacement keeps its artifacts. Apply the
   existing ephemeral-home marker and shared-home protections. Complete the
   removal record only after engine and host cleanup both finish. On failure,
   retain the intent, revalidate ownership, and retry with backoff.
6. On shutdown stop accepting requests, cancel watchers and timers,
   clear the published address, and release the socket and lock. Any
   interrupted cleanup attempt is reconciled on next start. Restarting the
   process preserves counts and policy deadlines.

| Policy | Eligible when |
| --- | --- |
| `exit` | At least one session in the policy generation ended and the last session closed. |
| `stop` | The engine confirms the box has stopped. The initial created state waits for a stop. |
| `boot` | The host boot ID differs from the one recorded when the policy was enabled. |
| `runs:N` | The generation has N completed sessions and every session has closed. |
| `idle:DURATION` | No session is open and the last confirmed end, or policy creation time, is older than the duration. |

All rows are subject to the same lock, setup, ownership, and session checks.
`otter ephemeral sweep --no-apply` is an explicit read-only diagnostic.
An applied `otter ephemeral sweep` asks the cleanup worker to run a pass now.
The worker uses the same scope and safety checks for a requested pass and
its scheduled passes. Remove implicit sweep hooks in `list`, `enter`,
`stop`, `backup`, batch commands, `dip`, and generic `cleanup`. Commands
keep direct rollback of resources they themselves failed to create and
explicit user-requested removal. A stopped worker means policy cleanup waits
until it starts again.

## Live updates

DistroShelf uses lifecycle events as a signal to refresh its list and also
refreshes on window focus. Otter adapts that behavior at the provider layer.
Use JSON event formats from Podman, Docker, and nerdctl. Events prompt a fresh
read of container state. Snapshots come from the same read-only list logic
used by the CLI. A lost stream triggers a resync with bounded retry.
Periodic reconciliation works from native structured
list data and catches changes the provider did not report.

`--live-updates` maintains the latest snapshot in memory. Provider events
trigger refreshes rather than becoming public output. During a burst of
events, coalesce refresh requests and emit a snapshot when displayed data
or scope health changes. A worker running only `--live-updates` uses the
read-only observation path throughout.

`otter daemon list --json` returns one snapshot through the private
per-user endpoint. `otter daemon list --watch --json` uses the same envelope
for the initial snapshot and emits each subsequent snapshot on one line.
This is the proposed envelope:

```json
{
  "results": [
    {
      "id": "7b20c8155b3210c94d1d0dd6ebf51eadec512e95b5a65bddeebbd5670794e963",
      "name": "dev",
      "state": "running",
      "image": "debian",
      "manager": "podman",
      "rootful": false,
      "ephemeral": null
    }
  ],
  "errors": [],
  "scopes": [
    {"manager": "podman", "rootful": false, "state": "ready"}
  ]
}
```

Both single-manager and all-manager snapshots include the manager, mode, and
ephemeral metadata on each row. Use the full engine ID as part of the row's
identity. Scope errors use `manager`, `rootful`, `status_code`, and `detail`.
An empty successful scope has a ready entry and zero results. While the
initial scan runs, its scope is `starting`. A failed scope carries an error
so clients can distinguish failure from absence. Ordinary `list --json`
emits a single result. Human watch output uses the normal list format for
updates.

Require `--live-updates` and coverage of every requested scope for either
listing form. If the worker covers only the configured engine, an all-manager
request reports which scopes it needs. Rejected requests exit nonzero. In JSON
mode they emit one envelope with empty results and a typed error code. Use
`daemon_unavailable`, `live_updates_disabled`, or `scope_not_covered`.
Request-level errors may omit manager and mode. A covered scope can fail and
recover in-stream. A one-shot request returns the latest snapshot and exits
nonzero if any requested scope failed. A watch client stays subscribed
through scope failures. Loss of the worker ends the subscription with a
failing status and a stderr diagnostic. Keep one pending snapshot per consumer
so subscriber speed is independent of cleanup and other clients.

Holt replaces rows for scopes that report ready and marks last-known rows
stale when their scope fails. Cancel obsolete streams when the scope
changes. On disconnect, show the last-known rows as stale and retry with
bounded backoff. For a disabled job or uncovered scope, try again on focus,
explicit refresh, or a scope change. If live updates are unavailable, show
the connection state and offer a read-only refresh through
`otter list --root=false --json`. Include `--all-managers` for the All
engines view. Discard a fallback result if it belongs to an old scope or
a newer subscription has taken over.

Use a typed Electron request that accepts the Configured engine or All
engines scope. Build `otter daemon list --watch --json --root=false` in
the main process and append `--all-managers` only for All engines. The
renderer supplies the scope value. Give the streaming bridge independent
stdout and stderr channels. Decode buffered UTF-8 JSON lines from stdout
and handle status and diagnostics separately. Keep memory bounded and
preserve the stream's first snapshot when wiring the renderer. Stop the
CLI client when its owner closes or changes scope. The daemon keeps running.

The socket checks the peer's host UID and authorizes requests for that
user's selected worker scope. Its directory and files are private to that
user. Before using an endpoint, check the recorded path, socket owner, and
peer credentials. The worker replaces stale endpoints only after acquiring
its canonical lock and verifying directory ownership.

## Alternatives and rationale

- A timer running periodic sweep would cover idle deadlines. The daemon also
  reacts to state changes and can serve the same observations to subscribers.
- A watch process per Holt window would cover list refresh. A shared worker
  keeps policy enforcement independent of the GUI and avoids duplicate
  provider subscriptions.
- Keeping ephemeral policy inside each box would preserve the current
  storage choice. Host ownership removes routine marker probes, gives the
  scheduler durable state across engine restarts, and keeps a stopped box
  stopped. Immutable identity checks prevent stale host records from
  targeting a replacement box.
- One init installation convention would simplify packaging. Native templates
  keep supervision, enablement, and shutdown appropriate for each host init.

## Implementation and verification plan

1. **Prove the provider paths.** Verify structured list and event input for
   all six engine modes. Prove the guest receipt mount and session helper
   with rootless Docker and nerdctl UID mapping, normal and custom homes,
   and unshared host filesystems. Add regressions for stale IDs and stopped
   rootless nerdctl reads.
2. **Establish policy and session storage.** Prepare the host record,
   receipt channel, and explicit operation guard. Wire creation, conversion,
   listing, and session producers to those interfaces in the cutover.
   Test same-box contention, unrelated boxes progressing concurrently,
   simultaneous completion, launch failure, duplicate receipts, loss of
   the host client, conversion with an open session, and an unclean restart.
3. **Add the worker and CLI.** Test each job alone and both together, scope
   selection, duplicate startup, permission failures, signal shutdown, and
   partial scope health. Assert that a live-updates worker makes no
   policy-driven engine changes and a combined worker shares engine subscriptions.
   Drive an injected clock through idle, stop, boot, exit, and runs policies.
   Cover a lock or session appearing immediately before removal, a
   replacement with the same name during an interrupted cleanup, shared
   rootful engine ownership, and lost escalation credentials.
4. **Cut over cleanup ownership.** Remove implicit sweep calls as one
   behavioral change. Verify engine traces for ordinary list and command use
   with the worker stopped. Confirm that ephemeral boxes expire on schedule
   while both Holt and the interactive CLI are closed. Exercise manual
   preview and apply through their public entry points.
5. **Add service setup and uninstall.** Golden-test templates for five init
   families, including both SysV layouts. Exercise enable, start, restart
   where the supervisor supports it, normal stop, and uninstall in isolated
   hosts. Test repeat install, changed contents, inactive runit installation,
   replacement of a live service, noninteractive rootful access, and partial
   activation failures. Check a no-apply run has zero host writes. Render
   executable paths containing spaces and verify literal arguments.
6. **Connect live updates.** Verify that one-shot listing and the first watch
   snapshot have the same schema. Test external start, stop, and removal,
   missed events, uncovered scopes, disconnects, slow consumers, and same-name
   boxes on two engines. Run Holt with a fixture that splits JSON and UTF-8
   across chunks and writes diagnostics to stderr. Verify first-snapshot
   delivery, rootless arguments, scope switches, and daemon-absent refresh.
7. **Verify and document.** Add embedded help, built-in docs and completions
   for the worker, service commands, and watch. Update the ephemeral design
   rationale and help for the cutover. Run the Go overlay checks,
   `make tests`, Markdown lint, service fixture checks, and the Holt build.
   Run real-engine coverage one permitted engine mode at a time with scratch
   config, homes, and boxes. Let CI cover modes unavailable on the host.

## References

- [Otter's existing ephemeral design](2026-12-08-otter-ephemeral-design.md)
- [Named init systems inside Otter boxes](../../../otter/pkg/commands/assets/docs/05.Tutorials/10.Init%20Systems%20Inside%20Containers.md)
- [DistroShelf's event consumer](https://github.com/ranfdev/DistroShelf/blob/5f440ba17e330e06fa442b601ece300d97fc0f8d/src/models/main_store.rs#L399)
- [systemd service units](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html)
- [OpenRC supervision guide](https://github.com/OpenRC/openrc/blob/master/supervise-daemon-guide.md)
- [runit service supervision](https://www.smarden.org/runit/runsv.8)
- [Dinit service descriptions](https://davmac.org/projects/dinit/man-pages-html/dinit-service.5.html)
- [Debian SysV service policy](https://www.debian.org/doc/debian-policy/ch-opersys.html)
- [Slackware startup and shutdown hooks](https://docs.slackware.com/howtos%3Amisc%3Aget_acquainted_with_slackware)
