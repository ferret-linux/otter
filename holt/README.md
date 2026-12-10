# Holt

Holt is the Electron desktop interface that lives alongside the Otter CLI.
It is a graphical front end to `otter`, not a separate container manager:
every action runs an `otter` command and reads its JSON output. When Holt
needs something the CLI cannot express, the feature is added to `otter`
itself (for example `otter doctor --json` or
`otter export --available --json`), so scripts get it too.

Holt manages **rootless** containers only. It adds `--root=false` to
every command that accepts `--root`, and refuses manifests that would
create rootful containers.

Holt is currently an in-repository development app. Its package is marked
private and the repository does not define a release installer for it.

## What it does

| Screen | What you can do |
| --- | --- |
| Home | List containers with otter's state for each; start, stop, restart, pause. |
| Console | Your containers in groups and an order you choose (sorted manually, by name or by state), next to a real terminal inside the selected one. A stopped container is started, a paused one resumed, and one still setting up waited for, with otter's own progress shown (`otter enter --wait`). Several sessions per container; when a session exits, Enter again opens a new one. It never opens a shell on the host. |
| Container page | Inspect a container; start/stop/restart/pause, upgrade, lock/unlock, pin/unpin its app-menu entry, clone, back up, remove, open it in the Console. |
| Container › Apps & binaries | Export or unexport the container's apps, refresh exported ones, and export binaries by name. |
| Container › Logs | `otter journal`, with live follow. |
| Container › Health | `otter doctor` results for the container. |
| Create | Create a container with every `otter create` option. |
| Registry | Browse, pull, and remove registry images. |
| Assemble | Preview and apply a manifest (`otter assemble`). |
| Restore | Preview and restore an `otter backup` archive. |
| Cleanup | Scan for and remove otter leftovers (`otter cleanup`). |
| Settings | Edit `otter.conf` through `otter settings`. |
| Verbose | The log of every `otter` command Holt ran, kept in memory: the newest 300 commands and 50 MB of output, at most the last 5 MB of any one command's output. |

Holt shows the same nine states as `otter list` (`created`, `starting`,
`running`, `restarting`, `stopping`, `paused`, `stopped`, `removing`,
`broken`). A broken container, one whose first-time setup failed, can only
be removed; its overview and logs stay viewable. The Console's groups and
order are saved by Holt in `consoleLayout.json` in its user-data directory,
not by otter.

Home, the Console and container pages follow the user daemon's stream
(`otter daemon watch --json`, one per window), so a container created,
started or removed from a terminal shows up without a refresh. Without the
daemon, Holt says so, shows the containers it last knew marked "last
known", lists read-only through `otter list` when asked, and reconnects on
its own once the daemon runs (`otter daemon run`, or `otter daemon
install` to run it as a service). The configured engine is otter's
`container-manager`; with `autodetect`, the first of podman, nerdctl and
docker that the daemon covers, as otter's autodetect picks.

The menu button at the top left collapses the sidebar to its icons, with
each page's name in a tooltip; Holt remembers the choice.

## Requirements

- Node.js and npm compatible with the versions in `package-lock.json`
- A built or installed `otter` executable available on `PATH`
- A supported container manager configured for Otter (Podman, Docker, or
  nerdctl)

## Run in development

From `holt/`:

```sh
make run   # build the otter CLI and Holt, then launch Holt
make dev   # same, with live reload (Vite + Electron)
```

Both put this repository's `otter/bin` first on `PATH`, so Holt drives the
`otter` you just built rather than an installed one. The first run installs
the locked npm dependencies with `npm ci`, which also rebuilds the `node-pty`
terminal module for Electron (`postinstall` runs `electron-rebuild`), so a
C++ toolchain (`make`, `g++`) and Python are needed then.

## Make targets

| Command | Purpose |
| --- | --- |
| `make deps` | Install the locked npm dependencies (`npm ci`); skipped when up to date. |
| `make build` | Type-check the Electron main process and build the renderer. |
| `make otter` | Build the otter CLI in `../otter` (`OTTER_DIR=...` to change). |
| `make run` | Build otter and Holt, then launch Holt. |
| `make dev` | Run the renderer and Electron together with development reloads. |
| `make clean` | Remove `dist/` and `dist-electron/`. |
| `make distclean` | Also remove `node_modules/`. |

The `npm run dev`, `npm run build`, `npm start` and `npm run electron:dev`
scripts still work if you prefer npm; they do not touch `PATH`.

The UI communicates with Electron's main process through a narrow preload
API. That process runs the `otter` CLI and relays command output and status to
the interface. For CLI behavior and built-in documentation, see
[`../otter/README.md`](../otter/README.md).
