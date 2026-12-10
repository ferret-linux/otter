import { useCallback, useEffect, useState } from 'react';
import Alert from '@mui/material/Alert';
import Avatar from '@mui/material/Avatar';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CircularProgress from '@mui/material/CircularProgress';
import IconButton from '@mui/material/IconButton';
import InputAdornment from '@mui/material/InputAdornment';
import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemAvatar from '@mui/material/ListItemAvatar';
import ListItemText from '@mui/material/ListItemText';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import Tooltip from '@mui/material/Tooltip';
import Typography from '@mui/material/Typography';
import AppsOutlinedIcon from '@mui/icons-material/AppsOutlined';
import LaunchOutlinedIcon from '@mui/icons-material/LaunchOutlined';
import RefreshIcon from '@mui/icons-material/Refresh';
import SearchOutlinedIcon from '@mui/icons-material/SearchOutlined';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import UploadOutlinedIcon from '@mui/icons-material/UploadOutlined';
import type { AvailableApp, ExportRecord, Manager } from '../../types';
import { useNotifications } from '../../notifications';
import { errorMessage, runJson, runText } from '../../otterJson';
import { managerArgs } from '../../boxScope';

interface AppsTabProps {
  name: string;
  manager?: Manager;
  ownerManager: string;
}

// Exports and the available-app list come from inside the container; the
// export index lives on the host. Both are read through otter only.
const inContainer = (name: string, ...args: string[]) => ['enter', name, '--', 'otter', 'export', ...args];

