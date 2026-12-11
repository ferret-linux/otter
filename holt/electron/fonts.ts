// Fonts installed on the machine, as fontconfig lists them. Pure: the main
// process runs fc-list and hands its output here.

export interface SystemFont {
  family: string;
  /** fontconfig marks the family monospaced (mono, dual or charcell). */
  mono: boolean;
}

/** fontconfig's spacing for dual-width fonts; mono is 100, charcell 110. */
const FC_DUAL = 90;

/**
 * The families in `fc-list --format '%{family[0]}|%{spacing}\n'` output,
 * one per family whatever its spelling's case, sorted by name.
 */
export function parseFcList(text: string): SystemFont[] {
  const fonts = new Map<string, SystemFont>();
  for (const line of text.split('\n')) {
    const cut = line.lastIndexOf('|');
    const family = (cut === -1 ? line : line.slice(0, cut)).trim();
    if (!family) continue;
    const mono = cut !== -1 && Number(line.slice(cut + 1)) >= FC_DUAL;
    const key = family.toLowerCase();
    const known = fonts.get(key);
    if (known) known.mono ||= mono;
    else fonts.set(key, { family, mono });
  }
  return [...fonts.values()].sort((a, b) => a.family.localeCompare(b.family, undefined, { sensitivity: 'base' }));
}
