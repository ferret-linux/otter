# Home Mapping Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** On rootless docker and rootless nerdctl, let the container user write its home without otter taking your files. Offer four choices, `auto`, `acl`, `fuse` and `chown`, with a fallback chain that never fails a start.

**Architecture:**
- create records the choice in a marker file, only on the two modes without keep-id.
- On every boot, otter-init resolves the chain and calls a hidden `otter home-map` command (pure Go, already mounted into every container) to set ACLs or serve a go-fuse ownership-mapping layer, falling back to today's chown.
- Seeding stops changing the owner of anything it didn't create.

**Tech Stack:** Go (urfave/cli v3, `github.com/hanwen/go-fuse/v2` v2.12.1, `golang.org/x/sys/unix`), POSIX sh (otter-init helpers), Python (otter-doctor), bash tests.

**Spec:** `docs/superpowers/specs/2026-12-08-otter-home-mapping-design.md`

## Global Constraints

- All six manager modes are supported: podman, docker and nerdctl, each rootful and rootless. podman and every rootful engine behave exactly as today.
- No backwards compatibility code (pre-v1).
- Never a recursive change of owner, except the `chown` mode itself. Never ACLs or chown on a shared home.
- A start never fails because of the mapping. Every fallback is recorded (`container.home-mapped`, `container.home-fallback`) and reported by doctor.
- Go tests are overlay probes in `tests/golang/check.sh`; no in-tree `*_test.go`.
- New flags, rows and packages go in length order in `.help`, `.md` tables and Containerfiles.
- Real-engine runs:
  - use `XDG_CONFIG_HOME=$SCRATCH/config`, with `[settings]` and `scripts-dir = "$SCRATCH/scripts"`;
  - test containers are named `otter-hm-*`;
  - never touch `my-ubuntu`;
  - run `make build` before them.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Never push.

## Review Focus

