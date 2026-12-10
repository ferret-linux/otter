# Otter daemon

Proposed design for the Otter daemons, their host services, and Holt.
It supersedes the marker and command-time removal sections of the earlier
ephemeral design. Plans may refine details from real-engine behavior. The
division of work between the user daemon, the system daemon, Otter
commands, and Holt stays as decided here.

## Problem

Otter applies ephemeral policies when sessions end and when commands such as
`list`, `enter`, and `cleanup` examine boxes. An idle deadline can pass while
nothing runs, and ordinary commands pay for policy checks. A stopped rootless
nerdctl box can also be briefly started by the current marker reader. Holt
refreshes after its own commands and has no native Otter stream for changes
made elsewhere.

The daemons give time-dependent work processes that run independently of
Otter command invocations and Holt. They own scheduled cleanup and serve
container updates from the same observations. The user's container manager
and init system remain responsible for their own processes.

## Decisions

- Two daemons run from the same `otter` binary. The user daemon runs as one
  account and covers that account's rootless engines. The system daemon runs
  as root, once per host, and covers the rootful engines. Both cover every
  installed engine and always run cleanup and live updates. There is no
  engine, mode, or job selection.
- Otter commands and Holt talk only to the account's user daemon. The user
  daemon talks to the system daemon for rootful boxes and merges both into one
  view. Each box's policy, sessions, and locks belong to its owner's user
  daemon, so the two daemons never decide about the same box.
- The system daemon never writes in a user's home and never reads files a box
  writes. It runs rootful engine calls for a box's owner, checked against the
  box's owner and creation-token labels. Everything in the home (locks,
  records, receipts, ephemeral homes, exports) is done by the owner's user
  daemon.
- A process of an account, including one inside the account's boxes, can ask
  the system daemon to stop or remove that account's own rootful boxes without
  a password. It cannot create boxes, act on another account's boxes, or run
  any other engine command. That is no more than such a process can already
  do to the account's home.
- `otter daemon install` writes system services for both daemons: the system
  daemon once per host and a user daemon for the account. Both run from boot,
  without a login. `--enable-now` registers and starts them.
- The daemons own every automatic ephemeral removal. Remove command-time
  sweeps, including the end-of-session removal path. Session commands record
  lifecycle facts. Ordinary commands keep the operation locks and checks
  their own work requires.
- `otter daemon watch` streams the account's boxes and then each change. Use
  `otter list` for a one-off listing.
- Otter emits structured data through public CLI commands. Holt only invokes
  Otter. Provider code consumes native structured engine data.
  Human-readable output is for display.
- Podman, Docker, and nerdctl must work in rootful and rootless modes.
  Service templates cover systemd, OpenRC, runit, and dinit, the host
  inits with native supervision. On other inits users supervise
  `otter daemon run` themselves.
- JSON follows Otter's two shapes. Actions (`install`, `uninstall`) use the
  action envelope. Reads (`status`, `watch`) use `results` and `errors`
  like `list --all-managers --json`, plus a `scopes` array. Every error,
  request-level or per scope, has the `ActionError` shape: `manager`,
  `rootful`, `status_code`, and `detail`.

## CLI

Place `daemon` in Otter's Management section. Bare `otter daemon` shows this
command list with a brief example. Give each subcommand its normal help
screen and completion. The daemons cover every installed engine, so daemon
commands reject `--container-manager`. `install` and `uninstall` make their
root writes through `--sudo-command`.

| Command | Purpose |
| --- | --- |
| `daemon run` | Run the user daemon, or the system daemon with `--system`, in the foreground. |
| `daemon watch` | Stream the account's boxes and each change. |
| `daemon status` | Report both daemons' health and engine coverage. |
| `daemon install` | Install the services for both daemons. |
| `daemon uninstall` | Stop, disable, and remove an account's user daemon service. |

