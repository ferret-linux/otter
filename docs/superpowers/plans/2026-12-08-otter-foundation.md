# otter foundation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use
> superpowers:subagent-driven-development (recommended) or
> superpowers:executing-plans to implement this plan task-by-task. Steps use
> checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every `otter create` option can be read back from the container, every
home is mounted through a per-container anchor link, and marker files can be read
and written on every engine in every state.

**Architecture:** Seven new marker files in `/usr/lib/otter/` are written by otter
after the engine create (one tar stream through `cp -`), and read back the same
way. `ReadCreateRecord` merges markers, labels, engine inspect values, the home
anchor and the desktop entry into one `CreateRecord`. Homes mount
`~/.local/share/otter/containers/<key>` at `/home/<user>`. On rootless nerdctl, a
stopped container is quick-started in a hold mode of otter-init for the copy.

**Tech Stack:** Go (otter CLI, `pkg/containermanager`, `pkg/commands`), POSIX sh
(otter-init and its helpers), bash test harnesses.

**Spec:** `docs/superpowers/specs/2026-12-08-otter-foundation-design.md`

## Global Constraints

- **No backwards compatibility:** no fallbacks, legacy readers, migrations, or
  errors or docs about old containers or records.
- Engines: podman, docker and nerdctl, rootless and rootful.
- Flags and rows go in length order in `.help` files, `.md` tables and
  Containerfiles.
- Go tests are overlay probes in `otter/tests/golang/check.sh` (heredoc test file
  plus `-overlay` JSON, as the existing probes do). Never add an in-tree
  `*_test.go`.
- **Never touch the container `my-ubuntu`** (no enter, start, stop, doctor,
  modify). It mounts `~/.local/share/otter/otter-init` and
  `initialization-scripts/`, so **no command of the new build may run against the
  real scripts dir**. Every real-engine run sets
  `XDG_CONFIG_HOME=$SCRATCH/config` with `$SCRATCH/config/otter/otter.conf`
  containing `scripts-dir = "$SCRATCH/scripts"` (absolute path). Never run
  `otter upgrade`, and never run `otter cleanup` without `--no-apply`, against
  the real config.
- Real-engine containers are named `otter-test-*` or `otter-fdn-*` and removed
  afterwards.
- Commit messages end with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Work on `stable`;
  never push.
- Markdown passes `markdownlint-cli2 --config otter/.markdownlint.yaml`.
- Paths below are relative to `otter/` unless they start with `docs/`.

## Spec deviations (rulings)

- `ReadCreateRecord` and `CreateRecord` live in `pkg/commands/record.go`, not
  `pkg/containermanager`: the desktop-entry lookup (`desktopEntryExists`) is in
  `pkg/commands`, and importing it from `containermanager` would be a cycle.
- `oplock.Hold` becomes re-entrant within one process, so a quick start inside a
  command that already holds the container's lock (remove, restart) does not
  deadlock on its own `flock`.

## Review Focus

1. **A shared-home container on a host whose home isn't `/home/<user>`**
   (ostree `/var/home/you`): `otter export` from inside must still write host
   launchers to the real host home, and `enter` from `/var/home/you/proj` must
   land in `/home/<user>/proj`. Pinned in Task 5 (workdir probe with
   `/var/home/u`) and Task 4 (host-home link test).
2. **A broken container quick-started on rootless nerdctl** must still be
   reported as broken afterwards (exit code `70` kept). Pinned in Task 6.
3. **Volumes, flags and hooks with awkward characters** (`:` and spaces in a
   volume, a flag with `=` and spaces, a hook with quotes and newlines,
   non-ASCII package names) must round-trip exactly. Pinned in Task 1.
4. **`remove` of a shared-home container** must delete only the anchor link,
   never the user's real home, even with `--rm-home`. Pinned in Task 2 and Task 9.
5. **A failed marker write after the engine create** must not leave a
   half-recorded container behind: create removes it and reports the error.
   Pinned in Task 7 (fake podman `cp` failure).

---

### Task 1: Marker codec

**Files:**

- Create: `pkg/containermanager/markers.go`
- Test: `tests/golang/check.sh` (new probe `TestMarkerCodecProbe` in
  `pkg/containermanager`)

**Interfaces:**

- Produces:

```go
const MarkerDir = "/usr/lib/otter"
const (
    MarkerPlatform        = "container.platform"
    MarkerVolumes         = "container.volumes"
    MarkerOCIImage        = "container.oci-image"
    MarkerExtraPackages   = "container.extra-packages"
    MarkerPreInitHooks    = "container.pre-init-hooks"
    MarkerPostInitHooks   = "container.post-init-hooks"
    MarkerAdditionalFlags = "container.additional-flags"
)
type Markers struct {
    Platform        string
    Volumes         []string
    OCIImage        string
    ExtraPackages   []string
    PreInitHooks    string
    PostInitHooks   string
    AdditionalFlags []string
}
func (m Markers) Files() (map[string][]byte, error)
func ParseMarkers(files map[string][]byte) (Markers, error)
func WriteMarkerTar(w io.Writer, files map[string][]byte) error
func ReadMarkerTar(r io.Reader) (map[string][]byte, error)
```

