<!-- markdownlint-disable MD010 MD013 MD032 -->
# Holt Console and otter's Nine States Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** otter reports one of nine container states everywhere, gains `enter --wait` and an honest broken error; Holt gains a Console page and treats broken containers as remove-only.

**Architecture:** A state resolver in `pkg/commands` combines the engine's status text (parsed in `containermanager`), a reserved otter-init exit code, the in-container ready marker, and a per-container operation lock (`pkg/oplock`). `list`/`inspect` print only that state. Holt's Console runs `otter enter --wait` in a pty and stores its container layout in Holt's own settings file.

**Tech Stack:** Go 1.27 + urfave/cli v3, POSIX sh (otter-init), Python 3.9 test harness; Electron 45, React 19, MUI 9, xterm.js, node-pty.

**Spec:** `docs/superpowers/specs/2026-12-07-holt-console-design.md`

## Global Constraints

- States, exactly: `created`, `starting`, `running`, `restarting`, `stopping`, `paused`, `stopped`, `removing`, `broken`. No `other`.
- Engine status text never appears in output; `status` is removed from `list --json`, `list --all-managers --json` and `inspect --json`.
- `enter` without `--wait` behaves as today (initializing error stays).
- Broken error text: `container '<name>' is broken: its first-time setup failed; remove and recreate it (see 'otter journal <name>')`.
- Reserved otter-init exit code: `70` (`EX_SOFTWARE` from `sysexits.h`).
- Parallelism only in `list`'s ready checks (bounded to 8); never in `enter`/`start`/other interactive paths.
- Holt is rootless only; the Console pty only ever runs `otter enter --wait <name>`.
- Holt groups/order are stored in Holt's settings file, never in otter.
- No in-tree `*_test.go`: Go tests are overlay probes in `otter/tests/golang/check.sh`.
- New flags/rows go in length order in `.help` boxes and `.md` tables.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Never push.

## Review Focus

1. A container stopped with Ctrl+C/`otter stop` exits 137/143, not 70: it must read `stopped`, never `broken`.
2. A leftover ops file from a killed `otter remove` must not make `list` report `removing`.
3. `list` with no running containers must make zero exec calls (no ready checks on stopped ones).
4. Removing a container that has open Console sessions must close them and drop it from the saved layout without breaking the list.
5. Console "Enter again" after `exit` must never show a host prompt, even when `otter enter` itself fails (e.g. broken).

---

### Task 1: State core — engine parsing, op locks, resolver

**Files:**
- Modify: `otter/pkg/containermanager/types.go` (replace `State()` and the `State*` consts)
- Create: `otter/pkg/oplock/oplock.go`
- Create: `otter/pkg/commands/state.go`
- Test: `otter/tests/golang/check.sh` (three new probes)

**Interfaces:**
- Produces (containermanager): consts `StateCreated, StateStarting, StateRunning, StateRestarting, StateStopping, StatePaused, StateStopped, StateRemoving, StateBroken`; `const BrokenExitCode = 70`; `func ParseEngineStatus(status string) (state string, exitCode int)` — `state` is the engine-only state (`created|running|restarting|stopping|paused|stopped|removing`), `exitCode` is the number in `Exited (N)` or `-1`. `Container.State()` is deleted.
- Produces (oplock): `func Hold(containerID, op string) (release func(), err error)` (exclusive flock on `<dir>/<containerID>`, writes `op`); `func Current(containerID string) (op string, held bool)` (non-blocking shared flock; `held` only while a live holder exists); `<dir>` = `$XDG_RUNTIME_DIR/otter/ops`, fallback `os.TempDir()/otter-<uid>/ops`, created `0o700`; symlinked dir or file refused like `pkg/config/lock.go`.
- Produces (commands): `func ResolveState(engineState string, exitCode int, op string, opHeld bool, ready func() (setupDone, borked bool)) string` — precedence: held op → op; `stopped` with exitCode 70 → `broken`; `running` → `ready()`: borked → `broken`, !setupDone → `starting`, else `running`; otherwise engineState. `ready` is called only for `running`.

- [ ] **Step 1: Write the failing probes** (append to `check.sh`, same overlay pattern as `TestDesktopEntryExistsProbe`):

