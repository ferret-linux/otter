<!-- markdownlint-disable MD013 -->
# Holt Console and otter's container states

## Intent

Holt's container shell moves out of the container page into a **Console**
page in the sidebar: a list of your containers on the left (grouped,
sorted, and arranged the way you like) and the console on the right. The
console behaves like a real terminal session inside a container: it asks
before starting a stopped container, shows it starting and entering, and
when you exit, that session ends and it offers to enter again. It never
opens a shell on the host.

Doing that honestly needs otter to report what a container is really
doing. Today `enter` fails on a container that is still running its
first-time setup, calls a broken container "initializing", and `list`
mixes otter's states with raw engine text ("Up 22 minutes",
"Exited (143)"). So otter gets one consistent set of nine states, an
opt-in `enter --wait`, and an honest error for broken containers. Holt
then just runs otter.

## Goals

- otter reports exactly one of nine states for every container,
  identically across Podman, Docker and nerdctl, in the `list` table,
  `inspect`, and both `--json` outputs.
- `otter enter --wait` waits for a container that is still setting up.
  Without `--wait`, `enter` behaves as it does today.
- A broken container is reported as broken everywhere, and `enter` says
  so plainly.
- Holt's Console: container list with groups, sorting and manual order;
  start-and-enter like a real terminal; several sessions per container;
  "Enter again" after exit; never a host shell.
- In Holt, Remove is the only action on a broken container.

## Non-goals

- Rootful containers in Holt (Holt is rootless only).
- Storing groups or order in otter: they are Holt view preferences.
- Tracking restarts done outside otter (plain `podman restart`).

## Anti-goals

- Changing `enter`'s default behaviour (no waiting unless `--wait`).
- Showing engine-specific wording anywhere a state is shown.
- Parallelism where order or a terminal matters (`enter`, `start`, …).
- Any path from Holt to a host shell.

## otter: the nine states

| State | Meaning | Source |
| --- | --- | --- |
| `created` | Never started | Engine (`created`, `configured`, `initialized`) |
| `starting` | Running, first-time setup not finished | Engine running, no `/usr/lib/otter/container.ready` |
| `running` | Running and ready | Engine running, ready marker present |
| `restarting` | `otter restart` in progress, or engine `restarting` | Operation lock; engine |
| `stopping` | Being stopped | Engine (`stopping`; Podman only) |
| `paused` | Frozen | Engine |
| `stopped` | Not running | Engine (`exited`, `stopped`) |
| `removing` | `otter remove` in progress, or engine `removing` | Operation lock; engine |
| `broken` | First-time setup failed; can never become usable | Reserved otter-init exit code; `container.borked` marker on a running container |

Rules:

- **Precedence:** an operation lock wins; then `broken`; then the engine
  state refined by the ready marker.
- **Anything else the engine reports** (`dead`, `unknown`, …) maps to the
  nearest state: `dead` → `stopped`, unknown → `stopped`. `other` is
  removed.
- **Engine text disappears from output.** The `status` field is removed
  from `list --json` and `inspect --json`; `state` stays. The `list`
  table's status column and `inspect`'s status row show the state
  (coloured, consistent with other otter state colouring). Internal logic
  may still read engine status.
- **The ready check** runs in `list` for every running container, in
  parallel (bounded), since each check is an independent read. `inspect`
  checks its one container. Nothing interactive is parallelized.
- **Docker** has no `stopping` state; a container being stopped there
  shows `running` until it stops. Documented, not worked around.

### Operation locks (`restarting`, `removing`)

- `otter restart` and `otter remove` hold an exclusive `flock` on
  `$XDG_RUNTIME_DIR/otter/ops/<manager>-<rootless|rootful>-<name>` for the
  whole operation; the file holds the operation name. Same flock pattern
  as `pkg/config/lock.go`.
