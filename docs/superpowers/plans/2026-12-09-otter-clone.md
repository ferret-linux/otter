# otter clone Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `otter clone` (`pup`, `pp`) with `--from box|image`, otter-owned
private images that `remove` deletes, the lock as a marker, and remove
`create --clone`.

**Architecture:** Clone reads the source's `CreateRecord`, turns it into
`CreateOptions`, applies the flags the user set, prepares the home and the
image (a commit to a private name, or the registry image), then runs
create's pipeline. Small pure helpers (options, hostname, name, home plan,
export destinations) carry the rules and get Go probes; `CloneCommand`
orchestrates and rolls back. Providers gain three engine operations:
`ImageInUse`, `CopyHome`, and a private-image label.

**Tech Stack:** Go (urfave/cli v3), POSIX sh (otter-init helpers), Python
(otter-doctor), TypeScript/React (holt), bash e2e.

**Spec:** `docs/superpowers/specs/2026-12-09-otter-clone-design.md`

## Global Constraints

- No backwards compatibility: no fallbacks for `container.lock`, `create
  --clone`, or containers without the new markers; no "recreate it" errors.
- Flags, help rows, docs table rows and docs pages are ordered by length;
  insert new ones in length order and keep padding aligned.
- Go tests are overlay probes in `otter/tests/golang/check.sh` (heredoc
  `cat > "$tmp/zz_<name>_test.go" <<'EOF' … EOF`, then `overlay_probe
  '<label>' <pkg> zz_<name>_test.go <TestName>`); no in-tree `*_test.go`.
- Lint: no package globals (`gochecknoglobals`); keep functions small
  (cyclop package average).
- Six manager modes: podman, docker, nerdctl × rootful, rootless.
- Private image name: `localhost/otter/<key>:latest`, key = container key
  lowercased, every run of characters invalid in an image name component
  replaced by one `-`.
- The container label is `otter.private_image` (underscore, matching
  `otter.managed_container`; the spec's `otter.private-image` spelling is
  superseded by the existing label style).
- Lock marker: `markers/lock`, content `locked\n` when locked, empty when not.
- Clone marker: `markers/cloned-from`, two lines `<source>\n<box|image>\n`,
  empty for non-clones.
- Clone's own aliases: `--as -as`, `--from -f`, `--stop -st`,
  `--no-apply -na`, `--reuse-home -rh`, `--shared-home -sh`,
  `--duplicate-home -dh`, `--include-exports -ie`.
- `--from box` refuses: `image`, `platform`, `initsystem`,
  `pre-init-hooks`, `post-init-hooks`, `additional-packages`,
  `always-pull` (plus `gpu` if Task 6 finds it first-boot-only).
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
  Never push.
- Real-engine runs: `make build`; `PATH=$PWD/bin:$PATH`;
  `XDG_CONFIG_HOME=/tmp/claude-1000/s/784680674104/scratchpad/hm/config`
  (verify `otter settings get scripts-dir` is the scratch dir); test
  containers named `otter-hm-*`, `otter-test-*`, `otter-fdn-*` or
  `otter-cln-*`; one suite per background command; never touch `my-ubuntu`
  or `otter-fmt-docker`.

## Review Focus

1. A container name with upper case or `..` (`Dev..box`): the private image
   name must be valid, and a clash with another container's must refuse
   before anything changes. Test in Task 2.
2. `--duplicate-home` on rootless nerdctl/docker where files belong to the
   container user's sub-UID (chown mode): the copy must keep that owner.
   Test in Task 13 (real engine).
3. Ctrl-C (context cancel) after `--stop` stopped the source: rollback runs
   and the source is started again. Test in Task 9.
4. A clone of a clone `--from image`: it must use the original registry
   image from `oci-image`, never a private image. Test in Task 9.
5. A refused clone (existing `--as`, non-empty adjacent folder, refused
   override) must stop, commit, create and copy nothing. Test in Task 9
   (the fake engine log shows no `stop`/`commit`/`create`).

---

### Task 1: The lock becomes a marker

**Files:**

