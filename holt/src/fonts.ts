/** Fonts that ship inside Holt, by what they are for. */
export const BUILTIN_FONTS = { ui: ['Roboto'], mono: ['Fira Code', 'Cascadia Code'] } as const;

const FALLBACK = { ui: 'Roboto, sans-serif', mono: '"Fira Code", monospace' } as const;

/**
 * A CSS font stack for `family`, falling back to the built-in font when it
 * is not installed. Quotes and backslashes are dropped from the name so it
 * cannot break out of its quotes.
 */
export function fontStack(family: string, kind: 'ui' | 'mono'): string {
  return `"${family.replace(/["\\]/g, '')}", ${FALLBACK[kind]}`;
}