```text
otter daemon run [--system]
otter daemon watch [--json]
otter daemon status [--json]
otter daemon install [--account <name>] [--init <init>] [--runit-dir <path>]
                     [--replace] [--enable-now] [--no-apply] [--json]
otter daemon uninstall [--account <name>] [--no-apply] [--json]
```

`daemon run` runs the user daemon as the invoking account. `--system`
requires root. Diagnostics go to stderr for the supervisor to collect. An
engine that isn't installed has no scope. An installed engine that can't be
reached is a failed scope, retried independently while another scope stays
healthy. A daemon with every scope failed exits after a bounded attempt.

### Watch

`daemon watch` emits the current snapshot of the account's boxes on every
installed engine, rootless and rootful, then each change. `--json` emits one
JSON object per line: a full snapshot first, then only what changed. Rows
carry `manager` and `rootful`, so a client showing one engine or mode
filters rows itself.

### Status

`daemon status` reports both daemons, their scopes, and the latest error per
scope. Its JSON has a top-level `state` (`stopped`, `starting`, `ready`,
`degraded`, or `unreachable`), a `daemons` array, a `scopes` array, and an
`errors` array. Each daemon has `kind` (`user` or `system`) and `state`.
Each scope has `manager`, `rootful`, `state`, and `last_reconciled_at`, the
same scope row `watch` emits. A failed scope's latest error is in `errors`.
A confirmed stopped user daemon is a successful status query. An
inaccessible endpoint yields a `daemon_unavailable` error and a failing exit
status.

### Examples

#### Foreground daemons

```sh
otter daemon run
sudo otter daemon run --system
```

#### Status and live updates

```sh
otter daemon status
otter daemon watch --json
```

#### Service installation

```sh
otter daemon install --enable-now
otter daemon install --account dev --init runit --no-apply
otter daemon uninstall --no-apply --json
```

## The two daemons

### Endpoints and machine identity

A user daemon keeps its machine-local state in
`~/.local/share/otter/hosts/<machine-id>/`: box records, receipts, its lock,
and its socket. A home shared by several machines over NFS then keeps each
machine's boxes apart, and no machine takes another's records for boxes that
are gone. Read the machine ID from `/etc/machine-id`, then
`/var/lib/dbus/machine-id`. When neither exists, `install` writes
`/var/lib/otter/machine-id`. Machines cloned from one image need distinct
machine IDs. A host folder left by a reinstalled machine is never removed
automatically. Operation locks stay in the shared `~/.local/share/otter/ops`:
they are keyed by full engine IDs, which never collide between machines.

The system daemon keeps its lock and socket in `/run/otter` and its state in
`/var/lib/otter`. Any local account can connect to its socket. Each request
is authorized by the peer's UID.

Each daemon takes its lock, opens its Unix socket, and atomically publishes
the address beside the lock. A socket path under a long home can exceed the
kernel's 108-byte limit, so bind and connect through
`/proc/self/fd/<n>/daemon.sock` on an open folder descriptor. A second
daemon for the same account or host reports the running one. On shutdown a
daemon stops accepting requests, cancels watchers and timers, clears the
published address, and releases its socket and lock.

### Requests

The user daemon accepts only its account's UID and three requests:
`subscribe`, `status`, and `run_pass`. None names a box or carries a command.
Requests have a size limit, and repeated `run_pass` requests coalesce. Boxes
that share the home can reach this socket. Their processes already act as
the account.

The system daemon accepts four requests, each limited to rootful boxes whose
owner label is the peer's UID. Root's requests cover every box.

| Request | Behavior |
| --- | --- |
| `subscribe` | A snapshot, then changes, of the peer's rootful boxes. |
| `probe_sessions` | The read-only session probe on one running box. |
| `stop` | Stop one box by full ID. |
| `remove` | Remove one box by full ID. |

`stop` and `remove` carry the box's creation token. The system daemon
rereads the box and acts only when the full ID, owner label, and
creation-token label all match. It never touches host files for the box. The
user daemon cleans those afterwards.