Encoding: single-value markers are the value plus `\n` (empty value: empty
file). List markers are one item per line, each line `\n`-terminated (empty
list: empty file). Hooks are byte for byte, no added newline. `Files` returns an
error when a list item is empty or contains `\n`, or a single value contains
`\n`. `ParseMarkers` returns an error naming the first missing marker, in the
order of the constants. Tar entries are `otter/<name>`, mode `0644`, uid/gid 0.
`ReadMarkerTar` keeps only regular files directly under the top directory (it
skips `scripts/` and `hold/`, and anything nested).

- [ ] **Step 1: Write the failing probe** `TestMarkerCodecProbe`, asserting:
  - Round trip through `Files` → `WriteMarkerTar` → `ReadMarkerTar` →
    `ParseMarkers` returns an equal `Markers` for:
    - `Volumes: {"/data/my dir:/mnt/x:ro", "vol:/v"}`;
    - `AdditionalFlags: {"--env=A=b c", "--label", "x=y"}`;
    - `PreInitHooks: "echo 'a b'\nprintf \"%s\" x"`;
    - `ExtraPackages: {"git", "vim-enhanced", "ñandú"}`;
    - `Platform: "linux/arm64"`;
    - `OCIImage: "ghcr.io/reynard-linux/ubuntu-otr:lts"`.
  - An all-empty `Markers` round-trips; each of its seven files is zero bytes.
  - `Files()` errors for `Volumes: {"a\nb"}` and for `ExtraPackages: {""}`.
  - `ParseMarkers` with `container.volumes` missing errors with a message
    containing `container.volumes`.
  - A tar holding `otter/scripts/otter-init`, `otter/hold/podman-x` and
    `otter/container.platform` reads back as only `container.platform`.
- [ ] **Step 2: Run it and watch it fail**
  Run: `bash tests/golang/check.sh 2>&1 | grep -E '^(ok|FAIL) '`
  Expected: `FAIL marker codec probe` (undefined: `Markers`).
- [ ] **Step 3: Implement** `pkg/containermanager/markers.go` with the interface
  above (`archive/tar`).
- [ ] **Step 4: Run the probe** (same command). Expected: `ok   marker codec probe`.
- [ ] **Step 5: Commit** `feat(otter): marker file codec for create options`.

### Task 2: Home anchor and hold paths

**Files:**

- Create: `pkg/containermanager/anchor.go`
- Test: `tests/golang/check.sh` (probe `TestHomeAnchorProbe`)

**Interfaces:**

- Produces:

```go
// ContainerKey is "<manager>-<name>", prefixed "rootful-" when rootful.
func ContainerKey(manager string, rootful bool, name string) string
func OtterDataDir(userHome string) string          // <home>/.local/share/otter
func HomeAnchorPath(userHome, key string) string   // <data>/containers/<key>
func HoldDir(userHome string) string               // <data>/hold
func EnsureHomeAnchor(anchor, target string) error
func ResolveHomeAnchor(anchor string) (string, error)
func RemoveHomeAnchor(anchor string) error
const HoldMountPath = "/usr/lib/otter/hold"
```

- `EnsureHomeAnchor`:
  - creates `containers/` (0755) if needed;
  - replaces an existing **symlink** at `anchor`;
  - refuses (returns an error) when `anchor` exists and is not a symlink;
  - `target` must be absolute and an existing directory.
- `ResolveHomeAnchor` returns `filepath.EvalSymlinks(anchor)`. When the link is
  missing or dangling, it returns an error of the form
  `home anchor <path> is missing or points nowhere`.
- `RemoveHomeAnchor` checks the path is a symlink with `Lstat`, then
  `os.Remove`s it. A missing anchor is not an error; a non-symlink is an error.

- [ ] **Step 1: Write the failing probe** `TestHomeAnchorProbe`, asserting:
  - `ContainerKey("podman", false, "dev") == "podman-dev"` and
    `ContainerKey("docker", true, "dev") == "rootful-docker-dev"`.
  - `HomeAnchorPath("/h", "podman-dev") == "/h/.local/share/otter/containers/podman-dev"`
    and `HoldDir("/h") == "/h/.local/share/otter/hold"`.
  - Ensure → resolve gives the target. Re-ensure to a second dir → resolve gives
    the second dir.
  - Ensure over a regular file at the anchor path errors, and the file is
    untouched.
  - Resolve of a dangling link errors with a message containing `home anchor`.
  - For an anchor pointing at a directory containing `keep.txt` (it stands in for
    the real home), `RemoveHomeAnchor` deletes the link and `keep.txt` still
    exists.
  - Remove of a missing anchor returns nil; remove of a regular file errors.
