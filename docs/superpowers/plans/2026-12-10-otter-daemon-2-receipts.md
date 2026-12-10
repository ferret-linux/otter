# Otter daemon plan 2: receipts and session accounting

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to
> implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** every otter session in a box is admitted with a host-issued token and
leaves start and end receipts in a host folder the box can write, so a
session's end counts toward its box's policy even when the host CLI that
started it is gone.

**Architecture:** a box gets a receipt folder in the owner's machine folder,
keyed by its creation token and mounted into the box. `otter enter` reserves
a token in the box's host record under the box lock, then runs the session
through an in-box helper that writes a start receipt, runs the command and
writes an end receipt. The host reconciles receipts into the record: a
completion counts once, toward the policy generation it was admitted under.

**Tech Stack:** Go, POSIX `sh` and Python 3.9 inside boxes, the six engine
modes.

**Spec:** `docs/superpowers/specs/2026-12-10-otter-daemon-design.md`
("Ephemeral state and session accounting", "Operation ownership").

## Global Constraints

- No backwards compatibility: boxes made before this plan need not work.
- All six modes work; rootless docker and nerdctl have no keep-id, so the box
  user is a host sub-UID and the host user is root in the box.
- In-box scripts are POSIX `sh` (busybox and GNU); in-box Python is 3.9.
- Receipts are untrusted input: bounded size, strict JSON, no symlinks,
  tokens matched against reservations, guest times only hints.
- Terminal, exit status and signal behaviour of sessions are unchanged.

## Review Focus

1. A session whose host CLI is killed (terminal closed, SIGKILL) still counts
   once its receipt or a confirmed exit is seen.
2. Two sessions ending at once both count, exactly once each.
3. An engine that refuses to start the session leaves no reservation that
   blocks removal forever.
4. `modify --ephemeral` on a box with an open session: that session blocks
   removal but does not count toward the new generation.
5. A receipt written by the box for a token the host never issued is
   ignored and does not crash or block reconciliation.

---

### Task 1: prove the receipt mount and helper

Run a throwaway spike, one engine mode at a time, before changing otter:
create an `otter-test-*` box with an extra bind mount of a scratch host
folder at `/usr/lib/otter/receipts`, then, as the box user and as box root,
write a file there and read it back on the host; on rootless docker and
nerdctl first grant the box user with `otter-home-map acl` from box root.
Repeat with a custom home and with `--unshare-host-fs`. Record per mode who
owns the written file on the host and whether the host user can read and
delete it.

- [x] Spike in all six modes; record the findings in this task.
- [x] Decide the in-box path and the grant from the findings.

Findings (a 0700 host folder, alpine, `--user 1000:1000` and `--user 0`):

| Mode             | Result                                               |
| ---------------- | ---------------------------------------------------- |
| podman rootless  | all steps passed                                     |
| podman rootful   | all steps passed                                     |
| docker rootful   | all steps passed                                     |
| docker rootless  | all steps passed                                     |
| nerdctl rootless | all steps passed                                     |
| nerdctl rootful  | all but `dip --clone` (nerdctl commit, known before) |
