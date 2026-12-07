import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import CardActions from '@mui/material/CardActions';
import Chip from '@mui/material/Chip';
import Button from '@mui/material/Button';
import IconButton from '@mui/material/IconButton';
import Tooltip from '@mui/material/Tooltip';
import CircularProgress from '@mui/material/CircularProgress';
import Alert from '@mui/material/Alert';
import RefreshIcon from '@mui/icons-material/Refresh';
import DownloadIcon from '@mui/icons-material/Download';
import DeleteOutlinedIcon from '@mui/icons-material/DeleteOutlined';
import CheckCircleOutlinedIcon from '@mui/icons-material/CheckCircleOutlined';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import { normalizeRegistryEntries } from '../types';
import type { DataContainer, RegistryEntry } from '../types';
import { imageBase, prettyName } from '../distros';
import PageHeader from '../components/PageHeader';
import { useNotifications } from '../notifications';
import useOtterEvents from '../useOtterEvents';

const FAMILY_LABELS: Record<string, string> = {
  amazonlinux: 'Amazon Linux',
  opensuse: 'openSUSE',
};

function familyTitle(family: string): string {
  return FAMILY_LABELS[family] ?? prettyName(family);
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(Math.floor(Math.log2(bytes) / 10), units.length - 1);
  const value = bytes / 2 ** (10 * i);
  return `${value.toFixed(i > 0 ? 1 : 0)} ${units[i]}`;
}