- [ ] **Step 2: Run it and watch it fail.** Expected: `FAIL home anchor probe`.
- [ ] **Step 3: Implement** `anchor.go`.
- [ ] **Step 4: Run it.** Expected: `ok   home anchor probe`.
- [ ] **Step 5: Commit** `feat(otter): home anchor and hold path helpers`.

### Task 3: Re-entrant op lock, `Wait`, and the copying state

**Files:**

- Modify: `pkg/oplock/oplock.go`
- Modify: `pkg/containermanager/types.go` (add `StateCopying = "copying"` next
  to `StateRestarting`/`StateRemoving`); `pkg/commands/list.go:135` (add
  `StateCopying` to the yellow `◐` case)
- Test: `tests/golang/check.sh` (probe `TestOplockReentrantProbe` in
  `pkg/oplock`)

**Interfaces:**

- Produces: `oplock.Hold(containerID, op string) (func(), error)` keeps its
  signature but is re-entrant within the process. A process-local map
  (mutex-guarded) counts holders per ID; nested calls return a release that only
  decrements, and the outermost release unlocks.
  `oplock.Wait(containerID string) error` blocks until no other process holds
  the lock (`LOCK_SH`, then unlock), and returns at once if this process holds
  it.

- [ ] **Step 1: Write the failing probe.** With `XDG_RUNTIME_DIR` set to a temp dir:
  - `Hold("abc","removing")`, then a nested `Hold("abc","copying")`, completes
    within 1 s (no deadlock).
  - After the nested release, `Current("abc")` still reports held.
  - After the outer release, it reports not held.
  - `Wait("abc")` returns while this process holds it.
  - `Wait("free")` returns immediately.
- [ ] **Step 2: Run it and watch it fail.** Expected: the probe times out or fails
  on the nested hold.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run it.** Expected: `ok   oplock reentrant probe`.
- [ ] **Step 5: Commit** `feat(otter): re-entrant op lock and Wait`.

### Task 4: otter-init — hold mode, markers, host-home link

**Files:**

- Create: `internal/insidecontainer/assets/initialization-scripts/helpers/hold.sh`
- Create: `internal/insidecontainer/assets/initialization-scripts/helpers/markers.sh`
- Modify: `internal/insidecontainer/assets/initialization-scripts/helpers/parse_args.sh`
  (remove `--pre-init-hooks`, `--additional-packages`, the `--` hook; add
  `--hold-key`; update `show_help` and its doc comment)
- Modify: `internal/insidecontainer/assets/otter-init` (defaults, the
  hold check right after `parse_args`, the bootstrapped block, the host-home
  link)
- Test: `tests/scripts/check.sh`

**Interfaces:**

- Consumes: the marker names and encoding from Task 1, and `HoldMountPath` from
  Task 2.
- Produces:
  - `otter-init --hold-key <key>`, a required, non-empty value.
  - sh functions:
    - `hold_if_requested <dir> <key>`: if `<dir>/<key>` exists, it waits until
      SIGTERM and then exits with the integer in that file (0 if the file is
      empty).
    - `read_first_run_markers <dir>`: sets
      - `pre_init_hook` from `<dir>/container.pre-init-hooks`;
      - `init_hook` from `<dir>/container.post-init-hooks`;
      - `container_additional_packages` from the lines of
        `<dir>/container.extra-packages`, joined by single spaces.

      Missing files leave a variable empty.
    - `link_host_home <host_home> <home>`: when they differ and `<host_home>`
      doesn't exist, it creates the parent directories and a symlink
      `<host_home>` → `<home>`. When `<host_home>` already exists, it does
      nothing.

otter-init order:

1. `parse_args`.
2. `hold_if_requested /usr/lib/otter/hold "$hold_key"` (before the borked
   check and before anything else).
3. The existing borked check.
4. Only when `container.bootstrapped` is absent: `read_first_run_markers
   /usr/lib/otter`. This replaces the block that unset the variables.
5. `link_host_home "${OTTER_HOST_HOME}" "${container_user_home}"` on every boot,
   after the user is set up.

- [ ] **Step 1: Write the failing tests** in `tests/scripts/check.sh`, sourcing
  the helpers in a subshell with a temp dir:
  - **Hold mode:** with a hold file containing `70`, run `hold_if_requested`
    in the background. Send it `TERM` after 0.2 s: it exits with status 70.
    With no hold file, it returns 0 at once.
  - **Markers:** with marker files containing `git\nvim\n`, `echo pre`, and
    `echo 'post x'`, the variables are `git vim`, `echo pre` and
    `echo 'post x'`.
  - **Host-home link:** `link_host_home $tmp/var/home/u $tmp/home/u` makes
    `$tmp/var/home/u` a link to `$tmp/home/u`. A second call is a no-op. With
    equal paths, nothing is created.
  - **Arguments:** `otter-init --pre-init-hooks x` (via `parse_args` in a
    subshell) exits 1 with `Invalid flag`.
- [ ] **Step 2: Run them and watch them fail.**
  Run: `bash tests/scripts/check.sh 2>&1 | tail -20`. Expected: the new cases
  FAIL (functions not found).
