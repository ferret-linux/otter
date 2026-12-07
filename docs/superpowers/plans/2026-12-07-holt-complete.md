<!-- markdownlint-disable MD013 MD032 -->

# Completing Holt Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make Holt a complete rootless desktop front end for otter. Every
capability it needs is exposed by otter as a documented CLI feature.

**Architecture:** The work comes in four groups:

- otter changes first: `doctor --json`, two new `inspect --json` fields,
  `export --available`, `--bin` by name, and a `container.custom-home`
  marker;
- Holt's main-process bridge: an exec call that keeps the JSON on
  failure, pty terminals, streamed logs and file dialogs;
- the details page and the Apps tab;
- the collection pages: clone, backup/restore, assemble and cleanup.

**Tech Stack:**

- otter: Go 1.x (urfave/cli v3), Python 3 in-container scripts, POSIX sh
  (`otter-init`).
- Holt: Electron 45, React 19, MUI 9, react-router 7, TypeScript 7.
- New Holt dependencies: `node-pty`, `@xterm/xterm`, `@xterm/addon-fit`,
  `@electron/rebuild`.

**Spec:** `docs/superpowers/specs/2026-12-07-holt-complete-design.md`

## Global Constraints

- Holt is rootless-only. Every otter call goes through
  `enforceRootlessArgs` (`holt/electron/main.ts`), including the pty spawn.
- Holt only spawns `otter`. It never parses human-readable output and
  never calls podman/docker/nerdctl or reads container files.
- No hidden or Holt-only otter flags. Every addition gets a help-box
  row, a docs entry and a test.
- New flags and table rows go in length order in `.help` boxes, `.md`
  tables and in-script help boxes. Box borders must stay the same
  width (`tests/python/check.py` `check_help_boxes`).
- Go tests are overlay probes in `otter/tests/golang/check.sh`. Never
  add an in-tree `*_test.go`.
- Never touch the container `otter-fmt-irl`. Use a throwaway container
  for manual checks, and remove it afterwards.
- Commit after each task, with messages ending
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Never push.
- Markdown passes `markdownlint-cli2 --config otter/.markdownlint.yaml`.

## Review Focus

1. `otter enter <name> -- otter doctor --json` must put only JSON on
   stdout. Banners and init progress go to stderr, or Holt's parse
   fails. Task 6's manual check verifies this; fix it in otter if not.
2. A failing doctor check exits non-zero, but Holt must still render the
   report. Task 5's `exec` call resolves on any exit code.
3. In a shared-home container, `XDG_DATA_DIRS` may hold paths under
   `$HOME`, such as `~/.local/share/flatpak/exports/share`. Those are
   host apps and must not be listed. Task 3 skips every directory under
   `$HOME` unless the container has a custom home.
4. Desktop files that are broken or not apps must not crash or pollute
   `--available`:
   - unreadable files, files with no `[Desktop Entry]`, or `Type=Link`;
   - `NoDisplay=true` or `Hidden=true`;
   - otter's own exports.

   Task 3's fixture covers each one.
5. Terminal sessions must not leak `otter enter` processes when the
   window closes, or when a container is removed while a session is
   open. Task 5 kills sessions on window close; Task 6 kills that
   container's sessions after a successful remove.

---

### Task 1: `otter doctor --json`

**Files:**
- Modify: `otter/internal/insidecontainer/assets/otter-doctor`: argparse,
  final printing block (~line 412), and the help box.
- Modify: `otter/pkg/commands/assets/docs/03.Commands/15.doctor.md`
- Test: `otter/tests/python/check.py`

**Interfaces:**
- Produces this exact stdout with `--json`:
  `{"ok": bool, "checks": [{"id": str, "status": "ok"|"warn"|"fail", "message": str, "informational": bool}]}`,
  indented 2 spaces.
  - `informational` is true exactly for ids `official`, `root-mode`,
    `network` and `lock`.
  - `ok` is `exit_code == 0`.
  - The exit code is unchanged.