### Versions

Both daemons run the installed `otter` binary, but a running daemon keeps
executing the code it started with. A package upgrade replaces the file on
disk, so a new CLI can talk to a daemon still running the old code. Each
daemon records a build ID, the sha256 of its executable, at startup, and
every connection opens by exchanging build IDs. A mismatch fails the client
with `daemon_outdated` and the restart command. Each daemon also watches its
executable and exits cleanly when an upgrade replaces it. The service
templates restart a daemon whenever it exits, not only on failure, so the
new code takes over within seconds. A daemon started by hand stays down
after exiting and says why.

### Rootless engines before login

The user daemon runs from boot without a login. Rootless Podman works
without a session. Rootless Docker and nerdctl run their engines under the
account's own supervisor, so before login, without lingering, those scopes
fail with `engine_not_running`, naming the reason and how to enable
lingering. Deadlines that pass meanwhile apply once the scope is ready. Set
`XDG_RUNTIME_DIR` for an engine call when `/run/user/<uid>` exists at that
moment, so a later login is picked up without a restart. `install
--no-apply` warns when an installed rootless Docker or nerdctl would wait
for a login.

## Service installation and templates

`daemon install` installs two system services: the system daemon, once per
host, and a user daemon for the account. `--account` names the account and
defaults to the invoking user. Another account's install reuses the
installed system daemon. The install record describes the generated files,
their hashes, the account, the init family, and the arguments. Records live
in `/var/lib/otter/services`. Store an absolute Otter executable path and
render arguments as literal tokens using escaping for the target format. The
user daemon's service runs as the account, with its home and a `PATH` that
includes the engine directories found at install time.

An install plan identifies which runlevel or service directory it will touch
and shows the exact paths and arguments.

| Service option | Behavior |
| --- | --- |
| `--json` | Report the service configuration actions using Otter's JSON envelope. |
| `--replace` | Update previously generated services whose installed files match the record. |
| `--no-apply` | Show the files, arguments, registration, and start actions. Read-only. |
| `--enable-now` | Register the services for startup and start them immediately. |
| `--init <init>` | Choose the active supervisor. Default is `auto`. |
| `--account <name>` | The account whose user daemon to install or uninstall. Default is the invoking user. |
| `--runit-dir <path>` | Choose the service directory watched by runit when detection is ambiguous. |

Resolve the actual active supervisor. When the active layout is ambiguous,
the error identifies the choices and the explicit option to use. A repeat
install with identical files is idempotent. Changed files require
`--replace`. Protect hand-edited services by checking their recorded hashes.
Stage file changes and report partial outcomes if the init tool fails.
Re-running install can finish a failed registration or start without
rewriting the installed services. `--replace --enable-now` restarts active
managed services to apply the new arguments. With `--replace` alone, the new
arguments apply at the next service start. The installer identifies a daemon
started by hand before trying to start or restart the installed one.

Keep template installation separate from activation, including on runit.
Install its files outside the active supervised directory. `--enable-now`
registers the services there and allows native supervision to start them.
`--runit-dir` identifies the active supervisor directory.

`daemon uninstall` finds the account's user daemon service through its
record. It stops and disables the service using its native supervisor, then
removes the files whose recorded ownership and hashes match. When no user
daemon service remains, it removes the system daemon's service the same way.
`--no-apply` reports these actions. Service removal leaves all container and
policy data available to a future daemon.

| Init value | Native template and behavior |
| --- | --- |
| `systemd` | `otter-daemon.service` and the `otter-daemon@.service` template with `User=%i`, both with `Restart=always`. Registered with `systemctl enable`. |
| `openrc` | `openrc-run` scripts with `supervisor=supervise-daemon`, which respawns the daemon. Registered with `rc-update add` in the default runlevel. |
| `runit` | Service directories with an executable `run` script, installed under the distro's service directory. Registered by linking them into the selected `runsvdir`. |
| `dinit` | `type = process` services with `restart = true`. Registered with `dinitctl enable`. |

