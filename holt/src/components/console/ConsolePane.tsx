import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import Typography from '@mui/material/Typography';
import AddIcon from '@mui/icons-material/Add';
import CloseIcon from '@mui/icons-material/Close';
import DeleteOutlinedIcon from '@mui/icons-material/DeleteOutlined';
import KeyboardReturnOutlinedIcon from '@mui/icons-material/KeyboardReturnOutlined';
import OpenInNewOutlinedIcon from '@mui/icons-material/OpenInNewOutlined';
import PlayArrowOutlinedIcon from '@mui/icons-material/PlayArrowOutlined';
import type { ContainerState, DataContainer, Manager, TerminalInfo } from '../../types';
import { stateColor, stateLabel } from '../../containerState';
import { useNotifications } from '../../notifications';
import { errorMessage } from '../../otterJson';
import { containerPage } from '../../boxScope';
import TerminalView, { TERMINAL_BACKGROUND } from './TerminalView';

interface ConsolePaneProps {
  container: DataContainer;
  manager?: Manager;
  /** This container's sessions, oldest first. */
  sessions: TerminalInfo[];
  /** Re-read the session list after opening or closing one. */
  onSessionsChanged: () => Promise<void>;
  /** A session was opened; the container's state is about to change. */
  onEntered: () => void;
  onRemove: () => void;
}

interface Prompt {
  text: string;
  /** The button that opens a session, or null when none can be opened now. */
  action: string | null;
}

// What the pane offers before the first session. Every session runs
// `otter enter --wait`, which starts a stopped container, resumes a paused
// one and waits for one still setting up, printing its progress.
const prompts: Record<Exclude<ContainerState, 'broken'>, Prompt> = {
  running: { text: 'Open a shell inside the container.', action: 'Enter' },
  starting: { text: 'The container is still setting up. The console waits for it, then enters.', action: 'Enter' },
  stopped: { text: 'The container is stopped. The console starts it, then enters.', action: 'Start & enter' },
  created: { text: 'The container has never been started. The console starts it, then enters.', action: 'Start & enter' },
  paused: { text: 'The container is paused. The console resumes it, then enters.', action: 'Resume & enter' },
  stopping: { text: 'The container is stopping.', action: null },
  restarting: { text: 'The container is restarting.', action: null },
  removing: { text: 'The container is being removed.', action: null },
};

/** A session can be opened in this state. */
const canOpen = (state: ContainerState): boolean => state !== 'broken' && prompts[state]?.action !== null;

export default function ConsolePane({ container, manager, sessions, onSessionsChanged, onEntered, onRemove }: ConsolePaneProps) {
  const { notify } = useNotifications();
  const { name, state } = container;
  const [active, setActive] = useState<number | null>(sessions.at(-1)?.id ?? null);
  const [opening, setOpening] = useState(false);

  // Keep a valid session selected as sessions come and go.
  useEffect(() => {
    if (active === null || !sessions.some((session) => session.id === active)) {
      setActive(sessions.at(-1)?.id ?? null);
    }
  }, [sessions, active]);

  const open = async (replacing?: number) => {
    setOpening(true);
    try {
      if (replacing !== undefined) await window.otter.term.kill(replacing);
      const id = await window.otter.term.spawn(name, 80, 24, manager);
      await onSessionsChanged();
      setActive(id);
      onEntered();
    } catch (err) {
      notify('error', `Failed to open a console in ${name}`, errorMessage(err));
    } finally {
      setOpening(false);
    }
  };

  const close = async (id: number) => {
    await window.otter.term.kill(id);
    await onSessionsChanged();
  };

  const current = sessions.find((session) => session.id === active) ?? null;
  const openable = canOpen(state) && !opening;

  const header = (
    <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5, mb: 1, minHeight: 40 }}>
      <Typography variant="h6" component="h2" sx={{ fontWeight: 700, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
        {name}
      </Typography>
      <Chip label={stateLabel(state)} color={stateColor(state)} size="small" />
      <Box sx={{ flexGrow: 1 }} />
      <Button component={Link} to={containerPage(name, manager)} startIcon={<OpenInNewOutlinedIcon />}>
        Details
      </Button>
      {sessions.length > 0 && (
        <Button startIcon={<AddIcon />} onClick={() => void open()} disabled={!openable}>
          New session
        </Button>
      )}
    </Stack>
  );

  const frame = { flexGrow: 1, minHeight: 0, borderRadius: 1, overflow: 'hidden', border: 1, borderColor: 'divider', bgcolor: TERMINAL_BACKGROUND };

  if (state === 'broken') {
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
        {header}
        <Stack sx={{ ...frame, alignItems: 'center', justifyContent: 'center', gap: 2, p: 3, textAlign: 'center' }}>
          <Typography variant="h6" sx={{ fontWeight: 700 }}>
            This container is broken
          </Typography>
          <Typography color="text.secondary" sx={{ maxWidth: 460 }}>
            Its first-time setup failed, so it cannot be started or entered. Its logs show what went wrong.
          </Typography>
          <Button variant="contained" color="error" startIcon={<DeleteOutlinedIcon />} onClick={onRemove}>
            Remove
          </Button>
        </Stack>
      </Box>
    );
  }

  if (sessions.length === 0) {
    const prompt = prompts[state] ?? prompts.stopped;
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
        {header}
        <Stack sx={{ ...frame, alignItems: 'center', justifyContent: 'center', gap: 2, p: 3, textAlign: 'center' }}>
          <Typography color="text.secondary" sx={{ maxWidth: 460 }}>
            {prompt.text}
          </Typography>
          <Button
            // Focused, so Enter opens the session, as in a terminal.
            autoFocus
            variant="contained"
            startIcon={state === 'running' || state === 'starting' ? <KeyboardReturnOutlinedIcon /> : <PlayArrowOutlinedIcon />}
            onClick={() => void open()}
            disabled={!openable}
          >
            {prompt.action ?? stateLabel(state)}
          </Button>
        </Stack>
      </Box>
    );
  }

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
      {header}
      <Tabs
        value={current?.id ?? false}
        onChange={(_event, value: number) => setActive(value)}
        variant="scrollable"
        sx={{ minHeight: 36, mb: 1, '& .MuiTab-root': { minHeight: 36, py: 0 } }}
      >
        {sessions.map((session, index) => (
          <Tab
            key={session.id}
            value={session.id}
            label={
              <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 0.5 }}>
                <span>
                  Session {index + 1}
                  {session.exited ? ' (ended)' : ''}
                </span>
                <IconButton
                  component="span"
                  size="small"
                  aria-label={`Close session ${index + 1}`}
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
      <Box sx={{ ...frame, display: 'flex', flexDirection: 'column' }}>
        <Box sx={{ flexGrow: 1, minHeight: 0 }}>{current && <TerminalView key={current.id} id={current.id} />}</Box>
        {current?.exited && (
          // The session is over; nothing falls back to a host shell.
          <Stack
            sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5, px: 2, py: 1.25, borderTop: 1, borderColor: 'divider', bgcolor: 'background.paper' }}
          >
            <Typography sx={{ flexGrow: 1 }}>
              Session ended{current.exitCode !== null ? ` (exit ${current.exitCode})` : ''}
            </Typography>
            <Button onClick={() => void close(current.id)}>Close</Button>
            <Button
              autoFocus
              variant="contained"
              startIcon={<KeyboardReturnOutlinedIcon />}
              onClick={() => void open(current.id)}
              disabled={!openable}
            >
              Enter again
            </Button>
          </Stack>
        )}
      </Box>
    </Box>
  );
}
