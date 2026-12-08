# otter modify Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `otter modify` (`mod`, `md`) changes a box's limits live and its home or home mapping at the next start, with no recreation.

**Architecture:** a new `ContainerManager.Update` runs the engine's `update`; `commands.ModifyCommand` plans every change (from → to, when it applies) before making any, then updates limits, re-points the home anchor, rewrites the home-mapping marker and restarts on request. The CLI, help and docs follow clone's patterns.

**Tech Stack:** Go, urfave/cli v3, bash e2e.

**Spec:** `docs/superpowers/specs/2026-12-09-otter-modify-design.md`

## Global Constraints

- Rootless and rootful, podman, docker and nerdctl.
- No backwards compatibility.
- Flags and rows in length order in `.help` files and `.md` tables.
- Go tests are overlay probes in `otter/tests/golang/check.sh`; no in-tree `*_test.go`.
- `make tests && make lint` green before each commit; commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. `--swap` alone on a box with a memory limit keeps the memory; `--memory` alone keeps the swap.
2. A refused modify (bad value, broken box, nothing asked) makes no engine call and touches no anchor.
3. `--home` to the home the box already has is no change; `--home` and `--shared-home` together are refused.
4. A running box re-pointed without `--restart` keeps working, and the output says the change waits.
5. `--home-mapping` on podman or a rootful engine is refused.

---

### Task 1: Engine update

**Files:**
- Modify: `otter/pkg/containermanager/{interface,types}.go`, `otter/pkg/containermanager/providers/{engine,limits}.go`
- Test: `otter/tests/golang/check.sh`

**Interfaces:**
- Produces: `type UpdateOptions struct { Memory, Swap, Cpuset string; CPUThreads, PidsLimit int }` (zero = unchanged); `ContainerManager.Update(ctx, name string, opts UpdateOptions) error`; `func updateArgs(name string, opts UpdateOptions) ([]string, error)` building `update [--memory M --memory-swap T] [--cpus N] [--cpuset-cpus C] [--pids-limit P] name`, using `SwapLimit` for the total.

- [ ] **Step 1:** Probe `TestUpdateArgsProbe`: memory 2g + swap 1g → `--memory 2g --memory-swap 3g`; cpus 4 → `--cpus 4`; cpuset `0-1`; pids 64; empty options → error.
- [ ] **Step 2:** Run — fails.
- [ ] **Step 3:** Implement; every stub ContainerManager in probes that must satisfy the interface gains `Update`.
- [ ] **Step 4:** `make tests && make lint`.
- [ ] **Step 5:** Commit `feat(otter): engines update a container's limits`.

### Task 2: ModifyCommand

**Files:**
- Create: `otter/pkg/commands/modify.go`
- Test: `otter/tests/golang/check.sh`

**Interfaces:**
- Produces: `type ModifyOptions struct { Name, Memory, Swap, Cpuset, Home, HomeMapping string; CPUThreads, PidsLimit int; SharedHome, Restart, NoApply, Rootful, JSON bool }`; `type ModifyChange struct { Option, From, To, Applies string }` (JSON `option, from, to, applies`; applies `now` | `next_start`); `type ModifyResult struct { Name string; DryRun bool; Changes []ModifyChange; Restarted bool }` (JSON `name, dry_run, changes, restarted`); `NewModifyCommand(cfg, cm, progress)`, `Plan`, `Execute`, `Run(ctx, w, opts)`.

- [ ] **Step 1:** Probes with a recording stub manager: memory only keeps the recorded swap in the update; swap only keeps memory; swap with no memory anywhere → refused; home re-point writes the anchor and the ownership marker and reports `next_start`; shared home re-points to the user home; same home → no change → "nothing to change" error; `--home` + `--shared-home` refused; broken box refused; `--home-mapping` on a manager that doesn't need mapping refused; `--restart` on a running box ends with stop then start; `--no-apply` makes no update, no anchor change; refusals make no engine call.
- [ ] **Step 2:** Run — fails.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `make tests && make lint`.
- [ ] **Step 5:** Commit `feat(otter): modify changes limits, home and home mapping`.

### Task 3: CLI, help and docs

**Files:**
- Create: `otter/internal/cli/modify.go`, `otter/internal/cli/show-file/otter_modify.help`, `otter/pkg/commands/assets/docs/03.Commands/18.modify.md` (later pages renumber)
- Modify: `otter/internal/cli/root.go`, `otter/internal/cli/show-file/otter.help`, `otter/tests/python/check.py` (help file count), docs that tell users to recreate a box to change limits or the home
- Test: `otter/tests/e2e/cli/check.sh`

- [ ] **Step 1:** CLI cases: `modify`, `mod`, `md` with `--memory 8g --no-apply --json` show the change; no option → usage error; `--home` with `--shared-home` refused; `modify --help` prints the help file.
- [ ] **Step 2:** Run — fails.
- [ ] **Step 3:** Implement; page follows `11.clone.md`'s structure.
- [ ] **Step 4:** `make tests && make lint`; markdownlint clean.
- [ ] **Step 5:** Commit `feat(otter): modify command line, help and docs`.

### Task 4: Real-engine checks and CI

**Files:**
- Create: `otter/tests/e2e/ci/modify.sh`
- Modify: `.github/workflows/.tests.{x64,arm}.yml`, `otter/tests/scripts/check.sh`, `otter/tests/README.md`

- [ ] **Step 1:** `modify.sh` (structure of `clone.sh`, `otter-mod-*` names): memory, swap, cpus, cpuset and pids limits change on a running box and show in inspect and in the box's cgroup; `--home` to a new folder applies at the next start (a file there is seen), `--shared-home` and back; `--restart` applies it at once; `--home-mapping fuse` then `acl` on rootless docker/nerdctl; `--no-apply` changes nothing.
- [ ] **Step 2:** Run on podman, alone. Expected: `all modify steps passed`.
- [ ] **Step 3:** Run on rootless nerdctl, alone, after `free -h`.
- [ ] **Step 4:** CI step on the alpine job of every mode, its scripts check, README; commit `test(otter): real-engine modify checks`.
