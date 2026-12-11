import { app, BrowserWindow, clipboard, dialog, ipcMain, Menu, nativeTheme } from 'electron';
import type { WebContents } from 'electron';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { execFile, spawn } from 'child_process';
import type { ChildProcessWithoutNullStreams } from 'child_process';
import * as pty from 'node-pty';
import { readLines } from './lines';
import { parsePreferences, parseWindowColors } from './preferences';
import type { Preferences, WindowColors } from './preferences';
import { parseFcList } from './fonts';
import type { SystemFont } from './fonts';
import { LiveList } from './liveList';
import { keepTail, LOG_MAX_BYTES, LOG_MAX_COMMANDS, OUTPUT_MAX_BYTES, overflow } from './logCap';

function createWindow(): void {
  Menu.setApplicationMenu(null);
  const win = new BrowserWindow({
    width: 1200,
    height: 800,
    minWidth: 800,
    minHeight: 600,
    // Holt's background from the first frame, before the page paints:
    // Electron's default is white, which flashed on a dark launch.
    backgroundColor: windowBackground(),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
    },
  });

  const dev = process.argv.includes('--dev');
  if (dev) {
    win.loadURL('http://localhost:5173');
  } else {
    win.loadFile(path.join(__dirname, '..', 'dist', 'index.html'));
  }
  // Holt uses hash-based routing. Keep the renderer with the preload bridge
  // on the page selected by the main process.
  win.webContents.on('will-navigate', (event) => event.preventDefault());
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  // Terminal sessions, log streams and the live list outlive page
  // navigation, not the window.
  const contents = win.webContents;
  win.on('closed', () => {
    killTerminals((session) => session.owner === contents);
    killStreams((stream) => stream.owner === contents);
    stopLive(contents);
  });
}

app.whenReady().then(() => {
  createWindow();
  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) createWindow();
  });
});

app.on('window-all-closed', () => {
  if (process.platform !== 'darwin') app.quit();
});

const stripAnsi = (s: string): string => s.replace(/\u001b\[[0-9;]*m/g, '');

/** Sends to a window's page unless the window has closed. */
const sendTo = (owner: WebContents, channel: string, ...payload: unknown[]): void => {
  if (!owner.isDestroyed()) owner.send(channel, ...payload);
};

interface LogEntry {
  id: number;
  ts: number;
  command: string;
  args: string[];
  input?: string;
  status: 'running' | 'ok' | 'error';
  exitCode?: number;
  durationMs?: number;
  stdout?: string;
  stderr?: string;
}

let logId = 0;
const otterLog: LogEntry[] = [];
/** Each kept entry's size in bytes, in the same order as otterLog. */
const logSizes: number[] = [];

const entrySize = (entry: LogEntry): number =>
  [entry.stdout, entry.stderr, entry.input, entry.args.join(' ')].reduce(
    (sum, text) => sum + (text ? Buffer.byteLength(text) : 0),
    0,
  );

const broadcastLog = (entry: LogEntry): void => {
  for (const win of BrowserWindow.getAllWindows()) win.webContents.send('otter:log', entry);
};

const appendLog = (entry: LogEntry): void => {
  otterLog.push(entry);
  logSizes.push(entrySize(entry));
  // Past the caps the oldest commands go, here and in every open Verbose page.
  const drop = overflow(logSizes, LOG_MAX_COMMANDS, LOG_MAX_BYTES);
  if (drop > 0) {
    const dropped = otterLog.splice(0, drop).map((old) => old.id);
    logSizes.splice(0, drop);
    for (const win of BrowserWindow.getAllWindows()) win.webContents.send('otter:log:drop', dropped);
  }
  broadcastLog(entry);
};

// Replicate the shell's argument expansion (which a terminal applies before
// otter ever runs): $VAR / ${VAR} from the main process env, plus a leading
// "~" into the user's home directory. holt spawns without a shell, so this
// restores the behaviour CLI users get for free.
const expandEnv = (value: string): string =>
  value.replace(/\$\{(\w+)\}|\$(\w+)/g, (match, braced: string, plain: string) => {
    const name = braced || plain;
    return process.env[name] !== undefined ? process.env[name] : match;
  });

const expandValue = (value: string): string => {
  const expanded = expandEnv(value);
  if (expanded === '~') return os.homedir();
  if (expanded.startsWith('~/')) return `${os.homedir()}${expanded.slice(1)}`;
  return expanded;
};

ipcMain.handle('otter:expand-env', (_event, value: string) => expandValue(value));

ipcMain.handle('otter:log:get', () => otterLog.slice());
ipcMain.handle('holt:copy-text', (_event, text: string) => clipboard.writeText(text));

ipcMain.handle('holt:fetch-manifest', async (_event, source: string) => {
  const url = new URL(source);
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw new Error('Enter an HTTP or HTTPS manifest URL.');
  }
  const response = await fetch(url, { signal: AbortSignal.timeout(10_000) });
  if (!response.ok || !response.body) {
    await response.body?.cancel();
    throw new Error(`Could not download the manifest (HTTP ${response.status}).`);
  }
  const limit = 2 * 1024 * 1024;
  const reader = response.body.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: true });
  let size = 0;
  let manifest = '';
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) return manifest + decoder.decode();
      size += value.byteLength;
      if (size > limit) throw new Error('The manifest exceeds 2 MiB.');
      manifest += decoder.decode(value, { stream: true });
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
});
ipcMain.handle('otter:log:clear', () => {
  otterLog.length = 0;
  logSizes.length = 0;
});

