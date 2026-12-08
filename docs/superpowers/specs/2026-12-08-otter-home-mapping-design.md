# otter home mapping: home ownership on rootless docker and nerdctl

## Why

podman runs every container with keep-id: the container user is your host UID,
so what it writes is yours. Rootless docker and rootless nerdctl have no keep-id.
Inside their containers, **container root (UID 0) is you** on the host, and the
**container user (UID 1000) is a host sub-UID** (100999 here). The container user
can't write a folder you own, and what it writes belongs to the sub-UID.

otter-init covers this up with `chown -R` over the whole custom home after seeding
the XDG folders. That hands everything to the sub-UID, your own files and the
folder included, and you can no longer delete them normally. On podman and the
rootful engines the chown changes nothing, which is why nobody noticed.

All six manager modes are supported: podman, docker and nerdctl, each rootful and
rootless. This design makes homes right on the two modes without keep-id, with no
regression anywhere.

## Goals

- otter never takes ownership of anything already in a home, in any mode.
- On rootless docker and nerdctl the container user can write its home (custom
  and shared), and you keep control of your files.
- The user chooses the trade-off: exact ownership (`fuse`), native speed with a
  small gap (`acl`), or native speed with the container owning the home (`chown`).
- podman and every rootful engine behave exactly as today.

## Non-goals

- Changing how podman maps users.
- Root-owned or other users' files in a home: they pass through unchanged.

## Anti-goals

- Any recursive change of owner.
- Touching your real home's permissions. ACLs are never applied to a shared home.
- Failing a create or a start because a mapping mode is unavailable. A container
  user that can write its home today must still be able to.
- Silent fallbacks: every fallback is recorded and reported.

## Constraints

