# Completing Holt — design

Date: 2026-12-07

## Intent

Holt is the Electron desktop front end for otter, in the role DistroShelf
plays for distrobox. It should cover the day-to-day otter feature set
without workarounds. Holt only ever runs `otter` subcommands and reads
their structured output: `--json`, or the line-JSON progress stream it
already understands.

Whenever Holt needs something otter cannot yet expose that way, the
fix goes into the otter CLI, not into Holt. The change must be
documented, help-boxed and tested like any other flag, so scripters and
other app developers get the same capability. Past examples are
`list --json` (and its `state` field) and `settings list|get|set --json`,
which replaced the old hidden settings bridge.

## Goals

- A container details page that reaches every per-container otter
  action: inspect, terminal, logs, health, remove, upgrade, lock/unlock,
  and desktop entry pin/unpin.
- A built-in terminal, a plain xterm-style console like VS Code's, that
  runs `otter enter <name>`. No external terminal emulator is needed.
- Apps & Binaries management for a container:
  - browse the apps that can be exported;
  - export, unexport and refresh them;
  - export binaries by name or path.
- Whole-collection operations: clone, backup/restore, assemble from a
  manifest, and cleanup.
- Every otter addition is a public, documented CLI feature.

## Non-goals

- **Rootful containers.** Holt is rootless-only.
  `enforceRootlessArgs` in `holt/electron/main.ts` stays, and new
  commands Holt runs are added to its `ROOTLESS_COMMANDS` set. Rootful
  support is out of scope.
- External terminal emulators, and any "preferred terminal" setting.
- A list of binaries that could be exported. Every executable on
  `PATH` qualifies, and that cannot be listed in a meaningful way. Holt
  shows binaries that are already exported, plus a field to type a
  name or path.
- Holt packaging and installers (Holt stays an in-repo dev app).
- A multi-manager view (`list --all-managers`).

## Anti-goals

These would count as failure even if the feature "works":

- Holt parsing otter's human-readable output (tables, `[OK]` lines,
  help text). It reads JSON or nothing.
- Holt calling podman/docker/nerdctl directly, or reading container
  filesystems or otter's data directories itself.
- An otter flag that exists only for Holt: hidden, undocumented, or
  shaped around one UI. The settings bridge was removed for exactly this
  reason.

## Constraints

- **Toolchain.** Holt uses React 19, MUI 9, react-router 7, Vite 8,
  Electron 45 and TypeScript 7. The renderer reaches the main process
  only through `holt/electron/preload.ts`. The main process runs only
  the `otter` command (`runCommand` rejects anything else).
- **Help boxes and doc tables.** In otter, new flags and table rows go
  in length order in the `.help` boxes, `.md` tables and Containerfiles.
  The `.help` boxes are golden-tested by `tests/python/check.py`.
- **Tests.** Go tests are overlay probes in `tests/golang/check.sh`. No
  in-tree `*_test.go` files.
- **Command names.** The CLI rework is final. Use canonical command
  names only, and no compatibility shims for old names.
- **In-container scripts.** Scripts such as `otter-export` and
  `otter-doctor` run inside the container through the
  `/usr/bin/otter` wrapper. The host reaches them with
  `otter enter <name> -- otter <cmd> ...`, which auto-starts a stopped
  container. That auto-start is accepted (DistroShelf behaves the same).

## Approaches considered

1. **Grow the CLI, then build Holt screens on it (chosen).** Each phase
   adds the missing otter flags first, documents and tests them, then
   builds the Holt UI on top. This keeps the "otter is scriptable
   enough for app developers" promise true. Its cost: every phase
   touches both the Go/Python side and the React side.
2. **Holt-side adapters.** Holt would parse existing text output, for
   example doctor's `[OK]` lines or `--list-apps` tables. This is
   faster at first but exactly the distrobox/DistroShelf situation the
   user wants to avoid. Rejected.
3. **A Holt-specific JSON-RPC or daemon mode in otter.** One long-lived
   channel instead of many CLI calls. Rejected: it duplicates the CLI,
   it is the hidden-bridge pattern that was removed, and scripters
   gain nothing.