interface RunOptions {
  event?: Electron.IpcMainInvokeEvent;
  command: string;
  args: string[];
  input?: string;
  onStdoutLine?: (line: string) => void;
  // Resolve with the exit code instead of rejecting when otter fails, so
  // callers keep the JSON otter printed alongside the failure.
  resolveOnError?: boolean;
}

// Holt always invokes otter's canonical command names, never their aliases.
const ROOTLESS_COMMANDS = new Set([
  'create', 'enter', 'list', 'start', 'stop', 'restart', 'pause', 'remove',
  'upgrade', 'lock', 'unlock', 'inspect', 'journal', 'entry', 'cleanup',
  'backup', 'restore', 'clone',
]);
// Commands whose --root flag belongs after a subcommand. Assemble uses its
// own --rootless-only switch because scope belongs to each manifest entry.
const ROOTLESS_SUBCOMMANDS: Record<string, Set<string>> = {
  registry: new Set(['list', 'pull', 'remove']),
};

const isRootFlag = (arg: string): boolean =>
  arg === '--root' || arg.startsWith('--root=') || arg === '-r' || arg.startsWith('-r=');

const enforceRootlessArgs = (args: string[]): string[] => {
  if (args.length === 0) return args;
  // Arguments after "--" belong to the command run inside the container.
  const separator = args.indexOf('--');
  const otterArgs = separator === -1 ? args : args.slice(0, separator);
  if (otterArgs.some(isRootFlag)) return args;
  const offset = args[0]?.startsWith('--container-manager=') ? 1 : 0;
  const [sub, maybeSub] = args.slice(offset);
  if (sub === 'restore' && otterArgs.includes('--inspect')) return args;
  if (ROOTLESS_COMMANDS.has(sub)) return [...args.slice(0, offset + 1), '--root=false', ...args.slice(offset + 1)];
  const subcommands = ROOTLESS_SUBCOMMANDS[sub];
  if (subcommands && maybeSub !== undefined && subcommands.has(maybeSub)) {
    return [...args.slice(0, offset + 2), '--root=false', ...args.slice(offset + 2)];
  }
  return args;
};

interface RunOutcome {
  stdout: string;
  stderr: string;
  exitCode: number | null;
  spawnCode?: string;
}

