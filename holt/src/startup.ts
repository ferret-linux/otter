import { errorMessage, runText } from './otterJson';
import type { DataContainer } from './types';

export type StartupResult =
  | { status: 'ready'; version: string; containers: DataContainer[]; warning: string }
  | { status: 'cli'; detail: string }
  | { status: 'engine'; detail: string; version: string };

export async function checkStartup(): Promise<StartupResult> {
  let version: string;
  try {
    const result = await window.otter.exec(['--version']);
    if (result.exitCode !== 0) {
      return {
        status: 'cli',
        detail: result.spawnCode === 'ENOENT'
          ? 'Install Otter and make sure otter is on Holt’s PATH, then try again.'
          : result.stderr.trim() || 'Otter could not start. Check your installation.',
      };
    }
    version = result.stdout.trim();
  } catch (err) {
    return { status: 'cli', detail: errorMessage(err) };
  }

  try {
    const { stdout, stderr } = await runText(['list', '--json']);
    return { status: 'ready', version, containers: JSON.parse(stdout) as DataContainer[], warning: stderr.trim() };
  } catch (err) {
    return { status: 'engine', detail: errorMessage(err), version };
  }
}
