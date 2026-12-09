import { useEffect } from 'react';

const CHANGE_ACTIONS = new Set([
  'create', 'start', 'stop', 'restart', 'pause', 'remove', 'cleanup', 'upgrade', 'lock', 'unlock',
  'entry', 'restore', 'assemble', 'backup',
]);

export default function useOtterEvents(onChange: () => void): void {
  useEffect(() => {
    return window.otter.onLog((entry) => {
      if (entry.status === 'running' || entry.args.includes('--no-apply')) return;
      const offset = entry.args[0]?.startsWith('--container-manager=') ? 1 : 0;
      const command = entry.args[offset];
      if (command === 'restore' && entry.args.includes('--inspect')) return;
      const subcommand = entry.args[offset + 1];
      if (command === 'registry') {
        if (subcommand === 'pull' || subcommand === 'remove') onChange();
        return;
      }
      if (command === 'settings' && subcommand === 'set') onChange();
      if (CHANGE_ACTIONS.has(command)) onChange();
    });
  }, [onChange]);
}
