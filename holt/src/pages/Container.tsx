import { useCallback, useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import CircularProgress from '@mui/material/CircularProgress';
import Divider from '@mui/material/Divider';
import IconButton from '@mui/material/IconButton';
import Stack from '@mui/material/Stack';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import ArrowBackIcon from '@mui/icons-material/ArrowBack';
import PlayArrowOutlinedIcon from '@mui/icons-material/PlayArrowOutlined';
import StopOutlinedIcon from '@mui/icons-material/StopOutlined';
import ReplayOutlinedIcon from '@mui/icons-material/ReplayOutlined';
import PauseOutlinedIcon from '@mui/icons-material/PauseOutlined';
import SystemUpdateAltOutlinedIcon from '@mui/icons-material/SystemUpdateAltOutlined';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import LockOpenOutlinedIcon from '@mui/icons-material/LockOpenOutlined';
import PushPinOutlinedIcon from '@mui/icons-material/PushPinOutlined';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import ContentCopyOutlinedIcon from '@mui/icons-material/ContentCopyOutlined';
import ArchiveOutlinedIcon from '@mui/icons-material/ArchiveOutlined';
import type { ContainerState, InspectInfo } from '../types';
import { useNotifications } from '../notifications';
import { envelopeError, errorMessage, runAction, runJson } from '../otterJson';
import useOtterEvents from '../useOtterEvents';
import { useKeepAlive } from '../KeepAlive';
import OverviewTab from '../components/container/OverviewTab';
import TerminalTab from '../components/container/TerminalTab';
import LogsTab from '../components/container/LogsTab';
import HealthTab from '../components/container/HealthTab';
import AppsTab from '../components/container/AppsTab';
import RemoveDialog from '../components/container/RemoveDialog';
import CloneDialog from '../components/container/CloneDialog';
import BackupDialog from '../components/container/BackupDialog';

type TabKey = 'overview' | 'terminal' | 'logs' | 'health' | 'apps';

const stateColors: Record<ContainerState, 'success' | 'warning' | 'error' | 'info' | 'default'> = {
  running: 'success',
  paused: 'warning',
  stopped: 'error',
  created: 'info',
  other: 'default',
};

interface HeaderAction {
  key: string;
  label: string;
  icon: ReactNode;
  args: string[];
  disabled?: boolean;
}

export default function Container() {
  const { name = '' } = useParams();
  const navigate = useNavigate();
  const { drop: dropPage } = useKeepAlive();
  const { notify } = useNotifications();
  const [info, setInfo] = useState<InspectInfo | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [tab, setTab] = useState<TabKey>('overview');
  const [removing, setRemoving] = useState(false);
  const [dialog, setDialog] = useState<'clone' | 'backup' | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      setInfo(await runJson<InspectInfo>(['inspect', '--json', name]));
      setLoadError(null);
    } catch (err) {
      setLoadError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [name]);

  useEffect(() => {
    void load();
  }, [load]);

  useOtterEvents(load);

  const run = async (action: HeaderAction) => {
    setBusy(action.key);
    try {
      const failure = envelopeError(await runAction(action.args));
      if (failure) notify('error', `${action.label} failed for ${name}`, failure);
    } catch (err) {
      notify('error', `${action.label} failed for ${name}`, errorMessage(err));
    } finally {
      setBusy(null);
      void load();
    }
  };

  if (!info) {
    return (
      <Box>
        <Button component={Link} to="/" startIcon={<ArrowBackIcon />} sx={{ mb: 2 }}>
          Containers
        </Button>
        {loading ? (
          <Box sx={{ display: 'flex', justifyContent: 'center', py: 12 }}>
            <CircularProgress />
          </Box>
        ) : (
          <Alert severity="error">{loadError ?? `Container ${name} not found.`}</Alert>
        )}
      </Box>
    );
  }

  const running = info.state === 'running';
  const paused = info.state === 'paused';
  const lifecycle: HeaderAction[] = [
    { key: 'start', label: paused ? 'Resume' : 'Start', icon: <PlayArrowOutlinedIcon />, args: ['start', '--json', name], disabled: running },
    { key: 'stop', label: 'Stop', icon: <StopOutlinedIcon />, args: ['stop', '--json', name], disabled: !running && !paused },
    { key: 'restart', label: 'Restart', icon: <ReplayOutlinedIcon />, args: ['restart', '--json', name], disabled: !running && !paused },
    { key: 'pause', label: 'Pause', icon: <PauseOutlinedIcon />, args: ['pause', '--json', name], disabled: !running },
  ];
  const manage: HeaderAction[] = [
    { key: 'upgrade', label: 'Upgrade packages', icon: <SystemUpdateAltOutlinedIcon />, args: ['upgrade', '--json', name] },
    info.locked
      ? { key: 'unlock', label: 'Unlock', icon: <LockOpenOutlinedIcon />, args: ['unlock', '--json', name] }
      : { key: 'lock', label: 'Lock', icon: <LockOutlinedIcon />, args: ['lock', '--json', name] },
    info.entry
      ? { key: 'entry', label: 'Unpin from app menu', icon: <PushPinOutlinedIcon />, args: ['entry', '--delete', '--json', name] }
      : { key: 'entry', label: 'Pin to app menu', icon: <PushPinOutlinedIcon />, args: ['entry', '--json', name] },
  ];

  const actionButton = (action: HeaderAction) => (
    <Tooltip key={action.key} title={action.label}>
      <span>
        <IconButton
          aria-label={action.label}
          disabled={action.disabled || busy !== null}
          onClick={() => void run(action)}
          color={action.key === 'entry' && info.entry ? 'primary' : 'default'}
        >
          {busy === action.key ? <CircularProgress size={24} /> : action.icon}
        </IconButton>
      </span>
    </Tooltip>
  );

  return (
    <Box>
      <Button component={Link} to="/" startIcon={<ArrowBackIcon />} sx={{ mb: 1 }}>
        Containers
      </Button>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5, flexWrap: 'wrap', mb: 1 }}>
        <Typography variant="h5" component="h1" sx={{ fontWeight: 700 }}>
          {info.name}
        </Typography>
        <Chip label={info.state} color={stateColors[info.state]} variant="outlined" size="small" />
        {info.locked && <Chip label="locked" size="small" variant="outlined" icon={<LockOutlinedIcon />} />}
        <Typography color="text.secondary" variant="body2" sx={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
          {info.image}
        </Typography>
        <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center' }}>
          {lifecycle.map(actionButton)}
          <Divider orientation="vertical" flexItem sx={{ mx: 1 }} />
          {manage.map(actionButton)}
          <Divider orientation="vertical" flexItem sx={{ mx: 1 }} />
          <Tooltip title="Clone">
            <span>
              <IconButton aria-label="Clone" disabled={busy !== null} onClick={() => setDialog('clone')}>
                <ContentCopyOutlinedIcon />
              </IconButton>
            </span>
          </Tooltip>
          <Tooltip title="Back up">
            <span>
              <IconButton aria-label="Back up" disabled={busy !== null} onClick={() => setDialog('backup')}>
                <ArchiveOutlinedIcon />
              </IconButton>
            </span>
          </Tooltip>
          <Tooltip title="Remove">
            <span>
              <IconButton aria-label="Remove" disabled={busy !== null} onClick={() => setRemoving(true)}>
                <DeleteOutlineIcon />
              </IconButton>
            </span>
          </Tooltip>
          <Tooltip title="Refresh">
            <span>
              <IconButton aria-label="Refresh" disabled={loading} onClick={() => void load()}>
                {loading ? <CircularProgress size={20} /> : <RefreshIcon />}
              </IconButton>
            </span>
          </Tooltip>
        </Box>
      </Stack>

      <Tabs value={tab} onChange={(_event, value: TabKey) => setTab(value)} sx={{ mb: 2 }}>
        <Tab value="overview" label="Overview" />
        <Tab value="terminal" label="Terminal" />
        <Tab value="apps" label="Apps & binaries" />
        <Tab value="logs" label="Logs" />
        <Tab value="health" label="Health" />
      </Tabs>

      {tab === 'overview' && <OverviewTab info={info} />}
      {tab === 'terminal' && <TerminalTab name={name} />}
      {tab === 'apps' && <AppsTab name={name} />}
      {tab === 'logs' && <LogsTab name={name} />}
      {tab === 'health' && <HealthTab name={name} />}

      {dialog === 'clone' && (
        <CloneDialog
          info={info}
          open
          onClose={() => setDialog(null)}
          onCloned={(clone) => {
            setDialog(null);
            notify('success', `Cloned ${info.name} as ${clone}`);
            navigate(`/container/${encodeURIComponent(clone)}`);
          }}
        />
      )}
      {dialog === 'backup' && (
        <BackupDialog
          info={info}
          open
          onClose={() => setDialog(null)}
          onDone={(path) => {
            setDialog(null);
            notify('success', `Backed up ${info.name}`, path);
          }}
        />
      )}

      {removing && (
        <RemoveDialog
          info={info}
          open={removing}
          onClose={() => setRemoving(false)}
          onRemoved={() => {
            notify('success', `Removed ${info.name}`);
            // Its kept-alive page would otherwise linger, reporting a missing container.
            dropPage(`/container/${encodeURIComponent(name)}`);
            navigate('/');
          }}
        />
      )}
    </Box>
  );
}
