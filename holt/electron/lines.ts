// A child's output read as UTF-8 lines. Kept free of Electron so the
// fixture test can run it under plain Node.
import type { Readable } from 'stream';

/** The longest line the decoder holds, in characters. */
export const MAX_LINE = 64 * 1024 * 1024;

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

/**
 * Calls onLine with each line of source as it completes, and with the last
 * one when source ends. A line past MAX_LINE, or a throw from onLine, goes
 * to onError and ends the reading.
 */
export function readLines(source: Readable, onLine: (line: string) => void, onError: (err: unknown) => void): void {
  const lines = new LineDecoder();
  let failed = false;
  const each = (read: () => string[]) => {
    if (failed) return;
    try {
      for (const line of read()) onLine(line);
    } catch (err) {
      failed = true;
      onError(err);
    }
  };
  source.on('data', (chunk: Buffer) => each(() => lines.push(chunk)));
  source.on('end', () => each(() => lines.end()));
}
