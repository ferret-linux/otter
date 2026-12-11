#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Holt's live box list (holt/electron/liveList.ts) against a fake otter
# whose `daemon watch --json` splits JSON lines and a UTF-8 character
# across chunks, writes diagnostics to stderr, loses the daemon, reports it
# unavailable, and comes back. Then the Registry and Cleanup pages in a
# headless Electron against a fake window.otter. Needs Node and Holt's npm
# dependencies (make -C holt deps); without them it is skipped.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
holt="$root/holt"
pass() { printf 'ok   %s\n' "$1"; }
if ! command -v node >/dev/null 2>&1 || [[ ! -x "$holt/node_modules/.bin/tsc" ]]; then
    printf 'SKIP holt: needs node and holt/node_modules (make -C holt deps)\n'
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

# Holt's pure main-process modules, compiled on their own.
(cd "$holt" && node_modules/.bin/tsc --ignoreConfig electron/preferences.ts electron/fonts.ts --outDir "$tmp/pure" --module nodenext \
    --moduleResolution nodenext --target es2022 --strict --types node --skipLibCheck)
cat >"$tmp/pure.js" <<'JS'
const assert = require('assert');
const dir = process.argv[2];
const { parsePreferences, parseWindowColors, DEFAULT_PREFERENCES } = require(`${dir}/preferences.js`);

assert.deepStrictEqual(parsePreferences(undefined), DEFAULT_PREFERENCES);
assert.deepStrictEqual(
  parsePreferences({ theme: 'light', accent: 'teal', scheme: 'vibrant', uiFont: '', monoFont: 'Iosevka',
    animations: 'no', toasts: false }),
  { theme: 'light', accent: '#00BCD4', scheme: 'vibrant', uiFont: 'Roboto', monoFont: 'Iosevka',
    animations: true, toasts: false });
assert.strictEqual(parsePreferences({ scheme: 'tonal_spot' }).scheme, 'neutral');
assert.strictEqual(parsePreferences({ uiFont: 'Bad\nName', monoFont: 'Tab\tbed' }).uiFont, 'Roboto');
assert.strictEqual(parsePreferences({ monoFont: 'Tab\tbed' }).monoFont, 'Fira Code');
console.log('ok   preferences: bad fields fall back to defaults, good ones kept');
assert.deepStrictEqual(parseWindowColors({ light: '#FAFAFA', dark: 'black' }), { light: '#FAFAFA', dark: '#111414' });
assert.deepStrictEqual(parseWindowColors(null), { light: '#F5FAFA', dark: '#111414' });
console.log('ok   window colours: bad ones fall back to the defaults');

const { parseFcList } = require(`${dir}/fonts.js`);
assert.deepStrictEqual(
  parseFcList('Fira Code|100\nNoto Sans|\nFira Code|100\n|0\nDejaVu Sans Mono|100\nnoto sans|0\n'),
  [{ family: 'DejaVu Sans Mono', mono: true }, { family: 'Fira Code', mono: true }, { family: 'Noto Sans', mono: false }]);
assert.deepStrictEqual(parseFcList(''), []);
console.log('ok   fonts: fc-list families parse, mono marked, duplicates merged');
JS
node "$tmp/pure.js" "$tmp/pure"

# The pages, built from the real sources and clicked in a headless Electron.
ui="$tmp/ui"
mkdir "$ui"
ln -s "$holt/node_modules" "$ui/node_modules"
cat >"$ui/index.html" <<'HTML'
<!doctype html>
<div id="root"></div>
<script type="module" src="./entry.tsx"></script>
HTML
cat >"$ui/vite.config.mjs" <<'JS'
export default { base: './', logLevel: 'error', oxc: { jsx: { runtime: 'automatic' } },
  build: { chunkSizeWarningLimit: 5000 } };
