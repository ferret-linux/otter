#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/e2e/backup/check.sh
# Container-free backup/restore checks using an isolated HOME and a fake
# podman; no real runtime, root or network access is involved.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$ROOT_DIR"

# The fixture build runs after HOME is isolated, so keep using the caller's
# populated module cache instead of an empty cache under the temporary HOME.
GOMODCACHE="$(go env GOMODCACHE)"
export GOMODCACHE

pass() { printf 'ok   %s\n' "$1"; }
fail() {
    printf 'FAIL %s\n' "$1" >&2
    exit 1
}

SCRATCH="$(mktemp -d)"
trap 'rm -rf "$SCRATCH"' EXIT

if [[ -n "${OTTER_BIN:-}" ]]; then
    OTTER="$OTTER_BIN"
    [[ "$OTTER" == /* ]] || OTTER="$ROOT_DIR/$OTTER"
else
    OTTER="$SCRATCH/otter"
    (
        unset GOOS GOARCH CGO_ENABLED
        cd "$ROOT_DIR"
        go build -o "$OTTER" ./cmd/otter
    )
fi
[[ -x "$OTTER" ]] || fail "otter binary is not executable: $OTTER"

HOME_DIR="$SCRATCH/home"
XDG_DIR="$SCRATCH/config"
mkdir -p "$HOME_DIR" "$XDG_DIR"
export HOME="$HOME_DIR"
export XDG_CONFIG_HOME="$XDG_DIR"
export NO_COLOR=1
export TERM=dumb

# Fake podman records every engine invocation. Container inspection fails
# until a restore has created the target, so backup reports a missing target
# while restore apply can still complete. No registry properties file is
# exported or synthesized.
FAKE_BIN="$SCRATCH/bin"
mkdir -p "$FAKE_BIN"
export OTTER_FAKE_MANAGER_LOG="$SCRATCH/fake-manager.log"
export OTTER_FAKE_CREATED="$SCRATCH/fake-created"
export OTTER_FAKE_STARTED="$SCRATCH/fake-started"
export OTTER_FAKE_LOADED="$SCRATCH/fake-loaded"
export OTTER_FAKE_LOADS="$SCRATCH/fake-loads"
export OTTER_FAKE_TAGS="$SCRATCH/fake-tags"
# Marker tars create wrote, one per container. Reading markers back serves
# the stored tar (or a default set) plus the bootstrapped marker, unless
# OTTER_FAKE_NEVER_STARTED is set.
export OTTER_FAKE_MARKERS="$SCRATCH/fake-markers"
mkdir -p "$OTTER_FAKE_MARKERS"
cat > "$FAKE_BIN/podman" <<'STUB'
#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail
printf '%s\n' "$*" >> "$OTTER_FAKE_MANAGER_LOG"

has_container() {
    [[ -f "$OTTER_FAKE_CREATED" ]] && grep -Fxq -- "$1" "$OTTER_FAKE_CREATED"
}

record_container() {
    local file="$1" name="$2"
    touch "$file"
    grep -Fxq -- "$name" "$file" || printf '%s\n' "$name" >> "$file"
}

forget_container() {
    local file="$1" name="$2"
    [[ -f "$file" ]] || return 0
    grep -Fxv -- "$name" "$file" > "$file.tmp" || true
    mv "$file.tmp" "$file"
}

create_name() {
    local previous="" argument
    for argument in "$@"; do
        if [[ "$previous" == "--name" ]]; then
            printf '%s' "$argument"
            return 0
        fi
        previous="$argument"
    done
    return 1
}

case "${1:-}" in
    image)
        case "${2:-}" in
            ls)
                loads=0
                if [[ -f "$OTTER_FAKE_LOADS" ]]; then
                    read -r loads < "$OTTER_FAKE_LOADS"
                fi
                case "$loads" in
                    0) image_id=old-image-id ;;
                    1) image_id=new-image-id ;;
                    *) image_id="new-image-id-$loads" ;;
                esac
                printf '[{"ID":"%s","RepoTags":[],"Labels":{}}]\n' "$image_id"
                ;;
            inspect)
                # Private names exist once tagged.
                if [[ "${!#}" == localhost/otter/* ]] &&
                    ! { [[ -f "$OTTER_FAKE_TAGS" ]] && grep -Fxq -- "${!#}" "$OTTER_FAKE_TAGS"; }; then
                    printf 'Error: %s: image not known\n' "${!#}" >&2
                    exit 125
                fi
                printf '[{"ID":"new-image-id","Config":{"Labels":{}}}]\n'
                ;;
        esac
        ;;
    ps)
        printf '['
        sep=''
        if [[ -f "$OTTER_FAKE_CREATED" ]]; then
            while IFS= read -r name; do
                printf '%s{"Id":"container-id","Names":["%s"],"Labels":{"otter.managed_container":"1"}}' "$sep" "$name"
                sep=','
            done < "$OTTER_FAKE_CREATED"
        fi
        printf ']\n'
        ;;
    inspect)
        if [[ "${2:-}" != "--type" ]]; then
            exit 4
        fi
        name="${!#}"
        status=exited
        if [[ -f "$OTTER_FAKE_STARTED" ]] && grep -Fxq -- "$name" "$OTTER_FAKE_STARTED"; then
            status=running
        fi
        if [[ "$*" == *"--format json"* ]]; then
            if ! has_container "$name"; then
                printf '[]\n'
                exit 0
            fi
            printf '[{"Id":"container-id","Created":"2026-11-29T16:00:00Z","Image":"new-image-id","State":{"Status":"%s"},"Config":{"Image":"new-image-id","Hostname":"otter-host","Labels":{}}}]\n' "$status"
        else
            if ! has_container "$name"; then
                exit 4
            fi
            printf '%s\n' "$status"
        fi
        ;;
    load)
        loads=0
        if [[ -f "$OTTER_FAKE_LOADS" ]]; then
            read -r loads < "$OTTER_FAKE_LOADS"
        fi
        printf '%s\n' "$((loads + 1))" > "$OTTER_FAKE_LOADS"
        : > "$OTTER_FAKE_LOADED"
        ;;
    save) head -c 1024 /dev/zero ;;
    container) ;;
    tag) record_container "$OTTER_FAKE_TAGS" "${!#}" ;;
    create)
        name="$(create_name "$@")" || {
            printf 'fake podman create has no --name\n' >&2
            exit 1
        }
        record_container "$OTTER_FAKE_CREATED" "$name"
        ;;
    start)
        record_container "$OTTER_FAKE_STARTED" "${!#}"
        printf '%s\n' "${!#}"
        ;;
    stop) forget_container "$OTTER_FAKE_STARTED" "${!#}" ;;
    rm)
        forget_container "$OTTER_FAKE_CREATED" "${!#}"
        forget_container "$OTTER_FAKE_STARTED" "${!#}"
        ;;
    exec)
        # Readiness polls stat the setup marker (GNU stat -c, BSD stat -f,
        # through sh -c); report it written now.
        if [[ "${3:-} ${4:-}" == "sh -c" && "${5:-}" == *"stat -c %y"* && "${5:-}" == *"stat -f %m"* ]]; then
            date '+%Y-%m-%d %H:%M:%S.%N %z'
        fi
        ;;
    cp)
        # create streams the new container's marker files in as a tar.
        if [[ "${2:-}" == -- && "${3:-}" == - && "${4:-}" == *:/usr/lib ]]; then
            cat > "$OTTER_FAKE_MARKERS/${4%%:*}.$(date +%s%N).tar"
            exit 0
        fi
        if [[ "${2:-}" == -- && "${3:-}" == *:/usr/lib/otter/markers && "${4:-}" == - ]]; then
            python3 - "$OTTER_FAKE_MARKERS/${3%%:*}" "${OTTER_FAKE_NEVER_STARTED:-}" <<'PY'
import glob
import io
import sys
import tarfile

prefix, never_started = sys.argv[1], sys.argv[2]
files = {n: b"" for n in (
    "platform", "volumes", "extra-packages", "pre-init-hooks", "post-init-hooks", "additional-flags",
    "cloned-from")}
files["oci-image"] = b"example/image:latest\n"
for stored in sorted(glob.glob(glob.escape(prefix) + ".*.tar")):
    with tarfile.open(stored) as archive:
        for member in archive.getmembers():
            if member.isfile():
                files[member.name.rsplit("/", 1)[1]] = archive.extractfile(member).read()
if not never_started:
    files["bootstrapped"] = b""
out = io.BytesIO()
with tarfile.open(fileobj=out, mode="w") as archive:
    for name, data in files.items():
        info = tarfile.TarInfo("markers/" + name)
        info.size = len(data)
        archive.addfile(info, io.BytesIO(data))
sys.stdout.buffer.write(out.getvalue())
PY
            exit 0
        fi
        printf 'unexpected fake podman copy: %s\n' "$*" >&2
        exit 1
        ;;
    rmi | untag | logs) ;;
    *)
        printf 'unexpected fake podman call: %s\n' "$*" >&2
        exit 1
        ;;
esac
STUB
chmod 0755 "$FAKE_BIN/podman"
export PATH="$FAKE_BIN:$PATH"
unset OTTER_REGISTRY_PROPERTIES_FILE

OUT="$SCRATCH/stdout"
ERR="$SCRATCH/stderr"
CORRUPT="$SCRATCH/corrupt.ocb"
printf 'not an ocb archive\n' > "$CORRUPT"

VALID_DIR="$SCRATCH/valid"
mkdir -p "$VALID_DIR"
FIXTURES="$SCRATCH/fixtures"
go build -o "$FIXTURES" ./tests/e2e/backup/fixtures
"$FIXTURES" -out "$VALID_DIR"

VALID_ARCHIVE="$VALID_DIR/valid.ocb"

for profile in ocl ocb ocx; do
    archive="$VALID_DIR/inspect.$profile"
    "$OTTER" --container-manager=unavailable restore "$archive" -i --json >"$OUT"
    python3 - "$OUT" "$archive" "$VALID_DIR" "$profile" <<'PYTEST'
import json
import pathlib
import sys

output, archive, fixture_dir = map(pathlib.Path, sys.argv[1:4])
profile = sys.argv[4]
info = json.loads(output.read_text())
image_bytes = (fixture_dir / "image.tar").stat().st_size
home_bytes = (fixture_dir / "home" / "marker").stat().st_size
assert info["format"] == profile and info["archive_version"] == 1
assert info["archive_bytes"] == archive.stat().st_size
assert info["decoded_image_tar_bytes"] == image_bytes
assert info["custom_home_file_bytes"] == home_bytes
assert info["restore_staging_bytes"] == image_bytes + home_bytes
assert info["locked"] and info["home_included"]
assert info["custom_home"] == str(fixture_dir / "home")
PYTEST
    pass "inspect reports decoded sizes for $profile"
done
"$OTTER" restore "$VALID_ARCHIVE" --inspect >"$OUT"
grep -Fq 'Restore staging' "$OUT" || fail 'inspect renders a staging summary'
expect_inspect_conflict() {
    if "$OTTER" restore "$VALID_ARCHIVE" --inspect --replace >"$OUT" 2>"$ERR"; then
        fail 'inspect accepted a conflicting restore option'
    fi
    grep -Fq 'cannot be combined' "$ERR" || fail 'inspect conflict was not explained'
}
expect_inspect_conflict
[[ ! -s "$OTTER_FAKE_MANAGER_LOG" ]] || fail 'inspect accessed the manager'
pass 'inspect has no manager access'

# Rootful planning still checks the archive mode, even without an escalator.
if "$OTTER" --container-manager=podman --sudo-command=missing-escalator restore "$VALID_ARCHIVE" \
    --root --no-apply --json >"$OUT" 2>"$ERR"; then
    fail 'rootful plan accepted a rootless archive'
fi
grep -Fq 'root flag does not match' "$OUT" || fail 'plan resolved an escalator before reading the archive'
[[ ! -s "$OTTER_FAKE_MANAGER_LOG" ]] || fail 'plan accessed the manager'
pass 'rootful restore plan reads metadata without an escalator'



# The footer lives after the encoded payload, so plain tar tools see trailing
# garbage. Trim at the footer boundary, then decode by payload magic rather
# than by filename so the extension stays cosmetic.
archive_members() {
    python3 - "$1" "$FIXTURES" <<'PY'
import io
import struct
import subprocess
import sys
import tarfile
import zlib

trailer_len = 78
raw = open(sys.argv[1], "rb").read()
meta_len = struct.unpack(">I", raw[-14:-10])[0]
payload = raw[: -(trailer_len + meta_len)]
if payload.startswith(b"\x1f\x8b"):
    payload = zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(payload)
elif payload.startswith(b"\x28\xb5\x2f\xfd"):
    payload = subprocess.run(
        [sys.argv[2], "-decode-zstd"],
        input=payload,
        check=True,
        capture_output=True,
    ).stdout
with tarfile.open(fileobj=io.BytesIO(payload), mode="r:") as archive:
    for member in archive.getmembers():
        print(member.name)
PY
}

expect_envelope_fail() {
    local name="$1"
    local needle="$2"
    shift 2
    printf '  $ %s (expected failed envelope)\n' "$*"
    if "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected success)"
    fi
    if grep -Fq -- "$needle" "$OUT" || grep -Fq -- "$needle" "$ERR"; then
        pass "$name"
    else
        printf 'FAIL %s (missing expected text: %s)\n' "$name" "$needle" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        return 1
    fi
}

archive_profile() {
    python3 - "$1" <<'PY'
import json
import struct
import sys

with open(sys.argv[1], "rb") as archive:
    raw = archive.read()
trailer_len = 78
meta_len = struct.unpack(">I", raw[-14:-10])[0]
meta = json.loads(raw[-(trailer_len + meta_len):-trailer_len])
print(meta["profile"])
PY
}

expected_members() {
    case "$1" in
        ocl) printf '%s\n' archive-version manifest.json image.tar checksums.sha256 ;;
        ocb) printf '%s\n' archive-version manifest.json image.tar.gz checksums.sha256 ;;
        ocx) printf '%s\n' archive-version manifest.json image.tar.zst checksums.sha256 ;;
        *)
            printf 'unknown fixture profile: %s\n' "$1" >&2
            return 1
            ;;
    esac
}

assert_archive_layout() {
    local archive="$1" profile="$2"
    local actual_members expected actual_profile
    actual_members="$(archive_members "$archive")"
    expected="$(expected_members "$profile")"
    if [[ "$actual_members" != "$expected" ]]; then
        printf 'FAIL pinned %s archive member order\n' "$profile" >&2
        printf 'actual:\n%s\nexpected:\n%s\n' "$actual_members" "$expected" >&2
        exit 1
    fi
    actual_profile="$(archive_profile "$archive")"
    if [[ "$actual_profile" != "$profile" ]]; then
        printf 'FAIL %s archive footer profile is %s\n' "$profile" "$actual_profile" >&2
        exit 1
    fi
}

for profile in ocl ocb ocx; do
    assert_archive_layout "$VALID_DIR/valid.$profile" "$profile"
    pass "pinned $profile archive member order"
done

if ! "$OTTER" --container-manager=podman restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json >"$OUT" 2>"$ERR"; then
    fail 'restore --no-apply accepts a valid archive'
fi
if ! grep -Fq '"status": "would_change"' "$OUT"; then
    printf 'FAIL restore plan did not report would_change\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore --no-apply plans a valid archive'

# The default container-manager value is the autodetect sentinel. Plans must
# accept it because no manager is resolved until apply.
if ! "$OTTER" restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json >"$OUT" 2>"$ERR"; then
    fail 'restore --no-apply accepts default autodetect manager'
fi
if ! grep -Fq '"status": "would_change"' "$OUT"; then
    printf 'FAIL autodetect restore plan did not report would_change\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore --no-apply accepts default autodetect manager'

if ! "$OTTER" --container-manager=podman restore "$VALID_ARCHIVE" \
    --name otter-backup-target --json >"$OUT" 2>"$ERR"; then
    printf 'FAIL restore apply accepts a valid archive\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
if ! python3 -c 'import json, sys; sys.exit(json.load(sys.stdin)["results"][0]["status"] != "changed")' <"$OUT"; then
    printf 'FAIL restore apply did not report changed\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore apply completes with the fake manager'
python3 - "$OTTER_FAKE_MARKERS/otter-backup-target" <<'PY'
import glob
import sys
import tarfile

files = {}
for stored in sorted(glob.glob(glob.escape(sys.argv[1]) + ".*.tar")):
    with tarfile.open(stored) as archive:
        files.update({m.name: archive.extractfile(m).read().decode() for m in archive.getmembers() if m.isfile()})
expected = {
    "otter/markers/volumes": "/a:/b\n",
    "otter/markers/extra-packages": "git\n",
    "otter/markers/post-init-hooks": "echo restored",
    "otter/markers/oci-image": "example/image:latest\n",
    "otter/markers/cloned-from": "dev\nbox\n",
}
for name, content in expected.items():
    if files.get(name) != content:
        sys.exit(f"restore recorded {name} as {files.get(name)!r}, want {content!r}")
# The archive's home_mapping is fuse, but podman maps the user itself.
if "otter/markers/home-mapping" in files:
    sys.exit("restore onto podman recorded a home mapping choice")
PY
pass 'restore recreates the recorded create options'
private=localhost/otter/podman-otter-backup-target:latest
grep -Eq "^tag otter-restore-otter-backup-target-[0-9t.]+ $private\$" "$OTTER_FAKE_MANAGER_LOG" ||
    fail "restore did not give the loaded image its private name: $(grep '^tag' "$OTTER_FAKE_MANAGER_LOG" || true)"
grep -E '^create ' "$OTTER_FAKE_MANAGER_LOG" | tail -1 | grep -Fq -- "--label otter.private_image=$private" ||
    fail 'the restored container does not carry its private image label'
grep -E '^create ' "$OTTER_FAKE_MANAGER_LOG" | tail -1 | grep -Eq -- " $private( |\$)" ||
    fail 'the restored container is not created from its private image'
pass 'restore runs the container on its own private image'

if grep -Eqi 'pull|fetch|staleness' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore apply queried the registry\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'restore apply has no registry fetch, pull or staleness verbs'

# The archived hook only lands in the markers; the restored image is already
# set up, so nothing passes it to the engine or to otter-init.
if grep -Fq 'echo restored' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore passed an archived hook to the engine\n' >&2
    exit 1
fi
pass 'restore apply never runs archived hooks'

if ! grep -Eq 'tag new-image-id otter-restore-[a-z0-9.-]+-[0-9]{8}t[0-9]{6}\.[0-9]{9}$' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore did not tag the loaded image with a scratch tag\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'restore apply uses a locally generated scratch tag'

for profile in ocl ocb ocx; do
    if ! "$OTTER" --container-manager=podman restore "$VALID_DIR/valid.$profile" \
        --name "otter-plan-$profile" --no-apply --json >"$OUT" 2>"$ERR"; then
        printf 'FAIL restore --no-apply rejected an %s archive\n' "$profile" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    if ! grep -Fq '"status": "would_change"' "$OUT"; then
        printf 'FAIL restore --no-apply did not plan an %s archive\n' "$profile" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    pass "restore --no-apply plans an $profile archive"
done

for profile in ocl ocb ocx; do
    if ! "$OTTER" --container-manager=podman restore "$VALID_DIR/valid.$profile" \
        --name "otter-restore-$profile" --json >"$OUT" 2>"$ERR"; then
        printf 'FAIL restore apply rejected an %s archive\n' "$profile" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    if ! grep -Fq '"status": "changed"' "$OUT"; then
        printf 'FAIL restore apply did not change for an %s archive\n' "$profile" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    pass "restore apply completes for an $profile archive"
done

cp "$VALID_DIR/valid.ocx" "$SCRATCH/renamed.ocb"
cp "$VALID_DIR/valid.ocl" "$SCRATCH/renamed.ocx"
for renamed in "$SCRATCH/renamed.ocb" "$SCRATCH/renamed.ocx"; do
    if ! "$OTTER" --container-manager=podman restore "$renamed" \
        --name "otter-renamed-$(basename "$renamed")" --no-apply --json >"$OUT" 2>"$ERR"; then
        printf 'FAIL restore did not sniff %s by payload magic\n' "$(basename "$renamed")" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    if ! grep -Fq '"status": "would_change"' "$OUT"; then
        printf 'FAIL restore plan rejected renamed %s\n' "$(basename "$renamed")" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    pass "restore ignores the file extension for $(basename "$renamed")"
done

# Successful backups exercise format selection through the real write path.
backup_ok() {
    local label="$1"
    shift
    if ! "$OTTER" --container-manager=podman backup otter-backup-target --json "$@" >"$OUT" 2>"$ERR"; then
        printf 'FAIL %s\n' "$label" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    if ! grep -Fq '"status": "changed"' "$OUT"; then
        printf 'FAIL %s (no changed row)\n' "$label" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    pass "$label"
}

printf 'otter-backup-target\n' > "$OTTER_FAKE_CREATED"
rm -f "$OTTER_FAKE_STARTED"

backup_ok 'backup defaults to ocb' --output "$SCRATCH/default"
[[ -f "$SCRATCH/default.ocb" ]] || fail 'default backup did not create a .ocb archive'
assert_archive_layout "$SCRATCH/default.ocb" ocb

backup_ok 'backup keeps a matching suffix' --output "$SCRATCH/exact.ocb"
[[ -f "$SCRATCH/exact.ocb" ]] || fail 'matching output suffix was not preserved'
assert_archive_layout "$SCRATCH/exact.ocb" ocb

backup_ok 'backup --format ocl writes raw tar' --output "$SCRATCH/raw" --format ocl
[[ -f "$SCRATCH/raw.ocl" ]] || fail 'ocl backup did not create a .ocl archive'
assert_archive_layout "$SCRATCH/raw.ocl" ocl

backup_ok 'backup --format ocx writes zstd' --output "$SCRATCH/zstd" -f ocx
[[ -f "$SCRATCH/zstd.ocx" ]] || fail 'ocx backup did not create a .ocx archive'
assert_archive_layout "$SCRATCH/zstd.ocx" ocx

backup_ok 'backup appends a mismatched suffix' --output "$SCRATCH/mismatch.ocb" --format ocx
[[ -f "$SCRATCH/mismatch.ocb.ocx" ]] || fail 'mismatched output suffix was not appended'
assert_archive_layout "$SCRATCH/mismatch.ocb.ocx" ocx

for archive in "$SCRATCH/default.ocb" "$SCRATCH/raw.ocl" "$SCRATCH/zstd.ocx" "$SCRATCH/mismatch.ocb.ocx"; do
    if ! "$OTTER" --container-manager=podman restore "$archive" --name otter-backup-target --no-apply --json >"$OUT" 2>"$ERR"; then
        printf 'FAIL restore --no-apply rejected %s\n' "$(basename "$archive")" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    if ! grep -Fq '"status": "would_change"' "$OUT"; then
        printf 'FAIL restore --no-apply did not plan %s\n' "$(basename "$archive")" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        exit 1
    fi
    pass "restore --no-apply accepts $(basename "$archive")"
done

if OTTER_FAKE_NEVER_STARTED=1 "$OTTER" --container-manager=podman backup otter-backup-target \
    --output "$SCRATCH/never" --json >"$OUT" 2>"$ERR"; then
    fail 'backup accepted a container that never finished its first run'
fi
grep -Fq 'has never been started' "$OUT" || fail 'never-started refusal was not explained'
pass 'backup refuses a stopped container without the bootstrapped marker'

manager_calls="$(wc -l < "$OTTER_FAKE_MANAGER_LOG")"
expect_envelope_fail 'backup rejects an unknown format' \
    '"status_code": "invalid_input"' \
    "$OTTER" --container-manager=podman backup otter-backup-target \
    --output "$SCRATCH/bogus" --format bogus --json
if [[ "$(wc -l < "$OTTER_FAKE_MANAGER_LOG")" != "$manager_calls" ]]; then
    fail 'invalid format reached the container manager'
fi
pass 'invalid format is rejected before manager access'

# Later cases need the fake runtime to report no container again.
rm -f "$OTTER_FAKE_CREATED" "$OTTER_FAKE_STARTED" "$OTTER_FAKE_LOADED" "$OTTER_FAKE_TAGS"

for profile in ocl ocb ocx; do
    expect_envelope_fail "restore rejects $profile checksum corruption" \
        '"status_code": "checksum_mismatch"' \
        "$OTTER" --container-manager=podman restore "$VALID_DIR/checksum-corrupt.$profile" \
        --name otter-backup-target --json
done

expect_envelope_fail 'restore --name rejects rootful mismatch' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$VALID_ARCHIVE" \
    --name otter-backup-target --root --no-apply --json

expect_envelope_fail 'restore --no-apply rejects manager mismatch' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=docker restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json

expect_envelope_fail 'restore --no-apply rejects corrupt archive' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$CORRUPT" --name otter-backup-target --no-apply --json

expect_envelope_fail 'restore rejects corrupt archive' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$CORRUPT" --name otter-backup-target --json

expect_envelope_fail 'backup reports missing container' \
    '"status_code": "not_found"' \
    "$OTTER" --container-manager=podman backup otter-backup-target --output "$SCRATCH/target.ocb" --json

if grep -Eq 'registry\.(Fetch|Pull)|CheckStaleness|(^| )pull( |$)' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore/backup must not query a registry\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'no registry fetch, pull or staleness query'

pass 'backup/restore archive validation checks'
