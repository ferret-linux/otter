import type { Preferences, WindowColors } from '../electron/preferences';
import type { SystemFont } from '../electron/fonts';

export interface RunResult {
  stdout: string;
  stderr: string;
}

export interface LogEntry {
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

export type ImageVariant = 'generic' | 'free' | 'nonfree' | 'negativo17';

export interface RegistryEntry {
  name: string;
  architecture: string[];
  built_at: string;
  pulled: boolean;
  staleness: 'not_pulled' | 'current' | 'behind' | 'ahead' | 'unknown';
  behind_count?: number;
  size?: number;
  image: string;
  family: string;
  image_variant: ImageVariant;
  is_reliable_fallback: boolean;
}

const IMAGE_VARIANTS = new Set<ImageVariant>(['generic', 'free', 'nonfree', 'negativo17']);
const STALENESS_VALUES = new Set<RegistryEntry['staleness']>([
  'not_pulled',
  'current',
  'behind',
  'ahead',
  'unknown',
]);

// Older CLI builds don't emit the classification fields. Fill them in so the
// UI keeps working without treating every entry as an odd one-off.
export function normalizeRegistryEntry(value: unknown): RegistryEntry {
  const raw = (value && typeof value === 'object' ? value : {}) as Record<string, unknown>;
  const staleness = raw.staleness;
  const imageVariant = raw.image_variant;
  const family = raw.family;

  return {
    name: typeof raw.name === 'string' ? raw.name : '',
    architecture: Array.isArray(raw.architecture)
      ? raw.architecture.filter((arch): arch is string => typeof arch === 'string')
      : [],
    built_at: typeof raw.built_at === 'string' ? raw.built_at : '',
    pulled: raw.pulled === true,
    staleness:
      typeof staleness === 'string' && STALENESS_VALUES.has(staleness as RegistryEntry['staleness'])
        ? (staleness as RegistryEntry['staleness'])
        : 'unknown',
    behind_count:
      typeof raw.behind_count === 'number' && Number.isFinite(raw.behind_count)
        ? raw.behind_count
        : undefined,
    size: typeof raw.size === 'number' && Number.isFinite(raw.size) ? raw.size : undefined,
    image: typeof raw.image === 'string' ? raw.image : '',
    family: typeof family === 'string' && family.trim() ? family : 'other',
    image_variant:
      typeof imageVariant === 'string' && IMAGE_VARIANTS.has(imageVariant as ImageVariant)
        ? (imageVariant as ImageVariant)
        : 'generic',
    is_reliable_fallback:
      typeof raw.is_reliable_fallback === 'boolean' ? raw.is_reliable_fallback : true,
  };
}

export function normalizeRegistryEntries(value: unknown): RegistryEntry[] {
  return Array.isArray(value) ? value.map(normalizeRegistryEntry) : [];
}

/** otter's nine container states, as `otter list --json` / `inspect --json` report them. */
export type ContainerState =
  | 'created'
  | 'starting'
  | 'running'
  | 'restarting'
  | 'stopping'
  | 'paused'
  | 'stopped'
  | 'removing'
  | 'broken';

export interface DataContainer {
  id: string;
  name: string;
  state: ContainerState;
  image: string;
}

export type Manager = 'podman' | 'docker' | 'nerdctl';

export interface ManagedContainer extends DataContainer {
  manager: Manager;
  rootful: boolean;
}

/** A box from the user daemon's stream (mirrors electron/liveList.ts). */
export interface LiveRow extends ManagedContainer {
  ephemeral: unknown;
  /** Last-known: its engine failed or the stream is away. */
  stale: boolean;
}

export interface LiveScope {
  manager: string;
  rootful: boolean;
  state: string;
  last_reconciled_at: string | null;
}

/** The window's live box list, kept by Electron's main process. */
export interface LiveState {
  connection: 'connecting' | 'live' | 'retrying' | 'unavailable';
  rows: LiveRow[];
  scopes: LiveScope[];
  /** Failed engines' errors, or the request's error while unavailable. */
  errors: ActionError[];
  /** otter daemon watch's last stderr lines. */
  diagnostic: string;
  /** Counts snapshots: a fallback list read before a newer one is dropped. */
  generation: number;
  /** Counts changes: the newest state wins. */
  version: number;
}

export interface AllManagersList {
  results: ManagedContainer[];
  errors: { manager: string; rootful: boolean; status_code: string; detail: string }[];
}

/** `otter inspect --json` */
export interface InspectInfo {
  id: string;
  name: string;
  created: string;
  state: ContainerState;
  image: string;
  platform: string;
  hostname: string;
  shell: string;
  home: string;
  custom_home: boolean;
  locked: boolean;
  entry: boolean;
  rootful: boolean;
  manager: string;
  memory: string;
  cpu_threads: number;
  init: boolean;
  gpu: string;
  unshare_ipc: boolean;
  unshare_netns: boolean;
  unshare_process: boolean;
  unshare_devsys: boolean;
  unshare_groups: boolean;
  unshare_host_fs: boolean;
  unshare_tmpfs: boolean;
  userns_nolimit: boolean;
}

/** One check from `otter doctor --json` */
export interface DoctorCheck {
  id: string;
  status: 'ok' | 'warn' | 'fail';
  message: string;
  informational: boolean;
}

export interface DoctorReport {
  ok: boolean;
  checks: DoctorCheck[];
}

/** One item from `otter export --available --json` */
export interface AvailableApp {
  id: string;
  name: string;
  exec: string;
  icon: string;
  path: string;
  exported: boolean;
}

/** One record from `otter index list --json` */
export interface ExportRecord {
  version: number;
  kind: 'app' | 'binary';
  owner: { container: string; manager: string; rootful: boolean };
  path: string;
  icon?: string;
  source?: string;
  requested?: string;
  original_name?: string;
  created_at?: string;
  updated_at?: string;
}

/** Per-item result in otter's `--json` action envelope */
export interface ActionResult {
  name: string;
  manager: string;
  rootful: boolean;
  status: string;
  status_code?: string;
  detail?: string;
  action: string;
  home?: string;
  image?: string;
}

export interface ActionSummary {
  targets: number;
  would_change: number;
  changed: number;
  unchanged: number;
  skipped: number;
  failed: number;
}

export interface ActionError {
  manager?: string;
  rootful?: boolean;
  status_code: string;
  detail: string;
}

/** otter's shared `--json` action envelope */
export interface ActionEnvelope {
  ok: boolean;
  dry_run: boolean;
  command: string;
  summary: ActionSummary;
  results: ActionResult[];
  errors: ActionError[];
}

export interface ExecResult {
  stdout: string;
  stderr: string;
  exitCode: number | null;
  spawnCode?: string;
}

export interface TerminalInfo {
  id: number;
  name: string;
  exited: boolean;
  /** The session's exit code once it has exited. */
  exitCode: number | null;
}

export interface PickFileOptions {
  title: string;
  save?: boolean;
  defaultPath?: string;
  filters?: { name: string; extensions: string[] }[];
}

export interface SettingsEntry {
  section: string;
  field: string;
  kind: 'text' | 'toggle';
  value: string | boolean;
  description: string;
  options?: string[];
  numeric?: boolean;
}

/** The Console's container list arrangement, saved by Holt (never by otter). */
export interface ConsoleGroup {
  id: string;
  name: string;
  collapsed: boolean;
  members: string[];
}

export interface ConsoleLayout {
  groups: ConsoleGroup[];
  ungrouped: string[];
  sort: 'manual' | 'name' | 'state';
}

export interface OtterApi {
  copyText: (text: string) => Promise<void>;
  fetchManifest: (url: string) => Promise<string>;
  run: (command: string, args: string[], input?: string) => Promise<RunResult>;
  runStream: (command: string, args: string[], input?: string) => Promise<RunResult>;
  onRunStep: (callback: (message: string | null) => void) => () => void;
  getLog: () => Promise<LogEntry[]>;

