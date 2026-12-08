# otter foundation: recorded options, home anchor, quick start

Status: design, awaiting approval. Scope: otter (CLI, providers, otter-init,
manifests, docs, tests).

This is the first of four projects, built in order:

1. **Foundation** (this document): every option a container was created with
   can be read back; homes go through an anchor link; marker files can be read
   and written on every engine in every state.
2. `otter clone` (`pup`, `pp`): its own command, `--from box|image`.
3. `otter modify` (`mod`, `md`): changes that need no recreation.
4. `otter ephemeral` (`dip`, `dp`): its spec (`2026-12-08-otter-ephemeral-design.md`)
   gets updated for 1 to 3 before it is built.

## Why

otter cannot recreate a container as it was made, because it doesn't keep
everything it was made with:

| Option | Today |
| --- | --- |
| pre/post-init hooks, extra packages | Only inside otter-init's arguments. `otter backup` writes them as empty. |
| `--volume` | Mixed into otter's own ~20 mounts |
| `--additional-flags`, `--platform` | Lost |
| the original image of a clone | Lost (the image is the commit tag) |

Clone, backup/restore, and the coming `modify` and `ephemeral` all need a
complete, reliable record. Homes are also fixed at creation (the mount and
`OTTER_CUSTOM_HOME` are immutable), so changing a home, or switching between a
shared and a custom home, would need recreation.

## Goals

- Every `otter create` option can be read back from the container.
- One Go function returns them all, for `inspect`, `backup` and later `clone`
  and `modify`.
- Every container's home is mounted through an anchor link, so a home can later
  be changed, or switched between shared and custom, by re-pointing the link.
- Marker files in `/usr/lib/otter/` can be read and written on podman, docker
  and nerdctl, running or stopped, rootless or rootful.
- `otter pin --list` shows which containers have desktop entries.
- `create` gains `--swap`, `--cpuset` and `--pids-limit`.
- otter's legacy code paths are removed.

## Non-goals

- `otter clone`, `otter modify`, `otter ephemeral` (projects 2 to 4).
- Moving or merging home data: changing a home only re-points the link; moving
  files is the user's job.
- Anything for containers made before this change. otter is pre-v1: they are
  not detected, migrated or mentioned (see Constraints).

## Constraints

- **No backwards compatibility.** No fallbacks, legacy readers, migrations, or
  errors or docs about old containers or records. Existing containers simply
  don't work with the new code.
- Rootless and rootful, podman, docker and nerdctl.
- Flags and rows go in length order in `.help` files, `.md` tables and
  Containerfiles.
- Go tests are overlay probes in `otter/tests/golang/check.sh`; no in-tree
  `*_test.go`.

## Approaches considered

For storing the options that are not recorded today:

1. **One `otter.spec` label with everything.** Rejected by the user: it repeats
   what labels and the engine already record, and it can't change later.
2. **Labels for the new values.** Readable everywhere for free. Rejected: the
   user wants container facts in markers alongside otter-init's own, since some
   of them change later (ephemeral, in project 4).