- [ ] **Step 3: Implement** the helpers and the otter-init changes. otter-init
  sources `hold.sh` and `markers.sh` next to `parse_args.sh`.
- [ ] **Step 4: Run the tests** `bash tests/scripts/check.sh` and
  `bash tests/shellcheck/check.sh`. Expected: all ok.
- [ ] **Step 5: Commit**
  `feat(otter-init): hold mode, hooks and packages from markers, host-home link`.

### Task 5: Providers — anchor and hold mounts, init args

**Files:**

- Modify: `pkg/containermanager/providers/podman.go`, `docker.go`, `nerdctl.go`
  (`Create`, `makeCreateCommand`, `InspectContainer`)
- Modify: `pkg/containermanager/helpers.go` (`GetWorkDir` unchanged in signature;
  callers pass the resolved anchor target)
- Modify: `pkg/containermanager/providers/enter.go` and
  `providers/engine.go:519` (the `hostHome` passed to `GetWorkDir`)
- Modify: `tests/golang/check.sh`. Update the existing probes
  `TestProviderMarkerUsesTargetHome` and the host-fs workdir probe to the new
  mounts, and add `TestCreateCommandHomeAnchorProbe`.

**Interfaces:**

- Consumes: `ContainerKey`, `HomeAnchorPath`, `HoldDir`, `EnsureHomeAnchor`,
  `ResolveHomeAnchor` and `HoldMountPath` (Task 2); `--hold-key` (Task 4).
- Produces:
  - `InspectResult.ContainerCustomHomeSource` is the anchor's resolved target
    when it is not the user's real home, else `""`.
  - New field `InspectResult.HomeAnchor string`: the anchor path, read from the
    mount whose destination is `/home/<user>`.
  - `ContainerHome` is always `/home/<user>`.

In each provider's `Create`:

1. `EnsureCustomHome` as today (custom homes only).
2. `EnsureHomeAnchor(HomeAnchorPath(targetHome, ContainerKey(name(), root,
   containerName)), customHome or the real home)`.
3. `MkdirAll(HoldDir(targetHome))`.

`targetHome` is `opts.TargetUserHome`, else `LoadTargetUserEnvironment(ctx).Home`.

In `makeCreateCommand`:

- **Home:** one mount `<anchor>:/home/<user><BindPropagation>`. `HOME` and
  otter-init's `--home` are `/home/<user>`.
- **Hold:** a mount `<holdDir>:/usr/lib/otter/hold:ro`.
- **otter-init args:** add `--hold-key <key>`; remove `--pre-init-hooks`,
  `--additional-packages` and `-- <hook>`.
- **Removed:**
  - the `customHome == ""` host-home mount;
  - the `OTTER_CUSTOM_HOME` env;
  - the custom-home mount;
  - the `/var/home/<user>` mount.

`OTTER_HOST_HOME` stays.

- [ ] **Step 1: Write the failing probe** `TestCreateCommandHomeAnchorProbe`.
  For each of podman, docker and nerdctl, call `makeCreateCommand` with
  `TargetUserHome` set to a temp home, once shared and once with a custom home.
  Assert:
  - the args contain `--volume <temp>/.local/share/otter/containers/<key>:/home/<user>`
    (with the propagation suffix);
  - they contain `<temp>/.local/share/otter/hold:/usr/lib/otter/hold:ro`;
  - they contain `--hold-key <key>`;
  - they contain no `OTTER_CUSTOM_HOME`, no `--pre-init-hooks`, no `/var/home`;
  - `HOME=/home/<user>`.

  Extend the workdir probe: `GetWorkDir("/var/home/u", "/home/u", false, false)`
  from cwd `/var/home/u/proj` returns `/home/u/proj`.
- [ ] **Step 2: Run it and watch it fail.** Expected:
  `FAIL create command home anchor probe`.
- [ ] **Step 3: Implement** in all three providers. Inspect reads the anchor
  from `Mounts` and resolves it with `ResolveHomeAnchor`; a resolve error leaves
  `ContainerCustomHomeSource` empty (start and enter report it; see Task 9).
- [ ] **Step 4: Run** `bash tests/golang/check.sh`. Expected: every probe ok.
- [ ] **Step 5: Commit** `feat(otter): mount every home through its anchor link`.

### Task 6: Marker read/write, nerdctl quick start

**Files:**

- Modify: `pkg/containermanager/interface.go` (two methods)
- Modify: `pkg/containermanager/providers/engine.go` (generic implementation;
  `runOptions` gains `Stdin io.Reader` and `Stdout io.Writer`)
- Modify: `pkg/containermanager/providers/nerdctl.go` (overrides with the quick
  start)
- Modify: `pkg/commands` fakes or test managers that implement the interface
  (add the methods)
- Test: `tests/golang/check.sh` (probe `TestNerdctlQuickStartProbe` in
  `providers`, using a fake `nerdctl` script on `PATH`, as `TestPodmanStart`
  does)