- Modify: `otter/pkg/containermanager/markers.go` (constants, helpers)
- Modify: `otter/pkg/commands/{lock,unlock,remove,assemble,restore,create,plan_reader,constants}.go`
- Modify: `otter/internal/insidecontainer/assets/otter-doctor`
- Modify: docs `03.Commands/02.lock.md`, `14.unlock.md`, help `otter_lock.help`, `otter_unlock.help`
- Test: `otter/tests/golang/check.sh`, `otter/tests/e2e/cli/check.sh`, `otter/tests/e2e/backup/check.sh`, `otter/tests/python/check.py`

**Interfaces:**

- Produces: `containermanager.MarkerLock = "lock"`;
  `func LockMarker(locked bool) map[string][]byte` (`{"lock": "locked\n"}`
  or `{"lock": ""}`); `func Locked(files map[string][]byte) bool`;
  `PlanReader.ReadMarkers(ctx context.Context, rootful bool, name string) (map[string][]byte, error)`;
  `readLockState(ctx, cm, name) (bool, error)` now reads markers.
- Removes: `lockFilePath`, every `FileExistsInContainer`/`DeleteFromContainer`
  use for the lock.

- [ ] **Step 1: Write the failing probes**

`TestLockMarkerProbe` (pkg containermanager): `Locked(LockMarker(true))` is
true; `Locked(LockMarker(false))`, `Locked(map[string][]byte{})` are false;
`Locked({"lock": "locked"})` (no newline) is true.
`TestLockCommandWritesMarkerProbe` (pkg commands, stub manager recording
`WriteMarkers` calls): `lock dev` writes exactly `{"lock": "locked\n"}`;
`unlock dev` writes `{"lock": ""}`; neither calls `DeleteFromContainer`
or needs the container running (stub status `exited`).
Fake-engine `tests/e2e/cli/check.sh`: the fake marker tar gains
`"lock": ""`; a case with `"lock": "locked\n"` makes `remove` skip with
"locked". Python: doctor reports locked when `markers/lock` holds `locked`.

- [ ] **Step 2: Run to verify they fail**

Run: `make tests` (from `otter/`). Expected: the new probes fail to compile
(`LockMarker` undefined) and the cli case fails.

- [ ] **Step 3: Implement**

create's `recordCreateOptions` adds `LockMarker(false)` to the files it
writes. `lock`/`unlock` call `WriteMarkers(ctx, name, LockMarker(…))` and
drop the running-container requirement. `readLockState`, remove's and
assemble's lock reads, and restore's lock handling (`restore.go:616`,
`:953`, `:967`, `:1106`) use markers. `otter-doctor` reads
`f"{MARKERS_DIR}/lock"` content. Docs/help: drop "must be running", name
`/usr/lib/otter/markers/lock`.

- [ ] **Step 4: Run to verify they pass**

Run: `make tests && make lint`. Expected: all pass, `0 issues.`

- [ ] **Step 5: Commit** — `refactor(otter): the lock is a marker`

### Task 2: Private images and their removal

**Files:**

- Create: `otter/pkg/containermanager/private_image.go`
- Modify: `otter/pkg/containermanager/{types,interface}.go`
- Modify: `otter/pkg/containermanager/providers/{podman,docker,nerdctl,engine,quickstart}.go`
- Modify: `otter/pkg/commands/{create,remove}.go`
- Test: `otter/tests/golang/check.sh`, `otter/tests/e2e/cli/check.sh`

**Interfaces:**

- Produces: `const LabelPrivateImage = "otter.private_image"`;
  `func PrivateImageRef(key string) (string, error)` (error when the
  sanitized name is empty);
  `containermanager.CreateOptions.PrivateImage string` (replaces
  `ContainerClone`; providers add `--label otter.private_image=<ref>` when
  set); `InspectResult.PrivateImage string` (read from the label);
  `ContainerManager.ImageInUse(ctx context.Context, image string) (bool, error)`;
  `commands.CreateOptions.PrivateImage string`;
  `func removePrivateImage(ctx context.Context, cm containermanager.ContainerManager, ref string, quiet bool)`.

- [ ] **Step 1: Write the failing probes**