1. **`otter upgrade` on a FUSE-mapped container** re-runs otter-init in the running container. It must not mount a second layer over the live one or redo ACL passes. The test is in Task 5 (`map_home` with `upgrade=1` does nothing).
2. **A home re-pointed between boots in `acl` mode** gets its own recursive pass; the old one is left as it is. The test is in Task 5 (`container.home-acl` holding another path triggers `--recursive`).
3. **Symlinks in a home pointing outside it** (`~/etc -> /etc`): the recursive ACL pass and `--rm-home` never follow them. Tests are in Task 3 (the link's target keeps its ACL) and Task 7 (cleanup uses `find -xdev ... -delete`, which never follows links).
4. **Files in a home owned by an ID otter can't change** (e.g. 65534): the ACL pass skips them and counts them, and never aborts. FUSE passes other IDs through. Tests are in Task 3 (EPERM is skipped and counted) and Task 4 (`toView` and `toDisk` pass other IDs through).
5. **FUSE with `--initsystem`**: the layer started before otter-init execs the init system must keep serving afterwards. The test is in Task 10 (real engine, `--initsystem`, `fuse`).

---

### Task 1: The choice as a recorded option

**Files:**
- Modify:
  - `pkg/containermanager/markers.go`
  - `pkg/commands/record.go`
  - `pkg/commands/inspect.go`
  - `pkg/backupfmt/format.go`
  - `pkg/backupfmt/strictjson.go`
  - `pkg/commands/backup.go`
  - `pkg/commands/restore.go`
- Test: `tests/golang/check.sh` (probes), `tests/e2e/backup/check.sh`

**Interfaces:**
- Produces, in `containermanager`:
  - constants `MarkerHomeMapping = "container.home-mapping"`, `MarkerHomeMapped = "container.home-mapped"`, `MarkerHomeFallback = "container.home-fallback"`, `MarkerHomeLayer = "container.home-layer"`, `MarkerHomeACL = "container.home-acl"`;
  - constants `HomeMappingAuto = "auto"`, `HomeMappingACL = "acl"`, `HomeMappingFUSE = "fuse"`, `HomeMappingChown = "chown"`;
  - `func ValidHomeMapping(v string) error` (accepts the four; the error names them);
  - field `Markers.HomeMapping string`.
  - `Files()` omits the file when `HomeMapping` is empty; `ParseMarkers` treats it as optional (absent → `""`).
- Produces: `CreateRecord.HomeMapping string \`json:"home_mapping"\`` (empty: the engine maps users itself).
- Produces: `backupfmt.Source.HomeMapping string \`json:"home_mapping"\``, a required key whose value is `""` or one of the four.

- [ ] **Step 1: Write failing probes.**
  - `TestHomeMappingMarkerProbe`:
    - `Markers{HomeMapping:"fuse"}.Files()` has `container.home-mapping` = `"fuse\n"`;
    - `Markers{}.Files()` has no such key;
    - `ParseMarkers` of the seven old files alone gives `HomeMapping == ""`;
    - `ValidHomeMapping("acl") == nil`;
    - `ValidHomeMapping("bindfs")` errors, mentioning `auto, acl, fuse, chown`.
  - Extend `TestReadCreateRecordProbe` so a marker set with `container.home-mapping` = `acl` yields `record.HomeMapping == "acl"`, and JSON contains `"home_mapping": "acl"`.
  - Add a strictjson case: a `Source` without `home_mapping` is rejected, and `home_mapping: "bindfs"` is rejected.
- [ ] **Step 2: Run `bash tests/golang/check.sh`.** Expected: the new probes fail (undefined names).
- [ ] **Step 3: Implement the constants, the field, `Files`/`ParseMarkers`, `CreateRecord.HomeMapping`, `Source.HomeMapping`, its validation, and the plumbing.**
  - backup fills the field from the record; restore passes it to `CreateOptions.HomeMapping` (Task 2 adds that field; add the field there now).
  - inspect "Created with" shows `Home Mapping` when it isn't empty.
  - inspect also shows `Home Mapping In Use` from `container.home-mapped`, with the reason from `container.home-fallback` in parentheses when present. JSON carries these as top-level `home_mapping_in_use` and `home_mapping_fallback`, outside `options`, since they are state rather than options.
- [ ] **Step 4: Backup e2e.** The fixture adds `HomeMapping: "fuse"`. The round-trip check expects it back.
- [ ] **Step 5:** `bash tests/golang/check.sh && bash tests/e2e/backup/check.sh` pass. Commit `feat(otter): record the home mapping choice`.

### Task 2: Choosing it: flag, setting, manifest, engine detection

**Files:**
- Modify:
  - `pkg/config/types.go`
  - `pkg/config/defaults.go`
  - `pkg/commands/settings_tui.go`
  - `internal/cli/create.go`
  - `internal/cli/show-file/otter_create.help`
  - `pkg/commands/create.go`
  - `pkg/manifest/types.go`
  - `pkg/manifest/resolve.go`
  - `pkg/commands/assemble.go`
  - `pkg/containermanager/interface.go`
  - `pkg/containermanager/providers/docker.go`, `nerdctl.go`, `podman.go`
- Test: `tests/golang/check.sh`, `tests/e2e/cli/check.sh`

**Interfaces:**
- Consumes: Task 1's constants, `ValidHomeMapping` and `Markers.HomeMapping`.
- Produces: `SettingsConfig.HomeMapping string \`toml:"home-mapping"\``, and `Values.DefaultHomeMapping string`, defaulting to `"auto"` when empty.
- Produces: `CreateOptions.HomeMapping string`.
- Produces: the interface method `NeedsHomeMapping(ctx context.Context) (bool, error)`:
  - podman: `false, nil`;
  - nerdctl: `!root`;
  - docker: `!root` and the daemon's `docker info --format '{{range .SecurityOptions}}{{println .}}{{end}}'` has a line `name=rootless`.
- Produces: the flag `--home-mapping`, alias `hm`, usage `How the home is shared on rootless docker/nerdctl: auto, acl, fuse or chown`, default from the setting. Manifest key `home-mapping` sits beside `home`.

- [ ] **Step 1: Failing probes.**
  - `TestNeedsHomeMappingProbe`, with stub engine binaries as in `TestCreateCommandHomeAnchorProbe`:
    - podman → false;
    - nerdctl rootless → true, rootful → false;
    - docker rootless stub (`info` prints `name=seccomp,profile=builtin\nname=rootless`) → true;
    - docker stub without it → false;
    - docker stub whose `info` exits 1 → error.
  - `TestCreateHomeMappingMarkerProbe`, with a fake manager:
    - create with `HomeMapping:"acl"` on a manager whose `NeedsHomeMapping` is true writes `container.home-mapping` = `acl`;
    - with it false, no such file;
    - `HomeMapping:"bogus"` → create fails before any engine call, with ValidHomeMapping's error.
  - A setting probe: empty `home-mapping` gives `DefaultHomeMapping == "auto"`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Create validates, then writes the marker through `recordCreateOptions` when `NeedsHomeMapping` is true.
  - When it is false and the flag was explicitly set, create prints `--home-mapping has no effect with <engine>: it maps the container user to you itself`.
  - A clone takes its source's `HomeMapping` from the source's markers unless the flag is set.
  - assemble passes the manifest value or the setting.
  - The settings TUI row goes after `userns-nolimit`, `kind: settingsKindText`, `options: []string{"auto","acl","fuse","chown"}`, description `How a home is shared on rootless docker/nerdctl: auto, acl (fast), fuse (exact ownership) or chown.`
  - The help row and the `11.create.md` table row go in length order.
- [ ] **Step 4: e2e cli.** `create --home-mapping bogus` exits 1 with `auto, acl, fuse, chown`. The fake podman create succeeds with `--home-mapping acl`, prints the "no effect" note, and writes no `container.home-mapping` in the captured marker tar.
- [ ] **Step 5:** `bash tests/golang/check.sh && bash tests/e2e/cli/check.sh` pass. Commit `feat(otter): choose the home mapping on create`.

### Task 3: ACL writer

**Files:**
- Create:
  - `pkg/homemap/acl.go`
  - `internal/cli/homemap.go` (the hidden command; registered in `subcommands` with `Hidden: true` and no engine options)
- Modify: `go.mod`/`go.sum` if `golang.org/x/sys` isn't already direct
- Test: `tests/golang/check.sh`

**Interfaces:**
- Produces: `homemap.GrantACL(dir string, uid, gid uint32, recursive bool) (skipped int, err error)` and `var homemap.ErrUnsupported = errors.New("the filesystem has no POSIX ACLs")`. `EOPNOTSUPP` on `dir` itself returns `ErrUnsupported`.
- Entries:
  - on `dir`: access and default `user:<uid>:rwx`, `group:<gid>:rwx`, default `user:0:rwx`, `group:0:rwx`, default `mask::rwx`;
  - access mask `rwx`.
- With `recursive`, everything below `dir`:
  - access `user:<uid>`/`group:<gid>` get `rw` plus `x` on directories and on files already executable;
  - directories also get the default entries;
  - symlinks are skipped (`Lstat`), never followed;
  - entries that fail with EPERM or EACCES are counted in `skipped` and the walk goes on;
  - existing ACL entries are kept, and ours are added or replaced.
- Produces the CLI `otter home-map acl --uid N --gid N [--recursive] DIR`: exit 0; exit 3 with `unsupported` on `ErrUnsupported`; prints `skipped N` when N > 0.
- Encoding: the `system.posix_acl_access` / `system.posix_acl_default` xattr is version 2, as a 4-byte header plus 8-byte entries `(tag uint16, perm uint16, id uint32)`, sorted by tag then ID: `USER_OBJ=1, USER=2, GROUP_OBJ=4, GROUP=8, MASK=0x10, OTHER=0x20`, with the undefined ID `0xffffffff` for the `*_OBJ`, `MASK` and `OTHER` entries.

- [ ] **Step 1: Failing probe `TestGrantACLProbe`**, on a `t.TempDir()`, skipped when `getfacl` is missing.
  - `GrantACL(dir, 4242, 4343, false)`, then `getfacl -n dir` contains `user:4242:rwx`, `group:4343:rwx`, `default:user:0:rwx`, `default:mask::rwx`.
  - A file `dir/a/f` (0644) and a symlink `dir/l -> <outside>`, then `GrantACL(dir, 4242, 4343, true)`:
    - `getfacl -n dir/a/f` has `user:4242:rw-`;
    - `dir/a` has `default:user:4242:rwx`;
    - `<outside>` has no `4242`.
  - An existing `user:4444:r--` entry on `dir/a/f` survives.
  - Decoding what was written gives back the same entries.
- [ ] **Step 2:** Run. Expected: FAIL (package missing).
- [ ] **Step 3:** Implement with `unix.Getxattr`/`unix.Setxattr`/`unix.Lstat`. Map `unix.EOPNOTSUPP` (and `ENOTSUP`) on the root to `ErrUnsupported`.
- [ ] **Step 4:** Run. Expected: PASS. Also run the CLI by hand on a temp dir: exit 0, and `getfacl` shows the entries.
- [ ] **Step 5:** Commit `feat(otter): ACL home mapping writer`.

### Task 4: FUSE ownership-mapping layer

**Files:**
- Create: `pkg/homemap/fuse.go`
- Modify: `internal/cli/homemap.go` (the `serve` subcommand), `go.mod`, `go.sum` (`github.com/hanwen/go-fuse/v2 v2.12.1`)
- Test: `tests/golang/check.sh`

**Interfaces:**
- Produces:
  - `homemap.ToView(id, user uint32) uint32` and `homemap.ToDisk(id, user uint32) uint32`: 0 and `user` swap; every other ID is unchanged.
  - `homemap.Serve(ctx context.Context, raw, mountpoint string, uid, gid uint32) error`: mounts and blocks until unmounted or `ctx` is done.
- Behaviour:
  - a loopback over `raw`, built on go-fuse `fs.LoopbackNode`;
  - attributes leaving the layer (`Getattr`, `Lookup`, `Create`, `Mkdir`, `Mknod`, `Symlink`, `Setattr` results, readdirplus) pass through `ToView`;
  - IDs set from inside (`Setattr` with uid or gid) pass through `ToDisk`;
  - new nodes are created as the process (container root), so on disk they are root's, which is you on the host;
  - mount options: `AllowOther: true`, `DirectMount: true`, `FsName: "otter-home"`, `Name: "otter"`, `MaxWrite: 1<<20`, `AttrTimeout` and `EntryTimeout` of 1 s; `default_permissions` through `Options: []string{"default_permissions"}`.
- Produces the CLI `otter home-map serve --uid N --gid N RAW MOUNTPOINT`: foreground; returns non-zero if the mount fails; on SIGTERM unmounts and exits 0.

- [ ] **Step 1: Failing probe `TestHomeMapIDsProbe`.**
  - `ToView(0,1000)==1000`, `ToView(1000,1000)==0`, `ToView(65534,1000)==65534`.
  - `ToDisk` is the same swap.
  - A `Setattr` input with uid 1000 is stored as 0. Test this through the exported helper `homemap.DiskOwner(in *fuse.SetAttrIn, uid, gid uint32) (uid, gid uint32, setUID, setGID bool)`, also used by `Setattr`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. A real mount can't run in the probe (it needs container root), so the real-engine checks in Task 10 cover mounting.
- [ ] **Step 4:** Run the probe: PASS. Then run by hand on rootless nerdctl, as in the benchmark: `otter home-map serve --uid 1000 --gid 1000 /raw /m` inside an alpine container with `--privileged`. As container user 1000:
  - `ls -ln /m` shows 1000 for files the host user owns;
  - a file the user creates is owned by 1000 on the host (your UID).

  Record the commands and output in the ledger.
- [ ] **Step 5:** Commit `feat(otter): FUSE home mapping layer`.

### Task 5: otter-init resolves and applies the mapping; seeding stops taking over

**Files:**
- Create: `internal/insidecontainer/assets/initialization-scripts/helpers/home_mapping.sh`
- Modify: `internal/insidecontainer/assets/otter-init` (source the helper; call it after `link_host_home` and before the skel section; replace the XDG `chown -R`)
- Test: `tests/scripts/check.sh`

**Interfaces:**
- Consumes the Task 3 and 4 CLIs and the Task 1 marker names.
- Produces `map_home <marker_dir> <home> <uid> <gid> <upgrade>`:
  - with `upgrade` non-zero, it returns at once;
  - it reads `<marker_dir>/container.home-mapping` (absent → writes `container.home-mapped` = `none`, and no fallback file);
  - custom vs shared comes from `[ -s <marker_dir>/container.custom-home ]`;
  - it follows the spec's chain table;
  - otter is called through `${OTTER_BIN:-/usr/bin/otter}`.
- Per mode:
  - `acl`: `otter home-map acl --uid --gid [--recursive] <home>`. `--recursive` is used when `container.home-acl` doesn't hold the current custom home path; on success that file is set to the path.
  - `fuse`: `mount --bind <home> <marker_dir>/home-raw` (creating the folder); `setsid otter home-map serve ... <marker_dir>/home-raw <home> &`; wait up to 10 s for `<home>` to become a mountpoint of type `fuse` (`grep` in `/proc/self/mountinfo` through `${OTTER_MOUNTINFO:-/proc/self/mountinfo}`); on success write `container.home-layer` = `<home>`; on failure kill the daemon and `umount <marker_dir>/home-raw`.
  - `chown`: `chown -R <uid>:<gid> <home>`.
- It writes `container.home-mapped` with the mode used and `container.home-fallback` with a one-line reason. Reasons: `acl: the filesystem has no POSIX ACLs`, `fuse: <first line of the daemon's error>`, `chown: <error>`. The fallback file is removed when the first choice worked.
- Produces `chown_new_entries <dir> <before_list> <owner>`: changes the owner (non-recursively) of each entry of `<dir>` not listed in `<before_list>`, and of `.config/user-dirs.dirs` and `.config/user-dirs.locale` when they are new.
- The skel loop's two `chown` calls use the home folder's owner (`stat -c %u:%g "$container_user_home"`) instead of the user's IDs.

- [ ] **Step 1: Failing tests in `tests/scripts/check.sh`.** Stub `OTTER_BIN` as a script that logs its arguments and exits with the code from `$STUB_ACL`/`$STUB_SERVE`. Stub `mount`, `umount`, `chown`, `setsid` and `sleep` as shell functions or PATH stubs that log. Fake mountinfo through `OTTER_MOUNTINFO`. Cases:
  - **Chain table**, for every choice × custom/shared, with acl exiting 3, serve failing, or both. Check `container.home-mapped` and `container.home-fallback` contents:
    - auto custom, acl ok → `acl`, no fallback file;
    - auto custom, acl 3 → fuse → `fuse`, fallback `acl: the filesystem has no POSIX ACLs`;
    - auto custom, both fail → `chown`;
    - shared, fuse fails → `none`, with a fallback reason;
    - `chown` choice, custom → `chown`, no otter call;
    - `acl` choice, shared → fuse is tried, and acl never;
    - no marker → `none` and no otter call.
  - **Upgrade:** `upgrade=1` → no calls, markers untouched.
  - **Re-pointed home:** `container.home-acl` = `/old` with a custom home of `/new` → `--recursive` is passed, and the file becomes `/new`. A second run with `/new` passes no `--recursive`.
  - **Seeding:** a home containing `keep` owned by the test user and new `Documents` and `.config/user-dirs.dirs` → `chown_new_entries` changes the owner of only the new ones (check the chown log), never `keep` or the home itself.
  - **No takeover left:** a source check that `otter-init` has no `chown -R` other than inside `home_mapping.sh`'s chown mode.
- [ ] **Step 2:** `bash tests/scripts/check.sh`. Expected: FAIL.
- [ ] **Step 3:** Implement the helper and wire it into otter-init:
  - `map_home /usr/lib/otter "${container_user_home}" "${container_user_uid}" "${container_user_gid}" "${upgrade:-0}"`;
  - the XDG block snapshots `ls -A` before `xdg-user-dirs-update` and calls `chown_new_entries` with the home folder's owner.
  - shellcheck clean.
- [ ] **Step 4:** `bash tests/scripts/check.sh && make tests` pass.
- [ ] **Step 5:** Commit `fix(otter): otter-init maps the home instead of taking it over`.

### Task 6: doctor and enter report the mapping

**Files:**
- Modify:
  - `internal/insidecontainer/assets/otter-doctor` (check 12 becomes mode-aware; add a `home-mapping` check)
  - `pkg/containermanager/interface.go`
  - `pkg/containermanager/providers/engine.go`
  - `pkg/commands/enter.go`
- Test: `tests/python/check.py`, `tests/golang/check.sh`

**Interfaces:**
- Produces the interface method `CheckHomeLayer(ctx context.Context, containerName string) error`, implemented once on `engine`:
  - `exec <name> sh -c 'p=$(cat /usr/lib/otter/container.home-layer 2>/dev/null) || exit 0; [ -z "$p" ] || stat "$p" >/dev/null 2>&1 || exit 3'`;
  - exit 3 → `errors.New("the home layer stopped; restart the container")`;
  - any other exec failure → nil (enter goes on; doctor reports).
- enter calls it after `awaitSetup` and fails with `cannot enter '<name>': <err>`.
- doctor:
  - `home-mapping`: ok `in use: <mode>` when it matches the choice (or the choice is absent);
  - warn `chose <choice>, using <mode>: <reason>` with the fix:
    - acl → `use a filesystem with POSIX ACLs (ZFS: zfs set acltype=posixacl)`;
    - fuse → `allow /dev/fuse (drop --unshare-devsys)`;
  - a chosen `chown` → ok `this home belongs to host UID <n>; otter remove --rm-home can still delete it`;
  - fail when `container.home-layer` is set and `stat` fails: `the home layer stopped; restart the container`;
  - check 12 accepts owner 0 when the mode in use is `acl`.

- [ ] **Step 1: Failing tests.**
  - Python `check_doctor_home_mapping`: with markers `home-mapping=acl`, `home-mapped=fuse` and `home-fallback=acl: the filesystem has no POSIX ACLs`, the `home-mapping` line is `[WARN]` and contains `zfs set acltype=posixacl`.
  - With `home-layer` pointing at a missing path → `[FAIL]` and `restart the container`.
  - `doctor_with_marker` grows optional extra markers.
  - Go `TestCheckHomeLayerProbe`, with a stub engine: exec exiting 3 → that error; exit 0 → nil; exit 125 → nil.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Doctor reads markers from `/usr/lib/otter` through the same path override the tests already use.
- [ ] **Step 4:** `python3 tests/python/check.py && bash tests/golang/check.sh` pass.
- [ ] **Step 5:** Commit `feat(otter): doctor and enter report the home mapping`.

### Task 7: `--rm-home` deletes through the engine on these modes

**Files:**
- Modify:
  - `pkg/containermanager/types.go` (`RmOptions.HomeCleanupImage string`)
  - `pkg/containermanager/providers/engine.go` (`Remove`)
  - `pkg/commands/remove.go`
- Test: `tests/golang/check.sh`

**Interfaces:**
- Consumes `NeedsHomeMapping` (Task 2).
- remove sets `HomeCleanupImage` to `ContainerImageID` (read before the engine `rm`) when `RemoveHome` is allowed and `NeedsHomeMapping` is true.
- `engine.Remove`, when `HomeCleanupImage != ""` and `RemoveHome`, runs this after `rm` and before `os.RemoveAll`:
  - `run --rm --net none --user 0:0 --entrypoint /bin/sh -v <home>:/otter-home <image> -c 'find /otter-home -xdev -mindepth 1 -delete'`;
  - if that fails, it still tries `os.RemoveAll` and returns the joined error.

- [ ] **Step 1: Failing probe `TestRemoveHomeThroughEngineProbe`**, with a stub nerdctl logging its arguments:
  - with `HomeCleanupImage: "sha256:abc"`, the log has `rm` then `run --rm --net none --user 0:0 --entrypoint /bin/sh -v <home>:/otter-home sha256:abc -c find /otter-home -xdev -mindepth 1 -delete`;
  - the home folder is gone afterwards;
  - without it, there is no `run`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run: PASS. `bash tests/e2e/cli/check.sh` still passes.
- [ ] **Step 5:** Commit `fix(otter): --rm-home deletes sub-UID files through the engine`.

### Task 8: `acl` and `fuse3` in every image and setup script

**Files:**
- Modify: every `images/*.Containerfile`, and every `setup_*.sh` base dependency list (`setup_apk.sh`, `setup_apt.sh`, `setup_dnf.sh`, `setup_emerge.sh`, `setup_guix.sh`, `setup_pacman.sh`, `setup_slackpkg.sh`, `setup_xbps.sh`, `setup_zypper.sh`, and `setup_brew.sh` if it has a list)
- Test: `tests/scripts/check.sh`

**Interfaces:** none. Package names come from the spec's table, each confirmed by a real search before it's added:
- `<engine> run --rm <distro base image> <search command>`, e.g. `apk search -qe acl fuse3`, `apt-cache show acl fuse3`, `dnf info acl fuse3`, `pacman -Si acl fuse3`, `xbps-query -R acl-progs fuse3`, `zypper info acl fuse3`;
- a name that doesn't exist gets the distro's real name, recorded as a ledger ruling.

- [ ] **Step 1: Failing check in `tests/scripts/check.sh`**: every Containerfile and every `setup_*.sh` with a dependency list names an ACL package and a FUSE package (the distro-specific names from the table).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Search each distro's repos (podman, rootless, `--rm`, no `my-ubuntu`), then add the names in length order.
- [ ] **Step 4:** `bash tests/scripts/check.sh && make tests` pass.
- [ ] **Step 5:** Commit `feat(images): acl and fuse3 in every base image and setup`.

### Task 9: Docs and full support for six modes

**Files:**
- Modify:
  - `pkg/commands/assets/docs/04.Concepts/13.Custom Home.md`
  - `04.Concepts/09.Rootful vs Rootless.md`
  - `04.Concepts/05.Compatibility.md`
  - `04.Concepts/04.Configuration.md`
  - `03.Commands/11.create.md`
  - `03.Commands/26.settings.md` (if it lists settings)
  - `03.Commands/13.remove.md`
  - `03.Commands/15.doctor.md`
  - `tests/e2e/ci/common.sh` (stop skipping rootless nerdctl)
  - `tests/scripts/check.sh` (any check pinning that skip)
- Test: markdownlint, `make tests`

- [ ] **Step 1:** Write the docs. Describe the four choices, the measured trade-offs, the fallback chain, what doctor reports, and `--rm-home` through the engine. Present all six modes as supported, describing only current behaviour.
- [ ] **Step 2:** In `common.sh`, remove the `nerdctl rootless is not supported` skip and update its script check.
- [ ] **Step 3:** `markdownlint-cli2 --config .markdownlint.yaml "pkg/commands/assets/docs/**/*.md"` gives 0 issues, and `make tests` passes.
- [ ] **Step 4:** Commit `docs(otter): home mapping, six supported manager modes`.

### Task 10: Real-engine verification

**Files:**
- Create: `tests/e2e/ci/home_mapping.sh <runtime> [rootless]`
- Test: run on rootless nerdctl (and podman, for no change)

Checks, on alpine, containers `otter-hm-*`, `--additional-flags "--net=host"` on nerdctl:

- [ ] **Step 1: Write the script.** For each choice and home, check a write by the container user (`touch ~/x`), the host owner of `x`, `container.home-mapped`, and that a host-owned `keep` still belongs to you:
  - **`auto`, custom:** mode `acl`; `x` is owned by the sub-UID; you can `rm` `x`.
  - **`auto`, shared:** uses a scratch `HOME` for otter, so the shared home is a scratch folder, never the real one. Mode `fuse`; `x` is owned by you.
  - **`fuse`, custom:** mode `fuse`; `x` is yours; `stat` inside shows the user.
  - **`chown`, custom:** mode `chown`; `keep` now belongs to the sub-UID, as chosen; `--rm-home` removes the home completely.
  - **`fuse` with `--unshare-devsys`:** mode `acl`; doctor `home-mapping` is `[WARN]` with `drop --unshare-devsys`.
  - **`fuse` with `--initsystem`:** after boot, `touch ~/y` works and `x` is still readable.
  - **`otter upgrade`** of the `fuse` container: still exactly one fuse mount on the home (`grep -c` in `/proc/self/mountinfo` = 1).
  - **`--rm-home`** on the `acl` custom home: the folder is gone.
  - **podman rootless:** no `container.home-mapping`; `container.home-mapped` = `none`; `x` is yours.
- [ ] **Step 2:** `make build`, set up the isolated config, run `OTTER_E2E_MUTATE=1 bash tests/e2e/ci/home_mapping.sh nerdctl rootless` and the same for podman. Then rerun `foundation.sh` and `alpine.sh` for podman and nerdctl (common.sh no longer skips nerdctl rootless). Expected: all ok, and nothing `otter-hm-*` or `otter-test-*` left; `my-ubuntu` still running.
- [ ] **Step 3:** Commit `test(otter): real-engine home mapping checks`.
