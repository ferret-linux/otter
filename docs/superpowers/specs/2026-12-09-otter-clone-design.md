# otter clone (`pup`, `pp`): design

Date: 2026-12-09. Project 2 of 4, after the foundation
(`2026-12-08-otter-foundation-design.md`), before `otter modify` and
`otter ephemeral`.

## Why

Cloning used to be a flag on create, `create --clone <box>`. It committed
the box and built a new container from the commit, but took every other
option from whatever you typed that time: the hooks, packages, unshare
flags, init system, GPU and limits you had chosen were silently dropped. It
also left a timestamped image tag behind for every clone, forever.

The foundation made every create option readable back from a container.
`otter clone` is built on that record. It recreates a box as it was made, in
one of two ways:

- **From the box:** a 1:1 copy. Everything installed or changed inside the
  box comes along, with every original option.
- **From the image:** a fresh twin. The same registry image and options,
  set up from scratch, as if you ran the original create again.

Along the way it fixes how otter treats the images it makes for clones and
restores. Today they pile up forever; with this change each one belongs to
its container and is deleted with it.

## What it looks like

```text
otter clone dev                          # dev-clone: a 1:1 copy of dev
otter clone dev --as work                # named work
otter clone dev --as fresh --from image  # same image and options, fresh setup
otter clone dev --as big --memory 8g     # a copy with one option changed
otter clone dev --stop                   # dev is running: stop, copy, restart it
otter clone dev --duplicate-home         # the copy gets a copy of dev's home too
otter clone dev --no-apply               # show what would happen, change nothing
```

## Goals

- One command that recreates a box from its record, as a copy (`box`) or a
  fresh twin (`image`), on every engine and mode otter supports.
- Every create option can be overridden at clone time, unless it can't take
  effect on a copied box (see Overrides).
- The clone's home is never a surprise: a new folder next to the source's
  by default, the same folder or a copy only when asked.
- Images otter makes for a container (clone commits, restore loads) are
  named, owned by that container, and removed with it.
- A plan mode and JSON output, like `restore`, for scripts and holt.

## Non-goals

- Moving a box to another engine or mode (podman to docker, rootless to
  rootful). That is `backup` then `restore`.
- Cloning several boxes in one command.
- Copying the source's host-side state other than its desktop entry and,
  when asked, its exports: no locks, no ephemeral settings (those arrive
  with `otter ephemeral` and will define their own clone rule).
- Merging or syncing homes. Clone copies a home once, at clone time.

## Anti-goals: it fails if

- a clone ever writes into, deletes from, or takes over a folder you
  didn't name or that clone didn't create;
- removing a clone (or its home) can damage the source, its home, or your
  real home;
- a clone silently ends up with different options than its record says;
- a failed clone leaves anything behind: container, image, home, exports;
- the source box ends up in a different state than before (a box `--stop`
  stopped is started again, even when the clone fails).

## Approaches

1. **Clone is its own command, built on create (chosen).** It reads the
   source's record, turns it into create options, applies the overrides,
   prepares the image (a commit, or the registry image) and the home, then
   runs create's normal pipeline. Everything create does (validation,
   anchors, markers, home mapping, the desktop entry) stays in one place,
   and the record is exactly "the options to pass back to create".
2. **Keep it inside create, with more flags.** Rejected: you asked for its
   own command, and a create invocation where most options come from
   another box and the rest from flags is hard to read and to document.
3. **Run backup then restore internally.** Rejected: it writes the whole
   image to disk and loads it back, which is slow and doubles disk use, for
   a copy that never leaves the engine.

For the images, three options were weighed:

1. **A stable otter-owned name per container, recorded in a label, removed
   with the container (chosen).** The image is visible and explained in
   `podman images` and the like, and its owner is unambiguous.
2. **Untagged images tracked by ID in a label.** Works, but leaves
   nameless `<none>` images that users can't attribute.
3. **Leave them.** That is the current leak.

## The command

```text
otter pp    <container> [options]
otter pup   <container> [options]
otter clone <container> [options]
```

`pp` and `pup` are full aliases of `clone`. The source is one existing otter
container on the selected engine and mode (`--root` for rootful, as
everywhere).

### Clone's own options

