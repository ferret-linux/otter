# Otter daemon plan 6: Holt live updates

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Holt's box lists follow the user daemon's stream, so a box
started, stopped, created or removed anywhere shows up without Refresh,
and Holt keeps working, read-only refresh included, while the daemon is
away.

**Architecture:** Electron's main process runs one `otter daemon watch
--json` per window through an electron-free module, `electron/liveList.ts`:
it decodes stdout's UTF-8 lines in bounded buffers, keeps stderr apart as
diagnostics, applies snapshots and changes to the window's rows, marks
rows stale when their scope fails or the stream goes, and starts the
client again with bounded backoff. The renderer reads that state once and
then gets it again after each change, coalesced, and filters it per view;
changing views starts no new subscription. With no daemon, the renderer
shows the connection state and offers a read-only refresh through `otter
list`, whose result is dropped when a stream has taken over meanwhile.

**Tech Stack:** TypeScript, Electron IPC, React; Node 26 for the fixture
test.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md`
("Holt", the stream's JSON in "CLI", plan item 6).

## Global Constraints

- Holt shows rootless rows only: the configured engine's, or every
  engine's in the All engines view. The configured engine is
  `container-manager` from `otter settings get`; with `autodetect` it is
  the first of podman, nerdctl and docker, autodetect's documented order,
  that the stream covers. The stream sorts scopes by engine name, so
  its order can't be used.
- One watch client per window, started when the window's renderer first
  asks and killed when the window closes. The daemons keep running.
- stdout is decoded as UTF-8 across chunks; a line over 64 Mi characters
  ends the client as a protocol error. stderr lines are diagnostics, never JSON.
- A snapshot replaces every row; a change adds or replaces `results`,
  drops `removed`, and replaces the listed `scopes` and their `errors`.
- Retry after 1 s, doubling to at most 30 s; a snapshot resets it.
- The fallback is `otter list --root=false --json`, with
  `--all-managers` for the All engines view.

## Review Focus

1. A multi-byte character or a JSON line split across stdout chunks is
   decoded once and whole.
2. A renderer that asks after the first snapshot arrived still gets it.
3. Rows of a failed scope, and every row after the stream ends, are shown
   stale, not dropped.
4. A fallback result that returns after a stream reconnected is dropped.
5. Closing the window ends its client; no client outlives its window.

---

### Task 1: the live list in the main process

**Files:** create `holt/electron/liveList.ts`; test
`otter/tests/holt/check.sh` with a fake `otter`, run by `make tests-local`
and shellchecked.

`LineDecoder` turns byte chunks into whole lines with a `TextDecoder` in
stream mode. `applyUpdate(state, update)` applies a snapshot or change.
`LiveList` spawns the client, feeds stdout and stderr, tracks
`connection` (`connecting`, `live`, `retrying`, `unavailable`), marks
stale rows, retries with backoff, and calls back on every change.

- [x] Fixture test: chunks splitting a line and a UTF-8 character,
  stderr diagnostics, first snapshot, a change, a failed scope's rows
  stale, the client exiting and coming back, `daemon_unavailable`.
- [x] Implement; Holt's build passes; commit.

  The test compiles `liveList.ts` alone with Holt's `tsc` and drives it
  under Node; it is skipped without Node or `holt/node_modules`, as Holt
  isn't built in CI. Mutants of the UTF-8 streaming, stale marking,
  snapshot reset, unavailable state and stop are each caught.

### Task 2: wiring and views

**Files:** `holt/electron/main.ts`, `holt/electron/preload.ts`,
`holt/src/types.ts`, a `holt/src/useLiveBoxes.ts` hook, `Home.tsx`,
`Console.tsx`, `Container.tsx`, `holt/README.md`.

`live:get` returns the window's state, starting its client;
`live:state` pushes it again after changes, at most every 100 ms. Home and
Console filter it per view and replace their list calls and busy polling;
the container page reads its row's state to inspect again. Stale rows are
dimmed; the connection state shows with Refresh when the stream is away.

- [x] Implement; Holt's build passes; run Holt against the real daemon
  and with it stopped; commit.

  Run headless (`--ozone-platform=headless`, page text read over the
  DevTools protocol) with a scratch HOME and config and a scratch user
  daemon over rootless podman: one watch client per window; a box
  created, started and removed from a terminal appeared, changed and went
  without a refresh; the All engines view started no client; with the
  daemon killed rows showed "last known" and Refresh listed read-only;
  Holt reconnected when the daemon came back; closing Holt ended its
  client. While the stream is away, Home and Console list once when they
  have nothing to show, and again after Holt's own commands and while a
  box is changing. The fixture test now kills its fake clients on exit.
- [ ] Tick "Live updates" in `parity-to-do.md`; commit.
