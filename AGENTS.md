# Agents guide

How to work on this repository: what it is, how it's built and tested, and
the rules, style and decisions every change follows. Read it whole before
the first change of a session. `otter/PROMPT.md` defines how to work with
the maintainer (the two operating modes, verification and honesty rules);
this file doesn't repeat it. An agent with direct access to the tree works
in its Human-Assisted Mode unless told otherwise.

## The project

Otter is a host-integrated container environment manager: it creates and
manages Linux containers ("boxes") that share the host's home, devices,
sockets and display, with optional init systems, exported apps and
namespace controls. It is pre-v1 and moves fast.

| Path | What it holds |
| --- | --- |
| `otter/cmd/otter` | The CLI's entry point |
| `otter/internal/cli` | Command wiring; `show-file/*.help` are the help screens |
| `otter/internal/insidecontainer` | Scripts and helpers that run inside a box |
| `otter/pkg/commands` | One file per command; `assets/docs` is `otter docs` |
| `otter/pkg/containermanager` | Engine-neutral types; `providers/engine.go` runs engines |
| `otter/pkg/*` | Config, backups, registry, ephemeral boxes, home mapping, UI |
| `otter/tests` | Every test (see Testing) |
| `images/` | Containerfiles and catalogs for the curated `*-otr` images |
| `holt/` | The Holt desktop app (Electron, TypeScript) |
| `.github/` | CI, the image build workflows and their scripts |

### Engines and modes

Otter supports six manager modes: podman, docker and nerdctl, each rootful
and rootless. All six are first-class. A fix or feature must work, and be
tested, in all of them; "that mode isn't supported" is never an answer.

Rootless docker and nerdctl have no keep-id: the box's user (UID 1000) is
one of the host user's sub-UIDs, and the host user is root inside the box.
Design for that mapping. Podman maps the box user to the host user.

## Decisions that stand

These were settled by the maintainer. Don't reopen them or work around
them.

- **No backwards compatibility.** Don't write or keep compat code,
  migrations, legacy readers, fallbacks for old records, or "recreate your
  old box" errors and docs. Breaking old boxes, records and scripts is
  expected and goes unmentioned. Remove legacy paths you find. Fallbacks
  for older guest distros inside a box (real targets) are fine.
- **The CLI redesign is final.** Renamed commands, flags and short aliases
  stay. Never flag them as a compatibility risk.
- **No engine version checks.** Don't add minimum-version gates, version
  tables or "needs X ≥ N" hints for podman, docker or nerdctl, even on
  failure paths. Relying on a newer engine feature is fine.
- **Images build with podman**, pushed as zstd:chunked so podman users pull
  only what changed. A base podman can't build on is flattened by
  `.github/scripts/prepare-base.sh`, not built with another tool.

## Building

From `otter/`:

```sh
make build                 # bin/otter
make lint                  # golangci-lint
make tests                 # go vet + go test, then tests-local
make tests-local           # the local suite (below), no engine needed
```

Put `$PWD/bin` first on `PATH` when testing, so the build under test runs
rather than an installed otter.

## Testing

All tests live under `otter/tests/`. Never add a `*_test.go` next to the
code.

| Check | What it covers |
| --- | --- |
| `tests/golang/check.sh` | Build, vet, lint, and Go tests as overlay probes |
| `tests/python/check.py` | Golden help screens, in-box Python helpers |
| `tests/shellcheck/check.sh` | Every shipped, image, CI and test shell script |
| `tests/scripts/check.sh` | Shell-level regressions in throwaway copies |
| `tests/e2e/cli/check.sh` | The CLI against a fake engine |
| `tests/e2e/backup/check.sh` | Backup and restore without a container |
| `tests/e2e/images/check.sh` | The image catalogs |
| `tests/e2e/ci/*.sh` | Real engines: one script per distro or feature |

- A Go test is an overlay probe in `tests/golang/check.sh`: a heredoc
  writing `zz_<name>_probe_test.go`, then
  `overlay_probe '<label>' <pkg> <file> '<test regex>'`.