JS
cat >"$ui/entry.tsx" <<TSX
import { useEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { NotificationProvider, NotificationToggle, useNotifications } from '$holt/src/notifications';
import Button from '@mui/material/Button';
import Registry from '$holt/src/pages/Registry';
import Cleanup from '$holt/src/pages/Cleanup';
import Settings from '$holt/src/pages/Settings';
import { errorMessage } from '$holt/src/otterJson';
import { getLuminance, useTheme } from '@mui/material/styles';
import { buildTheme, schemeColors } from '$holt/src/theme';
import { DEFAULT_PREFERENCES, SCHEME_STYLES } from '$holt/electron/preferences';
import type { Preferences } from '$holt/electron/preferences';
import { PreferencesProvider, usePreferences } from '$holt/src/preferences';
import { fontStack } from '$holt/src/fonts';
import '$holt/src/global.css';
import '@fontsource/cascadia-code/400.css';
import LinearProgress from '@mui/material/LinearProgress';
import TerminalView, { setTerminalFont } from '$holt/src/components/console/TerminalView';
TSX
cat >>"$ui/entry.tsx" <<'TSX'

const check = (ok: unknown, what: string) => { if (!ok) throw new Error(what); };
const tick = () => new Promise((resolve) => setTimeout(resolve, 50));
const listeners = new Set<(entry: unknown) => void>();
const emit = (args: string[]) => listeners.forEach((listener) => listener({ args, status: 'ok' }));
const done = (value: unknown) => ({ stdout: JSON.stringify(value), stderr: '', exitCode: 0 });

// Registry: each removal and each list read ends when the test says so.
const pulled = new Set(['alpha', 'bravo']);
const removals = new Map<string, () => void>();
const heldReads: (() => void)[] = [];
let holdReads = false;
const images = () => ['alpha', 'bravo'].map((name) => ({
  name, image: `example/${name}`, family: 'test', architecture: ['amd64'], size: 1,
  built_at: '2026-01-01T00:00:00Z', pulled: pulled.has(name),
  staleness: pulled.has(name) ? 'current' : 'not_pulled',
}));

// Cleanup: two leftovers, one of which can't be removed.
let leftovers = ['/tmp/gone', '/tmp/stuck'];
const report = (mode: string, paths: string[], removed: number, failed: string[]) => ({
  mode, removed, scopes: [],
  items: paths.map((path) => ({ category: 'icon', scope: 'host', path, reason: 'unused', action: 'remove' })),
  problems: failed.map((path) => ({ severity: 'error', category: 'icon', scope: 'host', path,
    message: 'permission denied', hard: true })),
});

// Preferences saved by Holt, and a desktop whose light/dark the test flips.
const saved: Preferences[] = [];
const windowColorCalls: unknown[] = [];
let failSaves = false;
let desktopDark = true;
const desktopListeners = new Set<() => void>();
window.matchMedia = ((media: string) => ({
  media,
  get matches() { return media.includes('dark') ? desktopDark : false; },
  addEventListener: (_type: string, listener: () => void) => desktopListeners.add(listener),
  removeEventListener: (_type: string, listener: () => void) => desktopListeners.delete(listener),
  addListener: () => {},
  removeListener: () => {},
})) as unknown as typeof window.matchMedia;
const flipDesktop = (dark: boolean) => {
  desktopDark = dark;
  desktopListeners.forEach((listener) => listener());
};

(window as unknown as { otter: unknown }).otter = {
  run: (_command: string, args: string[]) => {
    if (args[0] === 'list') return Promise.resolve(done([]));
    if (args[0] === 'settings') {
      return Promise.resolve(done([{ section: 'container', field: 'hostname', kind: 'text', value: '',
        description: 'Default hostname.' }]));
    }
    if (args[1] === 'list') {
      const result = done(images());
      if (!holdReads) return Promise.resolve(result);
      return new Promise((resolve) => heldReads.push(() => resolve(result)));
    }
    return new Promise((resolve) => removals.set(args[2], () => {
      pulled.delete(args[2]);
      emit(args);
      resolve({ stdout: '', stderr: '', exitCode: 0 });
    }));
  },
  exec: (args: string[]) => {
    if (args.includes('--no-apply')) return Promise.resolve(done(report('plan', leftovers, 0, [])));
    const planned = leftovers;
    leftovers = ['/tmp/stuck'];
    emit(args);
    return Promise.resolve(done(report('apply', planned, 1, leftovers)));
  },
  onLog: (listener: (entry: unknown) => void) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  },
  copyText: () => Promise.resolve(),
  windowColors: (colors: unknown) => {
    windowColorCalls.push(colors);
    return Promise.resolve();
  },
  term: {
    attach: () => Promise.resolve(''),
    onData: () => () => {},
    write: () => Promise.resolve(),
    resize: () => Promise.resolve(),
  },
  fonts: () => Promise.resolve([{ family: 'Noto Sans', mono: false }, { family: 'Iosevka', mono: true }]),
  preferences: {
    initial: DEFAULT_PREFERENCES,
    set: (value: Preferences) => {
      if (failSaves) return Promise.reject(new Error('disk full'));
      saved.push(value);
      return Promise.resolve();
    },
  },
};