- [ ] **Step 1: Add `check_doctor_json()` to `tests/python/check.py`.**
  - Run it like `check_doctor_custom_home` does, with `--json`.
  - Assert:
    - `json.loads(stdout)` succeeds;
    - `ok == (returncode == 0)`;
    - every check has the four keys;
    - the `lock` entry has `informational is True`;
    - the `custom-home` entry has `informational is False`;
    - stdout contains no `[OK]` and no `\x1b`.
  - Call it from `main()` with
    `print("ok   otter-doctor --json emits one JSON report")`.
- [ ] **Step 2:** Run `python3 tests/python/check.py`. It should FAIL at
  `check_doctor_json` (argparse rejects `--json`).
- [ ] **Step 3: Implement.**
  - Add `parser.add_argument("-j", "--json", action="store_true")`.
  - Add `INFORMATIONAL = {"official", "root-mode", "network", "lock"}`.
  - With `--json`, `json.dumps` the report instead of the `[TAG]` lines.
  - Add a `--json ┆ -j  Output as JSON` row to the help box, in length
    order, with the border width kept.
- [ ] **Step 4:** Run `python3 tests/python/check.py`. It should PASS
  with both `otter-doctor` lines `ok`.
- [ ] **Step 5: Document it.**
  - Add `--json`, `-j` to the synopsis and to an Options table and
    section in `15.doctor.md`, with the schema above and the
    unchanged-exit-code note.
  - Add an example: `otter enter my-box -- otter doctor --json`.
- [ ] **Step 6:** Commit `feat(doctor): add --json output`.

### Task 2: `custom_home` and `entry` in `otter inspect`

**Files:**
- Modify: `otter/pkg/commands/entry.go`: add a helper next to
  `getEntryFilePath`.
- Modify: `otter/pkg/commands/inspect.go`: add
  `InspectOptions.DesktopEntryBaseDir`, the JSON fields and the table
  rows.
- Modify: `otter/pkg/commands/assets/docs/03.Commands/17.inspect.md`
- Test: `otter/tests/e2e/cli/check.sh` (after the
  `inspect JSON exposes host-fs label` check, ~line 1478) and
  `otter/tests/golang/check.sh`.

**Interfaces:**
- Produces
  `func desktopEntryExists(desktopEntryBaseDir, manager, containerName string, root bool) bool`.
  It is true when `<base>/applications/<manager>-<name>.desktop`
  exists, or the legacy `<name>.desktop` does, with the rootful prefix
  applied when `root`.
- `inspect --json` gains `"custom_home": bool` (true when
  `ContainerCustomHomeSource != ""`) and `"entry": bool`, placed after
  `home` and `locked` respectively.
- The table gains a `Custom Home` row (General, after `Home`) and a
  `Desktop Entry` row (Features, after `GPU`), both rendered with
  `boolToEnabledStr`.
- When `DesktopEntryBaseDir` is empty, it resolves from
  `userenv.LoadTargetUserEnvironment(ctx).DesktopEntryBaseDir`.

- [ ] **Step 1: Write the failing tests.**
  - Go probe `TestDesktopEntryExistsProbe` (package `commands`). It
    covers:
    - an empty temp dir gives false;
    - `applications/podman-box.desktop` gives true for
      `("podman","box",false)`;
    - legacy `applications/box.desktop` gives true;
    - the same file with `root=true` gives false.
  - e2e: `inspect phase5-inspect --json` asserts `"entry": false` and
    `"custom_home": false`. Then touch
    `$HOME/.local/share/applications/podman-phase5-inspect.desktop`,
    re-run, assert `"entry": true`, and remove the file.
- [ ] **Step 2:** Run `bash tests/golang/check.sh` and
  `bash tests/e2e/cli/check.sh`. Both should FAIL (undefined function;
  missing keys).
- [ ] **Step 3:** Implement the helper, the option, the fields and the
  rows.
