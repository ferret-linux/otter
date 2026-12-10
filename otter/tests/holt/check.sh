#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Holt's live box list (holt/electron/liveList.ts) against a fake otter
# whose `daemon watch --json` splits JSON lines and a UTF-8 character
# across chunks, writes diagnostics to stderr, loses the daemon, reports it
# unavailable, and comes back. Needs Node and Holt's npm dependencies
# (make -C holt deps); without them it is skipped.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
holt="$root/holt"
pass() { printf 'ok   %s\n' "$1"; }
if ! command -v node >/dev/null 2>&1 || [[ ! -x "$holt/node_modules/.bin/tsc" ]]; then
    printf 'SKIP holt live list: needs node and holt/node_modules (make -C holt deps)\n'
    exit 0
fi

tmp="$(mktemp -d)"
# A failed run must not leave the fake otter's clients running.
trap 'pkill -f "$tmp/otter" || true; rm -rf "$tmp"' EXIT

(cd "$holt" && node_modules/.bin/tsc --ignoreConfig electron/liveList.ts --outDir "$tmp/out" --module nodenext \
    --moduleResolution nodenext --target es2022 --strict --types node --skipLibCheck)
pass 'liveList.ts compiles on its own'

# The fake otter: each run takes the next scenario.
cat >"$tmp/otter" <<'PY'
#!/usr/bin/env python3
import json, os, sys, time

state = os.environ["FAKE_STATE"]
run = int(open(state).read()) if os.path.exists(state) else 0
open(state, "w").write(str(run + 1))
with open(state + ".argv", "a") as log:
    log.write(" ".join(sys.argv[1:]) + "\n")

def row(name, state):
    return {"id": name + "-id", "name": name, "state": state, "image": "alpine", "manager": "podman",
            "rootful": False, "ephemeral": None}