Terminal options considered: xterm.js plus node-pty (chosen; the same
stack as VS Code's terminal) versus piping `otter enter` without a pty
(rejected: interactive shells, job control, resizing and curses apps
all break). node-pty is a native addon, so Holt gains an Electron
rebuild step (`@electron/rebuild` in `postinstall`).

## Design

### Otter CLI additions

The phase each addition belongs to is noted.

| Addition | Where | Phase |
| --- | --- | --- |
| `otter doctor --json` | `internal/insidecontainer/assets/otter-doctor` | 1 |
| `entry` in `otter inspect --json` | `pkg/commands/inspect.go` | 1 |
| `otter export --available --json` | `internal/insidecontainer/assets/otter-export` | 2 |
| `container.custom-home` marker | `internal/insidecontainer/assets/otter-init` | 2 |
| `otter assemble ... --json` | `pkg/commands/assemble.go` | 3 |

**`otter doctor --json`.** Output is one JSON object on stdout, with no
colour or tags:

```json
{
  "ok": true,
  "checks": [
    {"id": "host-spawn", "status": "ok", "message": "...", "informational": false}
  ]
}
```

- `status` is one of `ok`, `warn` or `fail`.
- `id` is the label `report()` already uses.
- `informational` marks the checks that never affect the exit code
  (official image, rootful, network, lock).
- The exit code is unchanged: 0 when every non-informational check
  passes. Holt shows the result even on a non-zero exit, because a
  failing check is data, not an error.

**`entry` in `inspect --json`.** Holt needs this to show "Pin to app
menu" or "Unpin" correctly. Add `"entry": true|false`, true when the
container's desktop entry file exists on the host. Builder: reuse the
path logic `otter entry` already has.

**`otter export --available [--json]`.** Lists the apps that
`otter export --app` would accept, using the same folders and rules as
the export code, so "available" and "exportable" never disagree.

- **Sources.** Use the `desktop_data_dirs()` set, with one change: the
  user data dir (`$XDG_DATA_HOME/applications` or
  `~/.local/share/applications`) is included only when the container
  has a custom home. Otherwise that folder is the host user's own, and
  host apps would show up as container apps.
- **Custom-home detection.** Check a new container marker,
  `/usr/lib/otter/container.custom-home`. Following the existing
  `/usr/lib/otter/container.*` pipeline, otter-init writes it on every
  run when `OTTER_CUSTOM_HOME` is set and removes it otherwise, as it
  already does for `container.rootful`/`container.rootless`.
  - Existing custom-home containers pick the marker up on their next
    start.
  - The host-side `~/.otter-custom-home` file is not used for this:
    `EnsureCustomHome` writes it only when the custom home is inside
    the host home (it gates `--rm-home`). A container with a custom
    home elsewhere, for example `--home /mnt/data/box`, never gets
    one.
  - Document the marker on the Custom Home concept page.
  - Decided: the user-data-dir rule and using a `container.*`
    marker. The marker name is my call.
- **Filtering.** Skip a file when any of these hold:
  - it has no `[Desktop Entry]`, or `Type` is not `Application`;
  - `NoDisplay=true` or `Hidden=true`;
  - it is itself an otter export (`X-Otter-Export=app`, as
    `find_desktop_candidates` already does).

  When the same file name appears in more than one folder, the first
  folder in search order wins, as in the XDG lookup.
- **Each JSON item:**

  ```json
  {"id": "org.gnome.gedit.desktop", "name": "Text Editor",
   "exec": "gedit %U", "icon": "org.gnome.gedit",
   "path": "/usr/share/applications/org.gnome.gedit.desktop",
   "exported": false}
  ```

  `exported` comes from the same `scan_apps(owner)` records that
  `--list-apps` uses, matched on the source path.
- **Without `--json`,** print a readable, length-aligned table so CLI
  users get the feature too.
- **Help and docs.** Add `--available` and `--json` to the export help
  box (length order) and the export docs page.

**Icons (my call).** For apps not yet exported, Holt shows a generic
app icon. Their icon files live inside the container, and Holt must not
read container filesystems. Exported apps already have host icon copies
recorded in `otter index list --json` (`icon`), and Holt shows those.
Embedding icon data in `--available` is deliberately left out for now.

**`otter assemble create|remove ... --json`.** Use the same envelope
shape the other batch commands use (`ok`, `dry_run`, `command`,
`results`, `errors`), with one result per manifest box. Builder: match
the existing batch JSON helpers instead of inventing a new shape.

**Existing commands Holt uses as they are:**

- `list --json` (switch Holt to the new `state` field and delete its
  `containerState()` regex);
- `inspect --json`;
- `start|stop|restart|pause|remove|upgrade|lock|unlock --json`;
- `entry [--delete] --json`;
- `journal --tail N [--follow]`: plain log lines are the data
  themselves, so that is not human-output parsing;
- `index list --json` and `index delete <path>`;
- `create --clone <src> --json`;
- `backup --json`, `restore [--no-apply] --json`;
- `cleanup [--no-apply] --json`;
- `registry`, `settings` (already wired).

### Holt changes

**Main process (`electron/main.ts`, `preload.ts`):**

- **Terminal sessions.** Add `term:spawn(name) → id`, `term:write(id, data)`,
  `term:resize(id, cols, rows)`, `term:kill(id)`, and events
  `term:data(id, chunk)` and `term:exit(id, code)`, backed by
  node-pty running `otter enter --root=false <name>`. It runs only
  `otter`, the same rule `runCommand` enforces. Sessions survive
  navigating away from the details page and are listed again on
  return; they are killed when the window closes (my call).
- **Streaming logs.** Add `otter:stream-lines` for `journal --follow`,
  which never exits. It needs a cancel handle so leaving the Logs tab
  kills the child process.
- **Rootless guard.** Add `enter`, `doctor` (via enter), `index`,
  `assemble` and `clone` paths to `ROOTLESS_COMMANDS` and the related
  guards as needed. `index` and `export` take no `--root` and need no
  injection, so only commands that accept `--root` belong in the set.
- **File dialogs.** Electron's `dialog.showOpenDialog` /
  `showSaveDialog` is exposed for backup output, restore input and
  manifest files. This is a host file dialog, not an otter workaround.

**Renderer.**

- **Container details page (`/container/:name`).** Opened from each
  Home row. The header shows name, image, state chip, and actions
  (start/stop/restart/pause, upgrade, lock/unlock, pin/unpin entry,
  clone, backup, remove). Remove opens a confirm dialog with a
  "Also delete custom home" option (`--rm-home`), shown only when
  `inspect` reports a custom home.
- **Tabs on the details page:**
  - **Overview:** `inspect --json` as grouped read-only fields
    (resources, isolation, home, GPU).
  - **Terminal:** xterm.js, with multiple sessions as sub-tabs, a "new
    session" button, and fit-to-size on resize.
  - **Logs:** `journal --tail 500`, with a Follow toggle that switches
    to `--follow`.
  - **Health:** a "Run checks" button, then doctor results as a list
    with ok/warn/fail icons and informational checks marked.
  - **Apps** (phase 2): available apps with Export/Unexport toggles, a
    filter box, and Refresh on exported ones. Binaries are the
    exported list plus an "Export binary" field.
- **Top-level additions (phase 3):**
  - **Restore** on Home, from an `.ocb` file. Preview it with
    `--no-apply` first.
  - **Assemble** page: pick a manifest file and run create or remove,
    with a per-box results list.
  - **Cleanup** in Settings or its own page: `--no-apply` preview, then
    apply.
- **Error handling.** Every action follows the existing pattern:
  `--json` result, a notification on warning or error, and an entry in
  the Verbose log.

### Phases

Each phase ships the otter additions it needs (code, help box, docs,
probes) together with the Holt screens, as separate commits.

1. **Container details page, terminal, logs, health.** Adds
   `doctor --json` and `entry` in `inspect --json`.
2. **Apps & Binaries tab.** Adds `export --available --json` and the
   `container.custom-home` marker.
3. **Clone, backup/restore, assemble, cleanup.** Adds
   `assemble --json`.

## Testing

- **otter:**
  - Go probes for `inspect`'s `entry` field and the `assemble --json`
    envelope.
  - Python checks (`tests/python/check.py`) for the help-box golden
    output, plus behaviour checks of `otter-doctor --json` and
    `otter-export --available`. Run them against fixture directories
    under a fake HOME and XDG dirs, including the custom-home on/off
    rule and NoDisplay/Hidden filtering.
  - `tests/e2e/cli/check.sh` frozen JSON where those commands have
    fake-engine coverage.
- **Holt:**
  - `npm run build` (type-check) must pass.
  - Do a manual run against a throwaway container, created and removed
    by the builder. Never touch `otter-fmt-irl`.

## Left to the builder

- Exact component layout and MUI styling, within Holt's existing look.
- The JSON field order and the readable table format for
  `export --available`.
- Whether the terminal uses xterm's fit and web-links addons.
- Making sure `otter enter <name> -- otter doctor --json` writes only
  the JSON to stdout, with no banner or init chatter. If it does not,
  fix that in otter so stdout stays clean for scripts, not in Holt.