- [ ] **Step 4:** Run `make build`, then both suites. Both should PASS.
- [ ] **Step 5:** Document both JSON fields and both table rows in
  `17.inspect.md`.
- [ ] **Step 6:** Commit
  `feat(inspect): report custom home and desktop entry state`.

### Task 3: `export --available`, `--bin` by name, `container.custom-home`

**Files:**
- Modify: `otter/internal/insidecontainer/assets/otter-init`: write the
  marker next to the rootful/rootless block (~line 182).
- Modify: `otter/internal/insidecontainer/assets/otter-export`:
  argparse, the new functions, dispatch, and the help box.
- Modify:
  - `otter/pkg/commands/assets/docs/03.Commands/12.export.md`;
  - the Custom Home concept page under `04.Concepts/`;
  - `04.Concepts/14.Storage & Layers.md` (the `--rm-home` wording:
    "a directory carrying the ownership marker written at creation",
    not "a directory otter created").
- Test: `otter/tests/python/check.py`

**Interfaces:**
- `CUSTOM_HOME_MARKER = "/usr/lib/otter/container.custom-home"`.
  otter-init does `touch` when `OTTER_CUSTOM_HOME` is non-empty, and
  `rm -f` otherwise.
- `def available_app_dirs(custom_home: bool) -> list[str]`:
  - Start from `desktop_data_dirs()`.
  - When `not custom_home`, drop any directory whose realpath is inside
    `realpath($HOME)`.
- `def list_available_apps(custom_home: bool) -> list[dict]` returns
  items `{"id","name","exec","icon","path","exported"}`, sorted by
  `name.lower()`.
  - Earlier dirs win on duplicate `id` (the file basename).
  - Skip a file when any of these hold:
    - it can't be read;
    - it has no `[Desktop Entry]` section;
    - `Type` is not `Application`;
    - `NoDisplay=true` or `Hidden=true`;
    - it contains `X-Otter-Export=app`.
  - `exported` is true when `path` is the `source` of any
    `scan_apps(owner_tuple())` record.
- CLI:
  - `-av/--available` lists apps as a length-aligned `NAME | ID | PATH`
    table, or the JSON array with `-j/--json`.
  - It is dispatched before the ownership and `host_home` checks, and
    needs only the in-container check.
  - Ownership is only used for `exported` (false when it is
    incomplete).
- `--bin NAME`: when the value is not absolute, resolve it with
  `shutil.which`. Error `Error: cannot find NAME in PATH.` with exit
  code 127 when it isn't found. Absolute paths behave exactly as
  before.

- [ ] **Step 1: Add `check_export_available()` to
  `tests/python/check.py`.** In a temp dir:
  - Build `sys/applications/` with:
    - `good.desktop` (Type=Application, Name=Good);
    - `hidden.desktop` (NoDisplay=true);
    - `link.desktop` (Type=Link);
    - `broken.desktop` (no section);
    - `ours.desktop` (`X-Otter-Export=app`).
  - Build `home/.local/share/applications/homeapp.desktop`.
  - Build `home/.local/share/flatpak/exports/share/applications/flat.desktop`.
  - Run otter-export with `-I --available --json` and env:
    - `container=podman`, `CONTAINER_ID=probe`, `HOME=<home>`;
    - `XDG_DATA_DIRS=<tmp>/sys:<home>/.local/share/flatpak/exports/share`.
  - Assert the ids equal `["good.desktop"]` and every item has the six
    keys.
  - Then copy the script to the temp dir, with
    `/usr/lib/otter/container.custom-home` replaced by a temp file that
    exists. Re-run it, and assert the ids include `homeapp.desktop` and
    `flat.desktop`.
  - Also assert that `--bin no-such-binary-xyz` exits 127 with
    `cannot find no-such-binary-xyz in PATH`.
- [ ] **Step 2:** Run `python3 tests/python/check.py`. It should FAIL at
  `check_export_available`.
