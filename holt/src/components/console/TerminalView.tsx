import { useEffect, useRef } from 'react';
import Box from '@mui/material/Box';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { surfaces } from '../../theme';

export const TERMINAL_BACKGROUND = surfaces.console;

/** One xterm view bound to a pty session that lives in the main process. */
export default function TerminalView({ id }: { id: number }) {
  const host = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const element = host.current;
    if (!element) return undefined;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: 'ui-monospace, "JetBrains Mono", "DejaVu Sans Mono", monospace',
      fontSize: 13,
      theme: { background: TERMINAL_BACKGROUND },
      scrollback: 5000,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(element);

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
      term.dispose();
    };
  }, [id]);

  // The padding goes on a wrapper: xterm's fit addon sizes the terminal from
  // its container's height, which under border-box would include padding
  // and push the last row out of view.
  return (
    <Box sx={{ height: '100%', width: '100%', p: 1, bgcolor: TERMINAL_BACKGROUND }}>
      <Box ref={host} sx={{ height: '100%', width: '100%' }} />
    </Box>
  );
}