**Interfaces:**

- Consumes: `ReadMarkerTar` and `WriteMarkerTar` (Task 1); `HoldDir` and
  `ContainerKey` (Task 2); `oplock.Hold` and `StateCopying` (Task 3).
- Produces:

```go
// ContainerManager
ReadMarkers(ctx context.Context, containerName string) (map[string][]byte, error)
WriteMarkers(ctx context.Context, containerName string, files map[string][]byte) error
```

- **Generic (engine):**
  - read: `cp -- <name>:/usr/lib/otter -`, with stdout into `ReadMarkerTar`;
  - write: `WriteMarkerTar` into the stdin of `cp -- - <name>:/usr/lib/`.
- **Nerdctl when `!n.root` and the state is created or exited,** wrap the
  generic call in `withQuickStart(ctx, name, fn)`:
  1. `oplock.Hold(id, StateCopying)`;
  2. write `HoldDir/<key>` containing the inspected `ContainerExitCode`;
  3. `nerdctl start <name>`;
  4. run `fn`;
  5. `nerdctl stop <name>`;
  6. remove the hold file;
  7. release the lock.

  Steps 5 to 7 always run, via `defer`. An error from `fn` wins over a stop
  error.

- [ ] **Step 1: Write the failing probe.** A fake `nerdctl` logs its argv and
  answers `inspect` with `{"State":{"Status":"exited","ExitCode":70}}`; `cp`
  reads or writes a tar.
  - Rootless `WriteMarkers` on it logs, in order: `start`, `cp`, `stop`.
  - The hold file existed during `cp` with content `70`, and is gone after.
  - Rootful logs `cp` only, without `start`.
  - When `cp` fails, `stop` is still logged and the hold file is gone.
- [ ] **Step 2: Run it and watch it fail.** Expected: undefined `WriteMarkers`.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash tests/golang/check.sh`. Expected: all ok.
- [ ] **Step 5: Commit**
  `feat(otter): read and write markers on every engine, quick start for rootless nerdctl`.

### Task 7: create writes the markers

**Files:**

- Modify: `pkg/commands/create.go` (`CreateOptions` gains `OCIImage string`;
  write markers after `containerManager.Create`)
- Modify: `pkg/containermanager/types.go` (remove `ContainerPreInitHook`,
  `ContainerInitHook` and `AdditionalPackages` from the provider
  `CreateOptions` if no provider uses them after Task 5)
- Test: `tests/e2e/cli/check.sh` (fake podman)

**Interfaces:**

- Consumes: `Markers.Files` (Task 1); `WriteMarkers` (Task 6).
- Produces: every container otter creates has all seven markers.
  `Markers.OCIImage` is `opts.OCIImage`, else the resolved `containerImage`.
  On a `--clone`, it is the source's `container.oci-image`, read with
  `ReadMarkers` before the commit. If `WriteMarkers` fails, create removes the
  container (`Remove` with force) and returns
  `failed to record create options: <err>`.

- [ ] **Step 1: Write the failing cases** in `tests/e2e/cli/check.sh`:
  - With `OTTER_FAKE_MANAGER_LOG`, `otter create -i alpine:latest -v /a:/b
    -ap "git vim" -ih "echo hi" fdn1` logs a `cp -- - fdn1:/usr/lib/` call. The
    fake podman saves its stdin to `$SCRATCH/cp.tar`, and the tar contains
    `otter/container.volumes` = `/a:/b\n` and `otter/container.extra-packages` =
    `git\nvim\n`.
  - With a new `OTTER_FAKE_CP_FAIL=1`, create exits non-zero, stderr contains
    `failed to record create options`, and the log shows `rm` for `fdn1` after
    the `cp`.
- [ ] **Step 2: Run** `bash tests/e2e/cli/check.sh`. Expected: the new cases FAIL.
- [ ] **Step 3: Implement**, and teach the fake podman `cp -` stdin capture and
  `OTTER_FAKE_CP_FAIL`.
- [ ] **Step 4: Run** `bash tests/e2e/cli/check.sh`. Expected: all ok.
- [ ] **Step 5: Commit** `feat(otter): record create options as marker files`.

### Task 8: `ReadCreateRecord`, inspect, backup and restore

**Files:**

- Create: `pkg/commands/record.go`
- Modify: `pkg/commands/inspect.go` (text section **Created with**, JSON
  `options`)
- Modify: `pkg/backupfmt/format.go` (`Source` gains the record's fields);
  `pkg/commands/backup.go`; `pkg/commands/restore.go:787`
- Test: `tests/golang/check.sh` (probe `TestReadCreateRecordProbe`);
  `tests/e2e/backup/check.sh`

**Interfaces:**

- Consumes: `ParseMarkers` (Task 1); `ReadMarkers` (Task 6); `InspectResult`
  with the anchor (Task 5); `desktopEntryExists`.
- Produces:

```go
type CreateRecord struct {
    Image, Hostname, Platform, Shell, GPU   string
    Home                                     string // anchor target; "" = shared
    Volumes, AdditionalFlags, ExtraPackages  []string
    PreInitHooks, PostInitHooks              string
    Memory, Swap, Cpuset                     string
    CPUThreads, PidsLimit                    int
    Init, Rootful, UsernsNoLimit, Nopasswd   bool
    Entry                                    bool
    Unshare struct{ Devsys, Groups, IPC, Netns, Process, HostFS, Tmpfs bool }
}
func ReadCreateRecord(ctx context.Context, cm containermanager.ContainerManager,
    manager, name string, rootful bool, desktopBaseDir string) (*CreateRecord, error)