def write(data, pieces):
    out = sys.stdout.buffer
    step = max(1, len(data) // pieces)
    for i in range(0, len(data), step):
        out.write(data[i:i + step])
        out.flush()
        time.sleep(0.03)

if run == 0:
    snapshot = {"type": "snapshot", "results": [row("bôx-📦", "stopped"),
                dict(row("dock", "running"), manager="docker")], "errors": [],
                "scopes": [{"manager": "podman", "rootful": False, "state": "ready", "last_reconciled_at": None},
                           {"manager": "docker", "rootful": False, "state": "ready", "last_reconciled_at": None}]}
    data = (json.dumps(snapshot, ensure_ascii=False) + "\n").encode()
    cut = data.index("📦".encode()) + 2
    sys.stderr.write('{"type":"snapshot","results":[],"errors":[],"scopes":[]} is a diagnostic\n')
    sys.stderr.flush()
    write(data[:cut], 3)
    time.sleep(0.05)
    write(data[cut:], 3)
    time.sleep(0.3)
    change = {"type": "change", "results": [row("bôx-📦", "running")], "removed": [], "errors": [], "scopes": []}
    write((json.dumps(change, ensure_ascii=False) + "\n").encode(), 1)
    time.sleep(0.3)
    failed = {"type": "change", "results": [], "removed": [],
              "errors": [{"manager": "docker", "rootful": False, "status_code": "engine_not_running",
                          "detail": "docker isn't running"}],
              "scopes": [{"manager": "docker", "rootful": False, "state": "degraded", "last_reconciled_at": None}]}
    write((json.dumps(failed) + "\n").encode(), 1)
    time.sleep(0.3)
    sys.stderr.write("ERROR lost the user daemon: EOF\n")
    sys.exit(1)
if run == 1:
    print(json.dumps({"ok": False, "dry_run": False, "command": "daemon watch", "results": [],
                      "errors": [{"status_code": "daemon_unavailable", "detail": "the user daemon isn't running"}]}))
    sys.exit(1)
open(state + ".pid", "w").write(str(os.getpid()))
snapshot = {"type": "snapshot", "results": [row("fresh", "running")], "errors": [],
            "scopes": [{"manager": "podman", "rootful": False, "state": "ready", "last_reconciled_at": None}]}
write((json.dumps(snapshot) + "\n").encode(), 1)
time.sleep(600)
PY
chmod 0755 "$tmp/otter"

cat >"$tmp/driver.js" <<'JS'
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const { PassThrough } = require('stream');
const { LiveList } = require(process.argv[2]);
const { LineDecoder, readLines } = require(path.join(path.dirname(process.argv[2]), 'lines.js'));
const [otter, stateFile] = process.argv.slice(3);

// The decoder alone: a character split over three chunks, a line over two.
const decoder = new LineDecoder();
const bytes = Buffer.from('ab📦\ncd');
assert.deepStrictEqual(decoder.push(bytes.subarray(0, 3)), []);
assert.deepStrictEqual(decoder.push(bytes.subarray(3, 5)), []);
assert.deepStrictEqual(decoder.push(bytes.subarray(5)), ['ab📦']);
assert.deepStrictEqual(decoder.end(), ['cd']);
console.log('ok   lines and characters split across chunks are decoded whole');

// readLines over a stream: the same, the last line at its end, and a throw
// from the reader ends the reading once.
const stream = new PassThrough();
const read = [];
const failures = [];
readLines(stream, (line) => {
  if (line === 'boom') throw new Error('boom');
  read.push(line);
}, (err) => failures.push(err.message));
stream.write(bytes.subarray(0, 3));
stream.write(bytes.subarray(3));
stream.end();
setImmediate(() => {
  assert.deepStrictEqual(read, ['ab📦', 'cd']);
  const failing = new PassThrough();
  readLines(failing, (line) => { if (line === 'boom') throw new Error('boom'); }, (err) => failures.push(err.message));
  failing.end('boom\nboom\n');
  setImmediate(() => {
    assert.deepStrictEqual(failures, ['boom']);
    console.log('ok   a stream is read as whole lines, and a failing reader stops it');
  });
});

const seen = [];
const runs = [];
const list = new LiveList({
  command: otter,
  args: ['daemon', 'watch', '--json'],
  retryMs: [200, 400],
  onChange: (state) => seen.push(state),
  onRunEnd: (run) => runs.push(run),
});
const wait = (test, what) => new Promise((resolve, reject) => {
  const started = Date.now();
  const poll = () => {
    const found = seen.find(test);
    if (found) return resolve(found);
    if (Date.now() - started > 15000) return reject(new Error(`no state where ${what}: ${JSON.stringify(seen.at(-1))}`));
    setTimeout(poll, 20);
  };
  poll();
});
const byName = (state, name) => state.rows.find((row) => row.name === name);

(async () => {
  list.start();
  const first = await wait((s) => s.connection === 'live', 'the first snapshot arrived');
  assert.strictEqual(first.rows.length, 2);
  assert.strictEqual(byName(first, 'bôx-📦').state, 'stopped');
  assert.strictEqual(first.generation, 1);
  assert.ok(first.rows.every((row) => !row.stale));
  console.log('ok   the first snapshot arrives whole, its UTF-8 intact');
  const late = list.state();
  assert.ok(late.rows.length === 2 && late.version >= first.version);
  console.log('ok   a reader asking after the first snapshot still gets it');

  const changed = await wait((s) => byName(s, 'bôx-📦')?.state === 'running', 'the change applied');
  assert.strictEqual(changed.rows.length, 2);
  console.log('ok   a change replaces its row and keeps the others');

  const failed = await wait((s) => s.errors.length === 1, 'docker failed');
  assert.strictEqual(byName(failed, 'dock').stale, true);
  assert.strictEqual(byName(failed, 'bôx-📦').stale, false);
  assert.strictEqual(failed.errors[0].status_code, 'engine_not_running');
  console.log("ok   a failed scope's rows are stale, the others not");

  const lost = await wait((s) => s.connection === 'retrying', 'the stream ended');
  assert.strictEqual(lost.rows.length, 2);
  assert.ok(lost.rows.every((row) => row.stale));
  assert.match(lost.diagnostic, /lost the user daemon/);
  assert.match(lost.diagnostic, /is a diagnostic/);
  assert.doesNotMatch(lost.diagnostic, /unreadable line/);
  console.log('ok   when the stream ends every row stays, stale; stderr is diagnostics only');

  const away = await wait((s) => s.connection === 'unavailable', 'the daemon is unavailable');
  assert.strictEqual(away.errors[0].status_code, 'daemon_unavailable');
  assert.strictEqual(away.rows.length, 2);
  console.log('ok   an unavailable daemon is reported, last-known rows kept');

  const back = await wait((s) => s.connection === 'live' && s.generation === 2, 'the stream came back');
  assert.deepStrictEqual(back.rows.map((row) => row.name), ['fresh']);
  assert.strictEqual(back.errors.length, 0);
  console.log('ok   the client starts again and a new snapshot replaces the rows');

  assert.strictEqual(runs.length, 2);
  assert.ok(fs.readFileSync(`${stateFile}.argv`, 'utf8').split('\n').filter(Boolean)
    .every((line) => line === 'daemon watch --json'));
  const pid = Number(fs.readFileSync(`${stateFile}.pid`, 'utf8'));
  list.stop();
  await new Promise((resolve) => setTimeout(resolve, 300));
  assert.throws(() => process.kill(pid, 0));
  const ended = seen.length;
  await new Promise((resolve) => setTimeout(resolve, 600));
  assert.strictEqual(seen.length, ended);
  console.log('ok   stop ends the client, and it is not started again');
})().catch((err) => {
  console.error(`FAIL ${err.stack}`);
  process.exit(1);
});
JS
FAKE_STATE="$tmp/state" node "$tmp/driver.js" "$tmp/out/liveList.js" "$tmp/otter" "$tmp/state"
