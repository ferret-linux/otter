// The live box list: one `otter daemon watch --json` client, its stream
// applied to rows. Kept free of Electron so the fixture test can run it
// under plain Node.
import { spawn } from 'child_process';
import type { ChildProcessWithoutNullStreams } from 'child_process';

// Mirrors LiveRow, LiveScope, LiveError and LiveState in src/types.ts (the
// Electron build cannot import them).
export interface LiveRow {
  id: string;
  name: string;
  state: string;
  image: string;
  manager: string;
  rootful: boolean;
  ephemeral: unknown;
  /** The row is last-known: its scope failed or the stream is away. */
  stale: boolean;
}

export interface LiveScope {
  manager: string;
  rootful: boolean;
  state: string;
  last_reconciled_at: string | null;
}

export interface LiveError {
  manager?: string;
  rootful?: boolean;
  status_code: string;
  detail: string;
}

export type Connection = 'connecting' | 'live' | 'retrying' | 'unavailable';

export interface LiveState {
  connection: Connection;
  rows: LiveRow[];
  scopes: LiveScope[];
  /** Failed scopes' errors, or the request's error while unavailable. */
  errors: LiveError[];
  /** The client's last stderr lines, newest last. */
  diagnostic: string;
  /** Counts snapshots: a fallback list read before a newer one is dropped. */
  generation: number;
  /** Counts changes, so a reader keeps the newest state it was sent. */
  version: number;
}

/** The longest line the decoder holds, in characters. */
export const MAX_LINE = 64 * 1024 * 1024;
const DIAGNOSTIC_MAX = 4096;

/** Splits a byte stream into UTF-8 lines, characters split across chunks included. */
export class LineDecoder {
  private readonly decoder = new TextDecoder('utf-8');
  private pending = '';

  /** The whole lines the chunk completes; throws past MAX_LINE. */
  push(chunk: Uint8Array): string[] {
    this.pending += this.decoder.decode(chunk, { stream: true });
    const lines = this.pending.split('\n');
    this.pending = lines.pop() ?? '';
    if (this.pending.length > MAX_LINE) throw new Error(`a line is longer than ${MAX_LINE} characters`);
    return lines;
  }

  /** The last line, when the stream ends without a newline. */
  end(): string[] {
    const rest = this.pending + this.decoder.decode();
    this.pending = '';
    return rest ? [rest] : [];
  }
}

interface Update {
  type: 'snapshot' | 'change';
  results: Omit<LiveRow, 'stale'>[];
  removed?: { manager: string; rootful: boolean; id: string }[];
  errors: LiveError[];
  scopes: LiveScope[];
}

const rowKey = (row: { manager: string; rootful: boolean; id: string }): string =>
  `${row.manager}\u0000${String(row.rootful)}\u0000${row.id}`;
const scopeKey = (scope: { manager?: string; rootful?: boolean }): string =>
  `${scope.manager ?? ''}\u0000${String(scope.rootful ?? false)}`;

const isUpdate = (value: unknown): value is Update => {
  if (typeof value !== 'object' || value === null) return false;
  const { type, results, errors, scopes } = value as Record<string, unknown>;
  return (type === 'snapshot' || type === 'change') && Array.isArray(results) && Array.isArray(errors) &&
    Array.isArray(scopes);
};

export interface LiveListOptions {
  /** The otter to run and its arguments. */
  command: string;
  args: string[];
  /** Called after every change of state. */
  onChange: (state: LiveState) => void;
  /** Called when a client ends, for the command log. */
  onRunEnd?: (run: { args: string[]; startedAt: number; code: number | null; stderr: string }) => void;
  /** The first retry's delay and the longest, in milliseconds. */
  retryMs?: [number, number];
}

/** Follows the user daemon's stream, starting the client again when it ends. */
export class LiveList {
  private readonly rows = new Map<string, Omit<LiveRow, 'stale'>>();
  private readonly scopes = new Map<string, LiveScope>();
  private readonly failed = new Map<string, LiveError>();
  private requestErrors: LiveError[] = [];
  private connection: Connection = 'connecting';
  private diagnostic = '';
  private generation = 0;
  private version = 0;
  private child: ChildProcessWithoutNullStreams | null = null;
  private timer: NodeJS.Timeout | null = null;
  private delay: number;
  private stopped = false;
  private readonly options: LiveListOptions;

  constructor(options: LiveListOptions) {
    this.options = options;
    this.delay = this.retryMs()[0];
  }

  /** Starts the client. */
  start(): void {
    this.stopped = false;
    this.run();
  }