| Flag                | Alias | Meaning                                                            |
| ------------------- | ----- | ------------------------------------------------------------------ |
| `--as`              | `-as` | The clone's name. Default `<source>-clone`, then `-clone-2` …      |
| `--from`            | `-f`  | `box` (default) or `image`                                         |
| `--stop`            | `-st` | `box` only: stop a running source, copy it, start it again         |
| `--no-apply`        | `-na` | Print the plan; change nothing                                     |
| `--reuse-home`      | `-rh` | Share the source's own home folder                                 |
| `--shared-home`     | `-sh` | Use your real home (a shared home), even if the source has its own |
| `--duplicate-home`  | `-dh` | Copy the source's home contents into the clone's home              |
| `--include-exports` | `-ie` | Re-export the source's exported apps and binaries for the clone    |

Plus every `create` option (see Overrides), `--json` and `--help`. The
aliases avoid every alias create uses, since create's options are valid on
clone; that is why `--no-apply` is `-na` here and not `-p` (create's
`--platform`).

`--reuse-home`, `--shared-home` and `--home` are mutually exclusive.
`--duplicate-home` can't be combined with `--reuse-home` or
`--shared-home`. `--stop` is refused with `--from image`, which never needs
the source stopped. With `--no-apply`, `--stop` only reports that the
source would be stopped.

A locked source can be cloned, and `--stop` may stop it: a lock guards
against removal and upgrades, not against stopping or reading.

### Names

- `--as` is checked like create's name. Without it, the first free name of
  `<source>-clone`, `<source>-clone-2`, `<source>-clone-3` … is used.
- An existing container with the `--as` name is an error; clone never
  replaces a container.

## How a clone is made

### `--from box` (the default)

1. Read the source's record (the foundation's `ReadCreateRecord`) and its
   state. Refuse a broken source (the `otter broken` check). Refuse a
   running source unless `--stop`; with `--stop`, stop it and remember to
   start it again at the end, whatever happens.
2. Work out the clone's options: the record, then the overrides, then the
   hostname rule (below). Refuse overrides that can't apply to a copy.
3. Work out the home (see Home) and, with `--duplicate-home`, copy it.
4. Commit the source to the clone's private image (see Images).
5. Create the clone from that image with the clone's options, through
   create's pipeline: labels, the anchor, markers, the desktop entry. The
   markers record the source's registry image (`oci-image`), never the
   commit, so a clone of a clone still knows its real image.
6. With `--include-exports`, start the clone and regenerate the exports.
7. Start the source again if `--stop` stopped it.

Hooks and extra packages already ran in the source and are part of the
commit, so they don't run again. The committed `markers/bootstrapped` is
what tells otter-init so.

### `--from image`

The same, minus the commit: the clone is created from the record's
registry image, pulled and checked for staleness like any create (so
`--always-pull` works). Its first start runs otter-init in full: hooks,
extra packages and the init system setup run again. The source can be
running; nothing is read from inside it but its markers.

### The hostname rule

If the source's hostname is its own name (create's default), the clone's
hostname is the clone's name. A hostname that was set on purpose is kept.
`--hostname` overrides either.

## What the clone gets

| Thing                               | `--from box`                      | `--from image`                |
| ----------------------------------- | --------------------------------- | ----------------------------- |
| Files and packages inside the box   | copied (the commit)               | fresh from the image          |
| Every create option                 | copied, unless overridden         | copied, unless overridden     |
| Hooks and extra packages            | not rerun (already in the copy)   | run on first start            |
| Registry image (`oci-image` marker) | the source's                      | the source's, or `--image`    |
| Home                                | see Home                          | see Home                      |
| Home mapping choice                 | the source's, or `--home-mapping` | the same                      |
| Desktop entry                       | made if the source has one        | the same                      |
| Lock                                | never                             | never                         |
| Exports                             | none, or with `--include-exports` | the same                      |
| Hostname                            | see the hostname rule             | the same                      |
| `cloned-from` marker                | the source's name and `box`       | the source's name and `image` |

`otter inspect` shows the new marker as **Cloned from** (for example
`dev (box)`), and `--json` has it as `cloned_from`. It is part of the
record, so backup keeps it.

## Overrides