const runCommand = (options: RunOptions): Promise<RunOutcome> => {
  const { event, command, args, input, onStdoutLine, resolveOnError } = options;
  if (command !== 'otter') return Promise.reject(new Error('Holt only runs the otter CLI'));
  const effectiveArgs = enforceRootlessArgs(args);
  return new Promise((resolve, reject) => {
    const entry: LogEntry = {
      id: logId++,
      ts: Date.now(),
      command,
      args: effectiveArgs,
      ...(input === undefined ? {} : { input }),
      status: 'running',
    };
    broadcastLog(entry);

    const sendStep = (message: string | null): void => {
      if (onStdoutLine && event) sendTo(event.sender, 'otter:run-step', message);
    };

    let settled = false;
    const finish = (status: 'ok' | 'error', exitCode: number | undefined, stdout: string, stderr: string) => {
      entry.status = status;
      entry.exitCode = exitCode;
      entry.durationMs = Date.now() - entry.ts;
      entry.stdout = keepTail(stripAnsi(stdout), OUTPUT_MAX_BYTES);
      entry.stderr = keepTail(stripAnsi(stderr), OUTPUT_MAX_BYTES);
      appendLog(entry);
    };

    const child = spawn(command, effectiveArgs);
    // Decoded once at the end, so a character split across chunks is whole.
    const stdoutChunks: Buffer[] = [];
    const stderrChunks: Buffer[] = [];
    child.stdout.on('data', (chunk: Buffer) => stdoutChunks.push(chunk));
    child.stderr.on('data', (chunk: Buffer) => stderrChunks.push(chunk));
    if (onStdoutLine) {
      // A line too long to decode ends the progress lines, not the command.
      readLines(child.stdout, (line) => {
        const trimmed = line.trim();
        if (trimmed) onStdoutLine(trimmed);
      }, () => {});
    }

    child.on('error', (err) => {
      if (settled) return;
      settled = true;
      sendStep(null);
      finish('error', undefined, '', err.message);
      if (resolveOnError) {
        resolve({ stdout: '', stderr: err.message, exitCode: null, spawnCode: (err as NodeJS.ErrnoException).code });
        return;
      }
      reject(new Error(err.message));
    });

    child.on('close', (code, signal) => {
      if (settled) return;
      settled = true;
      sendStep(null);
      const stdout = Buffer.concat(stdoutChunks).toString();
      const stderr = Buffer.concat(stderrChunks).toString();
      if (code !== 0 || signal) {
        finish('error', code ?? undefined, stdout, stderr);
        if (resolveOnError) {
          resolve({ stdout: entry.stdout ?? '', stderr: entry.stderr ?? '', exitCode: code });
          return;
        }
        reject(new Error(entry.stderr?.trim() || `command exited with code ${String(code)}`));
        return;
      }
      finish('ok', 0, stdout, stderr);
      resolve({ stdout: entry.stdout ?? '', stderr: entry.stderr ?? '', exitCode: 0 });
    });

    child.stdin.on('error', () => {});
    if (input !== undefined) {
      child.stdin.write(input);
    }
    child.stdin.end();
  });
};

ipcMain.handle('otter:run', (_event, command: string, args: string[], input?: string) =>
  runCommand({ command, args, input }),
);

ipcMain.handle('otter:run-stream', (event, command: string, args: string[], input?: string) =>
  runCommand({
    event,
    command,
    args,
    input,
    onStdoutLine: (line) => {
      try {
        const obj = JSON.parse(line) as Record<string, unknown>;
        if (typeof obj.message === 'string') sendTo(event.sender, 'otter:run-step', obj.message);
      } catch {
        // not JSON — ignore
      }
    },
  }),
);

ipcMain.handle('otter:exec', (_event, args: string[], input?: string) =>
  runCommand({ command: 'otter', args, input, resolveOnError: true }),
);

// ---- Long-running output streams (journal --follow) ----

interface StreamSession {
  child: ChildProcessWithoutNullStreams;
  owner: WebContents;
}

let streamId = 0;
const streams = new Map<number, StreamSession>();

const killStreams = (match: (stream: StreamSession) => boolean): void => {
  for (const [id, stream] of streams) {
    if (!match(stream)) continue;
    streams.delete(id);
    stream.child.kill();
  }
};

