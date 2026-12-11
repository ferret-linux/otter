// Holt's own preferences: how Holt looks and behaves, apart from otter's
// configuration. Shared by the main process, which keeps the file, and the
// renderer, which applies them; nothing here may import Electron or Node.

export type ThemeMode = 'auto' | 'light' | 'dark';

export type SchemeStyle =
  | 'neutral'
  | 'tonalSpot'
  | 'vibrant'
  | 'expressive'
  | 'fidelity'
  | 'content'
  | 'monochrome'
  | 'rainbow'
  | 'fruitSalad';

/** Material's scheme styles, in the order Settings lists them. */
export const SCHEME_STYLES: readonly SchemeStyle[] = [
  'neutral',
  'tonalSpot',
  'vibrant',
  'expressive',
  'fidelity',
  'content',
  'monochrome',
  'rainbow',
  'fruitSalad',
];

export interface Preferences {
  theme: ThemeMode;
  /** The seed colour, `#RRGGBB`. */
  accent: string;
  scheme: SchemeStyle;
  uiFont: string;
  monoFont: string;
  animations: boolean;
  toasts: boolean;
}

export const DEFAULT_PREFERENCES: Preferences = {
  theme: 'auto',
  accent: '#00BCD4',
  scheme: 'neutral',
  uiFont: 'Roboto',
  monoFont: 'Fira Code',
  animations: true,
  toasts: true,
};

const THEME_MODES: readonly ThemeMode[] = ['auto', 'light', 'dark'];
const MAX_FONT_NAME = 200;

export const isHexColor = (value: string): boolean => /^#[0-9a-f]{6}$/i.test(value);

// A control character would end the quoted name in the CSS font stack,
// and the browser would then drop the whole stack.
const isFontName = (value: unknown): value is string =>
  typeof value === 'string' && value.trim() !== '' && value.length <= MAX_FONT_NAME && !/[\x00-\x1f\x7f]/.test(value);

/**
 * The window's background in each mode: the scheme's base surface, saved
 * by the renderer so the next launch's first frame already matches it.
 */
export interface WindowColors {
  light: string;
  dark: string;
}

const DEFAULT_WINDOW_COLORS: WindowColors = { light: '#F5FAFA', dark: '#111414' };

/** The colours in `value`, each missing or invalid one replaced by its default. */
export function parseWindowColors(value: unknown): WindowColors {
  const raw = typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};
  const pick = (key: keyof WindowColors): string => {
    const item = raw[key];
    return typeof item === 'string' && isHexColor(item) ? item : DEFAULT_WINDOW_COLORS[key];
  };
  return { light: pick('light'), dark: pick('dark') };
}

/** The preferences in `value`, each missing or invalid field replaced by its default. */
export function parsePreferences(value: unknown): Preferences {
  const raw = typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};
  const pick = <T>(key: keyof Preferences, valid: (item: unknown) => boolean): T =>
    (valid(raw[key]) ? raw[key] : DEFAULT_PREFERENCES[key]) as T;
  return {
    theme: pick('theme', (item) => THEME_MODES.includes(item as ThemeMode)),
    accent: pick('accent', (item) => typeof item === 'string' && isHexColor(item)),
    scheme: pick('scheme', (item) => SCHEME_STYLES.includes(item as SchemeStyle)),
    uiFont: pick('uiFont', isFontName),
    monoFont: pick('monoFont', isFontName),
    animations: pick('animations', (item) => typeof item === 'boolean'),
    toasts: pick('toasts', (item) => typeof item === 'boolean'),
  };
}
