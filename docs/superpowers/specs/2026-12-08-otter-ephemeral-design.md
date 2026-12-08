# otter ephemeral: throwaway containers

Status: design, awaiting approval. Scope: otter (CLI, otter-init, manifests, docs).
Holt support and moving a container's home are follow-ups (see Non-goals).

## Why

People want a container for quick testing, trying out features, or an isolated
place to build something, and want it gone afterwards without thinking about
it. distrobox has `ephemeral`, but it is create + enter + a deferred remove in
the CLI process, which falls short:

- A killed process, closed terminal, crash or reboot leaves the container
  behind forever; nothing marks it as ephemeral, so nothing cleans it up.
- Names are random strings (`aZ3kQ9xP2m`), indistinguishable in `list`.
- It shares the real home, so whatever it writes there outlives it.
- The first session to exit removes it, killing any other open session.
- There is one lifetime (until exit) and no way to keep it.

otter's version fixes each of these and adds lifetimes to choose from.

## Goals

- One command for a throwaway container: create, enter, and clean up on its own.
- A choice of removal policies, changeable at any time.
- Its own home by default, deleted with it; never the real home.
- Crash- and reboot-safe: an ephemeral container that should be gone is
  removed the next time otter runs.
- Turn an ephemeral container into a normal one, and the reverse, without
  recreating it.
- Ephemeral containers from `otter assemble` manifests.

## Non-goals

- Holt support (marking, a dip button, policy controls): a follow-up once the
  CLI is settled.
- Moving a container's home to another path: a separate follow-up for all
  containers. Verified feasible without recreation on podman: the engine
  records a symlinked mount source as given and resolves it at each start.
- Renaming a container when keeping it.
- Any daemon, timer or systemd unit (see Removal).

## Anti-goals

- Deleting anything the user did not create through ephemeral: their real
  home, their own `--home` directory, or a locked container.
- Removing a container while a session is open in it.
- Making non-ephemeral commands noticeably slower beyond the marker read the
  user accepted (about 75 to 300 ms per container read, measured).

## Approaches considered

1. **Container label** (`otter.ephemeral`). Rejected: engine labels are fixed at
   creation, so the policy could not change and a container could not be made
   ephemeral or normal later without recreation.
2. **Host-side registry only.** Rejected: state lives apart from the container
   and drifts from it; otter's container facts already live in the container.
3. **Marker file inside the container** (chosen, the user's design). otter-init
   already keeps its markers in `/usr/lib/otter/` (`container.borked`,
   `markers/bootstrapped`, `container.ready`, `container.rootful`,
   `container.manager`). The marker is writable at any time, running or
   stopped, through the engine's `cp` (`CopyToContainer`/`CopyFromContainer`
   already exist), so policy changes and conversions need no recreation.

For carrying out removals, a daemon or systemd user timer was considered and
rejected: removal only matters when someone looks, and people look through
otter, which checks before it shows or touches anything.

## The command

```text
otter ephemeral ╷ dip ╷ dp   Create throwaway containers
```

It joins the Management group in `otter.help`, after `assemble` (name length
order).

### Create and enter: `otter dip [options] [-- command]`

Creates an ephemeral container, waits for setup with otter's progress (as
`enter --wait` does), and enters it; with `-- command`, runs that instead of a
shell. It exits with the session's exit code, so `otter dip -- make test` works
in scripts.

It takes every `otter create` option, plus:

| Flag | Short | Meaning |
| --- | --- | --- |
| `--name` | `-n` | Container name; default is a generated one |
| `--rm-policy` | `-rp` | Removal policy; default from settings, else `exit` |

Defaults that differ from `otter create`:

- **Home:** `~/.local/share/otter/ephemeral/<name>/`, created with
  `EnsureCustomHome` (so it carries `.otter-custom-home`). An explicit `--home`
  is honoured, and that home is never deleted by a policy.
- **No desktop entry:** `--no-entry` is always on. Exports made from inside are
  allowed and are pruned on removal.
- **Name:** `<adjective>-<water-noun>` (`mossy-brook`, `quiet-reed`), drawn from
  short built-in word lists, retried until unused; after 10 tries a numeric
  suffix is added.