Every create option can be passed to clone and replaces the recorded value.
`--from box` refuses the ones otter-init only applies on a container's
first boot, because the copy has already had it: `--image`, `--platform`,
`--initsystem`, `--pre-init-hooks`, `--post-init-hooks` and
`--additional-packages`. The error says why and suggests `--from image`.
The builder checks otter-init for any other first-boot-only option (`--gpu`
is the one to verify) and adds it to this list.

List options (`--volume`, `--additional-flags`, `--additional-packages`)
replace the recorded list when given; they don't append. This matches how
every other override works, and `--no-apply` shows the result.

## Home

| Source home                   | Default                               | `--reuse-home`      | `--duplicate-home`             | `--shared-home` | `--home <path>` |
| ----------------------------- | ------------------------------------- | ------------------- | ------------------------------ | --------------- | --------------- |
| custom, at `<dir>/<anything>` | new empty folder `<dir>/<clone name>` | the source's folder | new folder, filled with a copy | your real home  | that folder     |
| shared (your real home)       | your real home                        | your real home      | refused                        | your real home  | that folder     |

- **The default home** for a custom-home source is a new folder next to the
  source's, named after the clone: `~/boxes/dev` gives `~/boxes/dev-clone`.
  It starts empty and otter-init seeds it as on any first start.
- **The new folder must not exist, or be empty.** Clone never adopts a
  folder with content it didn't put there; it refuses and suggests
  `--home`. With `--home <path>` the folder may exist with content, as with
  create, since you named it.
- **`--duplicate-home`** copies the source's home into the clone's home
  (the default folder, or `--home <path>`, which must then be empty). For a
  shared-home source it is refused: copying your real home is almost never
  what you mean, and `--home <path>` plus a manual copy is still possible.
- **`--reuse-home`** points both boxes at one folder. Both keep working;
  they share dotfiles and state, which is the point. On rootless docker
  and nerdctl the clone gets the source's home mapping choice, so the two
  map the folder the same way.

### How the home is copied

The copy keeps owners, modes, symlinks (as links, never followed out of
the home), and special files; it never crosses into another filesystem
mounted inside the home. It runs with the same reach otter uses to delete a
home (`remove --rm-home`):

- **Podman and rootful engines:** on the host, as you (rootful: through the
  escalation program), so files owned by your sub-UIDs are copied as they
  are. Rootless podman runs it inside the user namespace (`podman unshare`)
  so files the container user's other IDs own copy too.
- **Rootless docker and nerdctl:** inside a throwaway container of the
  source's image, as container root, with both folders mounted, exactly
  like `--rm-home`'s delete. Files owned by the container user's sub-UID
  copy with that owner.

Where the filesystem supports it (btrfs, xfs), the copy uses reflinks: it
is near-instant and shares disk blocks until a file changes. Elsewhere it
is a normal copy. ACL entries aren't required to survive: otter-init's ACL
mode sees a new home path and reapplies them on the clone's first start
(the `home-acl` marker records the path it was applied to).

### Removing a home that another box uses

`--reuse-home` makes one folder the home of two boxes. `otter remove
--rm-home` must refuse to delete a home another otter container's anchor
still points at, and say which. This check is new and applies to any two
boxes sharing a home, however they got there.

## Exports

By default the clone has no exports, so your menus don't fill with
duplicates. `--include-exports` regenerates each of the source's exports
for the clone, the way `restore` regenerates an archive's exports: by
running `otter-export` inside the clone, with the same app or binary, sudo,
extra flags and enter flags the source's export has (read the same way
`backup` reads them).

- **Apps** get the clone's name in their label, as any export does.
- **Binaries** would collide with the source's (same folder, same name).
  The clone's copy is named `<binary>-<clone name>` in the same folder, and
  the JSON and text output list every exported path.
- The clone is started for this (exports need a running box) and left
  running.
- A failed export fails the clone, and the rollback removes the exports
  already made. With `--from image` this can happen when the app was
  installed by hand in the source and not through packages or hooks; the
  error names the export and suggests cloning without
  `--include-exports`.

## Images

Every container whose image otter made gets a private image:

- **Name:** `localhost/otter/<key>:latest`, where `<key>` is the container
  key lowercased (`podman-dev-clone`, `rootful-docker-work`). Each engine
  and mode has its own image store, so keys never meet across them.