```

- **JSON names (snake_case):**
  - `image`, `hostname`, `platform`, `shell`, `gpu`, `home`;
  - `volumes`, `additional_flags`, `extra_packages`;
  - `pre_init_hooks`, `post_init_hooks`;
  - `memory`, `swap`, `cpuset`, `cpu_threads`, `pids_limit`;
  - `init`, `rootful`, `userns_nolimit`, `nopasswd`, `entry`;
  - `unshare` (an object).
- **`Swap`, `Cpuset`, `PidsLimit`** are left zero until Task 11 fills them from
  inspect.
- **`Nopasswd`:** true when a mount targets `/run/.nopasswd`.
- **`inspect --json`** gains `"options": <CreateRecord>`.
- **Backup:** `backupfmt.Source` stores the record's fields; `InitHooks` and
  `PreInitHooks` are filled from the record, no longer written as empty.
- **Restore:** passes every field to `CreateOptions`, including volumes,
  additional flags, packages, hooks, platform and `OCIImage` (the source's
  image).
- **Never-started containers:** backup refuses a container whose `ReadMarkers`
  output lacks `container.bootstrapped` (new constant `MarkerBootstrapped` in
  `markers.go`, kept by `ReadMarkerTar`). This replaces the
  `backupCreatedStatus` check at `backup.go:128`, keeping its message. It is the
  spec's "treat as created": a nerdctl container quick-started before its first
  boot shows `exited`, not `created`.

- [ ] **Step 1: Write the failing probe** `TestReadCreateRecordProbe`, with a stub
  `ContainerManager` returning:
  - a fixed `InspectResult` (unshare flags, GPU `nvidia`, memory `512mb`);
  - marker files with two volumes and a multi-line hook;
  - a temp desktop dir holding the entry file.

  Assert every `CreateRecord` field. A stub missing `container.platform`
  returns an error naming it. In `tests/e2e/backup/check.sh`, a stopped
  container whose marker tar lacks `container.bootstrapped` is refused with
  `has never been started`.
- [ ] **Step 2: Run it and watch it fail.** Expected: undefined `ReadCreateRecord`.
- [ ] **Step 3: Implement** `record.go`, the inspect section and JSON, and the
  backup and restore fields. In `tests/e2e/backup/check.sh`, add a strict-JSON
  case: a manifest whose `source` has `"volumes": ["/a:/b"]` is accepted by
  `restore --inspect`.
- [ ] **Step 4: Run** `bash tests/golang/check.sh` and
  `bash tests/e2e/backup/check.sh`. Expected: all ok.
- [ ] **Step 5: Commit**
  `feat(otter): read back every create option; inspect, backup and restore use it`.

### Task 9: Anchor lifecycle — remove, start, enter, cleanup

**Files:**

- Modify: `pkg/commands/remove.go` (delete the anchor link after the engine
  remove; `--rm-home` keeps using `CustomHomeRemovalAllowed` on the resolved
  target, which is empty for a shared home)
- Modify: `pkg/commands/start.go`, `pkg/commands/enter.go` (check the anchor
  with `ResolveHomeAnchor`, then `oplock.Wait(id)`; before every start,
  `MkdirAll(HoldDir)`)
- Modify: `pkg/commands/cleanup.go` (`planAnchors`: for each link in
  `containers/` whose `<manager>-<name>` key has no live container in a
  queryable scope, `queueRemove("anchor", …)` with a guard that re-checks
  liveness, and removes it with `RemoveHomeAnchor`)
- Test: `tests/e2e/cli/check.sh`

**Interfaces:**

- Consumes: Task 2 helpers; `oplock.Wait` (Task 3); `InspectResult.HomeAnchor`
  (Task 5).

- [ ] **Step 1: Write the failing cases** (fake podman, isolated `HOME`):
  - **remove:** `otter remove --force fdn2`, where `fdn2`'s anchor points at
    `$HOME` (shared), deletes
    `$HOME/.local/share/otter/containers/podman-fdn2`, and `$HOME` still holds
    its files. With `--rm-home` on the same container, `$HOME` is still intact.
  - **enter:** `otter enter fdn3` with a dangling anchor exits non-zero, and
    stderr contains `home anchor` and the anchor path.
  - **cleanup:** `otter cleanup --no-apply --json` lists an orphaned anchor
    `podman-gone` under category `anchor`. A real run removes only the link.
- [ ] **Step 2: Run** `bash tests/e2e/cli/check.sh`. Expected: the new cases FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash tests/e2e/cli/check.sh`. Expected: all ok.
- [ ] **Step 5: Commit** `feat(otter): anchor removal, checks and cleanup`.