export default function AppsTab({ name, manager, ownerManager }: AppsTabProps) {
  const { notify } = useNotifications();
  const [apps, setApps] = useState<AvailableApp[] | null>(null);
  const [records, setRecords] = useState<ExportRecord[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [filter, setFilter] = useState('');
  const [binary, setBinary] = useState('');

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [available, index] = await Promise.all([
        runJson<AvailableApp[]>(managerArgs(manager, inContainer(name, '--available', '--json'))),
        runJson<ExportRecord[]>(['index', 'list', '--json']),
      ]);
      setApps(available);
      setRecords(index.filter(({ owner }) => owner.container === name && owner.manager === ownerManager && !owner.rootful));
      setLoadError(null);
    } catch (err) {
      setLoadError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [manager, name, ownerManager]);

  useEffect(() => {
    void load();
  }, [load]);

  const act = async (key: string, label: string, args: string[]) => {
    setBusy(key);
    try {
      const { stdout } = await runText(managerArgs(manager, args));
      if (stdout.trim()) notify('success', label, stdout.trim());
    } catch (err) {
      notify('error', `${label} failed`, errorMessage(err));
    } finally {
      setBusy(null);
      void load();
    }
  };

  const launch = async (app: AvailableApp, path: string) => {
    setBusy(`launch:${app.id}`);
    try {
      await runText(['index', 'launch', '--', path]);
    } catch (err) {
      notify('error', `Failed to launch ${app.name}`, errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const q = filter.trim().toLowerCase();
  const shownApps = (apps ?? []).filter(
    (app) => !q || app.name.toLowerCase().includes(q) || app.id.toLowerCase().includes(q),
  );
  const binaries = records.filter((record) => record.kind === 'binary');

  return (
    <Box>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 2, mb: 2 }}>
        <TextField
          hiddenLabel
          size="small"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
          placeholder="Filter apps…"
          sx={{ width: 280 }}
          slotProps={{
            input: {
              startAdornment: (
                <InputAdornment position="start">
                  <SearchOutlinedIcon fontSize="small" />
                </InputAdornment>
              ),
            },
          }}
        />
        <Button startIcon={loading ? <CircularProgress size={16} /> : <RefreshIcon />} onClick={() => void load()} disabled={loading}>
          Reload
        </Button>
        <Typography color="text.secondary" variant="body2" sx={{ ml: 'auto' }}>
          Exported apps appear in your host's app menu.
        </Typography>
      </Stack>

      {loadError && (
        <Alert severity="error" sx={{ mb: 2, whiteSpace: 'pre-wrap' }}>
          {loadError}
        </Alert>
      )}

      <Typography variant="subtitle1" sx={{ fontWeight: 500, mb: 1 }}>
        Applications
      </Typography>
      <Card sx={{ mb: 3 }}>
        {apps === null ? (
          <Box sx={{ display: 'flex', justifyContent: 'center', py: 4 }}>
            {loading ? <CircularProgress /> : <Typography color="text.secondary">No data.</Typography>}
          </Box>
        ) : shownApps.length === 0 ? (
          <Typography color="text.secondary" sx={{ p: 2 }}>
            {apps.length === 0
              ? `No graphical applications are installed in ${name}. Install one inside the container, then reload.`
              : 'No applications match the filter.'}
          </Typography>
        ) : (
          <List dense>
            {shownApps.map((app) => {
              const record = records.find((entry) => entry.kind === 'app' && entry.source === app.path);
              return (
                <ListItem
                  key={app.id}
                  secondaryAction={
                    <Stack sx={{ flexDirection: 'row', gap: 1 }}>
                      {record && app.exported && (
                        <Tooltip title={`Launch ${app.name}`}>
                          <span>
                            <IconButton
                              aria-label={`Launch ${app.name}`}
                              disabled={busy !== null}
                              onClick={() => void launch(app, record.path)}
                            >
                              {busy === `launch:${app.id}` ? <CircularProgress size={20} /> : <LaunchOutlinedIcon />}
                            </IconButton>
                          </span>
                        </Tooltip>
                      )}
                      {app.exported && (
                        <Tooltip title="Regenerate the exported launcher">
                          <span>
                            <IconButton
                              aria-label={`Refresh ${app.name}`}
                              disabled={busy !== null}
                              onClick={() =>
                                void act(`refresh:${app.id}`, `Refreshed ${app.name}`, inContainer(name, '--app', app.path, '--refresh'))
                              }
                            >
                              {busy === `refresh:${app.id}` ? <CircularProgress size={20} /> : <RefreshIcon />}
                            </IconButton>
                          </span>
                        </Tooltip>
                      )}
                      <Button
                        variant={app.exported ? 'tonal' : 'contained'}
                        color={app.exported ? 'inherit' : 'primary'}
                        disabled={busy !== null}
                        onClick={() =>
                          void act(
                            `app:${app.id}`,
                            app.exported ? `Unexported ${app.name}` : `Exported ${app.name}`,
                            app.exported
                              ? inContainer(name, '--app', app.path, '--delete')
                              : inContainer(name, '--app', app.path, '--skip-ask'),
                          )
                        }
                      >
                        {busy === `app:${app.id}` ? <CircularProgress size={20} /> : app.exported ? 'Unexport' : 'Export'}
                      </Button>
                    </Stack>
                  }
                >
                  <ListItemAvatar>
                    <Avatar variant="rounded" src={record?.icon ? `file://${record.icon}` : undefined} sx={{ bgcolor: 'action.hover' }}>
                      <AppsOutlinedIcon />
                    </Avatar>
                  </ListItemAvatar>
                  <ListItemText primary={app.name} secondary={app.exec || app.id} />
                </ListItem>
              );
            })}
          </List>
        )}
      </Card>

      <Typography variant="subtitle1" sx={{ fontWeight: 500, mb: 1 }}>
        Binaries
      </Typography>
      <Card>
        <Stack
          component="form"
          sx={{ flexDirection: 'row', gap: 1, p: 2 }}
          onSubmit={(event) => {
            event.preventDefault();
            const value = binary.trim();
            if (!value) return;
            void act('bin:new', `Exported ${value}`, inContainer(name, '--bin', value)).then(() => setBinary(''));
          }}
        >
          <TextField
            hiddenLabel
            size="small"
            value={binary}
            onChange={(event) => setBinary(event.target.value)}
            placeholder="Program name or absolute path, e.g. htop"
            sx={{ flexGrow: 1 }}
          />
          <Button type="submit" variant="contained" startIcon={<UploadOutlinedIcon />} disabled={busy !== null || !binary.trim()}>
            Export binary
          </Button>
        </Stack>
        {binaries.length === 0 ? (
          <Typography color="text.secondary" sx={{ px: 2, pb: 2 }}>
            No binaries exported from {name}.
          </Typography>
        ) : (
          <List dense>
            {binaries.map((record) => (
              <ListItem
                key={record.path}
                secondaryAction={
                  <Button
                    color="inherit"
                    disabled={busy !== null}
                    onClick={() => void act(`bin:${record.path}`, `Unexported ${record.path}`, ['index', 'delete', record.path])}
                  >
                    {busy === `bin:${record.path}` ? <CircularProgress size={20} /> : 'Unexport'}
                  </Button>
                }
              >
                <ListItemAvatar>
                  <Avatar variant="rounded" sx={{ bgcolor: 'action.hover' }}>
                    <TerminalOutlinedIcon />
                  </Avatar>
                </ListItemAvatar>
                <ListItemText primary={record.path} secondary={record.source ? `runs ${record.source}` : undefined} />
              </ListItem>
            ))}
          </List>
        )}
      </Card>
    </Box>
  );
}
