import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { ActionError, AllManagersList, DataContainer, LiveState, Manager } from './types';
import { isManager, managerArgs } from './boxScope';
import { isBusy } from './containerState';
import { errorMessage, runJson } from './otterJson';
import useOtterEvents from './useOtterEvents';

/** Which boxes a page lists: one engine's, the configured engine's, or every engine's. */
export type ListView = Manager | 'configured' | 'all';

export type ContainerRow = DataContainer & { manager?: Manager; stale?: boolean };

/** The window's live box list from Electron's main process; null until it answers. */
export function useLiveState(): LiveState | null {
  const [state, setState] = useState<LiveState | null>(null);
  useEffect(() => {
    let active = true;
    // A state pushed while get() is answered is newer; keep the newest.
    const keep = (next: LiveState) => setState((prev) => (prev && prev.version > next.version ? prev : next));
    const off = window.otter.live.onState(keep);
    void window.otter.live.get().then((next) => {
      if (active) keep(next);
    });
    return () => {
      active = false;
      off();
    };
  }, []);
  return state;
}

/** The order otter's autodetect tries engines in (otter docs: Hidden APIs). */
const AUTODETECT_ORDER: Manager[] = ['podman', 'nerdctl', 'docker'];

/**
 * The engine otter uses when none is named: container-manager, or with
 * autodetect the first, in autodetect's order, of the engines the stream
 * covers.
 */
export function useConfiguredManager(live: LiveState | null): Manager | undefined {
  const [setting, setSetting] = useState<string | null>(null);
  const read = useCallback(() => {
    runJson<{ value: string }>(['settings', 'get', 'container-manager', '--json']).then(
      (entry) => setSetting(entry.value),
      () => setSetting(null),
    );
  }, []);
  useEffect(() => {
    read();
    return window.otter.onLog((entry) => {
      const offset = entry.args[0]?.startsWith('--container-manager=') ? 1 : 0;
      if (entry.status !== 'running' && entry.args[offset] === 'settings' && entry.args[offset + 1] === 'set') read();
    });
  }, [read]);
  if (isManager(setting)) return setting;
  return AUTODETECT_ORDER.find((manager) => live?.scopes.some((scope) => !scope.rootful && scope.manager === manager));
}

export interface BoxList {
  /** The view's boxes; null until a list arrives. */
  rows: ContainerRow[] | null;
  /** The view's engines that failed. */
  errors: ActionError[];
  live: LiveState | null;
  /** Lists the view once through otter list; for when the stream is away. */
  refresh: () => Promise<void>;
  refreshing: boolean;
  refreshError: string | null;
}

interface Fallback {
  view: ListView;
  /** The live list's generation when it was read: a newer snapshot wins. */
  generation: number;
  rows: ContainerRow[];
  errors: ActionError[];
}

const inView = (view: ListView, configured: Manager | undefined, item: { manager?: string; rootful?: boolean }) =>
  !item.rootful && (view === 'all' || item.manager === (view === 'configured' ? configured : view));

/**
 * A page's boxes, following the user daemon's stream. While the stream is
 * away its last-known rows show stale, and refresh lists the view
 * read-only through otter list until the stream is back.
 */
export default function useLiveBoxes(view: ListView, initial?: DataContainer[]): BoxList {
  const live = useLiveState();
  const configured = useConfiguredManager(live);
  const latest = useRef(live);
  latest.current = live;
  const [fallback, setFallback] = useState<Fallback | null>(
    initial ? { view: 'configured', generation: 0, rows: initial, errors: [] } : null,
  );
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const away = live?.connection !== 'live';

  const refresh = useCallback(async () => {
    const generation = latest.current?.generation ?? 0;
    setRefreshing(true);
    try {
      let next: Fallback;
      if (view === 'all') {
        const list = await runJson<AllManagersList>(['list', '--all-managers', '--json']);
        next = {
          view,
          generation,
          rows: list.results.filter((row) => !row.rootful && isManager(row.manager)),
          errors: list.errors.filter((error) => !error.rootful),
        };
      } else {
        const manager = view === 'configured' ? undefined : view;
        const rows = await runJson<DataContainer[]>(managerArgs(manager, ['list', '--json']));
        next = { view, generation, rows: rows.map((row) => ({ ...row, manager })), errors: [] };
      }
      // A stream that took over meanwhile is newer than this list.
      const now = latest.current;
      if (now?.connection === 'live' || (now?.generation ?? 0) !== generation) return;
      setFallback(next);
      setRefreshError(null);
    } catch (err) {
      setRefreshError(errorMessage(err));
    } finally {
      setRefreshing(false);
    }
  }, [view]);

  const generation = live?.generation ?? 0;
  const current = fallback && fallback.view === view && fallback.generation === generation ? fallback : null;
  const { rows, errors } = useMemo((): { rows: ContainerRow[] | null; errors: ActionError[] } => {
    if (live && live.generation > 0 && (!away || !current)) {
      return {
        rows: live.rows.filter((row) => inView(view, configured, row)).map((row) => ({
          ...row,
          manager: row.manager as Manager,
        })),
        errors: away ? [] : live.errors.filter((error) => inView(view, configured, error)),
      };
    }
    return current ? { rows: current.rows, errors: current.errors } : { rows: null, errors: [] };
  }, [live, away, current, view, configured]);

  // While the stream is away, list once when there is nothing to show, and
  // again after commands Holt ran and while a box is changing.
  const empty = away && live !== null && live.connection !== 'connecting' && rows === null;
  useEffect(() => {
    if (empty) void refresh();
  }, [empty, refresh]);
  useOtterEvents(useCallback(() => {
    if (latest.current?.connection !== 'live') void refresh();
  }, [refresh]));
  const changing = away && current !== null && current.rows.some((row) => isBusy(row.state));
  useEffect(() => {
    if (!changing) return undefined;
    const timer = window.setTimeout(() => void refresh(), 2000);
    return () => window.clearTimeout(timer);
  }, [changing, current, refresh]);

  return { rows, errors, live, refresh, refreshing, refreshError };
}

/** What to tell the user while the stream is away; null while it is live or starting. */
export function connectionNotice(live: LiveState | null): string | null {
  if (!live || live.connection === 'live' || live.connection === 'connecting') return null;
  if (live.connection === 'unavailable') {
    const reason = live.errors[0]?.detail || 'the user daemon isn’t running';
    return `Live updates are off: ${reason}. Start it with otter daemon run, or install it as a service with otter daemon install. Holt reconnects on its own.`;
  }
  return 'Lost the user daemon; reconnecting. Containers shown may be out of date.';
}
