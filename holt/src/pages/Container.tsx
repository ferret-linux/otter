import { useCallback, useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import CircularProgress from '@mui/material/CircularProgress';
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
import ImageOutlinedIcon from '@mui/icons-material/ImageOutlined';
import DeleteOutlineIcon from '@mui/icons-material/DeleteOutlined';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import ContentCopyOutlinedIcon from '@mui/icons-material/ContentCopyOutlined';
import ArchiveOutlinedIcon from '@mui/icons-material/ArchiveOutlined';
import type { InspectInfo } from '../types';
import { isBusy, lifecycle as allowedActions, stateColor, stateLabel } from '../containerState';
import { useNotifications } from '../notifications';
import { envelopeError, errorMessage, runAction, runJson } from '../otterJson';
import useOtterEvents from '../useOtterEvents';
import { useConfiguredManager, useLiveState } from '../useLiveBoxes';
import { useKeepAlive } from '../KeepAlive';
import OverviewTab from '../components/container/OverviewTab';
import LogsTab from '../components/container/LogsTab';
import HealthTab from '../components/container/HealthTab';
import AppsTab from '../components/container/AppsTab';
import RemoveDialog from '../components/container/RemoveDialog';
import ForceActions from '../components/container/ForceActions';
import CloneDialog from '../components/container/CloneDialog';
import BackupDialog from '../components/container/BackupDialog';
import { containerPage, isManager, managerArgs } from '../boxScope';
import { surfaces } from '../theme';

type TabKey = 'overview' | 'logs' | 'health' | 'apps';

interface HeaderAction {
  key: string;
  label: string;
  icon: ReactNode;
  args: string[];
  disabled?: boolean;
}

/** A tonal pill holding a group of related toolbar buttons. */
function ToolGroup({ children }: { children: ReactNode }) {
  return (
    <Box sx={{ display: 'flex', alignItems: 'center', bgcolor: surfaces.high, borderRadius: 1, p: 0.25 }}>
      {children}
    </Box>
  );
}

export default function Container() {
  const { name = '', manager: engine } = useParams();
  const manager = isManager(engine) ? engine : undefined;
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

  // quiet: a background refresh, without the Refresh button's spinner.
  const load = useCallback(async (quiet = false) => {
    if (!quiet) setLoading(true);
    try {
      if (engine && !manager) throw new Error(`Unknown container engine ${engine}`);
      setInfo(await runJson<InspectInfo>(managerArgs(manager, ['inspect', '--json', name])));
      setLoadError(null);
    } catch (err) {
      setLoadError(errorMessage(err));
    } finally {
      if (!quiet) setLoading(false);
    }
  }, [name, engine, manager]);

  useEffect(() => {
    void load();
  }, [load]);

  useOtterEvents(load);

  // Inspect again when the stream shows the box changed, or gone.
  const live = useLiveState();
  const configured = useConfiguredManager(live);
  const streaming = live?.connection === 'live';
  const row = live?.rows.find((r) => !r.rootful && r.name === name && r.manager === (manager ?? configured));
  const rowKey = row ? `${row.id}\n${row.state}` : '';
  const seenRow = useRef<string | null>(null);
  useEffect(() => {
    if (!streaming) return;
    if (seenRow.current !== null && seenRow.current !== rowKey) void load(true);
    seenRow.current = rowKey;
  }, [streaming, rowKey, load]);

  // Without the stream, refresh quietly while the container is changing on
  // its own, until it settles.
  useEffect(() => {
    if (streaming || !info || !isBusy(info.state)) return undefined;
    const timer = window.setTimeout(() => void load(true), 2000);
    return () => window.clearTimeout(timer);
  }, [streaming, info, load]);

  const run = async (action: HeaderAction) => {
    setBusy(action.key);
    try {
      const failure = envelopeError(await runAction(managerArgs(manager, action.args)));
      if (failure) notify('error', `${action.label} failed for ${name}`, failure);
    } catch (err) {
      notify('error', `${action.label} failed for ${name}`, errorMessage(err));
    } finally {
      setBusy(null);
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

  // A broken container can only be removed (and looked at).
  const broken = info.state === 'broken';
  const allowed = allowedActions(info.state);
  const lifecycle: HeaderAction[] = [
    { key: 'start', label: info.state === 'paused' ? 'Resume' : 'Start', icon: <PlayArrowOutlinedIcon />, args: ['start', '--json', name], disabled: !allowed.start },
    { key: 'stop', label: 'Stop', icon: <StopOutlinedIcon />, args: ['stop', '--json', name], disabled: !allowed.stop },
    { key: 'restart', label: 'Restart', icon: <ReplayOutlinedIcon />, args: ['restart', '--json', name], disabled: !allowed.restart },
    { key: 'pause', label: 'Pause', icon: <PauseOutlinedIcon />, args: ['pause', '--json', name], disabled: !allowed.pause },
  ];
  const manage: HeaderAction[] = [
    { key: 'upgrade', label: 'Upgrade packages', icon: <SystemUpdateAltOutlinedIcon />, args: ['upgrade', '--json', name], disabled: broken },
    info.locked
      ? { key: 'unlock', label: 'Unlock', icon: <LockOpenOutlinedIcon />, args: ['unlock', '--json', name], disabled: broken }
      : { key: 'lock', label: 'Lock', icon: <LockOutlinedIcon />, args: ['lock', '--json', name], disabled: broken },
    info.entry
      ? { key: 'entry', label: 'Unpin from app menu', icon: <PushPinOutlinedIcon />, args: ['entry', '--delete', '--json', name], disabled: broken }
      : { key: 'entry', label: 'Pin to app menu', icon: <PushPinOutlinedIcon />, args: ['entry', '--json', name], disabled: broken },
  ];
  // Tabs that need a working container fall back to Overview once it breaks.
  const shownTab: TabKey = broken && (tab === 'apps' || tab === 'health') ? 'overview' : tab;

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

  const chooseEntryIcon = async () => {
    try {
      const icon = await window.otter.pickFile({
        title: 'Choose a desktop entry icon',
        filters: [{ name: 'Images', extensions: ['svg', 'png', 'xpm'] }],
      });
      if (icon) {
        await run({ key: 'entry', label: 'Set desktop entry icon', icon: null, args: ['entry', '--json', '--icon', icon, name] });
      }
    } catch (err) {
      notify('error', 'Failed to choose an icon', errorMessage(err));
    }
  };

  return (
    <Box>
      <Button component={Link} to="/" startIcon={<ArrowBackIcon />} sx={{ mb: 1 }}>
        Containers
      </Button>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5, flexWrap: 'wrap', mb: 1 }}>
        <Typography variant="h5" component="h1" sx={{ fontWeight: 500 }}>
          {info.name}
        </Typography>
        <Chip label={stateLabel(info.state)} color={stateColor(info.state)} size="small" />
        {manager && <Chip label={manager} size="small" />}
        {info.locked && <Chip label="locked" size="small" icon={<LockOutlinedIcon />} />}
        <Typography color="text.secondary" variant="body2" sx={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
          {info.image}
        </Typography>
        <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center', flexWrap: 'wrap', maxWidth: '100%', gap: 1 }}>
          <ToolGroup>
            <Tooltip title="Open in Console">
              <span>
                <IconButton
                  component={Link}
                  to={`/console?${new URLSearchParams(manager ? { c: name, manager } : { c: name })}`}
                  aria-label="Open in Console"
                  disabled={broken}
                >
                  <TerminalOutlinedIcon />
                </IconButton>
              </span>
            </Tooltip>
          </ToolGroup>
          <ToolGroup>
            {lifecycle.map(actionButton)}
            {(allowed.stop || allowed.restart) && (
              <ForceActions
                canStop={allowed.stop}
                canRestart={allowed.restart}
                busy={busy !== null}
                onForce={(action) => void run({
                  key: action,
                  label: action === 'stop' ? 'Force stop' : 'Force restart',
                  icon: null,
                  args: [action, '--json', '--force', name],
                })}
              />
            )}
          </ToolGroup>
          <ToolGroup>
            {manage.map(actionButton)}
            <Tooltip title={info.entry ? 'Change desktop entry icon' : 'Pin with a custom icon'}>
              <span>
                <IconButton
                  aria-label={info.entry ? 'Change desktop entry icon' : 'Pin with a custom icon'}
                  disabled={broken || busy !== null}
                  onClick={() => void chooseEntryIcon()}
                >
                  <ImageOutlinedIcon />
                </IconButton>
              </span>
            </Tooltip>
          </ToolGroup>
          <ToolGroup>
            <Tooltip title="Clone">
              <span>
                <IconButton aria-label="Clone" disabled={broken || busy !== null} onClick={() => setDialog('clone')}>
                  <ContentCopyOutlinedIcon />
                </IconButton>
              </span>
            </Tooltip>
            <Tooltip title="Back up">
              <span>
                <IconButton aria-label="Back up" disabled={broken || busy !== null} onClick={() => setDialog('backup')}>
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
          </ToolGroup>
        </Box>
      </Stack>

      <Tabs value={shownTab} onChange={(_event, value: TabKey) => setTab(value)} sx={{ mb: 2 }}>
        <Tab value="overview" label="Overview" />
        <Tab value="apps" label="Apps & binaries" disabled={broken} />
        <Tab value="logs" label="Logs" />
        <Tab value="health" label="Health" disabled={broken} />
      </Tabs>

      {shownTab === 'overview' && <OverviewTab info={info} />}
      {shownTab === 'apps' && <AppsTab name={name} manager={manager} ownerManager={info.manager} />}
      {shownTab === 'logs' && <LogsTab name={name} manager={manager} />}
      {shownTab === 'health' && <HealthTab name={name} manager={manager} />}

      {dialog === 'clone' && (
        <CloneDialog
          info={info}
          manager={manager}
          open
          onClose={() => setDialog(null)}
          onCloned={(clone) => {
            setDialog(null);
            notify('success', `Cloned ${info.name} as ${clone}`);
            navigate(containerPage(clone, manager));
          }}
        />
      )}
      {dialog === 'backup' && (
        <BackupDialog
          info={info}
          manager={manager}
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
          manager={manager}
          open={removing}
          onClose={() => setRemoving(false)}
          onRemoved={() => {
            notify('success', `Removed ${info.name}`);
            // Its kept-alive page would otherwise linger, reporting a missing container.
            dropPage(containerPage(name, manager));
            navigate('/');
          }}
        />
      )}
    </Box>
  );
}