- [ ] **Step 3:** Implement the marker in otter-init, the functions,
  the flags, `--bin` resolution, and the help box rows (Management
  group, length order: `--available`, then `--json` in Extras or
  Management, borders unchanged).
- [ ] **Step 4:** Run `python3 tests/python/check.py` and
  `bash tests/shellcheck/check.sh`. Both should PASS.
- [ ] **Step 5: Docs.**
  - `12.export.md`: add the options table rows and sections for
    `--available` and `--json`, the custom-home rule, and the
    `--bin` name resolution.
  - The Custom Home page: describe the `container.custom-home` marker.
  - The Storage page: apply the wording fix.
- [ ] **Step 6:** Commit
  `feat(export): list exportable apps with --available` (otter-init
  marker included).

### Task 4: Install Holt dependencies and the native rebuild

**Files:** Modify `holt/package.json` and `holt/package-lock.json`.

- [ ] **Step 1:** In `holt/`, run `npm ci`, then
  `npm install node-pty @xterm/xterm @xterm/addon-fit` and
  `npm install -D @electron/rebuild`.
- [ ] **Step 2:** Add the script
  `"postinstall": "electron-rebuild -f -w node-pty"`. Run
  `npm run postinstall`; it should exit 0.
- [ ] **Step 3:** Run `npm run build`. It should PASS.
- [ ] **Step 4:** Commit `build(holt): add terminal dependencies`.

### Task 5: Holt main-process bridge

**Files:**
- Modify: `holt/electron/main.ts`
- Modify: `holt/electron/preload.ts`
- Modify: `holt/src/types.ts`

**Interfaces (Produces, in `OtterApi`):**
- `exec(args: string[], input?: string): Promise<ExecResult>`, where
  `ExecResult = { stdout: string; stderr: string; exitCode: number | null }`.
  - Always resolves, logged like `run`.
  - The `otter` command is implicit.
- `stream(args: string[]): Promise<number>`, with
  `onStreamLine(cb: (id: number, line: string) => void): () => void`,
  `onStreamEnd(cb: (id: number, code: number | null) => void): () => void`
  and `stopStream(id: number): Promise<void>`.
- `term`:
  - `spawn(name: string, cols: number, rows: number): Promise<number>`
  - `attach(id: number): Promise<string>`: replays up to 256 KiB of
    buffered output.
  - `write(id: number, data: string): Promise<void>`
  - `resize(id: number, cols: number, rows: number): Promise<void>`
  - `kill(id: number): Promise<void>`
  - `killFor(name: string): Promise<void>`
  - `list(): Promise<{ id: number; name: string; exited: boolean }[]>`
  - `onData(cb: (id: number, data: string) => void): () => void`
  - `onExit(cb: (id: number, code: number) => void): () => void`
- `pickFile(opts: { title: string; save?: boolean; defaultPath?: string; filters?: { name: string; extensions: string[] }[] }): Promise<string | null>`
- Types:
  - `ContainerState = 'running' | 'paused' | 'stopped' | 'created' | 'other'`;
    `DataContainer.state: ContainerState`.
  - `InspectInfo` mirrors the inspect JSON fields, including
    `custom_home` and `entry`.
  - `DoctorReport` and `DoctorCheck` follow Task 1.
  - `AvailableApp` follows Task 3.
  - `ExportRecord` follows `otter index list --json`: `version, kind,
    owner{container,manager,rootful}, path, icon?, source?, requested?,
    original_name?, created_at?, updated_at?`.
  - `ActionEnvelope` and `ActionResult` follow
    `otter/pkg/commands/action_result.go`.

- [ ] **Step 1: Implement the pieces.**
  - `exec`: reuse `runCommand`'s spawn and logging, but resolve with
    the exit code.
  - `stream`: spawn `otter` with `enforceRootlessArgs`, send each
    stdout line, and keep children in a `Map` killed by `stopStream`
    and when the window closes.
  - `term`: use node-pty `spawn('otter', enforceRootlessArgs(['enter', name]), { name: 'xterm-256color', cols, rows, cwd: os.homedir(), env: process.env })`,
    with a per-session ring buffer.
  - Kill every pty and every stream on `BrowserWindow` `closed`.
  - Add `'assemble'` handling to `enforceRootlessArgs`, mirroring
    `registry`: put `--root=false` after the `create`/`remove`
    subcommand.