3. **Marker files in `/usr/lib/otter/`** (chosen, the user's design). The one
   gap, that rootless nerdctl can't copy files to or from a stopped container,
   is closed by a quick start (below).

For homes, the user's design: an anchor link per container, mounted in place of
the home itself.

## 1. Where each option is recorded

Every `otter create` option, and where its value is read back from:

| Option | Recorded in |
| --- | --- |
| `--gpu` | label `otter.gpu` |
| `--home` | the anchor link (section 2) |
| `--image` | marker `container.oci-image` |
| `--root` | label `otter.rootful` |
| `--swap` | engine (`HostConfig.MemorySwap` minus `Memory`) |
| `--shell` | engine env `SHELL` |
| `--cpuset` | engine (`HostConfig.CpusetCpus`) |
| `--memory` | engine (`HostConfig.Memory`) |
| `--volume` | marker `container.volumes` |
| `--hostname` | engine (`Config.Hostname`) |
| `--no-entry` | whether a desktop entry exists (`otter pin --list`) |
| `--platform` | marker `container.platform` |
| `--initsystem` | label `otter.init` |
| `--pids-limit` | engine (`HostConfig.PidsLimit`) |
| `--cpu-threads` | engine (`HostConfig.NanoCpus`) |
| `--unshare-*` | labels `otter.unshare_*` |
| `--pre-init-hooks` | marker `container.pre-init-hooks` |
| `--no-userns-limit` | label `otter.userns_nolimit` |
| `--post-init-hooks` | marker `container.post-init-hooks` |
| `--additional-flags` | marker `container.additional-flags` |
| `--additional-packages` | marker `container.extra-packages` |
| `--disable-root-password-…` | engine mount `/run/.nopasswd` |

Not container properties, so not recorded: `--clone`, `--always-pull`, `--json`.
The container name is the engine's.

Resource values are read from the engine, so once `modify` changes them live,
the record follows.

### The new markers

All in `/usr/lib/otter/`, owned by root, UTF-8, written for every container
(empty when the option wasn't given):

| Marker | Content |
| --- | --- |
| `container.platform` | One line, e.g. `linux/arm64` |
| `container.volumes` | One `--volume` value per line, exactly as given |
| `container.oci-image` | One line: the image reference create resolved and pulled |
| `container.extra-packages` | One package per line |
| `container.pre-init-hooks` | The hook text, byte for byte (may span lines) |
| `container.post-init-hooks` | The hook text, byte for byte |
| `container.additional-flags` | One flag per line, each argument as received |

`container.oci-image` holds the registry image, never a commit or restore
scratch tag. For a container made by `--clone` or `restore`, it is the
source's `container.oci-image`.

GPU stays in the `otter.gpu` label: it is fixed at creation, and the label
already records it.

### Who writes them

otter, right after the engine creates the container and before its first
start, with one copy of a directory holding all seven files into
`/usr/lib/otter/` (created if the image lacks it). On rootless nerdctl that
copy goes through a quick start (section 3).

otter-init no longer takes `--pre-init-hooks`, `--additional-packages` or the
`--` post-init hook. On its first run it reads `container.pre-init-hooks`,
`container.extra-packages` and `container.post-init-hooks` instead. These stay
first-run-only: once `container.bootstrapped` exists they are not run again.

### Who reads them

One function assembles the record:

```go
// pkg/containermanager
func ReadCreateOptions(ctx context.Context, m ContainerManager, name string) (*CreateRecord, error)
```

`CreateRecord` has one field per row of the table above, typed (lists as
`[]string`, the hooks as `string`, resource values in create's own units).
`ReadCreateOptions` takes the labels and engine values from the inspect otter
already runs, the home from the anchor, the entry from the pin lookup, and the
markers from **one** copy of `/usr/lib/otter` out of the container (a tar
stream; `scripts/` and `hold/` are skipped). It is an error, not a default,
when a marker is missing.

## 2. The home anchor

Every container gets a link on the host:

```text
~/.local/share/otter/containers/<engine>-<name>  →  the home directory
```

- A **custom home** points at that folder (`--home ~/foo/bar`, or the
  `--home-prefix` setting's folder).
- A **shared home** points at the user's real home.
- `<engine>` is `podman`, `docker` or `nerdctl`, and rootful anchors get
  the same rootful prefix desktop entries use, so two engines can each have a
  `dev`.

The container mounts the **anchor path**, not its target, at `/home/<user>`,
with the bind propagation otter uses today. All three engines record the anchor
path and follow it at every start (verified on podman, docker and nerdctl on
2026-12-08: re-pointing the link between two starts changed the mounted
content). So a later re-point applies at the next start, with no recreation:
that is what `otter modify --home`/`--shared-home` will do.

What changes with it:

- `HOME` is always `/home/<user>`, shared or custom.
- `OTTER_CUSTOM_HOME` goes. The host folder is the anchor's target
  (`ContainerCustomHomeSource` reads the link, and is empty for a shared home).
- The separate shared-home mount of the host home, and the `/var/home/<user>`
  mount on ostree systems, go. Instead, **otter-init**, on every boot, creates
  the host home's path inside the container as a link to `/home/<user>` when
  they differ (`OTTER_HOST_HOME`, e.g. `/var/home/you` on ostree), so host paths
  under the home resolve in both modes.
- **Working directory** on enter: `GetWorkDir` gets the anchor's resolved target
  as the host home, so a shell started in `~/proj` lands in `/home/<user>/proj`
  in a shared container, as today.
- `EnsureCustomHome` still creates a custom home and its `.otter-custom-home`
  marker; otter then creates the anchor.

Lifecycle:

- `create` (and `restore`, `assemble`) creates the anchor before the engine
  create. A leftover anchor for that name (no container of that name
  exists) is replaced; create already fails earlier if the container exists.
- `remove` deletes the anchor **link** (never following it). `--rm-home`
  deletes the target only as today: it must pass `CustomHomeRemovalAllowed`,
  which refuses the real home and system folders.
- `start`, `enter` and the quick start check the anchor first. If it is missing
  or dangling, they fail with an error naming the anchor path, instead of the
  engine's mount error.
- `cleanup` removes anchors whose container no longer exists (the link only),
  and honours `--no-apply`.
- `backup` records the anchor's target as the home; `restore` creates the
  anchor.

## 3. Quick start: marker copies on rootless nerdctl

Rootless nerdctl refuses to copy files to or from a stopped container
(`cannot use cp with stopped containers in rootless mode`). podman, docker and
rootful nerdctl copy directly, and keep doing so.

Every container gets one more mount, read-only:

```text
~/.local/share/otter/hold/  →  /usr/lib/otter/hold
```

otter-init gets a new argument, `--hold-key <engine>-<name>`. Its **very first
step**, before any setup, checks `/usr/lib/otter/hold/<hold-key>`. If that file
exists, otter-init does nothing else (no user setup, packages, hooks or init
system): it waits, and on SIGTERM exits with the number written in the file.

A copy on a stopped rootless-nerdctl container then runs:

1. Take the container's op lock (`pkg/oplock`).
2. Write `hold/<engine>-<name>` containing the container's current exit code,
   so a broken container keeps its exit code `70`.
3. `nerdctl start`, copy, `nerdctl stop`.
4. Delete the hold file and release the lock, even when a step fails.

On a container that was created but never started (the marker write right
after create), the quick start leaves it `exited` with code 0 rather than
`created`. otter must treat that the same as `created` wherever it tells them
apart: the container is not yet bootstrapped.

Measured on 2026-12-08 with a minimal container: start 340 ms, copy 55 ms,
stop 123 ms, about 0.5 s in all.

The copy helpers (`CopyToContainer`, `CopyFromContainer`) do this inside the
nerdctl provider, so callers don't know about it. otter creates the `hold/`
and `containers/` folders whenever it needs them, including before every start,
since they are bind-mount sources.

## 4. `otter pin --list`

`otter pin` (`entry`, `pn`) gains `--list` (`-l`):

```text
otter pin --list            every container with a desktop entry
otter pin --list dev        only dev
otter pin --list --json
```

It shows, per entry: container, engine, rootful, icon and the `.desktop` path.
`--list` with `--delete` or `--icon` is a usage error. The lookup behind it is
the function `ReadCreateOptions` uses for `--no-entry`.

## 5. New limits on `create`

| Flag | Short | Meaning | Engine flag |
| --- | --- | --- | --- |
| `--swap` | `-w` | Swap on top of `--memory` (e.g. `1g`, `0` for none) | `--memory-swap` = memory + swap |
| `--cpuset` | `-cs` | Pin to cores (e.g. `0-3,6`) | `--cpuset-cpus` |
| `--pids-limit` | `-pl` | Maximum number of processes | `--pids-limit` |

- `--swap` without `--memory` is a usage error (the engines need a memory limit
  for a swap limit).
- All three are supported by `podman update`, `docker update` and
  `nerdctl update` (checked 2026-12-08), so project 3 can change them live.
- If the host's cgroup setup doesn't delegate a controller (e.g. cpuset), the
  engine's error is shown as is.
- `create.help`: in the group with `--gpu`, `--memory` and `--cpu-threads`, in
  length order: `--gpu`, `--swap`, `--memory`, `--cpuset`, `--pids-limit`,
  `--cpu-threads`.
- Manifests: the `hardware` table gains `swap`, `cpuset` and `pids-limit`.
- `otter.conf` defaults are not added.

## 6. Legacy code to remove

| Where | What |
| --- | --- |
| `pkg/commands/entry.go:249`, `:402`, `:456` | Handling of the old `<name>.desktop` entry name |
| `pkg/commands/remove.go:531` | The old name in `staleDesktopEntryExists` |
| `pkg/commands/index.go:326` | The legacy branch of export-record removal |
| `pkg/commands/cleanup.go:1143` | "legacy unmarked launcher" reporting |
| providers (`podman.go`, `docker.go`, `nerdctl.go`) | `OTTER_CUSTOM_HOME`, the shared/custom home mount branches, the `/var/home` mount |
| otter-init `parse_args.sh` | `--pre-init-hooks`, `--additional-packages`, the `--` hook |
| `pkg/backupfmt` | The hooks written as empty; `Source` gets every `CreateRecord` field |

The builder also greps for other branches that exist only for old containers,
records or files (`legacy`, `old`, `pre-`, `fallback`), and removes them. Kept:
fallbacks for older guest distros inside containers (`chpasswd`,
`setup_initsystem.sh`), and the zstd format's own "legacy frames".

## Visibility

- `otter inspect` gains a **Created with** section listing every option of
  `CreateRecord`, and `--json` gains an `options` object with the same fields.
  This is how a user, and the e2e tests, check the record.
- `otter backup` archives carry the full record, and `restore` recreates every
  option from it.

## Docs and help

- `create.md`: the three new flags, and the home section (anchor, shared and
  custom both at `/home/<user>`).
- `entry.md`: `--list`.
- Concepts: `13.Custom Home.md` rewritten around the anchor; `08.How Otter
  Works.md` lists the new markers and the quick start.
- `otter_create.help`, `otter_entry.help`: new rows in length order.
- Regenerated shell completions.

## Testing

- **Go probes** (`tests/golang/check.sh`):
  - marker encoding round trip: volumes with `:` and spaces, multi-line hooks,
    additional flags containing spaces, empty values;
  - `CreateRecord` assembly from fixed inspect output, markers and an anchor;
  - anchor naming (engine, rootful prefix);
  - `GetWorkDir` with a resolved anchor target;
  - removal deletes the link, never the target (including a shared anchor
    pointing at the home);
  - `--swap` arithmetic and its usage error.
- **otter-init** (shellcheck and e2e): hold mode exits with the code in the
  hold file and runs nothing else; hooks and packages come from markers on the
  first run only; the host-home link on a host whose home isn't `/home/<user>`.
- **e2e** (`tests/e2e/cli`), on each engine available:
  - create with every recorded option, then `inspect --json` returns all of them;
  - backup then restore keeps every option;
  - re-point an anchor between two starts and the home content changes;
  - shared home: `~/proj` working directory maps to `/home/<user>/proj`;
  - rootless nerdctl: read and write a marker on a stopped container, and the
    exit code survives (a broken container stays broken);
  - `pin --list`;
  - `cleanup` removes an orphaned anchor.

## Review focus

Things the builder should check deliberately:

1. **otter-export and host integration** inside a shared container on a host
   whose home isn't `/home/<user>` (ostree): anything that wrote to `$HOME`
   expecting the host path must still reach the host.
2. **Init-system containers** in hold mode: otter-init must stop before
   anything that starts systemd.
3. **Copying into `/usr/lib/otter/`** on images that lack it, per engine: `cp`
   directory semantics differ (copy into vs copy as).
4. **Rootful anchors**: a rootful engine follows a link inside the user's home;
   check SELinux labelling (`:z`) is never applied through the anchor to the
   real home.
5. **Concurrent otter calls** around a quick start: the op lock must cover
   `enter`, `start` and `remove`.

## Left to the builder

- Exact error and help wording.
- The `CreateRecord` field names and the JSON key names (snake_case, like
  `inspect --json` today).
- How the marker directory is staged for the copy (temp dir or tar stream).

## Calls made in this design (not from the user)

- Hooks as two markers (`pre-init-hooks`, `post-init-hooks`) instead of one
  `container.hooks`, since hooks can span lines.
- No `container.gpu-type`: the `otter.gpu` label already records it and it can't
  change without recreation.
- otter writes the markers (one copy after create); otter-init reads hooks and
  packages from them and loses those arguments.
- `container.oci-image` stores the resolved reference, not a digest.
- Anchor path `containers/<engine>-<name>` (with the rootful prefix), not
  `containers/<name>`.
- Homes are always at `/home/<user>`; otter-init links the host home path on
  hosts where it differs.
- Quick start: the `hold/` mount at `/usr/lib/otter/hold` and the
  `--hold-key` argument.
- `pin --list` (`-l`) rather than `pin ls`.
- Short flags `-w`, `-cs`, `-pl`; `--swap` is on top of `--memory`.
- `inspect` gains the **Created with** section.
- A missing marker is an error, never a default.