- A new shell script must be added to `tests/shellcheck/check.sh`'s list.
- In-box Python must parse as Python 3.9 (Amazon Linux 2023's);
  `tests/python/check.py` enforces it.
- Every fix gets a regression test that fails without it. Check that it
  does.
- Real-engine suites take a runtime and mode
  (`OTTER_E2E_MUTATE=1 bash tests/e2e/ci/alpine.sh podman rootless`). Run
  them one at a time, each as its own job; check results, leftovers and
  `free -h` before the next. With `CI=true` an unavailable engine fails the
  run instead of skipping it.

## Safety on a real machine

The maintainer's own boxes, images, config and home share the machine with
your tests.

- Touch only containers and images you created. Name test boxes
  `otter-test-*`, `otter-eph-*` or `otter-aud-*`. Never pass `--all` to a
  command on a real engine.
- Use a scratch config: `XDG_CONFIG_HOME` pointing at a folder whose
  `otter.conf` sets its own `scripts-dir`. The default scripts folder is
  bind-mounted into the maintainer's boxes. Give test boxes a scratch
  `--home`. Never export into, or otherwise modify, the real home.
- Never run `otter cleanup` without `--no-apply`, `otter upgrade` against
  the real config, or `remove --rm-home` on a home you didn't create.
- Don't use an engine or mode the maintainer hasn't cleared for the
  machine; let CI cover it.
- Don't rebuild `bin/otter` while a test is running from it.
- Clean up everything a test created, and say so if something was
  removed that existed before.

## Git

- Commit locally when a change is done and verified. Never push; the
  maintainer pushes.
- Stage files by path. Never `git add` a whole directory: other agents
  (such as a docs rewrite) edit the tree at the same time. Never revert,
  restyle or "fix" changes you didn't make; if a check fails only because
  of them, report it.
- Subject: `type(scope): summary`. Types: `fix`, `feat`, `perf`,
  `refactor`, `test`, `docs`, `chore`. Scope: `otter`, `images`, `holt`.
  The summary states the new behaviour as a fact, in lowercase, with no
  trailing period: `fix(otter): a nerdctl box that never started is
  created, not missing`.
- Body: what was wrong and why, then what the change does, in plain prose
  wrapped at 72 columns. AI agents end it with their co-author trailer.
- One logical change per commit.

## Code

The aim is code that does each job once, in the best order, reliably.

- **No duplicate work.** Don't read or check the same thing twice in a
  flow; reuse a read already made (commands that act on boxes reuse the
  ephemeral sweep's inspect and markers). Order steps so the cheap or
  decisive ones run first.
- **No dead code or duplicates.** Remove what's unused, including legacy
  branches, and extend an existing function rather than adding a second
  one that does nearly the same.
- **Match the surrounding code**: its structure, naming, splitting into
  functions and error wording. New patterns, layers or dependencies need
  a clear reason.
- **Detect the real thing.** Branch on the binary, file or behaviour
  that's actually present, not on a name or label that usually implies it.
- **Go:** golangci-lint runs a strict set (`otter/.golangci.yml`); fix
  findings rather than silencing them. A `//nolint:<linter>` carries a
  reason. Package-level variables need a reason (`gochecknoglobals`).
- **Shell:** shellcheck runs with `enable=all` (`otter/.shellcheckrc`).
  Scripts that run inside a box are POSIX `sh` and must work on busybox
  as well as GNU userlands.
- **In-box Python:** Python 3.9, standard library only.

### Comments and messages

- Comments say why, in plain English. A function's comment says what it
  does or returns in one sentence. No history ("used to", "now"), no
  restating the code.
- Comments call a container a box. User-facing text follows the
  surrounding text.
- Errors name what failed and the next step when there is one. They don't
  mention old boxes or versions.

## Docs and help

- `otter docs` pages are `otter/pkg/commands/assets/docs/**`; help screens
  are `otter/internal/cli/show-file/*.help`, golden-tested by
  `tests/python/check.py`. A behaviour change updates both.
- Markdown passes markdownlint with `otter/.markdownlint.yaml`
  (`markdownlint-cli2 <file>`): 90-column lines, dash lists, fenced code
  with a language.
- In help boxes, docs option tables and Containerfile package lists,
  entries are ordered by length. Insert new ones by length and keep the
  padding aligned.

## Reporting back

- Say what you verified and how: what was run and passed, what was
  confirmed from source without running, and what is unverified.
- A failure is reported with its output, never as a pass.
- Bugs found outside the task are reported, not silently fixed.
- When a question is the maintainer's call, give a recommendation with
  the reason.