### Task 10: `otter pin --list`

**Files:**

- Modify: `internal/cli/entry.go` (flag `--list`, short `-l`)
- Modify: `pkg/commands/entry.go` (`EntryOptions.List bool`; list mode)
- Modify: `internal/cli/show-file/otter_entry.help` (row in length order:
  `--all`, `--json`, `--list`, `--root`, `--icon`, `--delete`) and
  `tests/python/check.py` expectations
- Modify: `pkg/commands/assets/docs/03.Commands/09.entry.md`
- Test: `tests/e2e/cli/check.sh`

**Interfaces:**

- Produces: `otter pin --list [names…] [--json]`.
  - **Text:** a table with columns `CONTAINER`, `ENGINE`, `ROOTFUL`, `ICON`,
    `PATH`.
  - **JSON:** `[{"container","engine","rootful","icon","path"}]`.
  - **Without names:** every entry otter owns in the desktop entry dir (the
    canonical `<manager>-<name>.desktop` and `rootful-` names).
  - **Usage error:** `--list` with `--delete` or `--icon`.

- [ ] **Step 1: Write the failing cases.** Create two fake entry files in the
  isolated `$HOME/.local/share/applications`.
  - `otter pin --list --json` returns both.
  - `otter pin --list fdn4 --json` returns one.
  - `otter pin --list --delete` exits 2 with a usage message.
- [ ] **Step 2: Run them and watch them fail.**
- [ ] **Step 3: Implement**, update the help and docs, and regenerate the help
  snapshot in `tests/python/check.py`.
- [ ] **Step 4: Run** `bash tests/e2e/cli/check.sh` and
  `python3 tests/python/check.py`. Expected: all ok.
- [ ] **Step 5: Commit** `feat(otter): pin --list`.

### Task 11: `--swap`, `--cpuset`, `--pids-limit`

**Files:**

- Modify: `internal/cli/create.go` (flags `swap`/`w`, `cpuset`/`cs`,
  `pids-limit`/`pl`)
- Modify: `pkg/commands/create.go`, `pkg/containermanager/types.go`
  (`CreateOptions` and `InspectResult` gain `Swap string`, `Cpuset string`,
  `PidsLimit int`)
- Modify: the three providers (create flags; inspect reads
  `HostConfig.MemorySwap`, `CpusetCpus`, `PidsLimit`)
- Modify: `pkg/commands/record.go` (fill `Swap`, `Cpuset`, `PidsLimit`)
- Modify: `pkg/manifest/types.go` and `resolve.go` (`hardware` keys `swap`,
  `cpuset`, `pids-limit`)
- Modify: `internal/cli/show-file/otter_create.help` (order `--gpu`, `--swap`,
  `--memory`, `--cpuset`, `--pids-limit`, `--cpu-threads`),
  `tests/python/check.py`, `pkg/commands/assets/docs/03.Commands/11.create.md`,
  `24.assemble.md`, `04.Concepts/03.Manifests.md`
- Test: `tests/golang/check.sh` (probe `TestSwapLimitProbe`) and
  `tests/e2e/cli/check.sh`

**Interfaces:**

- Produces: `func SwapLimit(memory, swap string) (string, error)` in
  `pkg/containermanager/helpers.go`. It returns the engine's `--memory-swap`
  value, memory plus swap in bytes (as a decimal string). Errors:
  - swap without memory: `--swap needs --memory`;
  - a swap value that doesn't parse.

  Inspect turns the engine's values back into create's units:
  - `Swap`: `MemorySwap - Memory`, in the same unit format `Memory` uses; `""`
    when the engine's value is unset, `0` or `-1`;
  - `Cpuset`: as given;
  - `PidsLimit`: 0 when unset.

- [ ] **Step 1: Write the failing probe**, asserting:
  - `SwapLimit("512m","1g")` is `1610612736`;
  - `SwapLimit("2g","0")` is `2147483648`;
  - `SwapLimit("","1g")` errors with `--swap needs --memory`.

  e2e: `otter create -i alpine:latest -m 512m -w 1g -cs 0-1 -pl 256 fdn5` logs
  `--memory-swap 1610612736 --cpuset-cpus 0-1 --pids-limit 256`. Without `-m`,
  it exits 2.
- [ ] **Step 2: Run them and watch them fail.**
- [ ] **Step 3: Implement**, then the help, docs and manifest keys.
- [ ] **Step 4: Run** `bash tests/golang/check.sh`, `bash tests/e2e/cli/check.sh`
  and `python3 tests/python/check.py`. Expected: all ok.