- **Label:** the container carries `otter.private-image=<that name>`, set at
  create.
- **Removal:** after `otter remove` removes a container with that label, it
  removes the image, unless another container still uses it. otter checks
  that itself (no container of the engine uses the image's ID) rather than
  trusting each engine's `rmi` to refuse, then removes it without force. If
  it can't, it warns and leaves it; the container removal still succeeds.
- **Names that aren't valid image names:** container names allow things
  image names don't (upper case, `..`, a trailing `.`). The key is
  lowercased and every run of characters an image name can't hold there
  becomes one `-`.
- **A name already taken** (for example two container names that differ
  only in case) is an error at clone or restore time, before anything is
  changed.
- **Backups** don't carry the label: backup archives the image itself, and
  restore sets its own label for the container it makes.

Who makes private images:

- **`clone --from box`** commits the source straight to the clone's
  private name.
- **`restore`** loads the archive's image under its scratch tag as today,
  then, where it now drops the scratch tag, renames it to the restored
  container's private name instead, and sets the label. When restore
  replaces a container, the replaced container's private image is removed
  after the swap, like `remove` would.
- **`clone --from image`** and plain `create` run on registry images and
  have no private image.

`create --clone` and its timestamped tags are removed with this change.

## Lock moves into the markers

A commit copies everything in the box, including the lock file
(`/usr/lib/otter/container.lock`). otter can write files into a stopped
container but never delete them, so a copy would start out locked, and
even `remove` before its first start would refuse it.

The lock becomes a marker: `markers/lock`, holding `locked` when locked and
empty otherwise. create writes it empty with the other markers, clone and
restore write it as they need, and `lock`/`unlock` write it the way otter
writes every marker. This also means `lock` and `unlock` no longer need a
running container. `remove`, `upgrade`, `backup`, `restore`, `inspect`,
`list`, `doctor`, holt and the docs read the marker instead of the old
file, and `container.lock` goes away.

## Stale state in a copy

Besides the lock, a commit carries the source's per-boot files. Each one
is handled:

| File                                                                  | Handling                                                                                                                                                                                                                                                                                                               |
| --------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `container.ready`                                                     | otter-init deletes it at the start of every boot, but `start` can look before that happens. otter's ready check must only accept a ready file written after the container's current start (for example by comparing against the start time the engine reports). This also fixes the same race for restored containers. |
| `container.borked`                                                    | Not reachable: a broken source is refused.                                                                                                                                                                                                                                                                             |
| `container.custom-home`, `home-mapped`, `home-fallback`, `home-layer` | Rewritten by otter-init on every boot.                                                                                                                                                                                                                                                                                 |
| `home-acl`                                                            | Holds the source's home path, so the clone's first boot reapplies ACLs to its own home.                                                                                                                                                                                                                                |
| `markers/*` create options                                            | Rewritten by clone with the clone's record, as create always does.                                                                                                                                                                                                                                                     |

## Plan mode and JSON

`--no-apply` prints what clone would do and changes nothing: the name, the
mode, the source state (and whether `--stop` would stop it), the options
that differ from the source's record, the home and what happens to it
(new, reused, shared, copied), the image (commit or registry), and the
exports it would regenerate. With `--json` it prints the same as one
object, like `restore --no-apply --json`.

Without `--no-apply`, `--json` prints the result as an action envelope,
like create's, with: `name`, `source`, `from`, `image` (the private name
or the registry image), `home`, `home_action` (`new`, `reused`, `shared`,
`duplicated`, `given`), `entry`, `exports` (the exported paths), and
`restarted_source`.

Progress steps go through otter's usual step output, so holt can show
them.

## Failure and rollback

Clone undoes everything it did when any step fails, in reverse order:
regenerated exports, the clone container and its anchor and desktop entry,
the private image, and the home folder if clone created it (a reused or
given folder is never touched). The source is started again if `--stop`
stopped it, whether the clone succeeded or not. An interrupt (Ctrl-C) runs
the same rollback. If rollback itself can't finish, clone names exactly
what is left.

Clone holds otter's operation lock on the source for its whole run, so a
concurrent `remove`, `upgrade` or second clone can't change it mid-copy.

## Manifests and assemble

A `[[container]]` entry with `clone = "dev"` is built by clone instead of
create. New fields, all optional:

| Field             | Type   | Meaning                    |
| ----------------- | ------ | -------------------------- |
| `clone-from`      | string | `box` (default) or `image` |
| `reuse-home`      | bool   | `--reuse-home`             |
| `shared-home`     | bool   | `--shared-home`            |
| `duplicate-home`  | bool   | `--duplicate-home`         |
| `include-exports` | bool   | `--include-exports`        |

The entry's other fields are overrides, with the same refusals as the
command. `clone` with `image` is only valid with `clone-from = "image"`.
assemble refuses `stop`-style behaviour: a running source with
`clone-from = "box"` is an error, since a manifest shouldn't stop your
boxes. Field order in the docs table follows the length rule.

## holt

The Clone dialog runs `otter clone --json`. It gets:

- the name field (default `<source>-clone`);
- **From:** box or image;
- **Home:** new folder next to the source's (default), reuse the source's,
  your real home, or a folder you pick; plus **duplicate the home** where
  it applies;
- **Include exports**;
- for a running source with **From: box**, a **Stop it while copying**
  checkbox (`--stop`) instead of today's "stop it first" message.

## What changes elsewhere

- **create:** `--clone` (`-c`) is removed, with its help, docs and the code
  that committed and tagged.
- **remove:** removes private images; refuses `--rm-home` on a home
  another box uses.
- **restore:** keeps its image under the private name; removes a replaced
  container's private image.
- **lock, unlock** and every reader of the lock: the lock marker.
- **inspect:** shows **Cloned from**; JSON `cloned_from`.
- **start/enter's ready check:** only a ready file from the current start
  counts.
- **Manifests and assemble:** the new fields; `clone` builds via clone.
- **holt:** the new dialog.
- **The ephemeral spec:** its `dip --clone <box>` is rewritten on top of
  clone before ephemeral is built (that project's job; noted here).

## Docs

- New `03.Commands/` page for clone, inserted by name length among the
  five-letter commands, with the pages after it renumbered; the same
  structure as the other command pages (synopsis, description, options
  table, options explained, examples).
- `otter_clone.help`, and clone in `otter.help`'s command list; flags in
  length order with aligned padding.
- create's page and help lose `--clone`.
- `05.Tutorials/17.Backing Up, Cloning & Restoring.md`: the cloning
  section is rewritten around `otter clone`, including what a clone keeps
  (now: everything in its record) and the two modes.
- `14.Declarative Manifests & Assemble.md`, `19.Per-Project Dev
  Environments.md`, `03.Manifests.md`, `08.How Otter Works.md`: updated
  for clone, private images and the lock marker.
- lock and unlock pages: no running container needed.
- remove's page: private images, the shared-home refusal.

## Testing

- **Go probes** (overlay probes in `tests/golang/check.sh`): option
  building from a record with overrides and refusals; name generation;
  the hostname rule; home resolution for every row of the Home table;
  private image naming and the collision error; the lock marker; the
  ready check; rollback on failure at each step.
- **Fake-engine checks** (`tests/e2e/cli`, `tests/e2e/backup`): the engine
  calls clone makes in both modes, `--no-apply` changing nothing, JSON
  output, remove's image cleanup and its in-use refusal, restore's private
  image, `--rm-home` refusing a shared folder.
- **Scripts and Python checks:** otter-init and doctor reading the lock
  marker; help and docs in length order.
- **Real engines** (`tests/e2e/ci/clone.sh`, new): both modes; overrides;
  every home choice including `--duplicate-home` on a home with sub-UID
  owned files; `--include-exports` with an app and a binary; `--stop`
  restarting the source; a clone of a clone keeping the registry image;
  removing a clone removes its image and leaves the source's home;
  rollback leaves nothing. Run on podman and rootless nerdctl locally, and
  in CI on all six manager modes. The distro e2e (`common.sh`) moves from
  `create --clone` to `otter clone`.

## Left to the builder

- Whether `--gpu` (or anything else) is first-boot-only in otter-init.
- How the ready check compares times on each engine.
- Which `cp` each copy path uses for reflinks (GNU `cp --reflink=auto`
  where present; the throwaway container's image may only have busybox).
- How `podman unshare` is invoked for rootless podman copies.
- Output wording, within the style of create and restore.
