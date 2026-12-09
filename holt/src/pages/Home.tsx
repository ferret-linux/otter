import { useCallback, useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import Button from '@mui/material/Button';
import IconButton from '@mui/material/IconButton';
import Tooltip from '@mui/material/Tooltip';
import CircularProgress from '@mui/material/CircularProgress';
import Alert from '@mui/material/Alert';
import Collapse from '@mui/material/Collapse';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import PlayArrowOutlinedIcon from '@mui/icons-material/PlayArrowOutlined';
import StopOutlinedIcon from '@mui/icons-material/StopOutlined';
import ReplayOutlinedIcon from '@mui/icons-material/ReplayOutlined';
import PauseOutlinedIcon from '@mui/icons-material/PauseOutlined';
import AddCircleOutlinedIcon from '@mui/icons-material/AddCircleOutlined';
import LayersOutlinedIcon from '@mui/icons-material/LayersOutlined';
import OpenInNewOutlinedIcon from '@mui/icons-material/OpenInNewOutlined';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutlined';
import { Link } from 'react-router-dom';
import type { DataContainer, InspectInfo } from '../types';
import type { StartupResult } from '../startup';
import PageHeader from '../components/PageHeader';
import RemoveDialog from '../components/container/RemoveDialog';
import ForceActions from '../components/container/ForceActions';
import { useNotifications } from '../notifications';
import useOtterEvents from '../useOtterEvents';
import { useKeepAlive } from '../KeepAlive';
import { errorMessage, runJson } from '../otterJson';
import { isBusy, lifecycle, stateColor, stateLabel } from '../containerState';
import { distroIcon } from '../distros';

type Action = 'start' | 'stop' | 'restart' | 'pause';

interface HomeProps {
  search?: string;
  takeStartup: () => StartupResult | null;
}

export default function Home({ search = '', takeStartup }: HomeProps) {
  const { notify } = useNotifications();
  const initialized = useRef(false);
  const [all, setAll] = useState<DataContainer[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState<Action | null>(null);
  const [removeInfo, setRemoveInfo] = useState<InspectInfo | null>(null);
  const { drop: dropPage } = useKeepAlive();

  const openRemove = async (c: DataContainer) => {
    try {
      setRemoveInfo(await runJson<InspectInfo>(['inspect', '--json', c.name]));
    } catch (err) {
      notify('error', `Failed to inspect ${c.name}`, errorMessage(err));
    }
  };

  // quiet: a background refresh, without the header's loading spinner.
  const load = useCallback(async (quiet = false) => {
    if (!quiet) setLoading(true);
    setFailed(false);
    try {
      const res = await window.otter.run('otter', ['list', '--json']);
      if (res.stderr && res.stderr.trim()) {
        notify('warning', 'otter reported', res.stderr.trim());
      }
      setAll(JSON.parse(res.stdout) as DataContainer[]);
    } catch (err) {
      const e = err as { message?: string; stderr?: string };
      setFailed(true);
      notify('error', 'Failed to list containers', e.stderr || e.message || 'Unknown error');
    } finally {
      if (!quiet) setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    if (initialized.current) return;
    initialized.current = true;
    const initial = takeStartup();
    if (initial?.status === 'ready') {
      setAll(initial.containers);
      if (initial.warning) notify('warning', 'otter reported', initial.warning);
      setLoading(false);
    } else if (initial?.status === 'engine') {
      setFailed(true);
      setLoading(false);
    } else {
      void load();
    }
  }, [load, notify, takeStartup]);

  useOtterEvents(load);

  // While a container is starting, stopping, restarting or being removed,
  // refresh quietly until it settles.
  const changing = all.some((c) => isBusy(c.state));
  useEffect(() => {
    if (!changing) return undefined;
    const timer = window.setTimeout(() => void load(true), 2000);
    return () => window.clearTimeout(timer);
  }, [changing, all, load]);

  const runAction = async (action: Action, container: DataContainer, force = false) => {
    setBusyAction(action);
    try {
      const res = await window.otter.run('otter', [action, ...(force ? ['--force'] : []), container.name]);
      if (res.stderr && res.stderr.trim()) {
        notify('warning', `otter reported on ${action} ${container.name}`, res.stderr.trim());
      }
    } catch (err) {
      const e = err as { message?: string; stderr?: string };
      notify('error', `Failed to ${action} ${container.name}`, e.stderr || e.message || 'Unknown error');
    } finally {
      setBusyAction(null);
    }
  };

  const q = search.trim().toLowerCase();
  const filtered = all.filter(
    (c) =>
      !q ||
      c.name.toLowerCase().includes(q) ||
      c.image.toLowerCase().includes(q),
  );

  const actionsFor = (c: DataContainer): { action: Action; label: string; icon: ReactNode; disabled: boolean }[] => {
    // A broken container can only be removed.
    if (c.state === 'broken') return [];
    const allowed = lifecycle(c.state);
    return [
      { action: 'start', label: c.state === 'paused' ? 'Resume' : 'Start', icon: <PlayArrowOutlinedIcon />, disabled: !allowed.start },
      { action: 'stop', label: 'Stop', icon: <StopOutlinedIcon />, disabled: !allowed.stop },
      { action: 'restart', label: 'Restart', icon: <ReplayOutlinedIcon />, disabled: !allowed.restart },
      { action: 'pause', label: 'Pause', icon: <PauseOutlinedIcon />, disabled: !allowed.pause },
    ];
  };

  const renderRow = (c: DataContainer) => {
    const isExpanded = expanded === c.name;
    const actions = actionsFor(c);
    const allowed = lifecycle(c.state);
    const dotColor = stateColor(c.state);
    const icon = distroIcon(c.image);
    return (
      <Card key={c.name} variant="outlined" sx={{ mb: 1.5 }}>
        <CardContent
          sx={{ py: 1.5, cursor: 'pointer' }}
          onClick={() => setExpanded(isExpanded ? null : c.name)}
        >
          <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5 }}>
            {icon
              ? <Box component="img" src={icon} alt="" sx={{ width: 26, height: 26, flexShrink: 0 }} />
              : <LayersOutlinedIcon fontSize="small" sx={{ color: 'text.secondary', flexShrink: 0 }} />}
            <Box
              sx={{
                width: 10,
                height: 10,
                borderRadius: '50%',
                flexShrink: 0,
                bgcolor:
                  dotColor === 'default' ? 'grey.500' : `${dotColor}.main`,
              }}
            />
            <Typography variant="h6" component="h2" sx={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {c.name}
            </Typography>
            <Chip label={stateLabel(c.state)} color={dotColor} size="small" />
            <ExpandMoreIcon
              sx={{
                ml: 'auto',
                flexShrink: 0,
                transition: 'transform 150ms ease',
                transform: isExpanded ? 'rotate(180deg)' : 'none',
                color: 'text.secondary',
              }}
            />
          </Stack>
        </CardContent>
        <Collapse in={isExpanded}>
          <Box sx={{ py: 1.5, px: 2, bgcolor: 'action.hover' }}>
            <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5 }}>
              {actions.map((a) => (
                <Tooltip key={a.action} title={a.label}>
                  <span>
                    <IconButton
                      aria-label={a.label}
                      disabled={a.disabled || busyAction !== null}
                      onClick={(e) => {
                        e.stopPropagation();
                        void runAction(a.action, c);
                      }}
                    >
                      {busyAction === a.action ? <CircularProgress size={24} /> : a.icon}
                    </IconButton>
                  </span>
                </Tooltip>
              ))}
              {(allowed.stop || allowed.restart) && (
                <ForceActions
                  canStop={allowed.stop}
                  canRestart={allowed.restart}
                  busy={busyAction !== null}
                  onForce={(action) => void runAction(action, c, true)}
                />
              )}
              {c.state === 'broken' && (
                <Tooltip title="Remove">
                  <IconButton
                    aria-label="Remove"
                    onClick={(e) => {
                      e.stopPropagation();
                      void openRemove(c);
                    }}
                  >
                    <DeleteOutlineIcon />
                  </IconButton>
                </Tooltip>
              )}
              <Button
                component={Link}
                to={`/container/${encodeURIComponent(c.name)}`}
                startIcon={<OpenInNewOutlinedIcon />}
                sx={{ ml: 'auto' }}
                onClick={(e) => e.stopPropagation()}
              >
                Details
              </Button>
            </Stack>
          </Box>
        </Collapse>
      </Card>
    );
  };

  return (
    <Box>
      <PageHeader
        title="Containers"
        subtitle="Manage otter containers"
        loading={loading}
        onRefresh={() => void load()}
      />

      {!loading && !failed && all.length === 0 && (
        <Card variant="outlined" sx={{ textAlign: 'center', py: 6, px: 3 }}>
          <Typography variant="h6" sx={{ fontWeight: 600 }}>
            No containers yet
          </Typography>
          <Typography color="text.secondary" sx={{ mt: 1 }}>
            Create your first otter container to get started.
          </Typography>
          <Stack sx={{ flexDirection: 'row', justifyContent: 'center', gap: 1.5, mt: 3 }}>
            <Button
              component={Link}
              to="/create"
              variant="contained"
              startIcon={<AddCircleOutlinedIcon />}
            >
              Create container
            </Button>
            <Button
              component={Link}
              to="/registry"
              startIcon={<LayersOutlinedIcon />}
            >
              Browse registry
            </Button>
          </Stack>
        </Card>
      )}

      {!loading && all.length > 0 && filtered.length === 0 && q && (
        <Alert severity="info">No containers match &ldquo;{search.trim()}&rdquo;.</Alert>
      )}

      {!loading && all.length > 0 && (
        <Box>{filtered.map(renderRow)}</Box>
      )}

      {removeInfo && (
        <RemoveDialog
          info={removeInfo}
          open
          onClose={() => setRemoveInfo(null)}
          onRemoved={() => {
            notify('success', `Removed ${removeInfo.name}`);
            dropPage(`/container/${encodeURIComponent(removeInfo.name)}`);
            setRemoveInfo(null);
            void load();
          }}
        />
      )}
    </Box>
  );
}