ipcMain.handle('otter:stream', (event, args: string[]) => {
  const id = ++streamId;
  const effectiveArgs = enforceRootlessArgs(args);
  const owner = event.sender;
  const entry: LogEntry = { id: logId++, ts: Date.now(), command: 'otter', args: effectiveArgs, status: 'running' };
  broadcastLog(entry);
  const child = spawn('otter', effectiveArgs);
  streams.set(id, { child, owner });
  const forward = (line: string) => sendTo(owner, 'otter:stream-line', id, stripAnsi(line));
  const tooLong = (err: unknown) => forward(err instanceof Error ? err.message : String(err));
  readLines(child.stdout, forward, tooLong);
  readLines(child.stderr, forward, tooLong);
  child.on('error', (err) => {
    sendTo(owner, 'otter:stream-line', id, err.message);
  });
  child.on('close', (code) => {
    streams.delete(id);
    entry.status = code === 0 || code === null ? 'ok' : 'error';
    entry.exitCode = code ?? undefined;
    entry.durationMs = Date.now() - entry.ts;
    appendLog(entry);
    sendTo(owner, 'otter:stream-end', id, code);
  });
  child.stdin.end();
  return id;
});

ipcMain.handle('otter:stream-stop', (_event, id: number) => {
  const stream = streams.get(id);
  if (!stream) return;
  streams.delete(id);
  stream.child.kill();
});

// ---- Live box list: one `otter daemon watch --json` per window ----

/** The renderer is sent the state at most this often, in milliseconds. */
const LIVE_PUSH_MS = 100;

interface LiveSession {
  list: LiveList;
  cancelPush: () => void;
}

const liveSessions = new Map<WebContents, LiveSession>();

/** The window's live list, its client started on first use. */
const liveSession = (owner: WebContents): LiveSession => {
  const existing = liveSessions.get(owner);
  if (existing) return existing;
  let push: NodeJS.Timeout | null = null;
  let lastOutcome = '';
  const list = new LiveList({
    command: 'otter',
    args: ['daemon', 'watch', '--json'],
    onChange: () => {
      push ??= setTimeout(() => {
        push = null;
        sendTo(owner, 'live:state', list.state());
      }, LIVE_PUSH_MS);
    },
    onRunEnd: ({ args, startedAt, code, stderr }) => {
      // A client that keeps failing the same way is logged once, not at
      // every retry.
      const outcome = `${String(code)}\n${stderr}`;
      if (outcome === lastOutcome) return;
      lastOutcome = outcome;
      appendLog({
        id: logId++,
        ts: startedAt,
        command: 'otter',
        args,
        status: code === 0 ? 'ok' : 'error',
        exitCode: code ?? undefined,
        durationMs: Date.now() - startedAt,
        stderr: keepTail(stripAnsi(stderr), OUTPUT_MAX_BYTES),
      });
    },
  });
  const session = { list, cancelPush: () => { if (push) clearTimeout(push); } };
  liveSessions.set(owner, session);
  list.start();
  return session;
};

const stopLive = (owner: WebContents): void => {
  const session = liveSessions.get(owner);
  if (!session) return;
  liveSessions.delete(owner);
  session.cancelPush();
  session.list.stop();
};

ipcMain.handle('live:get', (event) => liveSession(event.sender).list.state());

// ---- Built-in terminal: `otter enter <name>` on a pty ----

interface TerminalSession {
  id: number;
  name: string;
  manager?: string;
  proc: pty.IPty;
  buffer: string;
  exited: boolean;
  exitCode: number | null;
  owner: WebContents;
}

const TERMINAL_BUFFER_MAX = 256 * 1024;
const CONTAINER_NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$/;
let terminalId = 0;
const terminals = new Map<number, TerminalSession>();

function validateManager(manager?: string): void {
  if (manager !== undefined && manager !== 'podman' && manager !== 'docker' && manager !== 'nerdctl') {
    throw new Error('Unknown container engine');
  }
}

const killTerminals = (match: (session: TerminalSession) => boolean): void => {
  for (const [id, session] of terminals) {
    if (!match(session)) continue;
    terminals.delete(id);
    if (!session.exited) session.proc.kill();
  }
};

