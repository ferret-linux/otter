# otter modify: change a box without recreating it

Status: design, written from the decisions agreed in the foundation and clone
conversations; the user asked for it to be built without further questions.
Scope: otter (CLI, providers, docs, tests).

This is project 3 of 4 (foundation, clone, **modify**, ephemeral).

## Why

Some choices made at `otter create` can be changed on a box that exists, with
no recreation: resource limits the engine can update live, and the home, which
every box mounts through its home anchor. Today the only way to change any of
them is to remove the box and make it again, or clone it with an override.

## Goals

- One command, `otter modify` (`mod`, `md`), for every change that needs no
  recreation.
- Resource limits change live, on a running or a stopped box: `--memory`,
  `--swap`, `--cpu-threads`, `--cpuset`, `--pids-limit`.
- The home changes by re-pointing the anchor: a custom home moves to another
  folder (`--home`), or switches to your real home (`--shared-home`), or back.
- The home mapping on rootless docker and nerdctl can be switched
  (`--home-mapping`).
- `--no-apply` shows each change, from what to what, and when it applies.
- `--json` for Holt and scripts.

## Non-goals

- Anything that needs recreation: hostname, shell, volumes, GPU, init, unshare
  flags, additional flags, image, platform, packages, hooks. Those are
  `otter clone --from box` (or `--from image`) with the new option; modify does
  not take those flags at all, and its docs point to clone.
- Moving or merging home data: changing the home only re-points the anchor.
  Moving files is the user's job (agreed in the foundation design).
- Rename: the anchor path contains the name.
- Removing a limit. A limit can be changed, not dropped; a box without limits
  is a clone with the limit flags left out.
- Ephemeral on/off and policy. They join modify as `--ephemeral <policy>` and
  `--no-ephemeral` in project 4, which owns the ephemeral marker.

## Constraints

- Rootless and rootful, podman, docker and nerdctl.
- No backwards compatibility (pre-v1).
- Flags and rows in length order in `.help` files and `.md` tables.
- Go tests are overlay probes in `tests/golang/check.sh`.

## Approaches considered

1. **Recreate in place for everything** (commit, create with the new options,
   swap). Rejected for this command: slow, and not needed for the changes
   below. Clone already covers recreation.
2. **Engine `update` for limits, anchor re-point for the home** (chosen).
   Every engine supports `update --memory --memory-swap --cpus --cpuset-cpus
   --pids-limit` on running and stopped containers. The anchor was built so a
   home can change by re-pointing it (foundation design, section 2), and
   otter-init re-reads it on every start.

## The command

```text
otter modify ╷ mod ╷ md   Change a box without recreating it
```

It joins the Management group in `otter.help`, in name length order.

`otter modify [options] <box>`: one box per call.

| Flag | Short | Change | Applies |
| --- | --- | --- | --- |
| `--home <path>` | `-o` | Use this folder as the box's home | next start |
| `--json` | `-j` | Output as JSON | |
| `--swap <size>` | `-w` | Swap limit | now |
| `--root` | `-r` | A rootful box | |
| `--cpuset <cpus>` | `-cs` | CPUs the box may use | now |
| `--memory <size>` | `-m` | Memory limit | now |
| `--restart` | `-rs` | Restart a running box so a next-start change applies now | |
| `--no-apply` | `-na` | Show the changes, make none | |
| `--pids-limit <n>` | `-pl` | Process limit | now |
| `--cpu-threads <n>` | `-t` | CPU limit | now |
| `--shared-home` | `-sh` | Use your real home | next start |
| `--home-mapping <mode>` | `-hm` | Home mapping on rootless docker/nerdctl | next start |

Values are validated exactly as `create` validates them. At least one change
is required; a call with none is a usage error.

### Limits

- `--memory` and `--swap` are applied together, since the engine takes
  memory-plus-swap: the one not given keeps the box's current value, read
  from the engine. `--swap` needs a memory limit, given now or already set.
- `--cpu-threads` maps to the engine's `--cpus`, `--cpuset` to
  `--cpuset-cpus`, as create does.
- One engine `update` call carries every limit change. A stopped box takes the
  new limits at its next start; a running one at once. Either way they show in
  `inspect` immediately, because otter reads limits from the engine.

### Home

- `--home <path>`: the path must be absolute. It is made if missing and gets
  the custom-home ownership marker naming this box, as `create --home` does.
  The anchor is re-pointed at it.
- `--shared-home`: the anchor is re-pointed at your real home.
- `--home` and `--shared-home` can't be combined. Asking for the home the box
  already has is not a change.
- The old home is left where it is, and keeps its files.
- A running box keeps the home it started with until it starts again;
  `--restart` restarts it now. Without `--restart`, the output says the change
  waits for the next start.

### Home mapping

`--home-mapping auto|acl|fuse|chown` rewrites the `home-mapping` marker. It is
refused on engines that map the user themselves (podman, rootful engines),
where the choice does nothing, with the same wording `create` uses for its
warning. It applies at the next start.

### Refusals (all before any change)

- A box that doesn't exist, or is broken (setup failed).
- A box being removed or restarted by another otter process (the op lock).
- No change asked for, or an invalid value.
- `--restart` with nothing that applies at the next start.

A locked box can be modified: the lock guards against removal and upgrade, and
modify removes nothing.

### Output

Human: one line per change, `memory: 4g → 8g (now)`, `home: ~/boxes/a →
~/boxes/b (next start)`, then `restarted` when it was.

`--json`: one line, `{"name", "dry_run", "changes": [{"option", "from", "to",
"applies"}], "restarted"}`, with `applies` `now` or `next_start`. A failure
prints `{"error": "..."}` and exits nonzero, as clone does.

### Order of a modify

Under the box's op lock: validate and plan (every refusal) → engine `update`
for the limits → home and home-mapping changes → restart if asked. If the
update fails, nothing else is changed. If a home step fails after the update,
the error says which changes were made.

## Docs, help, tests

- `otter_modify.help`; the command page `03.Commands/NN.modify.md` (six-letter
  pages, renumbering the later ones); `otter.help` row; tutorials that say "you
  must recreate the box to change its limits or home" point to modify.
- Go probes: the plan for each flag (from → to, applies), memory/swap
  combining, refusals with no engine call, the update arguments per engine,
  the home re-point (anchor and ownership marker), `--restart`.
- Fake-engine CLI checks: aliases, `--no-apply --json`, refusals.
- Real-engine `tests/e2e/ci/modify.sh` on the alpine job of every mode: limits
  change live on a running box and show in inspect; a home re-point and a
  switch to the shared home and back apply at the next start; `--restart`;
  `--home-mapping` on rootless docker/nerdctl.

## Calls made in this design (not from the user)

- `--restart` instead of always restarting, so a running box is never
  interrupted unasked.
- No limit removal.
- Locked boxes can be modified.
- The JSON shape (one line, as clone's).
- `--home-mapping` included, since the home-mapping design names modify as
  the way to switch it.