Outside systemd, the user daemon's service is named
`otter-daemon.<account>`. These four supervise the daemons natively: they
restart them whenever they exit and stop them with a signal on shutdown,
with no PID files or rc-file edits. SysV-style inits have no supervisor, so
a generated script would need its own PID tracking and restart logic;
`install` reports them as unsupported and names `otter daemon run` for the
user's own supervision. Changes to login policy and user lingering are
administered separately.

Embed templates alongside Otter's other generated assets and test every
rendered format. Resolve the account's home and runtime directories the same
way at boot as in a login. The daemons' fixed scope and the engines'
existing permissions bound every cleanup action.

## Ephemeral state and session accounting

Use a host-owned record as the authoritative source of ephemeral policy and
counters. Keep it in the owner's machine folder, keyed by manager, root
mode, and full container ID. Name is display data. The record contains the
policy, creation and boot identity, policy generation, completed-session
count, last confirmed session end, pending and active session tokens, and
setup state. Present the policy facts through `list`, `inspect`, and
`ephemeral list` JSON. Use the same atomic host storage conventions as
existing Otter metadata. One record per box, updated under a scope-aware
operation lock, gives readers a complete old or new record. Writes affect
the one box being changed.

The current in-box ephemeral marker makes ordinary commands read container
state just to discover whether a box has a policy. The new host record gives
the user daemon a set of known boxes on startup and lists a box's policy
without starting it. Reconcile against the engine using the immutable ID. A
missing, unreadable, or conflicting record prevents automatic deletion. Only
a successful, authoritative scope query can establish that a record's box is
gone. A failed query leaves it pending. The pre-v1 cutover replaces the old
marker and its readers as one change. Record the owning UID and a unique
creation token as immutable labels on Otter's engine object. Before
background removal, require the full engine ID, owner, mode, and creation
token to match the host record. On shared rootful engines the system daemon
checks the owner and token again.

Move the protection changed by `otter lock` and `otter unlock` into that
same host-owned box record. All readers of the lock, including remove
preview, backup, batch commands, and inspect, use this single authority.
Initialize it for all managed boxes. This makes the stopped-box safety
check possible on rootless nerdctl without a marker copy. The new
lock representation replaces the in-box lock marker in the same cutover.
Persist first-setup outcomes using the in-box helper's receipt channel.
An explicit first-setup failure can trigger the existing failed-creation
policy. Unknown setup state protects the box until it can be resolved.

`dip`, apply for ephemeral manifests, and `modify --ephemeral` require the
account's user daemon to be ready, and the system daemon too for a rootful
box, before creating or converting a box. Without them, the error names the
missing daemon and `otter daemon install --enable-now`. A configuration or
manifest preview remains read-only and can report the required daemon while
it is stopped. Ordinary boxes and existing sessions work independently of
daemon availability. If a daemon goes down after preflight, durable
registration makes the box discoverable after restart. If registration
fails, the creating command rolls back its own incomplete creation. The
scheduler owns policy-based removal after creation. An interrupted creation
uses a durable pending record and a unique creation token so restart
recovery can match its exact engine object. The identity token serves only
as proof of identity. `modify --no-ephemeral` clears the policy under the
same lock used by cleanup. A clone gets its own identity and session
history. `dip --clone` assigns its requested policy to the clone. A restored
box gets a new identity and restores the archive's explicit lock metadata
into its host record.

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
host CLI. Give each new box a narrow receipt mount from the owner's machine
folder, separate from the selected home, prepared even for ordinary boxes.
Use the provider's supported UID mapping to give the guest access to that
one directory. The daemon sockets and authoritative policy store stay on the
host. The helper preserves the existing terminal, exit status, and signal
behavior.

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
removal check, through the system daemon for a rootful box.

