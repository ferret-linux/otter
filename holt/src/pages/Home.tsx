import { useEffect, useRef, useState } from 'react';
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
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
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
import type { InspectInfo, Manager } from '../types';
import type { StartupResult } from '../startup';
import PageHeader from '../components/PageHeader';
import BulkActions from '../components/container/BulkActions';
import RemoveDialog from '../components/container/RemoveDialog';
import ForceActions from '../components/container/ForceActions';
import { useNotifications } from '../notifications';
import useLiveBoxes, { connectionNotice } from '../useLiveBoxes';
import type { ContainerRow } from '../useLiveBoxes';
import { useKeepAlive } from '../KeepAlive';
import { errorMessage, runJson } from '../otterJson';
import { lifecycle, stateColor, stateLabel } from '../containerState';
import { distroIcon } from '../distros';
import { containerPage, managerArgs } from '../boxScope';

type Action = 'start' | 'stop' | 'restart' | 'pause';
type ListScope = 'configured' | 'all';

interface HomeProps {
  search?: string;
  takeStartup: () => StartupResult | null;
}

export default function Home({ search = '', takeStartup }: HomeProps) {
  const { notify } = useNotifications();
  const [scope, setScope] = useState<ListScope>('configured');
  // The startup check's list stands in until the stream's first snapshot.
  const startup = useRef<StartupResult | null | undefined>(undefined);
  if (startup.current === undefined) startup.current = takeStartup();
  const list = useLiveBoxes(scope, startup.current?.status === 'ready' ? startup.current.containers : undefined);
  const all = list.rows ?? [];
  const loading = list.rows === null && !list.refreshError;
  const away = list.live !== null && list.live.connection !== 'live';
  const notice = connectionNotice(list.live);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState<Action | null>(null);
  const [removeTarget, setRemoveTarget] = useState<{ info: InspectInfo; manager?: Manager } | null>(null);
  const { drop: dropPage } = useKeepAlive();

  const openRemove = async (c: ContainerRow) => {
    try {
      const info = await runJson<InspectInfo>(managerArgs(c.manager, ['inspect', '--json', c.name]));
      setRemoveTarget({ info, manager: c.manager });
    } catch (err) {
      notify('error', `Failed to inspect ${c.name}`, errorMessage(err));
    }
  };

  useEffect(() => {
    const warning = startup.current?.status === 'ready' ? startup.current.warning : '';
    if (warning) notify('warning', 'otter reported', warning);
  }, [notify]);

  const runAction = async (action: Action, container: ContainerRow, force = false) => {
    setBusyAction(action);
    try {
      const res = await window.otter.run('otter', managerArgs(container.manager, [action, ...(force ? ['--force'] : []), container.name]));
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
  const bulkManagers = scope === 'all' ? [...new Set(all.flatMap((c) => c.manager ? [c.manager] : []))] : undefined;
  const filtered = all.filter(
    (c) =>
      !q ||
      c.name.toLowerCase().includes(q) ||
      c.image.toLowerCase().includes(q) ||
      c.manager?.includes(q),
  );

  const actionsFor = (c: ContainerRow, allowed: ReturnType<typeof lifecycle>): { action: Action; label: string; icon: ReactNode; disabled: boolean }[] => {
    // A broken container can only be removed.
    if (c.state === 'broken') return [];
    return [
      { action: 'start', label: c.state === 'paused' ? 'Resume' : 'Start', icon: <PlayArrowOutlinedIcon />, disabled: !allowed.start },
      { action: 'stop', label: 'Stop', icon: <StopOutlinedIcon />, disabled: !allowed.stop },
      { action: 'restart', label: 'Restart', icon: <ReplayOutlinedIcon />, disabled: !allowed.restart },
      { action: 'pause', label: 'Pause', icon: <PauseOutlinedIcon />, disabled: !allowed.pause },
    ];
  };

  const renderRow = (c: ContainerRow) => {
    const route = containerPage(c.name, c.manager);
    const isExpanded = expanded === route;
    const allowed = lifecycle(c.state);
    const actions = actionsFor(c, allowed);
    const dotColor = stateColor(c.state);
    const icon = distroIcon(c.image);
    return (
      <Card key={route} variant="outlined" sx={{ mb: 1.5, opacity: c.stale ? 0.6 : 1 }}>
        <CardContent
          sx={{ py: 1.5, cursor: 'pointer' }}
          onClick={() => setExpanded(isExpanded ? null : route)}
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
            {c.manager && <Chip label={c.manager} size="small" />}
            {c.stale && <Chip label="last known" size="small" />}
            <IconButton
              size="small"
              aria-label={`Actions for ${c.name}${c.manager ? ` on ${c.manager}` : ''}`}
              aria-expanded={isExpanded}
              sx={{ ml: 'auto', flexShrink: 0 }}
              onClick={(event) => {
                event.stopPropagation();
                setExpanded(isExpanded ? null : route);
              }}
            >
              <ExpandMoreIcon sx={{ transition: 'transform 150ms ease', transform: isExpanded ? 'rotate(180deg)' : 'none' }} />
            </IconButton>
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
                to={route}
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
        loading={loading || list.refreshing}
        onRefresh={away ? () => void list.refresh() : undefined}
        wrap
        actions={(
          <>
            <ToggleButtonGroup
              aria-label="Container engine scope"
              exclusive
              size="small"
              value={scope}
              sx={{ whiteSpace: 'nowrap' }}
              onChange={(_event, next: ListScope | null) => {
                if (!next) return;
                setExpanded(null);
                setScope(next);
              }}
            >
              <ToggleButton value="configured">Configured engine</ToggleButton>
              <ToggleButton value="all">All engines</ToggleButton>
            </ToggleButtonGroup>
            <BulkActions
              disabled={loading || all.length === 0 || busyAction !== null}
              managers={bulkManagers}
              onRemoved={(name, manager) => {
                dropPage(containerPage(name, manager));
                void window.otter.term.killFor(name, manager).catch((err) => {
                  notify('warning', `Could not close terminals for ${name}`, errorMessage(err));
                });
              }}
            />
          </>
        )}
      />

      {notice && (
        <Alert severity="info" sx={{ mb: 1.5 }}>
          {notice}
        </Alert>
      )}

      {list.refreshError && list.rows === null && (
        <Alert severity="error" sx={{ mb: 1.5 }}>
          Failed to list containers: {list.refreshError}
        </Alert>
      )}

      {list.errors.map((error) => (
        <Alert key={error.manager} severity="warning" sx={{ mb: 1.5 }}>
          {error.manager} · {error.detail || error.status_code}
        </Alert>
      ))}

      {list.rows !== null && list.errors.length === 0 && all.length === 0 && (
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

      {removeTarget && (
        <RemoveDialog
          info={removeTarget.info}
          manager={removeTarget.manager}
          open
          onClose={() => setRemoveTarget(null)}
          onRemoved={() => {
            notify('success', `Removed ${removeTarget.info.name}`);
            dropPage(containerPage(removeTarget.info.name, removeTarget.manager));
            setRemoveTarget(null);
          }}
        />
      )}
    </Box>
  );
}