```go
// package containermanager
func TestParseEngineStatusProbe(t *testing.T) {
	cases := map[string]struct{ state string; code int }{
		"Up 2 hours": {"running", -1}, "Up 5 minutes (Paused)": {"paused", -1},
		"Exited (0) 3 hours ago": {"stopped", 0}, "Exited (70) 1 minute ago": {"stopped", 70},
		"Exited (143) 9 minutes ago": {"stopped", 143}, "Created": {"created", -1},
		"configured": {"created", -1}, "Stopping": {"stopping", -1},
		"Restarting (1) 5 seconds ago": {"restarting", -1}, "Removal In Progress": {"removing", -1},
		"Removing": {"removing", -1}, "Dead": {"stopped", -1}, "": {"stopped", -1},
	}
	for in, want := range cases {
		if s, c := ParseEngineStatus(in); s != want.state || c != want.code {
			t.Errorf("%q: got %s/%d want %s/%d", in, s, c, want.state, want.code)
		}
	}
}
// package oplock
func TestOplockProbe(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if _, held := Current("abc"); held { t.Fatal("held before Hold") }
	release, err := Hold("abc", "removing")
	if err != nil { t.Fatal(err) }
	// a second process is simulated by a fresh fd inside Current
	if op, held := Current("abc"); !held || op != "removing" { t.Fatalf("got %q %v", op, held) }
	release()
	if _, held := Current("abc"); held { t.Fatal("held after release") }
}
// package commands
func TestResolveStateProbe(t *testing.T) {
	never := func() (bool, bool) { t.Fatal("ready check on non-running"); return false, false }
	if got := ResolveState("stopped", 70, "", false, never); got != "broken" { t.Fatal(got) }
	if got := ResolveState("stopped", 143, "", false, never); got != "stopped" { t.Fatal(got) }
	if got := ResolveState("running", -1, "restarting", true, never); got != "restarting" { t.Fatal(got) }
	if got := ResolveState("stopped", -1, "removing", false, never); got != "stopped" { t.Fatal(got) }
	if got := ResolveState("running", -1, "", false, func() (bool, bool) { return false, false }); got != "starting" { t.Fatal(got) }
	if got := ResolveState("running", -1, "", false, func() (bool, bool) { return true, false }); got != "running" { t.Fatal(got) }
	if got := ResolveState("running", -1, "", false, func() (bool, bool) { return false, true }); got != "broken" { t.Fatal(got) }
}
```

- [ ] **Step 2: Run** `bash tests/golang/check.sh` — Expected: FAIL (undefined `ParseEngineStatus`, `Hold`, `ResolveState`).
- [ ] **Step 3: Implement** the three units above. Keep every existing `State()` caller compiling by switching it to `ParseEngineStatus` (Task 3 replaces them with the resolver); delete `StateOther`.
- [ ] **Step 4: Run** `bash tests/golang/check.sh` — Expected: all `ok`, including golangci-lint.
- [ ] **Step 5: Commit** `feat(state): add engine status parsing, operation locks and the state resolver`.

### Task 2: Broken containers — otter-init exit code and honest errors