`TestPrivateImageRefProbe`: `PrivateImageRef("podman-dev")` =
`localhost/otter/podman-dev:latest`; `"rootful-docker-Dev..Box"` →
`localhost/otter/rootful-docker-dev-box:latest`; `"podman-a_b.c"` keeps
`a_b.c`; `"podman-x."` → `podman-x`; `"---"` → error.
`TestCreateLabelsPrivateImageProbe` (providers, stub runner, all three
engines): `CreateOptions{PrivateImage: "localhost/otter/podman-x:latest"}`
yields `--label otter.private_image=localhost/otter/podman-x:latest`;
empty yields no such label.
`TestImageInUseProbe` (providers): stub `ps -a -q` → `a b`,
`inspect --format {{.Image}} a b` → `sha256:1\nsha256:2`, image ID of
the ref `sha256:2` → true; `sha256:3` → false; no containers → false
without an inspect call.
`TestRemoveDeletesPrivateImageProbe` (commands, stub manager): removing a
container with `PrivateImage` set calls `RemoveImage(ref, false)` after
`Remove`; with `ImageInUse` true it doesn't, and remove still succeeds;
a `RemoveImage` error is a warning, not a failure.

- [ ] **Step 2: Run to verify they fail** — `make tests`; undefined symbols.

- [ ] **Step 3: Implement**

`ImageInUse` resolves the ref's ID (`ImageID`), lists all container IDs
(`ps -a -q`, `--quiet` on nerdctl if needed), inspects them in one call
for `{{.Image}}`, and compares IDs (normalize a missing `sha256:`
prefix). Remove calls `removePrivateImage` after a successful `Remove`
and export cleanup. Delete `CreateOptions.ContainerClone` from
containermanager.

- [ ] **Step 4: Run** — `make tests && make lint`; pass.

- [ ] **Step 5: Commit** — `feat(otter): containers own their private images`

### Task 3: Restore keeps its image under the private name

**Files:**

- Modify: `otter/pkg/commands/restore.go` (around `:746` load, `:790`
  create, `:888` untag, `:1195` rollback)
- Test: `otter/tests/golang/check.sh` (restore probes),
  `otter/tests/e2e/backup/check.sh`

**Interfaces:**

- Consumes: `PrivateImageRef`, `CreateOptions.PrivateImage`,
  `removePrivateImage` (Task 2).

- [ ] **Step 1: Write the failing tests**

Restore behaviour probe: after a successful restore the manager log shows
`tag <scratch> localhost/otter/podman-<name>:latest`, then the scratch
untag; the create call carries `PrivateImage`. A replace restore removes
the replaced container's private image after the swap (via
`removePrivateImage`). A private name already present as an image of
another container fails before `LoadImage`. Backup fake: the restored
container's fake create args include the label.

- [ ] **Step 2: Run to verify they fail** — `make tests`.

- [ ] **Step 3: Implement**

Add `ContainerManager.TagImage(ctx, src, dst string) error` if no tag
primitive exists (podman/docker/nerdctl `tag -- src dst`). Restore creates
the container from the private ref (tag right after load), keeps the
existing scratch-untag step, and its rollback removes the private ref.

- [ ] **Step 4: Run** — `make tests && make lint`.

- [ ] **Step 5: Commit** — `feat(otter): restored containers own their image`

### Task 4: `remove --rm-home` refuses a home another box uses

**Files:**

- Modify: `otter/pkg/containermanager/anchor.go`, `otter/pkg/commands/remove.go`
- Modify: docs `03.Commands/13.remove.md`
- Test: `otter/tests/golang/check.sh`

**Interfaces:**

- Produces: `func HomeUsers(userHome, home, exceptKey string) ([]string, error)`
  — container keys whose anchor in `OtterDataDir(userHome)/containers`
  resolves (one `Readlink`, cleaned) to `home`, excluding `exceptKey`.

- [ ] **Step 1: Failing probe** `TestHomeUsersProbe`: anchors
  `podman-a → /h/x`, `podman-b → /h/x/`, `docker-c → /h/y`;
  `HomeUsers(u, "/h/x", "podman-a")` = `["podman-b"]`; a broken anchor is
  skipped. Remove probe: `--rm-home` with another user keeps the home,
  removes the container, and reports
  `refusing to remove home, also used by podman-b`.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement** in remove before setting `removeHome`.
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `fix(otter): remove keeps a home another box uses`

### Task 5: The `cloned-from` marker and inspect's "Cloned from"