### Operation ownership

Serialize each box's work across daemon goroutines and CLI processes on the
same user, engine, mode, and container ID. Lock files live in the account's
`~/.local/share/otter/ops`, resolved from its home, so a service and every
login session share them whatever their runtime directory. Key each file
by manager, mode, and full ID. The system daemon takes no operation locks:
the user daemon holds the box's lock across a rootful stop or removal it
requests. Change `oplock` to allow nesting through an explicit guard passed
to the inner operation. The current process-wide reentrancy would grant
concurrent goroutines the same box. Bound lock acquisition and keep it
cancellable. Calls waiting on one box leave unrelated boxes free to
progress. Session admission, policy changes, start, stop, and removal use
the same lock identity. Release the admission lock once the durable
reservation protects the launching or active session. When an operation
needs both a name slot and a box lock, acquire the name slot first, followed
by the box ID lock.

## Scheduler and removal

The user daemon runs the scheduler for all the account's boxes. It calls
rootless engines directly and reaches rootful boxes through the system
daemon.

1. Subscribe to engine events and to the system daemon, and reconcile before
   declaring scopes ready. Startup resolves events that race the first
   snapshot with a follow-up query.
2. Reconcile on session or policy changes, relevant structured engine events,
   a scheduled deadline, and bounded periodic checks. The timer uses the next
   due idle deadline. Reconnect and recheck after an engine stream or the
   system daemon connection drops. Restrict reconciliation to relevant scopes
   or tracked IDs where possible.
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
   and engine removal by full ID, through the system daemon's `stop` and
   `remove` for a rootful box. Serialize cleanup of name-keyed host
   resources with creation and ownership changes for the same name. A retry
   may remove only artifacts whose recorded ownership still matches that
   retiring box. A same-name replacement keeps its artifacts. Apply the
   existing ephemeral-home marker and shared-home protections. Complete the
   removal record only after engine and host cleanup both finish. On failure,
   retain the intent, revalidate ownership, and retry with backoff.
6. Reconcile any interrupted cleanup attempt on the next start. Restarting
   either daemon preserves counts and policy deadlines.

| Policy | Eligible when |
| --- | --- |
| `exit` | At least one session in the policy generation ended and the last session closed. |
| `stop` | The engine confirms the box has stopped. The initial created state waits for a stop. |
| `boot` | The host boot ID differs from the one recorded when the policy was enabled. |
| `runs:N` | The generation has N completed sessions and every session has closed. |
| `idle:DURATION` | No session is open and the last confirmed end, or policy creation time, is older than the duration. |

All rows are subject to the same lock, setup, ownership, and session checks.
`otter ephemeral sweep --no-apply` is an explicit read-only diagnostic.
An applied `otter ephemeral sweep` asks the user daemon to run a pass now.
The daemon uses the same safety checks for a requested pass and its
scheduled passes. Remove implicit sweep hooks in `list`, `enter`, `stop`,
`backup`, batch commands, `dip`, and generic `cleanup`. Commands keep direct
rollback of resources they themselves failed to create and explicit
user-requested removal. A stopped daemon means policy cleanup waits until it
starts again.

## Live updates

DistroShelf uses lifecycle events as a signal to refresh its list and also
refreshes on window focus. Otter adapts that behavior at the provider layer.
Use JSON event formats from Podman, Docker, and nerdctl. An event for one
box prompts a fresh read of that box only. Full reads use the same read-only
list logic as the CLI and run at startup, after a lost stream, and in
periodic reconciliation, which catches changes the provider did not report.
A lost stream triggers a resync with bounded retry.

The user daemon keeps the current state in memory: rootless scopes from its
own provider events, rootful scopes from its system daemon subscription.
During a burst of events, coalesce refreshes and emit one change when
displayed data or scope health changes. The design targets up to about
1,000 boxes per account: a change costs the same at any box count, and only
snapshots grow with it.