**Files:**
- Modify: `otter/internal/insidecontainer/assets/otter-init` (borked check at start: `exit 70`; EXIT trap: on failure `exit 70` after marking borked)
- Modify: `otter/pkg/containermanager/providers/errors.go` / `engine.go` (setup watcher: a `container is borked` or trap failure line returns the broken error)
- Modify: `otter/pkg/commands/enter.go`, `otter/pkg/commands/start.go`
- Create: `otter/pkg/commands/broken.go` — `func BrokenError(name string) error` with the exact Global Constraints text
- Test: `otter/tests/python/check.py` (`check_init_broken_exit_code`), `otter/tests/golang/check.sh` (`TestBrokenErrorProbe`)
- Docs: `pkg/commands/assets/docs/09.Hidden APIs.md` (reserved code 70), `03.Commands/07.enter.md`, `03.Commands/08.start.md` (or the start page's actual name)

**Interfaces:**
- Consumes: `containermanager.BrokenExitCode` (Task 1).
- Produces: `commands.BrokenError(name string) error`; enter/start check `IsBroken` before entering: `func (c *EnterCommand) isBroken(ctx, name, inspect) bool` = stopped with `InspectResult.ContainerExitCode == 70`, or running with `container.borked` present (via `FileExistsInContainer`).
- Adds `ContainerExitCode int` to `containermanager.InspectResult`, filled from `State.ExitCode` by podman, docker and nerdctl inspect parsers.

- [ ] **Step 1: Failing tests.** Python: extract otter-init's borked-check block and trap, run under `sh` with a temp marker dir; assert exit code `70` when the marker exists and when a command after the trap fails, and `0` on success. Go probe: `BrokenError("box").Error()` equals the constraint text with `box`.
- [ ] **Step 2: Run** `OTTER_BIN=bin/otter python3 tests/python/check.py` and `bash tests/golang/check.sh` — Expected: FAIL on the two new checks.
- [ ] **Step 3: Implement.** `enter` checks broken before starting and before the setup-done check; `start` returns `BrokenError` when the setup watcher hits the borked marker line. Inspect parsers read `State.ExitCode`.
- [ ] **Step 4: Run** both suites and `make build` — Expected: PASS. Live: create a throwaway container, `podman exec` it to `touch /usr/lib/otter/container.borked`, `otter stop` it, `otter start` it → exit code 70 recorded; `otter enter` prints the broken error. Remove it.
- [ ] **Step 5: Commit** `feat(broken): reserve exit code 70 and report broken containers honestly`.

### Task 3: `list` and `inspect` show only the nine states

**Files:**
- Modify: `otter/pkg/commands/list.go` (JSON shapes drop `Status`; tables: `STATUS` column → `STATE`; `formatListStatus` replaced by `formatState(state) (string, func(string) string)`; resolve states for all rows)
- Modify: `otter/pkg/commands/inspect.go` (JSON drops `status`; the status row shows the state)
- Modify: `otter/pkg/commands/state.go` (add the list resolver)
- Test: `otter/tests/e2e/cli/check.sh`, `otter/tests/golang/check.sh` (`TestResolveListStatesProbe`)
- Docs: `03.Commands` list and inspect pages, `05.Tutorials/20.Automating & Scripting Otter.md` (state table with all nine and their meaning)

**Interfaces:**
- Consumes: Task 1 (`ParseEngineStatus`, `oplock.Current`, `ResolveState`), `ContainerManager.IsSetupDone`, `FileExistsInContainer`.
- Produces: `func ResolveListStates(ctx context.Context, cm containermanager.ContainerManager, containers []containermanager.Container) map[string]string` (keyed by container ID; ready checks only for `running` rows, at most 8 concurrent, via `golang.org/x/sync/errgroup` with `SetLimit(8)` — promote x/sync to a direct dependency). `formatState`: `running` green `●`, `starting`/`restarting`/`stopping`/`removing` yellow `◐`, `paused` yellow `◑`, `created` teal `○`, `stopped` dim `○`, `broken` red `✕`.

- [ ] **Step 1: Failing tests.** Go probe with a fake manager counting `IsSetupDone` calls: rows `Up 1 hour`, `Exited (0)`, `Exited (70)` → states `running`/`stopped`/`broken`, exactly one ready call. e2e: `otter list --json` objects have keys `id,name,state,image` (no `status`); `inspect --json` has no `status`; a fresh running container reports `running`; the human `list` table header contains `STATE` and not `STATUS`.
- [ ] **Step 2: Run** `bash tests/golang/check.sh` and `bash tests/e2e/cli/check.sh` — Expected: FAIL on the new checks.
- [ ] **Step 3: Implement**, including `--all-managers` rows (resolver per scope; drop `Status` from `AllManagersListRow` and its sort key).
- [ ] **Step 4: Run** both suites plus `python3 tests/python/check.py` (help/doc goldens) — Expected: PASS.
- [ ] **Step 5: Commit** `feat(list,inspect): report otter's nine states instead of engine status`.

### Task 4: `restart` and `remove` hold operation locks

**Files:**
- Modify: `otter/pkg/commands/restart.go`, `otter/pkg/commands/remove.go`
- Test: `otter/tests/e2e/cli/check.sh`
- Docs: list/inspect pages (one line each: `restarting`/`removing` come from otter's own operations)

**Interfaces:**
- Consumes: `oplock.Hold(containerID, op)` (Task 1); container IDs from the inspect/list results these commands already have.
- Produces: `restart` holds `restarting` from before stop until after start; `remove` holds `removing` from its first step (unexport/entry cleanup) until the engine removal returns. Release on every return path (`defer release()`).

- [ ] **Step 1: Failing e2e test:** create a container; run `otter restart <name>` in the background; poll `otter list --json` every 0.2 s for up to 20 s; assert `restarting` is observed and `stopping`/`starting` is never observed for that name while the restart runs; after it ends, state is `running`. Same shape for `otter remove --force` → `removing` observed. A `kill -9` of a backgrounded `otter remove` mid-way leaves the state not `removing` on the next `list`.
- [ ] **Step 2: Run** `bash tests/e2e/cli/check.sh` — Expected: FAIL (`restarting` never observed).
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash tests/e2e/cli/check.sh` and `bash tests/golang/check.sh` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(restart,remove): report restarting and removing while otter works`.

### Task 5: `enter --wait`

**Files:**
- Modify: `otter/internal/cli/enter.go` (flag `--wait`, alias `w`, usage `Wait for setup to finish`), `otter/pkg/commands/enter.go` (`EnterOptions.Wait bool`)
- Modify: `otter/pkg/containermanager/interface.go` + providers: `WaitForSetup(ctx context.Context, containerName string) error` reusing the existing setup watcher that `Start` uses (same progress output, idle timeout, `OTTER_SETUP_TIMEOUT`)
- Modify: `otter/internal/cli/show-file/otter_enter.help` (row `--wait ┆ -w Wait for setup to finish`, length order), completions (`make completions`)
- Docs: `03.Commands/07.enter.md` (flag table row in length order, a `--wait` section, the initializing paragraph mentions `--wait`)
- Test: `otter/tests/e2e/cli/check.sh`

**Interfaces:**
- Consumes: Task 2's broken check (runs before waiting).
- Produces: `otter enter --wait NAME` — CLI contract Holt relies on.

- [ ] **Step 1: Failing e2e test:** create a container; `otter start <name> &`; after 1 s, `otter enter <name> -- true` exits non-zero with `is initializing`; `otter enter --wait <name> -- echo OK` prints `OK` and exits 0.
- [ ] **Step 2: Run** `bash tests/e2e/cli/check.sh` — Expected: FAIL (`flag provided but not defined: -wait`).
- [ ] **Step 3: Implement**, then regenerate completions.
- [ ] **Step 4: Run** e2e, `python3 tests/python/check.py` (help goldens), `bash tests/shellcheck/check.sh`, markdownlint — Expected: PASS.
- [ ] **Step 5: Commit** `feat(enter): add --wait for containers still setting up`.

### Task 6: Holt — nine states and remove-only broken containers

**Files:**
- Modify: `holt/src/types.ts` (`ContainerState` = the nine; drop `status` from `DataContainer`/`InspectInfo`)
- Create: `holt/src/containerState.ts` — `stateColor(state)`, `stateLabel(state)`, `isBusy(state)` (`starting|restarting|stopping|removing`), `canEnter(state)`
- Modify: `holt/src/pages/Home.tsx` (chip shows `stateLabel`, actions gated; broken → only Remove), `holt/src/pages/Container.tsx` (header actions disabled except Remove and Refresh when broken; Apps/Health tabs disabled when broken)

**Interfaces:**
- Produces: `containerState.ts` exports above, used by Tasks 7–8.

- [ ] **Step 1:** `npm run build` after changing `types.ts` — Expected: FAIL with type errors at every `.status` use (this is the failing check: the compiler lists every place to fix).
- [ ] **Step 2: Implement** until `npm run build` passes.
- [ ] **Step 3: Live check** (scratch harness): Home and container page for a running and a stopped container show `running`/`stopped`; a container made broken as in Task 2 shows a red `broken` chip with only Remove enabled. Remove the throwaway container.
- [ ] **Step 4: Commit** `feat(holt): show otter's nine states; broken containers are remove-only`.

### Task 7: Holt — Console backend

**Files:**
- Modify: `holt/electron/main.ts` (`term:spawn` runs `otter enter --wait <name>`; `holt:layout:get` / `holt:layout:set` persisting `consoleLayout.json` in `app.getPath('userData')`, written atomically via temp file + rename)
- Modify: `holt/electron/preload.ts`, `holt/src/types.ts` (`ConsoleLayout`)

**Interfaces:**
- Produces: `interface ConsoleLayout { groups: { id: string; name: string; collapsed: boolean; members: string[] }[]; ungrouped: string[]; sort: 'manual' | 'name' | 'state' }`; `window.otter.layout.get(): Promise<ConsoleLayout>`; `window.otter.layout.set(layout: ConsoleLayout): Promise<void>`. Invalid or missing file → empty layout `{groups: [], ungrouped: [], sort: 'manual'}`.

- [ ] **Step 1:** Add the `ConsoleLayout` type and the `window.otter.layout` declaration first; `npm run build` — Expected: FAIL (`layout` not implemented in preload).
- [ ] **Step 2: Implement** main + preload.
- [ ] **Step 3: Run** `npm run build` — Expected: PASS. Live: call `layout.set` then restart Holt, `layout.get` returns it; a corrupt file returns the empty layout.
- [ ] **Step 4: Commit** `feat(holt): console layout storage and enter --wait sessions`.

### Task 8: Holt — Console page

**Files:**
- Create: `holt/src/pages/Console.tsx` (two-pane layout)
- Create: `holt/src/components/console/ContainerList.tsx` (groups, sort, HTML5 drag and drop — no new dependency; create/rename/delete group)
- Create: `holt/src/components/console/ConsolePane.tsx` (per-state prompt, session tabs, xterm view reused from `TerminalTab`, "Session ended (exit N) — Enter again")
- Create: `holt/src/consoleLayout.ts` — `reconcileLayout(layout, names): ConsoleLayout` (drops missing names, appends new ones to `ungrouped`, removes duplicates)
- Modify: `holt/src/App.tsx` (sidebar "Console" after Create; route `/console` and `/console/:name` in `PAGE_PATTERNS`)
- Modify: `holt/src/pages/Container.tsx` (remove the Terminal tab; add "Open in Console" → `/console/<name>`); delete `holt/src/components/container/TerminalTab.tsx` after moving its xterm view into `ConsolePane`

**Interfaces:**
- Consumes: Tasks 6–7.
- Per-state prompt (spec): stopped/created → "Start & enter"; paused → "Resume & enter" (`otter unpause`, then spawn); starting → spawn immediately; stopping/restarting/removing → disabled button labelled with the state; broken → "This container is broken" + Remove (+ logs link `/container/<name>`).

- [ ] **Step 1:** Write `reconcileLayout` first with a throwaway Node check in the scratchpad (`node --experimental-strip-types`): missing names dropped, new names appended to `ungrouped`, a name in two groups kept once (first group wins). Run it — Expected: FAIL before the function exists, PASS after.
- [ ] **Step 2: Implement** the page and components; `npm run build` — Expected: PASS.
- [ ] **Step 3: Live check** with throwaway containers: stopped → Start & enter shows start-up then a shell; `exit` → "Session ended" → Enter again re-enters; a second session tab works; create a group, drag a container in, reorder, restart Holt → layout kept; remove a container with an open session → session closes and the container leaves the list; broken container → remove-only. No host prompt at any point. Remove all throwaway containers.
- [ ] **Step 4: Commit** `feat(holt): add the Console page`.

### Task 9: Docs and full verification

**Files:**
- Modify: `holt/README.md` (Console row in the screens table; Terminal row removed), `README.md` if it lists `list` output columns

- [ ] **Step 1:** Update docs.
- [ ] **Step 2: Run** from `otter/`: `make build`, `OTTER_BIN=bin/otter python3 tests/python/check.py`, `bash tests/golang/check.sh`, `bash tests/e2e/cli/check.sh`, `bash tests/shellcheck/check.sh`, markdownlint over all docs; from `holt/`: `npm run build` — Expected: all pass.
- [ ] **Step 3: Commit** `docs: describe the nine states and the Holt console`.