ipcMain.handle('term:spawn', (event, name: string, cols: number, rows: number, manager?: string) => {
  if (typeof name !== 'string' || !CONTAINER_NAME.test(name)) {
    throw new Error(`invalid container name: ${String(name)}`);
  }
  validateManager(manager);
  // --wait: a container still running its first-time setup is waited for
  // (with otter's own progress lines) instead of refused. The pty only ever
  // runs otter enter, never a host shell.
  const args = enforceRootlessArgs([...(manager ? [`--container-manager=${manager}`] : []), 'enter', '--wait', name]);
  const proc = pty.spawn('otter', args, {
    name: 'xterm-256color',
    cols: Math.max(2, Math.floor(cols) || 80),
    rows: Math.max(2, Math.floor(rows) || 24),
    cwd: os.homedir(),
    env: { ...process.env, TERM: 'xterm-256color' } as Record<string, string>,
  });
  const session: TerminalSession = { id: ++terminalId, name, manager, proc, buffer: '', exited: false, exitCode: null, owner: event.sender };
  terminals.set(session.id, session);
  const entry: LogEntry = { id: logId++, ts: Date.now(), command: 'otter', args, status: 'running' };
  broadcastLog(entry);
  proc.onData((data) => {
    session.buffer = (session.buffer + data).slice(-TERMINAL_BUFFER_MAX);
    sendTo(session.owner, 'term:data', session.id, data);
  });
  proc.onExit(({ exitCode }) => {
    session.exited = true;
    session.exitCode = exitCode;
    entry.status = exitCode === 0 ? 'ok' : 'error';
    entry.exitCode = exitCode;
    entry.durationMs = Date.now() - entry.ts;
    appendLog(entry);
    sendTo(session.owner, 'term:exit', session.id, exitCode);
  });
  return session.id;
});

ipcMain.handle('term:attach', (_event, id: number) => terminals.get(id)?.buffer ?? '');

ipcMain.handle('term:write', (_event, id: number, data: string) => {
  const session = terminals.get(id);
  if (session && !session.exited) session.proc.write(data);
});

ipcMain.handle('term:resize', (_event, id: number, cols: number, rows: number) => {
  const session = terminals.get(id);
  if (!session || session.exited) return;
  session.proc.resize(Math.max(2, Math.floor(cols)), Math.max(2, Math.floor(rows)));
});

ipcMain.handle('term:kill', (_event, id: number) => {
  killTerminals((session) => session.id === id);
});

ipcMain.handle('term:kill-for', (_event, name: string, manager?: string) => {
  killTerminals((session) => session.name === name && session.manager === manager);
});

ipcMain.handle('term:list', (_event, manager?: string) =>
  [...terminals.values()]
    .filter((session) => session.manager === manager)
    .map(({ id, name, exited, exitCode }) => ({ id, name, exited, exitCode })),
);

// ---- Console layout: groups and order of the Console's container list ----

// Mirrors ConsoleLayout in src/types.ts (the Electron build cannot import it).
interface ConsoleLayout {
  groups: { id: string; name: string; collapsed: boolean; members: string[] }[];
  ungrouped: string[];
  sort: 'manual' | 'name' | 'state';
}

const LAYOUT_SORTS = new Set(['manual', 'name', 'state']);
const emptyLayout = (): ConsoleLayout => ({ groups: [], ungrouped: [], sort: 'manual' });
function layoutPath(manager?: string): string {
  validateManager(manager);
  return path.join(app.getPath('userData'), manager ? `consoleLayout.${manager}.json` : 'consoleLayout.json');
}

const isStringArray = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((item) => typeof item === 'string');

/** The layout with only its known fields, or null if its shape is wrong. */
const parseLayout = (value: unknown): ConsoleLayout | null => {
  if (typeof value !== 'object' || value === null) return null;
  const { groups, ungrouped, sort } = value as Record<string, unknown>;
  if (!Array.isArray(groups) || !isStringArray(ungrouped) || typeof sort !== 'string' || !LAYOUT_SORTS.has(sort)) {
    return null;
  }
  const parsed: ConsoleLayout['groups'] = [];
  for (const group of groups as unknown[]) {
    if (typeof group !== 'object' || group === null) return null;
    const { id, name, collapsed, members } = group as Record<string, unknown>;
    if (typeof id !== 'string' || typeof name !== 'string' || typeof collapsed !== 'boolean' || !isStringArray(members)) {
      return null;
    }
    parsed.push({ id, name, collapsed, members });
  }
  return { groups: parsed, ungrouped, sort: sort as ConsoleLayout['sort'] };
};