const mount = async (page: JSX.Element) => {
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  root.render(
    <PreferencesProvider>
      <NotificationProvider>{page}</NotificationProvider>
    </PreferencesProvider>,
  );
  await tick();
  return { host, close: () => { root.unmount(); host.remove(); } };
};

const results: string[] = [];
const ok = (what: string) => results.push(`ok   ${what}`);

let notify: ReturnType<typeof useNotifications>['notify'] = () => {};
function Notifier() {
  notify = useNotifications().notify;
  return null;
}

let prefsProbe: ReturnType<typeof usePreferences> | null = null;
let notifyChanges = 0;
function NotifyWatcher() {
  const { notify: current } = useNotifications();
  useEffect(() => {
    notifyChanges += 1;
  }, [current]);
  return null;
}
let themeSeen: unknown = null;
function PrefsProbe() {
  prefsProbe = usePreferences();
  themeSeen = useTheme();
  return null;
}

async function run() {
  window.otter.preferences.initial = { ...DEFAULT_PREFERENCES, theme: 'auto' };
  const prefsHost = document.body.appendChild(document.createElement('div'));
  const prefsRoot = createRoot(prefsHost);
  prefsRoot.render(<PreferencesProvider><PrefsProbe /></PreferencesProvider>);
  await tick();
  const bodyColour = () => getComputedStyle(document.body).backgroundColor;
  const darkBody = bodyColour();
  check(prefsProbe!.mode === 'dark', `automatic started ${prefsProbe!.mode} on a dark desktop`);
  flipDesktop(false);
  await tick();
  check(prefsProbe!.mode === 'light' && bodyColour() !== darkBody, 'automatic did not follow the desktop to light');
  prefsProbe!.update({ theme: 'dark' });
  await tick();
  check(prefsProbe!.mode === 'dark', 'choosing dark did not apply');
  check(saved.length === 1 && saved[0].theme === 'dark' && saved[0].accent === DEFAULT_PREFERENCES.accent,
    `choosing dark saved ${JSON.stringify(saved)}`);
  ok('preferences: automatic follows the desktop live; a change applies and saves');
  prefsProbe!.update({ accent: '#111111' });
  prefsProbe!.update({ accent: '#222222' });
  prefsProbe!.update({ accent: '#333333' });
  await tick();
  check(saved.length === 3 && saved[1].accent === '#111111' && saved[2].accent === '#333333',
    `quick changes were not coalesced: ${saved.map((item) => item.accent).join(' ')}`);
  ok('preferences: quick changes save the first and the latest, not each one');
  const themeBefore = themeSeen;
  prefsProbe!.update({ toasts: false });
  await tick();
  check(themeSeen === themeBefore, 'switching toasts rebuilt the theme');
  ok('preferences: a change the theme does not use keeps the theme');
  await new Promise((resolve) => setTimeout(resolve, 400));
  const accent = '#333333';
  check(JSON.stringify(windowColorCalls[windowColorCalls.length - 1]) === JSON.stringify({
    light: schemeColors(accent, 'neutral', 'light').surface.base,
    dark: schemeColors(accent, 'neutral', 'dark').surface.base,
  }), `the window colours sent were ${JSON.stringify(windowColorCalls)}`);
  check(windowColorCalls.length <= 2, `window colours were sent ${windowColorCalls.length} times for one burst`);
  ok("preferences: the window opens in the scheme's own background next time");
  prefsRoot.unmount();
  prefsHost.remove();
  flipDesktop(true);
  saved.length = 0;
  window.otter.preferences.initial = DEFAULT_PREFERENCES;

  const dark = buildTheme(DEFAULT_PREFERENCES, 'dark');
  const light = buildTheme(DEFAULT_PREFERENCES, 'light');
  check(dark.palette.mode === 'dark' && light.palette.mode === 'light', 'the theme ignores its mode');
  check(getLuminance(dark.palette.surface.base) < getLuminance(light.palette.surface.base),
    'the dark theme is not darker than the light one');
  for (const style of SCHEME_STYLES) {
    for (const mode of ['light', 'dark'] as const) {
      const colors = schemeColors('#00BCD4', style, mode);
      const all = [...Object.entries(colors).filter(([key]) => key !== 'surface').map(([, value]) => value),
        ...Object.entries(colors.surface).filter(([key]) => !['selected', 'shadow'].includes(key)).map(([, value]) => value)];
      check(all.every((value) => /^#[0-9a-f]{6}$/i.test(value as string)), `${style} ${mode} has a colour that is not #RRGGBB`);
    }
  }
  check(schemeColors('#00BCD4', 'vibrant', 'dark').primary !== schemeColors('#E8638B', 'vibrant', 'dark').primary,
    'the accent does not change the primary colour');
  check(schemeColors('#00BCD4', 'neutral', 'dark').primary !== schemeColors('#00BCD4', 'vibrant', 'dark').primary,
    'the scheme style does not change the primary colour');
  ok('theme: every scheme style builds light and dark from the accent');
  const tooltip = light.components!.MuiTooltip!.styleOverrides!.tooltip as { color?: string };
  check(tooltip.color === schemeColors(DEFAULT_PREFERENCES.accent, DEFAULT_PREFERENCES.scheme, 'light').onSurface,
    `light tooltips have text ${tooltip.color}`);
  ok('theme: tooltip text follows the scheme, readable in light mode');
  const fontSets: string[] = [];
  const fakeTerm = { options: new Proxy({} as { fontFamily?: string }, {
    set: (target, key, value) => {
      if (key === 'fontFamily') fontSets.push(value);
      (target as Record<string | symbol, unknown>)[key] = value;
      return true;
    },
  }) };
  let measured = 0;
  const cascadia = fontStack('Cascadia Code', 'mono');
  setTerminalFont(fakeTerm, cascadia, () => true, () => { measured += 1; });
  for (let wait = 0; wait < 40 && measured === 0; wait += 1) await tick();
  check(measured === 1 && fontSets.length >= 3 && fontSets[fontSets.length - 1] === cascadia,
    `a terminal's new web font was not measured once loaded: ${measured} ${JSON.stringify(fontSets)}`);
  ok('terminal: a newly chosen web font is measured again once it loads');
  check(fontStack('My "Odd" Font', 'mono') === '"My Odd Font", "Fira Code", monospace',
    `a font name is not quoted safely: ${fontStack('My "Odd" Font', 'mono')}`);
  const gone = buildTheme({ ...DEFAULT_PREFERENCES, uiFont: 'Gone Font', monoFont: 'Gone Mono' }, 'dark');
  check(gone.typography.fontFamily!.endsWith('Roboto, sans-serif') && gone.mono.endsWith('"Fira Code", monospace'),
    'a missing font does not fall back to a built-in one');
  ok('fonts: any font name is quoted safely and falls back to a built-in');

  const wrapped = errorMessage(new Error("Error invoking remote method 'otter:run': Error: ERROR failed to stop 'x'"));
  check(wrapped === "ERROR failed to stop 'x'", `a failed otter run reads: ${wrapped}`);
  ok("errors: a failed call shows otter's message, not Electron's IPC wrapper");

  const notifier = await mount(<Notifier />);
  notify('success', 'First');
  await tick();
  notify('error', 'Second', 'it broke');
  await tick();
  const toasts = [...document.querySelectorAll('[role="status"]')];
  check(toasts.length === 1 && toasts[0].textContent!.includes('Second') && !toasts[0].textContent!.includes('First'),
    `a new notification did not replace the toast showing: ${toasts.map((toast) => toast.textContent).join(' | ')}`);
  ok('notifications: one toast at a time, the newest replacing the last');
  notifier.close();

  window.otter.preferences.initial = { ...DEFAULT_PREFERENCES, toasts: false, animations: false };
  const quietHost = document.body.appendChild(document.createElement('div'));
  const quietRoot = createRoot(quietHost);
  quietRoot.render(
    <PreferencesProvider>
      <NotificationProvider>
        <Notifier />
        <NotificationToggle />
        <div className="holt-page">page</div>
        <Button>Press</Button>
        <LinearProgress />
        <NotifyWatcher />
        <PrefsProbe />
      </NotificationProvider>
    </PreferencesProvider>,
  );
  await tick();
  notify('error', 'Hidden');
  await tick();
  check(quietHost.querySelectorAll('[role="status"]').length === 0 && document.querySelectorAll('[role="status"]').length === 0,
    'a toast showed with toasts off');
  check(quietHost.querySelector('.MuiBadge-badge')?.textContent === '1', 'with toasts off the notification was not recorded');
  ok('notifications: toasts off still records into the panel');
  const page = quietHost.querySelector('.holt-page')!;
  check(getComputedStyle(page).animationName === 'none', `with animations off a page still animates: ${getComputedStyle(page).animationName}`);
  const press = [...quietHost.querySelectorAll('button')].find((item) => item.textContent === 'Press')!;
  press.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
  await tick();
  check(!press.querySelector('.MuiTouchRipple-root'), 'with animations off a button still ripples');
  ok("animations: off stops holt's and MUI's motion");
  const bar = quietHost.querySelector('.MuiLinearProgress-bar')!;
  check(getComputedStyle(bar).animationName !== 'none', 'with animations off a busy bar stands still and empty');
  ok('animations: off still moves busy indicators');
  const watched = notifyChanges;
  prefsProbe!.update({ toasts: true });
  await tick();
  check(notifyChanges === watched, 'switching toasts changed notify, re-running every page effect that uses it');
  ok('notifications: switching toasts does not disturb the pages');
  quietRoot.unmount();
  quietHost.remove();
  window.otter.preferences.initial = DEFAULT_PREFERENCES;

  const registry = await mount(<Registry />);
  const remove = (name: string) =>
    registry.host.querySelector<HTMLButtonElement>(`button[aria-label="Remove ${name}"]`)!;
  const busy = (name: string) => remove(name).disabled && !!remove(name).querySelector('[role="progressbar"]');
  remove('Alpha').click();
  await tick();
  remove('Bravo').click();
  await tick();
  check(busy('Alpha') && busy('Bravo'), 'starting a second removal lost the first one\'s progress');
  holdReads = true;
  removals.get('alpha')!();
  await tick();
  check(busy('Bravo'), 'the first removal ending cleared the second one\'s progress');
  ok('registry: images being removed together each keep their own progress');
  removals.get('bravo')!();
  await tick();
  // The newer read answers first.
  for (const release of heldReads.reverse()) release();
  await tick();
  check(remove('Alpha').disabled && remove('Bravo').disabled, 'an older list read replaced a newer one');
  ok('registry: a list read that answers late is ignored');
  registry.close();

  const terminalPage = await mount(<div style={{ width: 400, height: 200 }}><TerminalView id={1} /></div>);
  for (let wait = 0; wait < 20 && !terminalPage.host.querySelector('.xterm-rows'); wait += 1) await tick();
  const rows = terminalPage.host.querySelector<HTMLElement>('.xterm-rows');
  check(rows && getComputedStyle(rows).fontFamily.includes('Fira Code'), `a new terminal does not use the mono font: ${rows && getComputedStyle(rows).fontFamily}`);
  ok("terminal: a new terminal starts in the theme's mono font");
  terminalPage.close();

  const settings = await mount(<Settings version="" />);
  await tick();
  const inside = (selector: string) => settings.host.querySelector<HTMLElement>(selector)!;
  const pressNamed = (label: string) =>
    [...settings.host.querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent === label)!;
  const typeInto = (input: HTMLInputElement, value: string) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  };
  const lastSaved = () => saved[saved.length - 1];
  check(inside('[aria-label="Settings for"]') && pressNamed('Holt').getAttribute('aria-pressed') === 'true',
    'Settings does not open on the Holt view');
  pressNamed('Light').click();
  await tick();
  check(lastSaved()?.theme === 'light', 'choosing Light did not save it');
  inside('[aria-label="Rose"]').click();
  await tick();
  check(lastSaved().accent === '#E8638B', `choosing Rose saved ${lastSaved().accent}`);
  const hex = inside('input[name="accent-hex"]') as HTMLInputElement;
  const count = saved.length;
  typeInto(hex, '#12');
  await tick();
  check(saved.length === count && hex.getAttribute('aria-invalid') === 'true', 'a half-typed colour was saved or not flagged');
  typeInto(hex, '#123456');
  await tick();
  check(lastSaved().accent === '#123456', `a typed colour saved ${lastSaved().accent}`);
  const picker = inside('[aria-label="Custom colour"] input[type="color"]') as HTMLInputElement | null;
  check(picker, 'with a custom colour chosen the colour picker is gone');
  typeInto(picker!, '#abcdef');
  await tick();
  check(lastSaved().accent === '#ABCDEF', `the colour picker saved ${lastSaved().accent}`);
  const mono = inside('input[name="mono-font"]') as HTMLInputElement;
  mono.focus();
  mono.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
  await tick();
  const options = [...document.querySelectorAll('[role="option"]')].map((item) => item.textContent);
  check(options.includes('Fira CodeBuilt-in') && options.includes('Iosevka') && !options.some((item) => item!.startsWith('Noto')),
    `the mono font list reads ${JSON.stringify(options)}`);
  mono.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  pressNamed('Otter').click();
  await tick();
  const hostname = inside('input[name="hostname"]') as HTMLInputElement;
  typeInto(hostname, 'edited');
  await tick();
  pressNamed('Holt').click();
  await tick();
  pressNamed('Otter').click();
  await tick();
  check((inside('input[name="hostname"]') as HTMLInputElement).value === 'edited', 'switching views lost an unsaved otter edit');
  ok('settings: holt view saves each choice; otter edits survive the switch');
  failSaves = true;
  pressNamed('Holt').click();
  await tick();
  pressNamed('Dark').click();
  await tick();
  failSaves = false;
  check([...document.querySelectorAll('[role="status"]')].some((toast) => toast.textContent!.includes('disk full')),
    'a failed save of the Holt settings went unreported');
  ok('settings: a Holt setting that cannot be saved is reported');
  settings.close();
  saved.length = 0;

  const cleanup = await mount(<Cleanup />);
  const button = (start: string) => [...cleanup.host.querySelectorAll('button')]
    .find((item) => item.textContent!.startsWith(start))!;
  const text = () => cleanup.host.textContent!;
  button('Scan').click();
  await tick();
  button('Clean up').click();
  await tick();
  check(text().includes('Removed 1 item.') && text().includes('permission denied'),
    'the outcome of the clean up is not shown');
  check(text().includes('Will remove') && !text().includes('/tmp/gone'),
    'after a clean up the page still lists what was removed');
  check(button('Clean up').textContent === 'Clean up 1 item', 'what is left cannot be cleaned up');
  ok('cleanup: after cleaning up, the page shows what is left');
  emit(['cleanup', '--json', '--no-apply']);
  await tick();
  check(text().includes('Will remove'), 'a preview command dropped the scan');
  emit(['remove', 'box']);
  await tick();
  check(!text().includes('/tmp/stuck') && !text().includes('Removed 1 item.'),
    'the scan stayed after Holt changed something');
  ok('cleanup: a change made elsewhere in Holt drops the old scan');
  cleanup.close();
}

(window as unknown as { result: Promise<unknown> }).result = run().then(
  () => ({ results, failure: '' }),
  (err: Error) => ({ results, failure: err.message }),
);
TSX
cat >"$ui/main.js" <<'JS'
const { app, BrowserWindow } = require('electron');
const path = require('path');
app.whenReady().then(async () => {
  const win = new BrowserWindow({ show: false });
  await win.loadFile(path.join(__dirname, 'dist', 'index.html'));
  const { results, failure } = await win.webContents.executeJavaScript('window.result');
  for (const line of results) console.log(line);
  if (failure) console.error(`FAIL ${failure}`);
  app.exit(failure ? 1 : 0);
}).catch((err) => {
  console.error(`FAIL ${err.stack}`);
  app.exit(1);
});
JS
(cd "$ui" && node_modules/.bin/vite build >/dev/null)
timeout 60 "$holt/node_modules/electron/dist/electron" --ozone-platform=headless --no-sandbox --disable-gpu \
    --user-data-dir="$ui/user-data" "$ui/main.js"