**Files:**

- Modify: `otter/pkg/containermanager/markers.go`, `otter/pkg/commands/{record,inspect,create,restore}.go`
- Modify: docs `03.Commands/17.inspect.md`, `04.Concepts/08.How Otter Works.md` (markers table, length order)
- Test: `otter/tests/golang/check.sh`, `otter/tests/e2e/cli/check.sh`, `otter/tests/e2e/backup/check.sh`

**Interfaces:**

- Produces: `type CloneOrigin struct { Source string; From string }`;
  `Markers.ClonedFrom CloneOrigin` (file `cloned-from`, required by
  `ParseMarkers`); `CreateRecord.ClonedFrom *CloneOrigin` with JSON
  `cloned_from` (`{"source","from"}`, `null` when not a clone);
  `commands.CreateOptions.ClonedFrom containermanager.CloneOrigin`.

- [ ] **Step 1: Failing tests** — marker codec probe round-trips
  `{Source:"dev", From:"box"}` as `dev\nbox\n` and the zero value as empty;
  a missing `cloned-from` file is an error naming it. Fake cli: `inspect
  --json` of a fake container whose marker holds `dev\nimage\n` has
  `"cloned_from": {"source": "dev", "from": "image"}`; text inspect shows
  `Cloned from` `dev (image)`. Backup/restore fake: the restored markers
  keep `cloned-from`.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement** — fake marker tars in the e2e checks gain
  `cloned-from`.
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `feat(otter): containers record what they were cloned from`

### Task 6: Clone options from a record

**Files:**

- Create: `otter/pkg/commands/clone_options.go`
- Modify: `otter/pkg/commands/create.go` (extract `defaultHostname`)
- Test: `otter/tests/golang/check.sh`

**Interfaces:**

