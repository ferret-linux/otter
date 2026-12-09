import type { Manager } from './types';

export function isManager(value: unknown): value is Manager {
  return value === 'podman' || value === 'docker' || value === 'nerdctl';
}

export function managerArgs(manager: Manager | undefined, args: string[]): string[] {
  return manager ? [`--container-manager=${manager}`, ...args] : args;
}

export function containerPage(name: string, manager?: Manager): string {
  return `/container/${manager ? `${manager}/` : ''}${encodeURIComponent(name)}`;
}