- `list` / `inspect` try a non-blocking shared lock: if it is held, the
  state is the file's operation. If the holder died, the kernel released
  the lock, so a leftover file is ignored. The directory is tmpfs and
  cleared on reboot.
- Without `XDG_RUNTIME_DIR`, otter falls back the way its other runtime
  paths do (builder checks the existing helper).

### Broken detection

- otter-init exits with one reserved code when setup fails (the EXIT trap)
  and when it finds an existing `container.borked` at start. The code is
  taken from `sysexits.h` so it cannot be confused with the shell codes
  otter-init already uses (1, 2, 126, 127); the exact value is the
  builder's call and is documented in the otter-init notes and
  "Hidden APIs".
- A stopped container whose engine exit code is that value is `broken` —
  no extra calls. A container that broke before this change shows
  `broken` after its next start attempt.
- A running container with `container.borked` (rare: marker without exit)
  is also `broken` via the ready check.

## otter: `enter`

- **`--wait` / `-w`** (new): if the container is running but setup is not
  done, wait for it using the same setup watcher `start` uses (progress
  lines, the existing 5-minute idle limit, `OTTER_SETUP_TIMEOUT`), then
  enter. Ctrl+C stops waiting. Without `--wait`, the current
  "initializing, please wait" error stays.
- **Broken:** with or without `--wait`, `enter` fails with an honest error:
  `container '<name>' is broken: its first-time setup failed; remove and recreate it (see 'otter journal <name>')`.
  The same wording is used by `start` when it hits a broken container.
- Help box, docs page, and completions get `--wait`.

## Holt

### Console page

- Sidebar entry **Console** (under Home/Create). Route `/console`, kept
  alive like other pages.
- **Left:** container list with each container's state chip.
  - User-created named groups, collapsible; containers in no group are
    under **Ungrouped**.
  - Drag a container into a group and into any position.
  - Sort: manual (default), name, state.
  - Create, rename and delete groups (deleting moves members to
    Ungrouped).
  - Saved in Holt's own settings file (Electron `userData`), not in otter.
    Containers that no longer exist drop out; new ones appear in
    Ungrouped.
- **Right:** the console for the selected container.
  - stopped / created → **Start & enter**
  - paused → **Resume & enter** (unpause, then enter)
  - starting → enters straight away, waiting (`--wait`)
  - stopping / restarting / removing → button disabled, shows the state
  - broken → "This container is broken" with **Remove** only (plus a link
    to its logs)
  - Entering always runs `otter enter --wait <name>` in a pty, so the
    start-up and setup progress appear exactly as in a terminal.
- **Sessions:** several per container, shown as tabs in the console pane
  ("New session"). Sessions live in the main process, survive page
  switches, and are closed when their container is removed.
- **Exit:** the session ends and the pane shows "Session ended (exit N)"
  with **Enter again**. Nothing ever falls back to a host shell; the pty
  only ever runs `otter enter`.

### Elsewhere

- The container page loses its Terminal tab and gains **Open in Console**.
- Home cards, the container page header and the Console list show otter's
  state (not engine text).
- **Broken** containers: red `broken` chip; Remove is the only enabled
  action on Home, the container page and the Console. Overview and Logs
  remain viewable.
- Holt's types gain the nine states; the `status` field is no longer read.

## Approaches considered

- **Waiting in Holt instead of otter** (poll until ready, then enter):
  rejected; it needs a readiness field in otter anyway and leaves the CLI
  failing.
- **Making `enter` always wait:** rejected by the user; the CLI default
  stays, `--wait` is opt-in.
- **Detecting `broken` by reading files from stopped containers**
  (`podman cp`): rejected; one process per stopped container on every
  `list`. The exit code is free.
- **Groups stored in otter:** rejected; a view preference the CLI never
  needs.

## Left to the builder

- The exact reserved exit code (from `sysexits.h`), state colours, the
  lock helper's location and fallback directory, the bounded parallelism
  limit, and the Console's visual details within the layout above.