- [ ] **Step 2:** Run `npm run build`. It should PASS.
- [ ] **Step 3:** Commit
  `feat(holt): add exec, streaming, terminal and file dialog bridges`.

### Task 6: Container details page

**Files:**
- Create: `holt/src/pages/Container.tsx` (page shell, header actions,
  tabs).
- Create:
  - `holt/src/components/container/OverviewTab.tsx`
  - `holt/src/components/container/TerminalTab.tsx`
  - `holt/src/components/container/LogsTab.tsx`
  - `holt/src/components/container/HealthTab.tsx`
  - `holt/src/components/container/RemoveDialog.tsx`
- Create: `holt/src/otterJson.ts`, with
  `runJson<T>(args: string[]): Promise<T>` (uses `exec`, parses stdout,
  and throws with stderr when stdout isn't JSON) and
  `envelopeError(env: ActionEnvelope): string | null`.
- Modify:
  - `holt/src/App.tsx`: route `/container/:name`, lazy-loaded.
  - `holt/src/pages/Home.tsx`: use `c.state`, delete
    `containerState()`, and add a "Details" button in each expanded
    row linking to `/container/<name>`.
  - `holt/src/useOtterEvents.ts`: add `upgrade`, `lock`, `unlock`,
    `entry`, `restore`, `assemble` and `backup` to `CHANGE_ACTIONS`.

**Interfaces:**
- **Header actions**, each `otter <cmd> --json <name>`, then reload
  `inspect`:
  - start/stop/restart/pause (state-gated as on Home);
  - `upgrade`, `lock`/`unlock` (from `locked`);
  - `entry` / `entry --delete` (from `entry`);
  - remove (`RemoveDialog`).
- `RemoveDialog`:
  - runs `remove --json [--force] [--rm-home] <name>`;
  - "Force (stop if running)" is shown when not stopped, and "Also
    delete custom home" only when `custom_home`;
  - on success, `term.killFor(name)` and navigate to `/`.
- `OverviewTab`: grouped read-only fields from `InspectInfo`.
- `TerminalTab`:
  - session sub-tabs from `term.list()` filtered by name, plus a "New
    session" button;
  - xterm with FitAddon, replaying `attach(id)` on mount;
  - a `ResizeObserver` calls `fit()` and then `term.resize`;
  - sessions survive unmount.
- `LogsTab`:
  - `exec(['journal','--tail','500',name])` in a monospace scroll box;
  - the Follow switch runs `stream(['journal','--follow','--tail','0',name])`
    and stops on toggle-off or unmount.
- `HealthTab`:
  - "Run checks" runs `exec(['enter',name,'--','otter','doctor','--json'])`
    and parses a `DoctorReport` whatever the exit code;
  - a list with icons per status, and an "info" chip when
    `informational`.

- [ ] **Step 1:** Implement the files above.
- [ ] **Step 2:** Run `npm run build`. It should PASS.
- [ ] **Step 3: Manual check.**
  - Create `holt-probe` (`otter create holt-probe --image alpine --json`).
  - Confirm `otter enter holt-probe -- otter doctor --json | python3 -m json.tool`
    succeeds; this is Review Focus 1.
  - Launch Holt (`PATH=../otter/bin:$PATH npm start`) and exercise each
    tab and action on `holt-probe` only.
- [ ] **Step 4:** Commit
  `feat(holt): add container details page with terminal, logs and health`.

### Task 7: Apps & Binaries tab

**Files:**
- Create: `holt/src/components/container/AppsTab.tsx`
- Modify: `holt/src/pages/Container.tsx` (add the tab).

**Interfaces:**
- Apps list: `runJson<AvailableApp[]>(['enter',name,'--','otter','export','--available','--json'])`,
  with a filter box.
  - The toggle runs `exec(['enter',name,'--','otter','export','--app',app.path,'--skip-ask'])`,
    or adds `--delete` to unexport.
  - Exported apps get a Refresh action (`--refresh`).
  - Icons: the host icon from the matching `ExportRecord.icon` when
    exported, otherwise a generic `AppsOutlined` icon.
- Binaries:
  - list `runJson<ExportRecord[]>(['index','list','--json'])` filtered
    to `kind === 'binary' && owner.container === name && !owner.rootful`;
  - Unexport runs `exec(['index','delete',record.path])`;
  - an "Export binary" field runs
    `exec(['enter',name,'--','otter','export','--bin',value])`.
- Re-fetch both lists after every action, and notify with the
  stderr/stdout on non-zero exit.

- [ ] **Step 1:** Implement.
- [ ] **Step 2:** Run `npm run build`. It should PASS.
- [ ] **Step 3: Manual check on `holt-probe`.** Export a binary by name
  (`sh`), see it listed, then unexport it.
- [ ] **Step 4:** Commit `feat(holt): manage exported apps and binaries`.

### Task 8: Clone, backup/restore, assemble, cleanup

**Files:**
- Create: `holt/src/components/container/CloneDialog.tsx`
  - runs `create --json --clone <name> <newName>`;
  - uses `runStream` for progress, like `Create.tsx`.
- Create: `holt/src/components/container/BackupDialog.tsx`
  - `pickFile({save:true, defaultPath:`${name}.ocb`, filters:[{name:'Otter backup', extensions:['ocb','ocx','ocl']}]})`;
  - then `backup --json --output <path> [--no-home] <name>`;
  - warns that backup refuses running containers when `state` is
    `running`.
- Create: `holt/src/pages/Restore.tsx`
  - pick a file, then preview with `restore --json --no-apply [--name N] <archive>`;
  - then apply, with the same flags plus optional `--replace` and
    `--replace-home`.
- Create: `holt/src/pages/Assemble.tsx`
  - pick a `.toml` or `.ini` file, choose create/remove, and an optional
    "Replace existing" toggle (create only);
  - run with `--no-apply --json` first, then apply;
  - show the per-result list from the `ActionEnvelope`.
- Create: `holt/src/pages/Cleanup.tsx`
  - runs `cleanup --json --no-apply [--images]`, lists the planned
    results, then applies.
- Modify:
  - `holt/src/pages/Container.tsx`: header Clone and Backup buttons;
  - `holt/src/App.tsx`: routes `/restore`, `/assemble` and `/cleanup`,
    with nav items for Assemble and Restore under Registry, and
    Cleanup in the bottom nav above Verbose.

- [ ] **Step 1:** Implement.
- [ ] **Step 2:** Run `npm run build`. It should PASS.
- [ ] **Step 3: Manual check.**
  - Stop `holt-probe`, back it up to the scratchpad, preview a restore
    as `holt-probe-2`, and apply it.
  - Clone `holt-probe`, and run a cleanup preview only.
  - Remove `holt-probe*`.
- [ ] **Step 4:** Commit
  `feat(holt): add clone, backup, restore, assemble and cleanup`.

### Task 9: Holt README and final verification

**Files:** Modify `holt/README.md`: describe the screens, the
`postinstall` native rebuild, and the rootless-only scope.

- [ ] **Step 1:** Update the README.
- [ ] **Step 2: Run every check.** All must exit 0 with 0 lint issues.
  - `cd otter && make build`
  - `python3 tests/python/check.py`
  - `bash tests/golang/check.sh`
  - `bash tests/e2e/cli/check.sh`
  - `bash tests/shellcheck/check.sh`
  - markdownlint
  - `cd ../holt && npm run build`
- [ ] **Step 3:** Commit `docs(holt): describe the full feature set`.