- [ ] **Step 5: Commit** `feat(otter): --swap, --cpuset and --pids-limit on create`.

### Task 12: Remove legacy code

**Files:**

- Modify:
  - `pkg/commands/entry.go`: remove `getLegacyEntryFilePath` and its two
    callers (`:249`, `:402`);
  - `pkg/commands/remove.go:531`: `staleDesktopEntryExists` checks only the
    canonical name;
  - `pkg/commands/index.go:326`: drop the legacy branch of `removeRecord`;
  - `pkg/commands/cleanup.go:1143`: drop the "legacy unmarked launcher" note
    branch.
- Then:

  ```bash
  grep -rniE "legacy|backward|old (container|record|marker|name|format)|pre-ownership|kept for|older otter" \
    --include=*.go --include=*.sh pkg internal cmd
  ```

  Remove every remaining branch that exists only for containers, records or
  files from earlier otter versions. Keep the guest-distro fallbacks
  (`setup_user.sh` `chpasswd`, `setup_initsystem.sh`) and the zstd "legacy
  frames" in `pkg/backupfmt/codec.go`.
- Test: existing suites.

- [ ] **Step 1: Find the probes or e2e cases that pin legacy behaviour.** Grep
  `tests/` for `legacy`. Delete those assertions in the same commit as the code.
- [ ] **Step 2: Remove the code.**
- [ ] **Step 3: Run** `make tests` (from `otter/`). Expected: all ok.
- [ ] **Step 4: Commit** `refactor(otter): remove legacy code paths`, listing
  each removed path in the body.

### Task 13: Docs and completions

**Files:**

- Modify: `pkg/commands/assets/docs/04.Concepts/13.Custom Home.md` (rewrite:
  the anchor; shared and custom both at `/home/<user>`; ostree link; remove
  deletes the link only)
- Modify: `04.Concepts/08.How Otter Works.md` (the seven markers, the hold
  mount and quick start, `--hold-key`)
- Modify: `03.Commands/11.create.md` (home section), `13.remove.md` (anchor),
  `16.backup.md`/`23.restore.md` (full record), `17.inspect.md` (**Created
  with**, `options`), `22.cleanup.md` (anchors)
- Regenerate shell completions with the repo's generator (see `Makefile`).
- Test: `tests/python/check.py`, markdownlint.

- [ ] **Step 1: Edit the docs.** Describe only the new behaviour, with no
  mention of how it used to work.
- [ ] **Step 2: Regenerate completions.**
- [ ] **Step 3: Run** `markdownlint-cli2 --config .markdownlint.yaml
  "pkg/commands/assets/docs/**/*.md"` and `make tests`. Expected: 0 issues, all
  ok.
- [ ] **Step 4: Commit** `docs(otter): records, home anchor, quick start, pin --list`.

### Task 14: Real-engine verification

**Files:**

- Modify: `tests/e2e/ci/common.sh` (mutating flow: after create, `inspect --json`
  has `options` with the given volume and packages; the anchor exists and
  resolves; after remove, the anchor is gone)
- Create: `tests/e2e/ci/foundation.sh <runtime> <mode>` for the checks the
  distro flow lacks:
  - re-point the anchor between two starts, and the content at `/home/<user>`
    changes;
  - shared home: `enter` from `$HOME/proj` runs in `/home/<user>/proj`;
  - backup then restore keeps every `options` field;
  - `nerdctl rootless`: `WriteMarkers` on a stopped container through `otter
    inspect` (it reads markers), then the exit code is unchanged. A container
    made broken (its `container.borked` written through the quick start) still
    lists as `broken`.

**Setup for every run (Global Constraints):**

```bash
SCRATCH=/tmp/claude-1000/s/784680674104/scratchpad/fdn
mkdir -p "$SCRATCH/config/otter" "$SCRATCH/scripts"
printf 'scripts-dir = "%s/scripts"\n' "$SCRATCH" > "$SCRATCH/config/otter/otter.conf"
export XDG_CONFIG_HOME="$SCRATCH/config" PATH="$PWD/bin:$PATH"
```

- [ ] **Step 1: Build** `make` (from `otter/`). Check that
  `otter settings --json` reports `scripts-dir` under `$SCRATCH`. If not,
  **stop**: running further would rewrite `my-ubuntu`'s scripts.
- [ ] **Step 2: Run**:
  - `OTTER_E2E_MUTATE=1 bash tests/e2e/ci/alpine.sh podman rootless`, the same
    for `docker rootless`, then `bash tests/e2e/ci/foundation.sh` for
    `podman rootless`, `docker rootless` and `nerdctl rootless`.

  Expected: all ok; nerdctl containers need `--additional-flags "--net host"`
  on this host (no CNI bridge plugin).
- [ ] **Step 3: Check** `podman ps -a --format '{{.Names}}'` has no `otter-test-*`
  or `otter-fdn-*` left, and `my-ubuntu` is still running.
- [ ] **Step 4: Commit**
  `test(otter): real-engine checks for records, anchors and quick start`.
