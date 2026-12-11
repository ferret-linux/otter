import type { ActionEnvelope, ExecResult } from './types';

/** otter failed and printed no JSON Holt could use. */
export class OtterError extends Error {
  constructor(
    message: string,
    readonly result: ExecResult,
  ) {
    super(message);
    this.name = 'OtterError';
  }
}

const failureText = (result: ExecResult): string =>
  result.stderr.trim() ||
  result.stdout.trim() ||
  (result.exitCode === null ? 'otter could not be started' : `otter exited with code ${result.exitCode}`);

/**
 * Run an otter command that prints JSON on stdout and parse it. otter keeps
 * printing JSON when it exits non-zero (failed checks, failed targets), so a
 * failure only throws when stdout holds no JSON at all.
 */
export async function runJson<T>(args: string[], input?: string): Promise<T> {
  const result = await window.otter.exec(args, input);
  try {
    return JSON.parse(result.stdout) as T;
  } catch {
    throw new OtterError(failureText(result), result);
  }
}

/** Run an action command with --json and return its envelope. */
export function runAction(args: string[], input?: string): Promise<ActionEnvelope> {
  return runJson<ActionEnvelope>(args, input);
}

/** Run an otter command whose output is text; throws on a non-zero exit. */
export async function runText(args: string[]): Promise<ExecResult> {
  const result = await window.otter.exec(args);
  if (result.exitCode !== 0) throw new OtterError(failureText(result), result);
  return result;
}

/** The failure detail of an envelope, or null when every target succeeded. */
export function envelopeError(envelope: ActionEnvelope): string | null {
  const details = [
    ...envelope.results
      .filter((result) => result.status === 'failed')
      .map((result) => `${result.name}: ${result.detail || result.status_code || 'failed'}`),
    ...envelope.errors.map((error) => error.detail || error.status_code),
  ];
  if (details.length > 0) return details.join('\n');
  return envelope.ok ? null : `otter ${envelope.command} failed`;
}

// Electron rejects a failed IPC call with the main process's error wrapped
// as "Error invoking remote method '<channel>': Error: <message>".
const IPC_WRAPPER = /^Error invoking remote method '[^']*': (?:\w*Error: )?/;

export function errorMessage(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err);
  return message.replace(IPC_WRAPPER, '');
}