- 100% correct ownership at native speed is impossible on these two modes. Only an
  engine-level user namespace mapping (keep-id) gives it, and neither engine offers
  one (nerdctl's `--userns` accepts only `host`). Idmapped mounts need privilege in
  the host's initial user namespace, which rootless engines lack.
- Containers already run `--privileged`, and `/dev/fuse` is present (checked on
  rootless nerdctl, 2026-12-08). Container root can mount FUSE there.
- The `otter` binary is static (`CGO_ENABLED=0`), so pure-Go code in it runs in
  every guest distro. A container's `/usr/bin/otter` is the in-container command
  wrapper, so create provisions a copy of the binary into `scripts-dir` as
  `otter-home-map` and docker and nerdctl mount it at
  `/usr/libexec/otter-home-map` (found in real-engine testing).
- otter reads markers by copying all of `/usr/lib/otter` out of the container
  into memory, so nothing large may live there: not the binary, and not the raw
  home (found in real-engine testing, where it copied a whole home).
- No backwards compatibility (pre-v1).

## Approaches considered

| Approach | Ownership on host | Container user writes | Speed | Verdict |
|---|---|---|---|---|
| Keep-id in the engine | exact | yes | native | impossible here |
| Run the user as container root | exact | yes | native | rejected: sudo is meaningless and tools that refuse root break |
| ACLs | container-written files stay sub-UID owned, you keep access | yes | native | **option `acl`** |
| FUSE ownership mapping (go-fuse, tuned) | exact | yes | ~2–4× on file-heavy work | **option `fuse`** |
| Give the home to the container user (today's chown) | the sub-UID owns the home | yes | native | **option `chown`** |
| `bindfs` package | exact | yes | ~13× on writes | rejected: slower than go-fuse, not packaged everywhere (Alpine) |
| FUSE passthrough | exact | yes | native | needs root in the host's initial user namespace; used automatically if a kernel allows it |
| Custom runtime faking keep-id | exact | yes | native | rejected: a shifted copy of the whole image per container, and engine internals |

Measured on rootless nerdctl, btrfs, 2026-12-08, best of two runs:

| | direct | `bindfs` 1.14 | go-fuse 2.12, tuned |
|---|---|---|---|
| write 512 MB | 0.15 s | 2.3 s (~13–15×) | 0.66 s (~4×) |
| stat 2000 files | 10–20 ms | 4–5× | 30–40 ms (~2×) |
| create 2000 files | 80 ms | 1.7× | 320 ms (~4×) |
| read 512 MB | page cache | 3× | 0.12 s (~4 GB/s) |

"Tuned" is 1 MiB `MaxWrite` and 1 s attribute and entry timeouts. Reads stayed at
~4 GB/s rather than native, confirming passthrough is unavailable rootless. go-fuse
2.12 exposes no write-back cache option.

The ACL gap was also measured: in a folder created with an explicit mode 0755 the
inherited ACL mask drops to `r-x`, so your `rm -rf` fails there.

The user chose to offer all three: some prefer 100% correct, some prefer speed.

## Design

### 1. The choice

- `otter create --home-mapping auto|acl|fuse|chown`. The default comes from the new
  `home-mapping` setting in `otter.conf`, and the setting defaults to `auto`.
- Manifests take `home-mapping` the same way.
- create writes the choice to the marker `/usr/lib/otter/container.home-mapping`,
  **only on rootless docker and rootless nerdctl**. Absent marker = the engine maps
  users itself, nothing to do. The marker joins the create record: `inspect` shows
  it (Created with; `options.home_mapping`), backup and restore and clone carry it,
  and `otter modify` (project 3) can switch it.
- Engine detection on the Go side:
  - nerdctl: the existing rootless flag.
  - docker: the daemon is rootless when `docker info` lists `name=rootless` in its
    security options. A rootless otter talking to a rootful daemon (docker group)
    maps users like rootful and gets no marker.
- On every other mode, `--home-mapping` is accepted and recorded nowhere; create
  says it has no effect there.

### 2. Resolving the mode at boot, and the fallback chain

otter-init reads the marker on every boot, after `record_custom_home`. No marker
means the engine maps users itself: nothing to do (today's behaviour minus the
chown). Otherwise it tries modes in order until one works:

| Choice | Custom home | Shared home |
|---|---|---|
| `auto` | `acl` → `fuse` → `chown` | `fuse` → nothing |
| `acl` | `acl` → `fuse` → `chown` | `fuse` → nothing |
| `fuse` | `fuse` → `acl` → `chown` | `fuse` → nothing |
| `chown` | `chown` | `fuse` → nothing |

- The other mapping mode comes before `chown`, since both keep your files yours.
- `chown` is today's `chown -R` of the custom home to the container user. As a
  choice it is native speed with the container owning its home: for a home you
  treat as the container's own. As a fallback it is the last resort, so nothing
  that works today stops working.
- doctor shows a chosen `chown` plainly ("this home belongs to host UID <n>;
  `otter remove --rm-home` can still delete it"), not as a fallback warning.
- A shared home is your real home: ACLs and chown never touch it, whatever the
  choice. With `acl` chosen, a shared home still gets FUSE, because ACLs can't serve
  it. If FUSE fails it stays as today: on these modes the container user can't
  write it.
- When something can fail:
  - ACL: the filesystem has no POSIX ACLs (ZFS with `acltype=off`, NFS, SMB/CIFS,
    sshfs and other FUSE filesystems).
  - FUSE: no `/dev/fuse` (no FUSE module on the host, or the device masked), or a
    host that blocks FUSE mounts. `--unshare-devsys` does not remove it: the
    containers are privileged, so the engine still creates every host device.
  - chown: filesystems that store no owners (FAT/exFAT) or NFS that refuses it.
    These fail today too.
  Never a missing package: otter does both ACLs and FUSE itself (sections 3 and 4).
- A start never fails because of the mapping.
- Each boot writes the mode actually used to `container.home-mapped` (`acl`,
  `fuse`, `chown` or `none`), and on a fallback writes why to
  `container.home-fallback`.
  - `inspect` shows the mode in use next to the chosen one.
  - doctor warns on every fallback, naming the cause and the fix (e.g. "ZFS
    acltype=off; using FUSE. For native speed: `zfs set acltype=posixacl`"), and
    for `chown`: "this home now belongs to host UID <n>; `otter remove --rm-home`
    can still delete it".

### 3. ACL mode

- otter sets ACLs itself, through a hidden internal command in the `otter` binary
  writing `system.posix_acl_access` and `system.posix_acl_default` with
  `setxattr`. It doesn't need `setfacl`; the `acl` package is there so users can
  run `getfacl`.
- On every boot, otter-init (container root, the folder's owner) sets on the home
  folder: access and default entries `u:<uid>:rwx` and `g:<gid>:rwx` for the
  container user, default entries `u:0:rwx` and `g:0:rwx` for you, and a default
  mask of `rwx`.
- The first time it meets a home folder, it applies the same recursively to the
  existing content: rwX for the container user, and default entries on folders.
  This adds permissions only; it never changes an owner, and `setfacl -Rb` undoes
  it. The marker `container.home-acl` holds the host path it was applied to, so a
  re-pointed home gets its own pass.
- If the filesystem has no ACLs (`EOPNOTSUPP`), the next mode in the chain is
  tried (section 2).
- The known 1% miss: in a folder a program creates with an explicit 0755, you can't
  delete files yourself. `otter remove --rm-home` still can (section 6).

### 4. FUSE mode

- A hidden internal command in the `otter` binary serves an ownership-mapping
  loopback filesystem, built on the pure-Go `github.com/hanwen/go-fuse/v2`
  (new dependency). It is not listed in help.
- Mapping: UID 0 ↔ the container user's UID, and GID 0 ↔ its GID. Files owned by
  container root (you, on the host) show as the user's; what the user creates,
  chowns or sets is stored as container root. Every other ID passes through.
- Mount: otter-init bind-mounts the engine's `/home/<user>` to
  `/var/lib/otter/home-raw` (not `/run` or `/tmp`, which an init system mounts
  over), then mounts the FUSE layer over `/home/<user>` with
  `allow_other` and `default_permissions`, `MaxWrite` 1 MiB and 1 s attribute and
  entry timeouts (the measured tuning), as a daemon that outlives otter-init's
  exec of an init system. It runs before any setup that touches the home, so
  seeding goes through the layer. `container.ready` comes only after the mount is
  up.
- The engine mounts the home shared, so `home-raw`, a bind of it, is its peer: the
  layer makes `home-raw` private before mounting, or the layer would appear on
  `home-raw` too and serve itself (a deadlock found in real-engine testing).
- If the mount fails (for example no `/dev/fuse`), the next mode in
  the chain is tried (section 2).
- If the daemon dies later, the home reads "Transport endpoint is not connected".
  `otter enter` checks the layer and fails with "the home layer stopped; restart the
  container", and doctor reports it.
- go-fuse's loopback files offer passthrough; when a kernel grants it, reads and
  writes go native with no change in otter.
- Hold mode (the nerdctl quick start) mounts nothing.

### 5. Seeding without takeover, every mode

- The `chown -R` of the home goes.
- otter-init gives each entry it creates (skel files, the new XDG folders,
  `user-dirs.dirs` and `user-dirs.locale`) the owner of the home folder. Existing
  entries are never touched.
- On podman and rootful engines the home folder's owner is the user, so nothing
  changes. In FUSE mode the folder shows as the user's. In ACL mode the folder is
  yours, and the ACLs give the container user access.

### 6. Removing a home

On rootless docker and nerdctl, `otter remove --rm-home` deletes the custom home's
content through the engine's user namespace: a throwaway container from the
container's own image, no network, container root, the home mounted. It deletes
only after the existing marker checks pass, never follows a link out of the home,
and then removes the empty folder on the host.

### 7. Packages

`acl` (setfacl/getfacl) and `fuse3` (fusermount3, `/etc/fuse.conf`) join the base
packages:

- every `images/*.Containerfile`, through `pkg-validator.sh` as today;
- every `setup_*.sh` base dependency list, so non-otter images get them too.

House rule: package lists are in length order. Expected names, each confirmed
against its distro's repositories while building:

| Distros | ACL | FUSE |
|---|---|---|
| alpine, wolfi | `acl` | `fuse3` |
| chimera | `acl` | `fuse` (FUSE 3; chimera has no `fuse3`) |
| debian, ubuntu, kali, devuan (and brew's base) | `acl` | `fuse3` |
| fedora, rhel, rhel-family, amazon | `acl` | `fuse3` |
| archlinux, artix, blackarch, steam | `acl` | `fuse3` |
| opensuse | `acl` | `fuse3` |
| void | `acl-progs` | `fuse3` |
| gentoo | `sys-apps/acl` | `sys-fs/fuse` |
| slackware | `acl` | `fuse3` |
| guix | `acl` | `fuse` |

FUSE mode mounts directly as container root and doesn't need `fusermount3`; the
package is there for a clean unmount and for user tools.

### 8. doctor and docs

- doctor: the chosen mode and the mode in use, the FUSE layer's health, and every
  fallback with its cause and fix.
- Docs:
  - `Custom Home` and `Rootful vs Rootless` explain the four choices and the
    trade-offs, with the measured numbers;
  - `create` gets `--home-mapping`;
  - `Configuration` gets the setting;
  - `Compatibility` lists all six modes as supported;
  - the "rootless nerdctl is not supported" text goes, and `tests/e2e/ci/common.sh`
    stops skipping that mode.

## Tests

- Go probes:
  - option and setting resolution and validation;
  - the marker written only on the two modes, including docker daemon detection;
  - record, inspect and backup round-trip;
  - the FUSE mapper's ownership translation (Getattr, Create, Mkdir, Chown, Setattr)
    against a fake backing directory;
  - the `--rm-home` path through the engine.
- Script tests:
  - the seeding helper: only new entries chowned, existing ones untouched;
  - the fallback chain for every choice, custom and shared, with each mode made to
    fail, including `chown` as the last resort and `container.home-mapped` and
    `container.home-fallback` contents.
- Go probes for the ACL writer: the xattr encoding matches `getfacl` output, and
  `EOPNOTSUPP` is reported as unsupported.
- Real engine, rootless nerdctl, with `auto`, `acl`, `fuse` and `chown`, custom and
  shared home:
  - the container user writes its home;
  - host ownership is as each mode promises;
  - your own files keep their owner;
  - `--rm-home` removes everything, including after a `chown` fallback;
  - FUSE made unavailable (`/dev/fuse` masked) falls back to `acl` and doctor says
    so;
  - the podman flow is unchanged.
- Rootless docker is not available on this machine (the docker daemon is rootful).
  Setting one up changes the system, so it waits for the user's go-ahead.

## Left to the builder

- The hidden command's name, and go-fuse options beyond those named, picked by
  measurement against the numbers above.
- How otter-init starts and supervises the daemon in initless and init-system
  containers, within section 4's guarantees.
