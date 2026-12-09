# Parity to-do

What otter can do that Holt doesn't expose yet, and what distrobox and DistroShelf
do that otter or Holt don't. Each item was checked against code, not docs:

- otter: `otter help <command>` for all 24 host commands, plus the in-container
  tools in `otter/internal/insidecontainer/assets`.
- Holt: every `otter` invocation in `holt/src` and `holt/electron`.
- distrobox: `aace0cb` (2026-12-01), the Go rewrite.
- DistroShelf: `5f440ba` (2026-11-24).

Holt is rootless only, so `--root` and
`--disable-root-password-i-fully-understand-the-risks-and-accept-the-responsibilities`
are out of scope, as is `otter completion`.

## 1. otter features Holt doesn't expose

### Host commands

- [ ] **Console options** (`enter`): Holt always runs `enter --wait`. Expose
  `--add-env`, `--empty-env`, `--clean-path`, `--no-workdir` and
  `--additional-flags`, plus running a one-off command (`-- cmd`) and
  `--background`.
- [ ] **Bulk actions**: `--all` on `start`, `stop`, `pause`, `restart`, `upgrade`,
  `lock`, `unlock`, `entry` and `remove`, and `upgrade --running`. Holt acts on one
  container at a time.
- [ ] **Create**: `--additional-packages` and `--unshare-host-fs`.
- [ ] **Remove preview**: `remove --no-apply`. Restore, Cleanup and Assemble
  preview; Remove doesn't.
- [ ] **Force stop and restart**: `stop --force`, `restart --force`.
- [ ] **Logs** (`journal`): `--since`, `--until` and `--timestamps`. Holt always
  shows the last 500 lines.
- [ ] **Desktop entry icon**: `entry --icon`.
- [ ] **Assemble from a URL**: otter accepts one, but Holt's Manifest field is a
  read-only file picker.
- [ ] **Assemble selected boxes**: otter takes box names after the manifest;
  Holt always applies every box.
- [ ] **Archive metadata**: `restore --inspect`.
- [ ] **Export index**: `index prune`, `index rebuild` and `--scan-path`. Holt
  uses only `index list` and `index delete`.
- [ ] **Cleanup**: `--scan-path` and `--all-managers`.
- [ ] **List**: `list --all-managers`, containers from every installed engine.
- [ ] **Docs**: otter's bundled offline docs (`otter docs`) can't be browsed in
  Holt.
- [ ] **Ephemeral boxes**: `otter ephemeral`, its policies, `ephemeral list` and
  `ephemeral sweep`. Holt can't create or show them.

### Tools inside containers

- [ ] **`otter export`**: Holt exports, unexports and refreshes apps and binaries.
  Missing: `--as`, `--sudo`, `--export-path`, `--export-label`, `--extra-flags`
  and `--enter-flags`.
- [ ] **`otter redirect`**: `add`, `remove` and `list` wrappers that run a host
  command. Not in Holt at all.
- [ ] **`otter service`**: `start`, `stop`, `restart`, `status`, `enable` and
  `disable` for services in init-system containers. Not in Holt at all.
- [ ] **`otter host-exec`**: no GUI; reachable through the Console today.

### Already covered

Registry, Settings (all 13 keys), backup formats (picked by the file extension),
`otter doctor` (the Health tab) and clone.

## 2. distrobox features otter lacks

These need otter first; Holt follows.

- [x] **Ephemeral containers**: distrobox `ephemeral` creates a container that is
  removed when you exit it. Done: `otter ephemeral` with idle and stop policies,
  `ephemeral list` and `ephemeral sweep`. Holt doesn't expose it yet (section 1).
- [ ] **Dry run for create and enter**: distrobox prints the container engine
  command without running it (`--dry-run`). otter previews only `remove`,
  `restore`, `cleanup` and `assemble`.
- [ ] **More `otter.conf` defaults**: distrobox has config keys for
  `container_home_prefix` (a home directory per container under one prefix),
  `container_clean_path`, `container_skip_workdir`, `container_always_pull` and
  removing the custom home on `rm`. otter has these only as per-command flags.
- [ ] **Environment overrides for settings**: distrobox's `DBX_*` variables
  override any setting. otter's `OTTER_*` variables are internal, set inside
  containers.
- [ ] **Foreground without a TTY**: distrobox `enter --no-tty`. otter's
  `--background` also drops the TTY but detaches.

Not applicable:

- `migrate` converts distrobox v1 containers to v2.
- `create --compatibility` corresponds to `otter registry`.
- lilipod: dropped in distrobox's Go rewrite, which supports podman and docker.

Everything else distrobox has, otter matches or exceeds, including URL manifests,
manifest `include`, nerdctl and the config file layering.

## 3. DistroShelf features Holt lacks

- [ ] **Live updates**: DistroShelf follows podman's event stream and reloads when
  its window regains focus. Holt refreshes only after commands it ran itself, so a
  container started or removed from a terminal shows up only after Refresh.
- [ ] **Live resource use**: CPU percentage and memory use per container.
- [ ] **Task manager**: running tasks with their output, a Stop button to cancel
  one, and Clear ended tasks. Holt has the Verbose log and notifications, but
  cannot cancel an operation.
- [ ] **Install a package file**: pick a `.deb`, `.rpm` or similar and install it
  into a container. otter has no command for this either.
- [ ] **Launch an exported app** from the GUI.
- [ ] **External terminal**: open a container in the user's terminal, from a
  configurable list. Holt only has its built-in Console.
- [ ] **Create preview**: show the generated command before creating. Needs a
  dry run in otter first (section 2).
- [ ] **Distro icons** in the container list.
- [ ] **Sort by last used**.
- [ ] **First-run check**: DistroShelf detects a missing container engine or CLI
  and shows versions. Holt shows a raw error on every page when `otter` isn't on
  `PATH`.
- [ ] **Stop all and upgrade all**: the same as the bulk actions in section 1.
- [ ] **Copy image URL**.

Not counted:

- The stale-container banner, which is specific to where distrobox keeps
  `distrobox-init`.
- The bundled distrobox download and updater.
- Flatpak packaging, a distribution choice; Holt has no installer yet.

## Suggested first picks

1. Live updates (section 3): no otter changes needed, and the most visible gap.
2. Bulk actions (section 1): otter already supports `--all`.
3. First-run check for a missing `otter` (section 3).