  /** Ends the client and any retry; the daemons keep running. */
  stop(): void {
    this.stopped = true;
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    this.child?.kill();
    this.child = null;
  }

  /** The rows, scopes and connection as they stand. */
  state(): LiveState {
    const away = this.connection !== 'live';
    const rows: LiveRow[] = [];
    for (const row of this.rows.values()) {
      rows.push({ ...row, stale: away || this.failed.has(scopeKey(row)) });
    }
    return {
      connection: this.connection,
      rows,
      scopes: [...this.scopes.values()],
      errors: this.connection === 'unavailable' ? this.requestErrors : [...this.failed.values()],
      diagnostic: this.diagnostic,
      generation: this.generation,
      version: this.version,
    };
  }

  private retryMs(): [number, number] {
    return this.options.retryMs ?? [1000, 30_000];
  }

  private changed(): void {
    this.version++;
    this.options.onChange(this.state());
  }

  private run(): void {
    const startedAt = Date.now();
    const child = spawn(this.options.command, this.options.args);
    this.child = child;
    const stdout = new LineDecoder();
    const stderr = new LineDecoder();
    let stderrText = '';
    let envelope: LiveError[] = [];
    let ended = false;
    const onLine = (line: string) => {
      if (!line.trim()) return;
      let parsed: unknown;
      try {
        parsed = JSON.parse(line);
      } catch {
        this.addDiagnostic(`unreadable line from otter daemon watch: ${line.slice(0, 200)}`);
        return;
      }
      if (isUpdate(parsed)) {
        this.apply(parsed);
        return;
      }
      // A request the daemon can't serve: one envelope, then the client exits.
      const errors = (parsed as { errors?: unknown }).errors;
      if (Array.isArray(errors)) envelope = errors as LiveError[];
    };
    const fail = (err: unknown) => {
      this.addDiagnostic(err instanceof Error ? err.message : String(err));
      child.kill();
    };
    child.stdout.on('data', (chunk: Buffer) => {
      try {
        for (const line of stdout.push(chunk)) onLine(line);
      } catch (err) {
        fail(err);
      }
    });
    child.stderr.on('data', (chunk: Buffer) => {
      try {
        for (const line of stderr.push(chunk)) {
          stderrText = keepEnd(`${stderrText}${line}\n`, DIAGNOSTIC_MAX);
          if (line.trim()) this.addDiagnostic(line);
        }
      } catch (err) {
        fail(err);
      }
    });
    const finish = (code: number | null) => {
      if (ended) return;
      ended = true;
      for (const line of stdout.end()) onLine(line);
      for (const line of stderr.end()) {
        stderrText = keepEnd(`${stderrText}${line}\n`, DIAGNOSTIC_MAX);
        if (line.trim()) this.addDiagnostic(line);
      }
      if (this.child === child) this.child = null;
      this.options.onRunEnd?.({ args: this.options.args, startedAt, code, stderr: stderrText });
      if (this.stopped) return;
      this.requestErrors = envelope;
      this.connection = envelope.length > 0 ? 'unavailable' : 'retrying';
      this.changed();
      this.timer = setTimeout(() => {
        this.timer = null;
        this.run();
      }, this.delay);
      this.delay = Math.min(this.delay * 2, this.retryMs()[1]);
    };
    child.on('error', (err) => {
      this.addDiagnostic(err.message);
      finish(null);
    });
    child.on('close', (code) => finish(code));
    child.stdin.end();
  }

  private apply(update: Update): void {
    if (update.type === 'snapshot') {
      this.rows.clear();
      this.scopes.clear();
      this.failed.clear();
      this.generation++;
      this.delay = this.retryMs()[0];
    }
    for (const row of update.results) {
      const { id, name, state, image, manager, rootful, ephemeral } = row;
      this.rows.set(rowKey(row), { id, name, state, image, manager, rootful, ephemeral });
    }
    for (const key of update.removed ?? []) this.rows.delete(rowKey(key));
    for (const scope of update.scopes) {
      this.scopes.set(scopeKey(scope), scope);
      this.failed.delete(scopeKey(scope));
    }
    for (const error of update.errors) this.failed.set(scopeKey(error), error);
    this.connection = 'live';
    this.requestErrors = [];
    this.changed();
  }

  private addDiagnostic(line: string): void {
    this.diagnostic = keepEnd(this.diagnostic ? `${this.diagnostic}\n${line}` : line, DIAGNOSTIC_MAX);
  }
}

const keepEnd = (text: string, max: number): string => (text.length > max ? text.slice(-max) : text);
