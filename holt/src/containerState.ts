import type { ContainerState } from './types';

export type StateColor = 'success' | 'warning' | 'error' | 'info' | 'default';

// Same colours as `otter list`: green running, yellow while changing or
// paused, teal (info) created, dim stopped, red broken.
const colors: Record<ContainerState, StateColor> = {
  created: 'info',
  starting: 'warning',
  running: 'success',
  restarting: 'warning',
  stopping: 'warning',
  paused: 'warning',
  stopped: 'default',
  removing: 'warning',
  broken: 'error',
};

/** Chip colour for a state; an unknown state (a newer otter) is neutral. */
export const stateColor = (state: ContainerState): StateColor => colors[state] ?? 'default';

/** The word shown for a state: otter's own, exactly as the CLI prints it. */
export const stateLabel = (state: ContainerState): string => state;

/** The container is changing on its own; refresh until it settles. */
export const isBusy = (state: ContainerState): boolean =>
  state === 'starting' || state === 'restarting' || state === 'stopping' || state === 'removing';

/** A shell can be opened right away (`otter enter --wait` covers a container still setting up). */
export const canEnter = (state: ContainerState): boolean => state === 'running' || state === 'starting';

/** Which lifecycle actions make sense in a state. A broken container allows none. */
export const lifecycle = (state: ContainerState) => ({
  start: state === 'stopped' || state === 'created' || state === 'paused',
  stop: state === 'running' || state === 'paused' || state === 'starting',
  restart: state === 'running' || state === 'paused',
  pause: state === 'running',
});