  clearLog: () => Promise<void>;
  onLog: (callback: (entry: LogEntry) => void) => () => void;
  /** The oldest commands were dropped from the log (past 300 or 50 MB). */
  onLogDrop: (callback: (ids: number[]) => void) => () => void;
  expandEnv: (value: string) => Promise<string>;
  /** Run otter and resolve with its exit code, even when it fails. */
  exec: (args: string[], input?: string) => Promise<ExecResult>;
  stream: (args: string[]) => Promise<number>;
  stopStream: (id: number) => Promise<void>;
  onStreamLine: (callback: (id: number, line: string) => void) => () => void;
  onStreamEnd: (callback: (id: number, code: number | null) => void) => () => void;
  live: {
    /** The window's live box list, starting its otter daemon watch. */
    get: () => Promise<LiveState>;
    onState: (callback: (state: LiveState) => void) => () => void;
  };
  term: {
    spawn: (name: string, cols: number, rows: number, manager?: Manager) => Promise<number>;
    attach: (id: number) => Promise<string>;
    write: (id: number, data: string) => Promise<void>;
    resize: (id: number, cols: number, rows: number) => Promise<void>;
    kill: (id: number) => Promise<void>;
    killFor: (name: string, manager?: Manager) => Promise<void>;
    list: (manager?: Manager) => Promise<TerminalInfo[]>;
    onData: (callback: (id: number, data: string) => void) => () => void;
    onExit: (callback: (id: number, code: number) => void) => () => void;
  };
  pickFile: (options: PickFileOptions) => Promise<string | null>;
  /** Saves the window's background per mode, for the next launch's first frame. */
  windowColors: (colors: WindowColors) => Promise<void>;
  /** The fonts installed on the machine; none if fontconfig is missing. */
  fonts: () => Promise<SystemFont[]>;
  preferences: {
    /** Holt's preferences as saved when the window opened. */
    initial: Preferences;
    set: (value: Preferences) => Promise<void>;
  };
  layout: {
    /** The saved Console layout; an empty one if none is saved or the file is unreadable. */
    get: (manager?: Manager) => Promise<ConsoleLayout>;
    set: (layout: ConsoleLayout, manager?: Manager) => Promise<void>;
  };
}

declare global {
  interface Window {
    otter: OtterApi;
  }
}