- **`--clone <box>`** gives a throwaway copy of an existing container: try
  something risky on a copy of your real box. It builds on `otter clone`
  (`--from box`, with the dip's own overrides), so it keeps the box's
  create options, runs on a private image that removal deletes, and refuses
  a running box unless the stop is asked for.

If first-time setup fails, `dip` prints the setup error, as `create` does, and
the container is removed (a broken ephemeral container is useless).

### Subcommands

| Subcommand | Aliases | Does |
| --- | --- | --- |
| `list` | `lst`, `ls` | List ephemeral containers: name, state, policy, progress |
| `policy <name> <policy>` | `pol`, `po` | Change a container's removal policy |
| `make <name> [-rp P]` | `mak`, `mk` | Make an existing container ephemeral |
| `keep <name>` | `kep`, `kp` | Make an ephemeral container normal |
| `sweep [--no-apply]` | `swp`, `sw` | Apply every policy now; `--no-apply` previews |

All take `--json`. Bare `otter dip <word>` with an unknown word is an error that
points to `--name`, so subcommands and names never clash.

`list` shows progress per policy: `exit` (open sessions), `runs:5` (`2/5`),
`idle:2d` (`idle 3h of 2d`), `boot` (`until reboot`), `stop` (`until stopped`).

## The marker

`/usr/lib/otter/container.ephemeral`, plain `key=value` lines (readable by
otter-init's shell and by Go):

```text
policy=idle:2d
created=2026-12-08T01:20:00+05:30
boot-id=5c1d7e9a-...
runs=2
last-session-end=2026-12-08T03:10:44+05:30
```

- `policy`: the removal policy (grammar below).
- `created`, `boot-id`: written when the container becomes ephemeral. `boot-id`
  is `/proc/sys/kernel/random/boot_id`, the same inside and outside a container
  because the kernel is shared.
- `runs`, `last-session-end`: updated by otter when a session ends.

The marker is owned by root, like otter-init's other markers. otter writes it
as root: `exec --user root` when the container is running, the engine's `cp`
when it is stopped.

Unknown keys are kept on rewrite. A marker that does not parse is treated as
**not ephemeral** (never deleted) and reported by `list` and `sweep`.

### How a container gets the marker

- **`otter dip` and manifests:** otter passes `--ephemeral <policy>` to
  otter-init. It is a **first-run-only** input, like `--additional-packages`
  and the hooks: otter-init writes the marker on the first boot only and
  ignores the flag once `markers/bootstrapped` exists. That is the user's
  `container.no-ephemeral` idea in simpler form. A container can never get its
  marker back on a later boot, so converting to normal is just deleting the
  marker.
- **`otter dip make`:** otter writes the marker directly, through `exec` when
  running and the engine's `cp` when stopped.

### Converting

- **`keep`:** deletes the marker. The container is now a normal container. A
  home under `ephemeral/` stays where it is and still works; moving it is the
  home-move follow-up.
- **`make`:** writes the marker with the given policy (default from settings).
  A home outside `ephemeral/` is never deleted by a policy.
- **`policy`:** rewrites `policy=`, keeping the counters.

## Policies

Grammar: `exit` | `stop` | `boot` | `runs:N` (N >= 1) | `idle:DURATION`, where
DURATION is a Go duration plus a `d` (day) unit, at least `1m` (`30m`, `12h`,
`2d`, `1d12h`).

| Policy | Removed when |
| --- | --- |
| `exit` | The last open session ends. |
| `stop` | The container is stopped for any reason: `otter stop`, a crash, a reboot. |
| `boot` | The host has rebooted since the container became ephemeral. |
| `runs:N` | Its Nth session has ended, and no session is open. |
| `idle:DURATION` | No session has been open for DURATION. |

The default is `exit`, overridable by the new setting
`ephemeral.default-policy` in `otter.conf` (section `ephemeral`).

### What counts as a session

Any session otter starts in the container: `otter enter`, `otter dip`,
exported apps and binaries launched from the host (they go through `enter`),
and Holt's console. Each session registers itself in
`/run/otter/sessions/<pid>` inside the container: enter's in-container command
is prefixed by a small `sh` step that writes the session shell's pid before it
`exec`s. A session is open while its pid is alive, so a killed session never
blocks removal. Stale entries are pruned when counted. otter-init creates
`/run/otter/sessions` on every boot, mode `1777`, because sessions run as the
user and `/run` belongs to root.

## Removal

### Who removes, and when

No daemon. Two places apply policies:

1. **When a session ends:** the `otter enter` or `otter dip` process that ran it,
   after the session returns (it already runs as a child, `cmd.Run`). It updates
   `runs` and `last-session-end`, then applies `exit` and `runs:N`. It also
   catches SIGHUP and SIGTERM (terminal closed), waits for the session to end,
   and does the same.
2. **The sweep:** applies `stop`, `boot` and `idle`. It also applies `exit` and
   `runs:N`, which catches a session process that was killed outright
   (SIGKILL), but only once at least one session has ended (`runs >= 1`). A
   container still in its first-time setup, or never entered yet, is never
   removed for having no open session. It runs:
   - before `otter list`, `otter dip` (all forms) and `otter cleanup`, over every
     container;
   - before any command that names one container (`enter`, `start`, `inspect`,
     ...), over that container. `otter enter mossy-brook` on an expired one
     removes it and says so instead of entering.

Removals during a sweep are reported on stderr (`mossy-brook removed: idle for
2d`), never in `--json` stdout.

### How a container is removed

Under the container's op lock (`pkg/oplock`), otter re-checks the marker and the
open sessions, then:

1. stops it if running;
2. removes it as `otter remove --force --prune` does (exports and index records
   go too);
3. deletes its home only if the home is under `~/.local/share/otter/ephemeral/`
   **and** passes `CustomHomeRemovalAllowed` (marker names this container).
   Any other home is kept, and otter says so.

How container states count:

- `stop` applies to a **stopped** container only. `created` (never started)
  does not count as stopped.
- **Paused** counts as running; its sessions are still open.
- **Broken** (first-time setup failed): removed under every policy.
- **Removing**: skipped; another process already has it.
- `idle` counts from `last-session-end`, or from `created` if no session has
  ended yet.

Never removed automatically:

- a **locked** container (`otter lock`); `list` shows the policy as paused;
- a container with an **open session**;
- a container whose marker is missing or does not parse.

`otter remove` on an ephemeral container behaves as today.

### Orphans

`otter cleanup` also deletes homes under `ephemeral/` whose
`.otter-custom-home` names a container that no longer exists (a crash between
removing a container and its home). It honours `--no-apply` like the rest of
cleanup.

## Visibility

- `otter list` marks ephemeral containers. `--json` gains an `ephemeral` field:
  `null`, or `{policy, created, runs, last_session_end, locked_pause}`.
- `otter inspect` gains an Ephemeral section with the same facts and the next
  removal condition.

## Manifests

A box takes `ephemeral = "<policy>"` at item level, next to `start-now`:

```toml
[[container]]
name = "scratch-build"
image = "fedora"
ephemeral = "idle:2d"
```

It inherits through `include` like other keys. assemble passes it to create as
`otter dip` does (own home under `ephemeral/` unless `home` is set, no entry).
Re-running the manifest recreates boxes a policy removed.

## Rootful

`dip` honours `--root` exactly as `create` does; the marker, policies and sweep
work the same. The sweep over rootful containers follows the rules `list`
already uses (`--root`, `settings.rootful`).

## Errors and edge cases

- Unknown policy or a duration under `1m`: usage error before anything is
  created.
- `dip make` on a container that is already ephemeral: error pointing to
  `dip policy`. `keep` on a normal one: error.
- Engine `cp` failing on a stopped container: the container is treated as not
  ephemeral for that run, and `sweep` reports it.
- Two otter processes sweeping at once: the op lock serialises them; the
  second finds the container gone and skips it.

## Docs, help and completions

- New help files under `internal/cli/show-file/`: `otter_ephemeral.help` and one
  per subcommand. Flags and rows in length order (repo rule); `otter.help` gains
  the row in the Management group.
- Command doc `pkg/commands/assets/docs/03.Commands/` (`ephemeral.md`, numbered
  in length order among the 9-letter commands), and a Concepts page
  "Ephemeral containers". `create.md`, `assemble.md` and the settings docs gain
  the new options.
- Regenerated shell completions.

## Testing

- **Go probes** (`tests/golang/check.sh`): policy parsing (each form, bounds,
  `d` unit), marker parse and rewrite (unknown keys kept), the removal decision
  as a pure function of marker, state, sessions, lock and boot id, home
  eligibility (`ephemeral/` plus marker, never the real home or a custom
  `--home`), name generation.
- **otter-init** (shellcheck plus e2e): `--ephemeral` writes the marker on the
  first boot only and is ignored once bootstrapped.
- **e2e** (`tests/e2e/cli`): `dip -- true` removes on exit; a second session keeps
  it alive until it ends; `runs:2`; `stop`; `boot` with an injected boot id;
  `idle` with an injected clock; `make`, `keep`, `policy`; a locked container is
  kept; `cleanup` removes an orphaned home; a manifest with `ephemeral`.

## Left to the builder

- Word lists for names (short, lowercase, water and riverbank themed).
- Exact wording of messages and help text.
- How tests inject the boot id and clock (an environment variable read only in
  test builds, or a seam in the sweep).
- Numbering of the new command doc among the 9-letter commands.

## Calls made in this design (not from the user)

- `--ephemeral` as a first-run-only otter-init input instead of a second
  `container.no-ephemeral` marker (the user agreed, if features are kept).
- Policy-driven deletion of a home only under `ephemeral/`; an explicit
  `remove --rm-home` is unchanged.
- The `boot` and `idle` policies (the user asked for two recommendations).
- Locked containers and containers with open sessions are never auto-removed.
- A failed `dip` setup removes the container after printing the error.
- `dip` always uses `--no-entry`.
- The setting `ephemeral.default-policy`.
- Subcommand names and aliases, and the `<adjective>-<water-noun>` names.
- Sessions tracked in `/run/otter/sessions/` by pid.
- The sweep runs on `list`, `dip`, `cleanup` and single-container commands, not
  on every command.