`otter daemon watch --json` subscribes through the user daemon's socket. It
writes one JSON object per line. The first is a snapshot in the read
envelope:

```json
{
  "type": "snapshot",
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
    {"manager": "podman", "rootful": false, "state": "ready"},
    {"manager": "podman", "rootful": true, "state": "ready"}
  ]
}
```

Each later line is a change. `results` holds added or changed rows in full,
`removed` names boxes that are gone, and `scopes` and `errors` hold only
scopes whose state changed:

```json
{
  "type": "change",
  "results": [],
  "removed": [{"manager": "podman", "rootful": false, "id": "7b20c815…"}],
  "errors": [],
  "scopes": []
}
```

A client applies changes by full ID, manager, and mode, and replaces its
state on a snapshot. Every row includes the manager, mode, and ephemeral
metadata. Use the full engine ID as part of the row's identity. Scope errors
use the `ActionError` shape. An empty successful scope has a ready entry and
zero results. While the initial scan runs, its scope is `starting`. A
failed scope carries an error so clients can distinguish failure from
absence. A stopped system daemon fails the rootful scopes with
`system_daemon_unavailable`. Ordinary `list --json` emits a single result.
Human watch output keeps the applied state and redraws it in the normal list
format after each change.

A request the user daemon can't serve exits nonzero. In JSON mode it emits
one envelope with empty results and a typed error code: `daemon_unavailable`
or `daemon_outdated`. Request-level errors may omit manager and mode. A
client stays subscribed through scope failures and receives updates when the
scopes recover. Loss of the daemon ends the subscription with a failing
status and a stderr diagnostic. Each consumer has a bounded queue of
changes. A consumer that falls behind has its queue dropped and gets a fresh
snapshot instead, so subscriber speed is independent of cleanup and other
clients and memory stays bounded. The system daemon serves the user daemon
the same way.

Holt shows rootless rows, for the configured engine or for all engines, by
filtering the one stream; changing the view starts no new subscription. It
applies changes to its rows and replaces them on a snapshot, and marks
last-known rows stale when their scope fails. On disconnect, show the
last-known rows as stale and retry with bounded backoff. If live updates are
unavailable, show the connection state and offer a read-only refresh
through `otter list --root=false --json`. Include `--all-managers` for the All
engines view. Discard a fallback result if a newer subscription has taken
over.

Run `otter daemon watch --json` from Electron's main process. Give the
streaming bridge independent stdout and stderr channels. Decode buffered
UTF-8 JSON lines from stdout and handle status and diagnostics separately.
Keep memory bounded and preserve the stream's first snapshot when wiring the
renderer. Stop the CLI client when its window closes. The daemons keep
running.

## Alternatives and rationale

- A timer running periodic sweep would cover idle deadlines. The daemons also
  react to state changes and can serve the same observations to subscribers.
- A watch process per Holt window would cover list refresh. Shared daemons
  keep policy enforcement independent of the GUI and avoid duplicate
  provider subscriptions.
- Sending the full list on every change is simpler, but each update grows
  with the box count and repeats unchanged rows. Changes after one snapshot
  keep updates small, and a snapshot still resets a client that falls
  behind.
- Put the live client under `daemon watch` to signal that it stays open.
  The existing `otter list` is the one-off query.
- One root daemon for everything would parse files boxes write and write in
  users' homes as root. The system daemon does neither.
- One user daemon calling rootful engines through passwordless sudo needs a
  NOPASSWD rule for the engine, which gives every process of the account,
  including those in its boxes, full root. The system daemon's requests stop
  at the account's own boxes.
- Engine, mode, and job options multiply validation, service variants, and
  coverage errors. Covering every installed engine with both jobs removes
  them.
- Keeping ephemeral policy inside each box would preserve the current
  storage choice. Host ownership removes routine marker probes, gives the
  scheduler durable state across engine restarts, and keeps a stopped box
  stopped. Immutable identity checks prevent stale host records from
  targeting a replacement box.
