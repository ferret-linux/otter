import { useEffect } from 'react';

const CHANGE_ACTIONS = new Set([
  'create', 'start', 'stop', 'restart', 'pause', 'remove', 'cleanup', 'upgrade', 'lock', 'unlock',
  'entry', 'restore', 'assemble', 'backup',
]);

export default function useOtterEvents(onChange: () => void): void {
  useEffect(() => {
    return window.otter.onLog((entry) => {
      if (entry.status === 'running' || entry.args.includes('--no-apply')) return;
      if (entry.args[0] === 'restore' && entry.args.includes('--inspect')) return;
      if (entry.args[0] === 'registry') {
        const sub = entry.args[1];
        if (sub === 'pull' || sub === 'remove') onChange();
        return;
      }
      if (CHANGE_ACTIONS.has(entry.args[0])) onChange();
    });
  }, [onChange]);
}