ipcMain.handle('holt:layout:get', async (_event, manager?: string): Promise<ConsoleLayout> => {
  try {
    return parseLayout(JSON.parse(await fs.promises.readFile(layoutPath(manager), 'utf8'))) ?? emptyLayout();
  } catch {
    return emptyLayout();
  }
});

// Writes go one at a time, each to a temp file renamed over the old one, so
// a file is always complete.
let jsonWrites: Promise<void> = Promise.resolve();

function writeJsonAtomic(target: string, value: unknown): Promise<void> {
  const write = async () => {
    const temp = `${target}.tmp`;
    await fs.promises.mkdir(path.dirname(target), { recursive: true });
    await fs.promises.writeFile(temp, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
    await fs.promises.rename(temp, target);
  };
  const done = jsonWrites.then(write);
  jsonWrites = done.catch(() => undefined);
  return done;
}

ipcMain.handle('holt:layout:set', (_event, value: unknown, manager?: string): Promise<void> => {
  const layout = parseLayout(value);
  if (!layout) return Promise.reject(new Error('invalid console layout'));
  return writeJsonAtomic(layoutPath(manager), layout);
});

// ---- Holt's own preferences ----

const preferencesPath = (): string => path.join(app.getPath('userData'), 'preferences.json');
const windowColorsPath = (): string => path.join(app.getPath('userData'), 'window-colors.json');

/** The parsed JSON file at `file`, or undefined when it is missing or unreadable. */
function readJson(file: string): unknown {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch {
    return undefined;
  }
}

// Each file is read once, on first use, and kept in step with every write.
let preferences: Preferences | null = null;
let windowColors: WindowColors | null = null;
const currentPreferences = (): Preferences => (preferences ??= parsePreferences(readJson(preferencesPath())));
const currentWindowColors = (): WindowColors => (windowColors ??= parseWindowColors(readJson(windowColorsPath())));

/** The window's background: its scheme's, light or dark as Holt opens. */
function windowBackground(): string {
  const { theme } = currentPreferences();
  const dark = theme === 'auto' ? nativeTheme.shouldUseDarkColors : theme === 'dark';
  return currentWindowColors()[dark ? 'dark' : 'light'];
}

// Read synchronously so the page's first render already uses them.
ipcMain.on('holt:preferences:get-sync', (event) => {
  event.returnValue = currentPreferences();
});

ipcMain.handle('holt:window-colors:set', (_event, value: unknown): Promise<void> => {
  windowColors = parseWindowColors(value);
  return writeJsonAtomic(windowColorsPath(), windowColors);
});

// The installed fonts; none when fontconfig is missing or fails, so Holt
// offers only its built-in ones.
ipcMain.handle('holt:fonts', (): Promise<SystemFont[]> =>
  new Promise((resolve) => {
    execFile('fc-list', ['--format', '%{family[0]}|%{spacing}\n'], { maxBuffer: 16 * 1024 * 1024 }, (err, stdout) =>
      resolve(err ? [] : parseFcList(stdout)));
  }));

ipcMain.handle('holt:preferences:set', (_event, value: unknown): Promise<void> => {
  preferences = parsePreferences(value);
  return writeJsonAtomic(preferencesPath(), preferences);
});

// ---- Native file dialogs for backup, restore and manifests ----

interface PickFileOptions {
  title: string;
  save?: boolean;
  defaultPath?: string;
  filters?: { name: string; extensions: string[] }[];
}

ipcMain.handle('holt:pick-file', async (event, options: PickFileOptions) => {
  const win = BrowserWindow.fromWebContents(event.sender);
  const defaultPath = options.defaultPath
    ? path.resolve(os.homedir(), expandValue(options.defaultPath))
    : os.homedir();
  if (options.save) {
    const result = win
      ? await dialog.showSaveDialog(win, { title: options.title, defaultPath, filters: options.filters })
      : await dialog.showSaveDialog({ title: options.title, defaultPath, filters: options.filters });
    return result.canceled || !result.filePath ? null : result.filePath;
  }
  const openOptions = {
    title: options.title,
    defaultPath,
    filters: options.filters,
    properties: ['openFile' as const],
  };
  const result = win ? await dialog.showOpenDialog(win, openOptions) : await dialog.showOpenDialog(openOptions);
  return result.canceled ? null : (result.filePaths[0] ?? null);
});