- One init installation convention would simplify packaging. Native templates
  keep supervision, enablement, and shutdown appropriate for each host init.
  Templates stop at inits that supervise: a SysV script would reimplement
  supervision, and Slackware's rc hooks would mean editing
  administrator-owned files.

## Implementation plans

Each item is its own plan. Plans 1 and 2 come first. 5 and 6 can proceed in
parallel once 3 and 4 exist.

1. **Host records, locks, and machine identity.** Add the machine folder and
   ID lookup, the host record, the lock record, and the scope-aware lock key
   with its explicit guard. Cut list, inspect, and lock readers over to the
   record. Add regressions for stale IDs, stopped rootless nerdctl reads, a
   home shared by two machine IDs, same-box contention, and unrelated boxes
   progressing concurrently.
2. **Receipts and session accounting.** First prove the receipt mount and
   session helper with rootless Docker and nerdctl UID mapping, normal and
   custom homes, and unshared host filesystems. Then wire creation,
   conversion, and session producers. Test simultaneous completion, launch
   failure, duplicate receipts, loss of the host client, conversion with an
   open session, and an unclean restart.
3. **User daemon and CLI.** Add `daemon run`, `status`, and `watch` for
   rootless scopes, the request set, the build-ID handshake, and the exit on
   binary replacement. Cut over cleanup ownership as one behavioral change.
   Drive an injected clock through idle, stop, boot, exit, and runs
   policies. Check that replaying a stream's changes over its snapshot equals
   a fresh snapshot, with 1,000 boxes, and that a slow consumer gets a
   snapshot. Cover a lock or session appearing immediately before removal, a
   same-name replacement during an interrupted cleanup, duplicate startup,
   signal shutdown, partial scope health, and a long home path. Verify
   engine traces for ordinary list and command use with the daemon stopped.
4. **System daemon.** Add `daemon run --system`, its requests and owner
   checks, and the user daemon's rootful scopes through it. Test requests
   from another account, a wrong creation token, a box replaced under the
   same name, shared rootful engines, and loss of the system daemon.
5. **Service install and uninstall.** Golden-test both daemons' templates for
   systemd, OpenRC, runit, and dinit, and the unsupported-init error.
   Exercise enable, start, restart after exit, normal stop, a second account
   sharing the system daemon, and uninstall of the last account in isolated
   hosts. Test repeat install, changed contents, inactive runit
   installation, replacement of a live service, and partial activation
   failures. Check a no-apply run has zero host writes. Render executable
   paths containing spaces and verify literal arguments.
6. **Holt.** Run Holt with a fixture that splits JSON and UTF-8 across
   chunks and writes diagnostics to stderr. Verify first-snapshot delivery,
   view filtering, stale rows, and daemon-absent refresh.

Every plan adds its embedded help, built-in docs, and completions, and runs
the Go overlay checks, `make tests`, Markdown lint, and the Holt build where
it applies. Real-engine coverage runs one permitted engine mode at a time
with scratch config, homes, and boxes. CI covers modes unavailable on the
host.

## References

- [Otter's existing ephemeral design](2026-12-08-otter-ephemeral-design.md)
- [Named init systems inside Otter boxes](../../../otter/pkg/commands/assets/docs/05.Tutorials/10.Init%20Systems%20Inside%20Containers.md)
- [DistroShelf's event consumer](https://github.com/ranfdev/DistroShelf/blob/5f440ba17e330e06fa442b601ece300d97fc0f8d/src/models/main_store.rs#L399)
- [systemd service units](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html)
- [OpenRC supervision guide](https://github.com/OpenRC/openrc/blob/master/supervise-daemon-guide.md)
- [runit service supervision](https://www.smarden.org/runit/runsv.8)
- [Dinit service descriptions](https://davmac.org/projects/dinit/man-pages-html/dinit-service.5.html)
