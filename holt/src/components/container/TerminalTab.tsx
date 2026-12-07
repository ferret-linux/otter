import { useCallback, useEffect, useRef, useState } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import Typography from '@mui/material/Typography';
import AddIcon from '@mui/icons-material/Add';
import CloseIcon from '@mui/icons-material/Close';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import type { TerminalInfo } from '../../types';
import { useNotifications } from '../../notifications';
import { errorMessage } from '../../otterJson';

interface TerminalTabProps {
  name: string;
}

/** One xterm view bound to a pty session that lives in the main process. */
function TerminalView({ id }: { id: number }) {
  const host = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const element = host.current;
    if (!element) return undefined;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: 'ui-monospace, "JetBrains Mono", "DejaVu Sans Mono", monospace',
      fontSize: 13,
      theme: { background: '#121414' },
      scrollback: 5000,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(element);

    let disposed = false;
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
    const offExit = window.otter.term.onExit((sessionId, code) => {
      if (sessionId === id) term.write(`\r\n\x1b[2m[session ended with code ${code}]\x1b[0m\r\n`);
    });
    const input = term.onData((data) => void window.otter.term.write(id, data));
    const observer = new ResizeObserver(resize);
    observer.observe(element);

    return () => {
      disposed = true;
      observer.disconnect();
      input.dispose();
      offData();
      offExit();
      term.dispose();
    };
  }, [id]);

  return <Box ref={host} sx={{ height: '100%', width: '100%', p: 1, bgcolor: '#121414' }} />;
}

export default function TerminalTab({ name }: TerminalTabProps) {
  const { notify } = useNotifications();
  const [sessions, setSessions] = useState<TerminalInfo[]>([]);
  const [active, setActive] = useState<number | null>(null);
  const [starting, setStarting] = useState(false);

  const refresh = useCallback(async () => {
    const all = (await window.otter.term.list()).filter((session) => session.name === name);
    setSessions(all);
    setActive((current) =>
      current !== null && all.some((session) => session.id === current) ? current : (all.at(-1)?.id ?? null),
    );
    return all;
  }, [name]);

  const start = useCallback(async () => {
    setStarting(true);
    try {
      const id = await window.otter.term.spawn(name, 80, 24);
      await refresh();
      setActive(id);
    } catch (err) {
      notify('error', `Failed to open a terminal in ${name}`, errorMessage(err));
    } finally {
      setStarting(false);
    }
  }, [name, notify, refresh]);

  useEffect(() => {
    void refresh();
    return window.otter.term.onExit(() => void refresh());
  }, [refresh]);

  const close = async (id: number) => {
    await window.otter.term.kill(id);
    await refresh();
  };

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', height: 'calc(100vh - 260px)', minHeight: 320 }}>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1, mb: 1 }}>
        <Tabs
          value={active ?? false}
          onChange={(_event, value: number) => setActive(value)}
          variant="scrollable"
          sx={{ minHeight: 36, flexGrow: 1, '& .MuiTab-root': { minHeight: 36, py: 0 } }}
        >
          {sessions.map((session, index) => (
            <Tab
              key={session.id}
              value={session.id}
              label={
                <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 0.5 }}>
                  <span>
                    Shell {index + 1}
                    {session.exited ? ' (ended)' : ''}
                  </span>
                  <IconButton
                    component="span"
                    size="small"
                    aria-label={`Close shell ${index + 1}`}
                    onClick={(event) => {
                      event.stopPropagation();
                      void close(session.id);
                    }}
                  >
                    <CloseIcon fontSize="inherit" />
                  </IconButton>
                </Stack>
              }
            />
          ))}
        </Tabs>
        <Button startIcon={<AddIcon />} onClick={() => void start()} disabled={starting}>
          New shell
        </Button>
      </Stack>
      <Box sx={{ flexGrow: 1, borderRadius: 2, overflow: 'hidden', border: 1, borderColor: 'divider' }}>
        {active !== null ? (
          <TerminalView key={active} id={active} />
        ) : (
          <Stack sx={{ height: '100%', alignItems: 'center', justifyContent: 'center', gap: 2 }}>
            <Typography color="text.secondary">
              Open a shell inside {name}. The container starts if it is stopped.
            </Typography>
            <Button variant="contained" startIcon={<AddIcon />} onClick={() => void start()} disabled={starting}>
              Open shell
            </Button>
          </Stack>
        )}
      </Box>
    </Box>
  );
}
