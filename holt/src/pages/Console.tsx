import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CircularProgress from '@mui/material/CircularProgress';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import type { ConsoleLayout, DataContainer, InspectInfo, Manager, TerminalInfo } from '../types';
import ContainerList from '../components/console/ContainerList';
import ConsolePane from '../components/console/ConsolePane';
import RemoveDialog from '../components/container/RemoveDialog';
import PageHeader from '../components/PageHeader';
import { emptyLayout, reconcileLayout } from '../consoleLayout';
import { isBusy } from '../containerState';
import { useKeepAlive } from '../KeepAlive';
import { useNotifications } from '../notifications';
import { errorMessage, runJson } from '../otterJson';
import useOtterEvents from '../useOtterEvents';
import { containerPage, managerArgs } from '../boxScope';

/**
 * The Console: your containers on the left, arranged in groups and in your
 * own order; a terminal session inside the selected one on the right. Every
 * session is `otter enter --wait`; when it exits it ends, and nothing falls
 * back to a host shell. `/console?c=<name>` selects a container.
 */
export default function Console({ manager }: { manager?: Manager }) {
  const location = useLocation();
  const { notify } = useNotifications();
  const { drop: dropPage } = useKeepAlive();
  const [containers, setContainers] = useState<DataContainer[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saved, setSaved] = useState<ConsoleLayout | null>(null);
  const [sessions, setSessions] = useState<TerminalInfo[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [removeInfo, setRemoveInfo] = useState<InspectInfo | null>(null);

  const load = useCallback(async () => {
    try {
      setContainers(await runJson<DataContainer[]>(managerArgs(manager, ['list', '--json'])));
      setLoadError(null);
    } catch (err) {
      setLoadError(errorMessage(err));
    }
  }, [manager]);

  const loadSessions = useCallback(async () => {
    setSessions(await window.otter.term.list(manager));
  }, [manager]);

  useEffect(() => {
    void load();
    void loadSessions();
    void window.otter.layout.get(manager).then(setSaved, () => setSaved(emptyLayout()));
  }, [load, loadSessions, manager]);

  useOtterEvents(load);
  useEffect(() => window.otter.term.onExit(() => void loadSessions()), [loadSessions]);

  // "Open in Console" links here with ?c=<name>; each visit selects it.
  useEffect(() => {
    const name = new URLSearchParams(location.search).get('c');
    if (name) setSelected(name);
  }, [location.key, location.search]);

  // While a container changes on its own, refresh quietly until it settles.
  const changing = containers?.some((c) => isBusy(c.state)) ?? false;
  useEffect(() => {
    if (!changing) return undefined;
    const timer = window.setTimeout(() => void load(), 2000);
    return () => window.clearTimeout(timer);
  }, [changing, containers, load]);

  // A new session may start or resume its container: look again shortly.
  const timers = useRef<number[]>([]);
  useEffect(() => () => timers.current.forEach((timer) => window.clearTimeout(timer)), []);
  const refreshSoon = useCallback(() => {
    for (const delay of [1500, 4000]) timers.current.push(window.setTimeout(() => void load(), delay));
  }, [load]);

  const names = useMemo(() => containers?.map((c) => c.name) ?? [], [containers]);
  const layout = useMemo(() => (saved ? reconcileLayout(saved, names) : null), [saved, names]);

  // Sessions of a container that no longer exists are closed, whoever removed it.
  useEffect(() => {
    if (!containers) return;
    const existing = new Set(names);
    const orphaned = new Set(sessions.filter((s) => !existing.has(s.name)).map((s) => s.name));
    if (orphaned.size === 0) return;
    void Promise.all([...orphaned].map((name) => window.otter.term.killFor(name, manager))).then(loadSessions);
  }, [containers, names, sessions, loadSessions, manager]);

  useEffect(() => {
    if (containers && selected && !names.includes(selected)) setSelected(null);
  }, [containers, names, selected]);

  const changeLayout = (next: ConsoleLayout) => {
    setSaved(next);
    window.otter.layout.set(next, manager).catch((err: unknown) => notify('error', 'Failed to save the console layout', errorMessage(err)));
  };

  const liveSessions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const s of sessions) if (!s.exited) counts.set(s.name, (counts.get(s.name) ?? 0) + 1);
    return counts;
  }, [sessions]);

  const current = containers?.find((c) => c.name === selected) ?? null;

  const openRemove = async (name: string) => {
    try {
      setRemoveInfo(await runJson<InspectInfo>(managerArgs(manager, ['inspect', '--json', name])));
    } catch (err) {
      notify('error', `Failed to inspect ${name}`, errorMessage(err));
    }
  };

  // The page fills the window below the app bar (64px) and main's padding (2 × 24px).
  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', height: 'calc(100vh - 112px)', minHeight: 420 }}>
      <PageHeader title="Console" subtitle={manager ? `Containers on ${manager}` : 'A shell inside your containers, never on the host'} />
      <Box sx={{ display: 'flex', gap: 2, flexGrow: 1, minHeight: 0 }}>
        <Card sx={{ width: 300, flexShrink: 0 }}>
          {layout && containers ? (
            <ContainerList
              containers={containers}
              layout={layout}
              onChange={changeLayout}
              selected={selected}
              onSelect={setSelected}
              liveSessions={liveSessions}
            />
          ) : (
            <Box sx={{ display: 'flex', justifyContent: 'center', py: 6 }}>
              {loadError ? <Alert severity="error" sx={{ mx: 1.5 }}>{loadError}</Alert> : <CircularProgress />}
            </Box>
          )}
        </Card>
        <Box sx={{ flexGrow: 1, minWidth: 0 }}>
          {current ? (
            <ConsolePane
              key={current.name}
              container={current}
              manager={manager}
              sessions={sessions.filter((s) => s.name === current.name)}
              onSessionsChanged={loadSessions}
              onEntered={refreshSoon}
              onRemove={() => void openRemove(current.name)}
            />
          ) : (
            <Stack sx={{ height: '100%', alignItems: 'center', justifyContent: 'center', gap: 1.5, color: 'text.secondary' }}>
              <TerminalOutlinedIcon sx={{ fontSize: 48 }} />
              <Typography>Pick a container to open a console inside it.</Typography>
            </Stack>
          )}
        </Box>

        {removeInfo && (
          <RemoveDialog
            info={removeInfo}
            manager={manager}
            open
            onClose={() => setRemoveInfo(null)}
            onRemoved={() => {
              notify('success', `Removed ${removeInfo.name}`);
              dropPage(containerPage(removeInfo.name, manager));
              setRemoveInfo(null);
              setSelected(null);
              void loadSessions();
            }}
          />
        )}
      </Box>
    </Box>
  );
}
