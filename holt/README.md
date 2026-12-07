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
| Home | List containers with their state; start, stop, restart, pause. |
| Container page | Inspect a container; start/stop/restart/pause, upgrade, lock/unlock, pin/unpin its app-menu entry, clone, back up, remove. |
| Container › Terminal | Built-in shells (`otter enter`) on a real terminal; several per container, kept while Holt runs. |
| Container › Apps & binaries | Export or unexport the container's apps, refresh exported ones, and export binaries by name. |
| Container › Logs | `otter journal`, with live follow. |
| Container › Health | `otter doctor` results for the container. |
| Create | Create a container with every `otter create` option. |
| Registry | Browse, pull, and remove registry images. |
| Assemble | Preview and apply a manifest (`otter assemble`). |
| Restore | Preview and restore an `otter backup` archive. |
| Cleanup | Scan for and remove otter leftovers (`otter cleanup`). |
| Settings | Edit `otter.conf` through `otter settings`. |
| Verbose | The log of every `otter` command Holt ran. |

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
