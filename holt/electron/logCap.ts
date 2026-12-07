// Limits for the Verbose log, which lives in memory for as long as Holt runs.

/** Commands kept at most. */
export const LOG_MAX_COMMANDS = 300;
/** Output kept at most, across every command; past it the oldest go. */
export const LOG_MAX_BYTES = 50 * 1024 * 1024;
/** Output one command keeps at most (each of stdout and stderr): its end. */
export const OUTPUT_MAX_BYTES = 5 * 1024 * 1024;

/**
 * How many of the oldest entries to drop so that at most `maxCount` remain
 * and their sizes total at most `maxBytes`. The newest entry always stays.
 */
export function overflow(sizes: readonly number[], maxCount: number, maxBytes: number): number {
  let total = sizes.reduce((sum, size) => sum + size, 0);
  let drop = Math.max(0, sizes.length - maxCount);
  for (let i = 0; i < drop; i++) total -= sizes[i];
  while (total > maxBytes && drop < sizes.length - 1) total -= sizes[drop++];
  return drop;
}

/** The end of `text`, at most about `maxBytes` long, marked when cut. */
export function keepTail(text: string | undefined, maxBytes: number): string | undefined {
  if (text === undefined || Buffer.byteLength(text) <= maxBytes) return text;
  // Characters, not bytes: close enough for a log, and never splits one.
  const tail = text.slice(-maxBytes);
  const dropped = Buffer.byteLength(text) - Buffer.byteLength(tail);
  return `[… ${dropped} earlier bytes dropped]\n${tail}`;
}
