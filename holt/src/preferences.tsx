import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { ThemeProvider } from '@mui/material/styles';
import CssBaseline from '@mui/material/CssBaseline';
import { DEFAULT_PREFERENCES } from '../electron/preferences';
import type { Preferences } from '../electron/preferences';
import { buildTheme, schemeColors } from './theme';
import type { Mode } from './theme';

interface PreferencesValue {
  prefs: Preferences;
  /** The mode in effect: the chosen theme, or the desktop's for automatic. */
  mode: Mode;
  /**
   * Applies `patch` at once and saves the result. Settles once it is saved
   * or a later change replaces it; rejects if saving it failed.
   */
  update: (patch: Partial<Preferences>) => Promise<void>;
}

// Defaults for code that reads preferences outside the provider, such as
// a test; rendering Holt still needs the provider's theme.
const PreferencesContext = createContext<PreferencesValue>({
  prefs: DEFAULT_PREFERENCES,
  mode: 'dark',
  update: () => Promise.resolve(),
});

const DARK_DESKTOP = '(prefers-color-scheme: dark)';

/** Holt's preferences, and the theme built from them, for everything inside. */
export function PreferencesProvider({ children }: { children: ReactNode }) {
  const [prefs, setPrefs] = useState(() => window.otter.preferences.initial);
  const latest = useRef(prefs);
  const [desktopDark, setDesktopDark] = useState(() => window.matchMedia(DARK_DESKTOP).matches);

  useEffect(() => {
    const query = window.matchMedia(DARK_DESKTOP);
    const follow = () => setDesktopDark(query.matches);
    query.addEventListener('change', follow);
    return () => query.removeEventListener('change', follow);
  }, []);

  // One save at a time, and only the latest waiting one: dragging the colour
  // picker changes the accent many times a second.
  const saving = useRef(false);
  const waiting = useRef<{ value: Preferences; resolve: () => void; reject: (err: unknown) => void } | null>(null);
  const save = useCallback((value: Preferences) => new Promise<void>((resolve, reject) => {
    // A change replaced before it was written settles with the newer one's
    // write, which carries it.
    waiting.current?.resolve();
    waiting.current = { value, resolve, reject };
    if (saving.current) return;
    saving.current = true;
    void (async () => {
      while (waiting.current) {
        const next = waiting.current;
        waiting.current = null;
        try {
          await window.otter.preferences.set(next.value);
          next.resolve();
        } catch (err) {
          next.reject(err);
        }
      }
      saving.current = false;
    })();
  }), []);

  // Saved outside the state updater, which StrictMode runs twice.
  const update = useCallback((patch: Partial<Preferences>) => {
    const next = { ...latest.current, ...patch };
    latest.current = next;
    setPrefs(next);
    return save(next);
  }, [save]);

  const mode: Mode = prefs.theme === 'auto' ? (desktopDark ? 'dark' : 'light') : prefs.theme;
  // Rebuilt only when the look changes: a new theme re-renders all of Holt.
  const { accent, scheme, uiFont, monoFont, animations } = prefs;
  const theme = useMemo(
    () => buildTheme({ accent, scheme, uiFont, monoFont, animations }, mode),
    [accent, scheme, uiFont, monoFont, animations, mode],
  );
  const value = useMemo(() => ({ prefs, mode, update }), [prefs, mode, update]);

  // The window's background for the next launch, once the accent settles:
  // dragging the colour picker changes it many times a second.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      const colors = { light: schemeColors(accent, scheme, 'light').surface.base, dark: schemeColors(accent, scheme, 'dark').surface.base };
      window.otter.windowColors(colors).catch((err: unknown) => console.error('could not save the window colours', err));
    }, 300);
    return () => window.clearTimeout(timer);
  }, [accent, scheme]);

  return (
    <PreferencesContext.Provider value={value}>
      <ThemeProvider theme={theme}>
        <CssBaseline />
        {children}
      </ThemeProvider>
    </PreferencesContext.Provider>
  );
}

export const usePreferences = (): PreferencesValue => useContext(PreferencesContext);
