import { useEffect, useRef } from 'react';
import type { ITheme } from '@xterm/xterm';
import Box from '@mui/material/Box';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { alpha, useTheme } from '@mui/material/styles';
import type { Theme } from '@mui/material/styles';

// xterm's default colours are for a dark background; on a light one its
// white and yellow are unreadable, so light mode gets its own.
const LIGHT_ANSI: ITheme = {
  black: '#1F2328',
  red: '#C62828',
  green: '#2E7D32',
  yellow: '#8D6E00',
  blue: '#1565C0',
  magenta: '#8E24AA',
  cyan: '#00838F',
  white: '#6E7781',
  brightBlack: '#57606A',
  brightRed: '#B71C1C',
  brightGreen: '#1B5E20',
  brightYellow: '#6D5500',
  brightBlue: '#0D47A1',
  brightMagenta: '#6A1B9A',
  brightCyan: '#006064',
  brightWhite: '#424A53',
};

/** The terminal's colours for Holt's theme. */
const terminalTheme = (theme: Theme): ITheme => ({
  ...(theme.palette.mode === 'light' ? LIGHT_ANSI : {}),
  background: theme.palette.surface.console,
  foreground: theme.palette.text.primary,
  cursor: theme.palette.primary.main,
  cursorAccent: theme.palette.surface.console,
  selectionBackground: alpha(theme.palette.primary.main, 0.3),
});

/**
 * Sets the terminal's font. xterm measures its cells when the font changes,
 * so a web font still loading leaves them sized for the fallback: once it
 * loads, measure again and call `measured`, unless the terminal is gone.
 */
export function setTerminalFont(
  term: { options: { fontFamily?: string } },
  family: string,
  live: () => boolean,
  measured: () => void,
): void {
  term.options.fontFamily = family;
  const font = `13px ${family}`;
  if (document.fonts.check(font)) return;
  void document.fonts.load(font).then(() => {
    if (!live()) return;
    term.options.fontFamily = 'monospace';
    term.options.fontFamily = family;
    measured();
  });
}

/** One xterm view bound to a pty session that lives in the main process. */
export default function TerminalView({ id }: { id: number }) {
  const host = useRef<HTMLDivElement>(null);
  const theme = useTheme();
  const terminal = useRef<Terminal | null>(null);
  const fitter = useRef<FitAddon | null>(null);
  // The theme a new terminal starts with; later changes apply below.
  const startTheme = useRef(theme);
  startTheme.current = theme;

  useEffect(() => {
    const element = host.current;
    if (!element) return undefined;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: startTheme.current.mono,
      fontSize: 13,
      theme: terminalTheme(startTheme.current),
      scrollback: 5000,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(element);
    terminal.current = term;
    fitter.current = fit;

    let disposed = false;
    // A hidden page (kept alive) has no size; fit again once it is shown.
    const resize = () => {
      if (disposed || element.clientWidth === 0) return;
      fit.fit();
      void window.otter.term.resize(id, term.cols, term.rows);
    };

    // Replay what the session printed while no view was attached, then
    // follow live output.
    void window.otter.term.attach(id).then((buffered) => {
      if (!disposed && buffered) term.write(buffered);
      resize();
      term.focus();
    });
    setTerminalFont(term, startTheme.current.mono, () => !disposed, resize);
    const offData = window.otter.term.onData((sessionId, data) => {
      if (sessionId === id) term.write(data);
    });
    const input = term.onData((data) => void window.otter.term.write(id, data));
    const observer = new ResizeObserver(resize);
    observer.observe(element);

    return () => {
      disposed = true;
      observer.disconnect();
      input.dispose();
      offData();
      terminal.current = null;
      term.dispose();
    };
  }, [id]);

  useEffect(() => {
    const term = terminal.current;
    if (!term) return;
    term.options.theme = terminalTheme(theme);
    if (term.options.fontFamily !== theme.mono) {
      // A new font has new cell sizes; refit unless the page is hidden.
      const refit = () => {
        if (!host.current?.clientWidth) return;
        fitter.current?.fit();
        void window.otter.term.resize(id, term.cols, term.rows);
      };
      setTerminalFont(term, theme.mono, () => terminal.current === term, refit);
      refit();
    }
  }, [theme, id]);

  // The padding goes on a wrapper: xterm's fit addon sizes the terminal from
  // its container's height, which under border-box would include padding
  // and push the last row out of view.
  return (
    <Box sx={{ height: '100%', width: '100%', p: 1, bgcolor: 'surface.console' }}>
      <Box ref={host} sx={{ height: '100%', width: '100%' }} />
    </Box>
  );
}