- Produces:
  - `func createOptionsFromRecord(record *CreateRecord) CreateOptions`
    (every record field to its create option; `Entry` → `GenerateEntry`;
    `Home` → `ContainerUserCustomHome`).
  - `type CloneOverrides struct { Options CreateOptions; Set map[string]bool }`
    — `Set` keys are create's flag names (`memory`, `volume`,
    `unshare-netns`, …); `unshare-all` and `initsystem` are expanded by the
    caller into the keys they imply.
  - `func applyCloneOverrides(base CreateOptions, over CloneOverrides, from string) (CreateOptions, error)`
    — copies each set field; list flags replace; with `from == "box"`
    any key in `boxRefusedFlags()` errors:
    `--<flag> can't change a copy of the box: it only applies on a box's first start; use --from image`.
  - `func boxRefusedFlags() []string`.
  - `func defaultHostname(cfg *config.Values, name string, unshareNetNs bool) (string, error)`
    (create's current default branch, moved).
  - `func cloneHostname(recorded, sourceDefault string) string` — `""`
    (use the clone's default) when `recorded == sourceDefault`, else
    `recorded`.
  - `func nextCloneName(source string, exists func(string) bool) string`.

- [ ] **Step 1: Failing probe** `TestCloneOptionsProbe`:
  - a full record (every field non-zero) → options equal field by field;
  - override `memory=8g` sets only Memory; `volume=[/a:/b]` replaces two
    recorded volumes;
  - `from=box` with `Set{"additional-packages"}` errors containing
    `--additional-packages` and `--from image`; `from=image` allows it;
  - `cloneHostname("host", "host")` = `""`; `cloneHostname("mine", "host")` = `mine`;
  - `nextCloneName("dev", {dev-clone, dev-clone-2})` = `dev-clone-3`.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement.** Check otter-init and `setup_initsystem.sh`:
  if the GPU setup runs only when `markers/bootstrapped` is absent, add
  `gpu` to `boxRefusedFlags()` and its probe case; otherwise note it in
  the commit message.
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `feat(otter): clone options from a container's record`

### Task 7: The clone's home, and copying a home

**Files:**

- Create: `otter/pkg/commands/clone_home.go`
- Modify: `otter/pkg/containermanager/{interface,types}.go`, `providers/{engine,podman,quickstart}.go`
- Test: `otter/tests/golang/check.sh`

**Interfaces:**

- Produces:
  - `type CloneHomeChoice struct { Path string; Reuse, Shared, Duplicate bool }`
  - `type cloneHomePlan struct { Path string; Action string; Create bool; CopyFrom string }`
    with `Action` one of `new`, `reused`, `shared`, `duplicated`, `given`
    (`Path` empty means your real home).
  - `func planCloneHome(sourceHome, cloneName string, choice CloneHomeChoice) (cloneHomePlan, error)`
  - `type CopyHomeOptions struct { From, To, Image string }`;
    `ContainerManager.CopyHome(ctx context.Context, opts CopyHomeOptions) error`.

- [ ] **Step 1: Failing probes**
  `TestPlanCloneHomeProbe`, one case per row of the spec's Home table:
  custom `/b/dev` default → `{Path:/b/dev-clone, Action:new, Create:true}`;
  `/b/dev-clone` existing and non-empty → error mentioning `--home`;
  existing and empty → allowed; reuse → `{/b/dev, reused}`; duplicate →
  `{/b/dev-clone, duplicated, Create:true, CopyFrom:/b/dev}`; shared →
  `{"", shared}`; `--home /x` → `{/x, given}`; `--home /x --duplicate` with
  non-empty `/x` → error; shared source + duplicate → error; shared source
  default → `{"", shared}`; reuse+shared → error.
  `TestCopyHomeProbe` (providers): rootless docker/nerdctl with `Image`
  run `run --rm --net none --user 0:0 --entrypoint /bin/sh -v From:/from:ro
  -v To:/to <image> -c <copy>`; rootless podman runs `podman unshare sh -c
  <copy>`; rootful runs `<escalator> sh -c <copy>`. `<copy>` uses
  `cp -a --reflink=auto` when `cp --help` mentions reflink, else `cp -a`,
  copying `<from>/.` into `<to>/`.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `feat(otter): clone home plans and home copies`

### Task 8: Shared export regeneration

**Files:**

- Create: `otter/pkg/commands/export_regen.go`
- Modify: `otter/pkg/commands/restore.go` (`regenerateExports` uses it)
- Test: `otter/tests/golang/check.sh`

**Interfaces:**

- Produces:
  - `func exportCommand(record backupfmt.ExportRecord, dest string) ([]string, error)`
    — the `otter-export` argv restore builds today, moved verbatim.
  - `func cloneExportDest(record ExportRecord, cloneName string) string` —
    apps: the path otter-export derives (unchanged); binaries:
    `<dir>/<base>-<cloneName>`.

- [ ] **Step 1: Failing probe** — `exportCommand` for an app and a binary
  equals the argv restore built before (copy the expectations from the
  existing restore probes); `cloneExportDest` for `~/.local/bin/rg` and
  clone `work` → `~/.local/bin/rg-work`.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement**; restore's probes stay green.
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `refactor(otter): share export regeneration`

### Task 9: `CloneCommand`, and `create --clone` goes

**Files:**

- Create: `otter/pkg/commands/clone.go`
- Modify: `otter/pkg/commands/create.go` (drop `ContainerClone`, `prepareClone`, the commit branch, the clone untag in `discardUnrecorded`)
- Test: `otter/tests/golang/check.sh`, `otter/tests/e2e/cli/check.sh`

**Interfaces:**

- Consumes: Tasks 2, 5, 6, 7, 8.
- Produces:
  - `type CloneOptions struct { Source, As, From string; Stop, NoApply, IncludeExports, Rootful, JSON bool; Home CloneHomeChoice; Overrides CloneOverrides }`
  - `type CloneResult struct` with JSON `name, source, from, image, home, home_action, entry, exports, restarted_source`.
  - `type ClonePlan struct` with JSON `name, source, from, source_running, would_stop, changed_options (map flag→value), home, home_action, image, exports`.
  - `func NewCloneCommand(cfg *config.Values, cm containermanager.ContainerManager, progress *ui.Progress) *CloneCommand`
  - `func (c *CloneCommand) Plan(ctx context.Context, opts CloneOptions) (*ClonePlan, error)`
  - `func (c *CloneCommand) Execute(ctx context.Context, opts CloneOptions) (*CloneResult, error)`
  - `func (c *CloneCommand) Run(ctx context.Context, w io.Writer, opts CloneOptions) error`

Order inside `Execute` (each step registers its undo; on error or context
cancel the undos run in reverse, then the source restarts if stopped):
take the oplock on the source → `Plan` (all refusals happen here, before
any change) → stop (box + `--stop`) → home create/copy → commit to
`PrivateImageRef(key)` (box) → `CreateCommand.Execute` with
`NoFetch`/`PrivateImage`/`OCIImage`/`ClonedFrom` (box) or the registry
image (image) → exports (start the clone, `exportCommand` with
`cloneExportDest`) → restart the source.

- [ ] **Step 1: Failing probes** (stub manager recording calls):
  - box: calls are `commit <id> localhost/otter/podman-dev-clone:latest`,
    then create with that image and label, markers `oci-image` = the
    source's registry image and `cloned-from` = `dev\nbox\n`;
  - image clone of a clone (source record image `docker.io/x:1`, private
    image set) creates from `docker.io/x:1` with no commit;
  - running source without `--stop` → error before any call but
    inspect/read; with `--stop` → `stop` … `start dev` last;
  - create fails → undo order: private image removed, created home folder
    removed, source started;
  - context cancelled after the stop → same undo, source started;
  - existing `--as` / non-empty adjacent folder / refused override → no
    `stop`, `commit`, `create` or copy in the log;
  - `--no-apply` → no mutating call; plan lists `memory: 8g` under
    changed options;
  - a broken source → refused;
  - the private name already exists as an image → refused before any
    change (Review Focus 1).
  Fake-engine cli case: `otter clone dev --as dev2 --json` envelope
  fields; `create --clone` is an unknown flag.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `feat(otter): otter clone, replacing create --clone`

### Task 10: CLI, help and docs

**Files:**

- Create: `otter/internal/cli/clone.go`, `otter/internal/cli/show-file/otter_clone.help`, `otter/pkg/commands/assets/docs/03.Commands/NN.clone.md`
- Modify: `otter/internal/cli/{create,root}.go`, `otter/internal/cli/show-file/{otter,otter_create}.help`
- Modify: docs `03.Commands/11.create.md`, `05.Tutorials/17.Backing Up, Cloning & Restoring.md`, `19.Per-Project Dev Environments.md`, `04.Concepts/08.How Otter Works.md`; rename `03.Commands/*.md` after the new page
- Test: `otter/tests/e2e/cli/check.sh`, existing help/docs ordering checks

**Interfaces:**

- Produces: `func newCloneCommand(cfg *config.Values) *cli.Command`
  (`Name: "clone"`, `Aliases: {"pup","pp"}`), registered as
  `{newCloneCommand, rootPrivilegesOpts}`; `func createFlags() []cli.Flag`
  (create's flags without `clone`, shared by both commands);
  `func createOptionsFromCLI(cmd *cli.Command, cfg *config.Values) commands.CreateOptions`;
  `func cloneOverridesFromCLI(cmd *cli.Command, cfg *config.Values) commands.CloneOverrides`
  (`Set` from `cmd.IsSet`).

- [ ] **Step 1: Failing tests** — cli fake: `otter pp dev --as x
  --no-apply --json` works through both aliases; `otter clone --help`
  prints the help file; `otter clone dev --stop --from image` errors;
  `--reuse-home --home /x` errors; flags in the help file are in length
  order (the existing help-order check covers the new file).
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement.** The docs page follows `23.restore.md`'s
  structure. It goes among the five-letter pages after `10.index.md` as
  `11.clone.md`; every later page renumbers by one, and in-docs links to
  renamed pages are updated (`grep -rn "Commands/" pkg/commands/assets/docs`).
  Tutorial 17's cloning section is rewritten for the two modes and what
  each keeps. In `docs/superpowers/specs/2026-12-08-otter-ephemeral-design.md`,
  replace `dip --clone <box>`'s description with a note that it builds on
  `otter clone` (`--from box` with the dip's overrides).
- [ ] **Step 4: Run** — `make tests && make lint`; `markdownlint-cli2
  --config .markdownlint.yaml "pkg/commands/assets/docs/**/*.md"` clean.
- [ ] **Step 5: Commit** — `feat(otter): clone command line, help and docs`

### Task 11: Manifests and assemble

**Files:**

- Modify: `otter/pkg/manifest/{types,resolve}.go`, `otter/pkg/commands/assemble.go`
- Modify: docs `04.Concepts/03.Manifests.md`, `05.Tutorials/14.Declarative Manifests & Assemble.md`
- Test: `otter/tests/golang/check.sh`, `otter/tests/e2e/cli/check.sh`

**Interfaces:**

- Produces: `manifest.Item` fields `CloneFrom string toml:"clone-from"`,
  `ReuseHome, SharedHome, DuplicateHome, IncludeExports *bool`
  (`toml:"reuse-home"` …); `finalizeBoolDefaults` leaves clone items'
  pointers nil; `func cloneOverridesFromItem(item manifest.Item) commands.CloneOverrides`.

- [ ] **Step 1: Failing tests** — a clone item with `hardware.memory =
  "8g"` and nothing else sets only `memory`; `clone` + `image` without
  `clone-from = "image"` is a parse error; assemble with a running source
  and `clone-from = "box"` fails with `stop` in the message and stops
  nothing.
- [ ] **Step 2: Run** — fails.
- [ ] **Step 3: Implement** — clone items go through `CloneCommand`;
  docs table rows in length order.
- [ ] **Step 4: Run** — `make tests && make lint`.
- [ ] **Step 5: Commit** — `feat(otter): manifests clone through otter clone`

### Task 12: holt's Clone dialog

**Files:**

- Modify: `holt/src/components/container/CloneDialog.tsx` (and
  `holt/src/types.ts` if the result type lives there)

- [ ] **Step 1:** The dialog runs `otter clone --json <source> --as <name>`
  with `--from`, the home choice (`--reuse-home`, `--shared-home`,
  `--home <picked>`, plus `--duplicate-home`), `--include-exports`, and,
  for a running source with From: box, a "Stop it while copying" checkbox
  (`--stop`) replacing the "stop it first" message.
- [ ] **Step 2: Verify** — `npm run build` in `holt/`: no type errors.
- [ ] **Step 3: Commit** — `feat(holt): clone dialog for otter clone`

### Task 13: Real-engine checks and CI

**Files:**

- Create: `otter/tests/e2e/ci/clone.sh` (executable; `# shellcheck shell=bash`)
- Modify: `otter/tests/e2e/ci/common.sh` (`E2E_CLONE` uses `otter clone`),
  `.github/workflows/.tests.{x64,arm}.yml` (run `clone.sh` on the alpine
  job of every mode), `otter/tests/README.md`, `otter/tests/scripts/check.sh`

- [ ] **Step 1: Write `clone.sh`** (structure of `home_mapping.sh`: scratch
  HOME, `otter-cln-*` names, cleanup trap including private images):
  box clone keeps a file written in the source; image clone doesn't and
  reruns a post-init hook; `--memory` override shows in inspect; default
  adjacent home, `--reuse-home`, `--duplicate-home` (on docker/nerdctl
  also with a sub-UID owned file, checking its owner on the host);
  `--include-exports` with a binary (`<bin>-<clone>` exists); `--stop`
  leaves the source running; clone of a clone `--from image` records the
  registry image; `remove` of a clone removes its private image and keeps
  the source's home; `remove --rm-home` of a `--reuse-home` clone keeps
  the home; a forced failure (`--as` an existing name) leaves no image;
  `otter enter` on a fresh box clone runs the clone's own setup (its
  output shows otter-init) rather than taking the source's committed
  `container.ready` as done. The spec's ready-check fix needs no code:
  `start` already accepts only a ready file written since this boot
  (`readyMarkerWrittenSince` in `providers/setup.go`); this step proves it
  for clones.
- [ ] **Step 2: Run on podman**, alone: `OTTER_E2E_MUTATE=1 bash
  tests/e2e/ci/clone.sh podman rootless`. Expected: `all clone steps passed`.
- [ ] **Step 3: Run on rootless nerdctl**, alone, after checking `free -h`.
- [ ] **Step 4: Run `alpine.sh` on podman**, alone (its clone step now
  uses `otter clone`).
- [ ] **Step 5:** Add the CI step and its scripts check (like the
  home-mapping one); shellcheck; commit — `test(otter): real-engine clone checks`