function relativeTime(iso: string): string {
  const diff = Date.now() - new Date(iso).getTime();
  if (Number.isNaN(diff)) return iso;
  const mins = Math.round(diff / 60_000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins}m ago`;
  const hours = Math.round(mins / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(iso).toLocaleDateString();
}

interface StalenessChip {
  label: string;
  color: 'success' | 'warning' | 'info' | 'error' | 'default';
}

function stalenessChip(entry: RegistryEntry): StalenessChip {
  switch (entry.staleness) {
    case 'current':
      return { label: 'Up to date', color: 'success' };
    case 'behind':
      return {
        label: entry.behind_count ? `${entry.behind_count} behind` : 'Behind',
        color: 'warning',
      };
    case 'ahead':
      return { label: 'Ahead', color: 'info' };
    case 'unknown':
      return { label: 'Unknown', color: 'default' };
    case 'not_pulled':
      return { label: 'Not pulled', color: 'error' };
  }
}

type BusyAction = 'pull' | 'remove';

type Filter = 'all' | 'pulled' | 'updates' | 'not_pulled';

const FILTERS: { id: Filter; label: string; match: (entry: RegistryEntry) => boolean }[] = [
  { id: 'all', label: 'All', match: () => true },
  { id: 'pulled', label: 'Pulled', match: (entry) => entry.pulled },
  { id: 'updates', label: 'Updates', match: (entry) => entry.pulled && entry.staleness === 'behind' },
  { id: 'not_pulled', label: 'Not pulled', match: (entry) => !entry.pulled },
];

// Every card is exactly this tall, whatever its name or chips, so the grid
// stays even. The name gets two full-width lines of its own.
const CARD_HEIGHT = 236;

interface SyncAction {
  label: string;
  icon: ReactNode;
  disabled: boolean;
  tooltip: string;
}

function syncAction(entry: RegistryEntry): SyncAction {
  const pretty = prettyName(entry.name);
  if (entry.staleness === 'behind' && entry.pulled) {
    return { label: 'Refresh', icon: <RefreshIcon fontSize="small" />, disabled: false, tooltip: 'Update to the latest build' };
  }
  if (entry.staleness === 'current') {
    return { label: 'Up to date', icon: <CheckCircleOutlinedIcon fontSize="small" />, disabled: true, tooltip: 'Image is already up to date' };
  }
  if (entry.staleness === 'ahead') {
    return { label: 'Ahead', icon: <CheckCircleOutlinedIcon fontSize="small" />, disabled: true, tooltip: 'Pulled image is ahead of the registry' };
  }
  return { label: 'Pull', icon: <DownloadIcon fontSize="small" />, disabled: false, tooltip: `Pull ${pretty}` };
}

interface RegistryProps {
  search?: string;
}

export default function Registry({ search }: RegistryProps) {
  const { notify } = useNotifications();
  const [entries, setEntries] = useState<RegistryEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState<{ name: string; action: BusyAction } | null>(null);
  const [inUseImages, setInUseImages] = useState<string[]>([]);
  const [filter, setFilter] = useState<Filter>('all');

  const load = useCallback(async () => {
    setLoading(true);
    setFailed(false);
    try {
      const [reg, containers] = await Promise.all([
        window.otter.run('otter', ['registry', 'list', '--json']),
        window.otter.run('otter', ['list', '--json']),
      ]);
      const nonEmpty = (s: string) => s.trim().length > 0;
      const warnings = [reg.stderr, containers.stderr].filter(nonEmpty).join('\n');
      if (warnings) notify('warning', 'otter reported', warnings.trim());
      setEntries(normalizeRegistryEntries(JSON.parse(reg.stdout)));
      const list = JSON.parse(containers.stdout) as DataContainer[];
      setInUseImages(list.map((c) => imageBase(c.image)));
    } catch (err) {
      const e = err as { message?: string; stderr?: string };
      setFailed(true);
      notify('error', 'Failed to load registry', e.stderr || e.message || 'Unknown error');
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void load();
  }, [load]);

  useOtterEvents(load);

  const run = async (name: string, action: BusyAction, args: string[]) => {
    setBusy({ name, action });
    try {
      const { stderr } = await window.otter.run('otter', args);
      if (stderr.trim()) notify('warning', `otter reported on ${action} ${name}`, stderr.trim());
    } catch (err) {
      const e = err as { message?: string; stderr?: string };
      notify('error', `Failed to ${action} ${name}`, e.stderr || e.message || 'Unknown error');
    } finally {
      setBusy(null);
    }
  };

  const q = (search ?? '').trim().toLowerCase();
  const searched = useMemo(
    () =>
      q
        ? entries.filter(
            (entry) =>
              entry.name.toLowerCase().includes(q) ||
              prettyName(entry.name).toLowerCase().includes(q) ||
              imageBase(entry.image).toLowerCase().includes(q),
          )
        : entries,
    [entries, q],
  );

  // One flat grid, sorted by family so a family's images sit together; the
  // family is shown on each card instead of as a heading that breaks rows.
  const visible = useMemo(() => {
    const match = FILTERS.find((item) => item.id === filter)?.match ?? (() => true);
    return searched
      .map((entry, index) => ({ entry, index }))
      .filter(({ entry }) => match(entry))
      .sort(
        (a, b) =>
          familyTitle(a.entry.family.trim() || 'other').localeCompare(familyTitle(b.entry.family.trim() || 'other')) ||
          a.index - b.index,
      )
      .map(({ entry }) => entry);
  }, [searched, filter]);

  return (
    <Box>
      <PageHeader
        title="Registry"
        subtitle="Container images available for otter"
        loading={loading}
        onRefresh={() => void load()}
      />

      {!loading && !failed && entries.length === 0 && (
        <Alert severity="info">No entries in the registry.</Alert>
      )}

      {entries.length > 0 && (
        <Stack direction="row" useFlexGap sx={{ flexWrap: 'wrap', gap: 1, mb: 2 }}>
          {FILTERS.map((item) => {
            const count = searched.filter(item.match).length;
            const selected = filter === item.id;
            return (
              <Chip
                key={item.id}
                label={`${item.label} ${count}`}
                color={selected ? 'primary' : 'default'}
                variant={selected ? 'filled' : 'outlined'}
                onClick={() => setFilter(item.id)}
              />
            );
          })}
        </Stack>
      )}

      <Box
        sx={{
          display: 'grid',
          gridTemplateColumns: 'repeat(auto-fill, minmax(300px, 1fr))',
          gap: 2,
        }}
      >
        {visible.map((entry) => {
          const pretty = prettyName(entry.name);
          const chip = stalenessChip(entry);
          const inUse = inUseImages.includes(imageBase(entry.image));
          const isBusy = busy?.name === entry.name;
          const sync = syncAction(entry);

          let statusLabel = chip.label;
          let statusColor = chip.color;
          if (isBusy) {
            if (busy?.action === 'pull') {
              statusLabel = entry.staleness === 'behind' && entry.pulled ? 'Refreshing' : 'Pulling';
              statusColor = 'info';
            } else {
              statusLabel = 'Removing';
              statusColor = 'error';
            }
          }

          const removeDisabled = isBusy || !entry.pulled || inUse;
          const removeTooltip = inUse
            ? 'Image is in use by a container'
            : !entry.pulled
              ? 'Image is not pulled'
              : `Remove ${pretty}`;

          return (
            <Card
              key={entry.name}
              variant="outlined"
              sx={{ height: CARD_HEIGHT, display: 'flex', flexDirection: 'column' }}
            >
              <CardContent sx={{ flexGrow: 1, minWidth: 0, pb: 1 }}>
                <Stack direction="row" sx={{ alignItems: 'center', gap: 1 }}>
                  <Typography
                    variant="overline"
                    noWrap
                    sx={{ color: 'text.secondary', lineHeight: 1.6, minWidth: 0 }}
                  >
                    {familyTitle(entry.family.trim() || 'other')}
                  </Typography>
                  <Chip
                    label={statusLabel}
                    color={statusColor}
                    variant="outlined"
                    size="small"
                    sx={{ ml: 'auto', flexShrink: 0 }}
                  />
                </Stack>

                <Typography
                  variant="h6"
                  component="h2"
                  title={pretty}
                  sx={{
                    fontWeight: 600,
                    lineHeight: 1.3,
                    // Two lines are always reserved, so a long name wraps
                    // instead of being cut, and every card keeps its height.
                    minHeight: '2.6em',
                    mt: 0.25,
                    overflowWrap: 'anywhere',
                    display: '-webkit-box',
                    WebkitLineClamp: 2,
                    WebkitBoxOrient: 'vertical',
                    overflow: 'hidden',
                  }}
                >
                  {pretty}
                </Typography>

                <Stack direction="row" sx={{ alignItems: 'center', gap: 1, mt: 0.5, minWidth: 0 }}>
                  <Typography
                    variant="body2"
                    noWrap
                    title={entry.image}
                    sx={{ fontFamily: 'monospace', color: 'text.secondary', minWidth: 0 }}
                  >
                    {entry.image}
                  </Typography>
                  {inUse && (
                    <Tooltip title="In use by a container">
                      <LockOutlinedIcon sx={{ fontSize: 16, color: 'text.secondary', flexShrink: 0 }} />
                    </Tooltip>
                  )}
                </Stack>

                <Typography variant="body2" noWrap sx={{ color: 'text.secondary', mt: 0.75 }}>
                  {entry.architecture.join(' · ') || '—'}
                </Typography>
                <Typography variant="body2" noWrap sx={{ color: 'text.secondary' }}>
                  {formatBytes(entry.size ?? 0)} · built {relativeTime(entry.built_at)}
                </Typography>
              </CardContent>

              <CardActions sx={{ borderTop: 1, borderColor: 'divider', px: 2, py: 1 }}>
                <Tooltip title={sync.tooltip}>
                  <span>
                    <Button
                      size="small"
                      variant="outlined"
                      startIcon={isBusy && busy?.action === 'pull' ? <CircularProgress size={14} /> : sync.icon}
                      disabled={sync.disabled || isBusy}
                      onClick={() => void run(entry.name, 'pull', ['registry', 'pull', entry.name])}
                    >
                      {sync.label}
                    </Button>
                  </span>
                </Tooltip>
                <Tooltip title={removeTooltip}>
                  <span style={{ marginLeft: 'auto' }}>
                    <IconButton
                      size="small"
                      color="error"
                      aria-label={`Remove ${pretty}`}
                      disabled={removeDisabled}
                      onClick={() => void run(entry.name, 'remove', ['registry', 'remove', entry.name])}
                    >
                      {isBusy && busy?.action === 'remove' ? <CircularProgress size={16} /> : <DeleteOutlinedIcon fontSize="small" />}
                    </IconButton>
                  </span>
                </Tooltip>
              </CardActions>
            </Card>
          );
        })}
      </Box>

      {!loading && entries.length > 0 && visible.length === 0 && (
        <Alert severity="info">
          {q ? <>No entries match &ldquo;{search?.trim()}&rdquo;.</> : 'No entries in this view.'}
        </Alert>
      )}
    </Box>
  );
}
