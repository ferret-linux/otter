import { useCallback, useEffect, useRef, useState } from 'react';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import FormControlLabel from '@mui/material/FormControlLabel';
import Stack from '@mui/material/Stack';
import Switch from '@mui/material/Switch';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import RefreshIcon from '@mui/icons-material/Refresh';
import { useNotifications } from '../../notifications';
import { errorMessage, runText } from '../../otterJson';
import { surfaces } from '../../theme';
import type { Manager } from '../../types';
import { managerArgs } from '../../boxScope';

interface LogsTabProps {
  name: string;
  manager?: Manager;
}

const TAIL = 500;
const MAX_LINES = 5000;

interface LogFilters {
  since: string;
  until: string;
  timestamps: boolean;
}

const initialFilters: LogFilters = { since: '', until: '', timestamps: false };

function journalArgs(name: string, filters: LogFilters, follow = false): string[] {
  const args = ['journal', '--tail', String(TAIL)];
  if (filters.since.trim()) args.push('--since', filters.since.trim());
  if (filters.until.trim()) args.push('--until', filters.until.trim());
  if (filters.timestamps) args.push('--timestamps');
  if (follow) args.push('--follow');
  return [...args, name];
}

export default function LogsTab({ name, manager }: LogsTabProps) {
  const { notify } = useNotifications();
  const [lines, setLines] = useState<string[]>([]);
  const [loading, setLoading] = useState(false);
  const [filters, setFilters] = useState(initialFilters);
  const [follow, setFollow] = useState<LogFilters | null>(null);
  const box = useRef<HTMLDivElement>(null);

  const load = useCallback(async (requested: LogFilters) => {
    setLoading(true);
    try {
      const { stdout, stderr } = await runText(managerArgs(manager, journalArgs(name, requested)));
      const text = [stdout, stderr].filter(Boolean).join('\n');
      setLines(text.split('\n').filter((line, index, all) => line !== '' || index < all.length - 1));
    } catch (err) {
      notify('error', `Failed to read logs for ${name}`, errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [manager, name, notify]);

  useEffect(() => {
    void load(initialFilters);
  }, [load]);

  useEffect(() => {
    if (!follow) return undefined;
    let streamId: number | null = null;
    let stopped = false;
    setLines([]);
    const offLine = window.otter.onStreamLine((id, line) => {
      if (id !== streamId) return;
      setLines((current) => [...current, line].slice(-MAX_LINES));
    });
    const offEnd = window.otter.onStreamEnd((id) => {
      if (id === streamId) setFollow(null);
    });
    void window.otter.stream(managerArgs(manager, journalArgs(name, follow, true))).then((id) => {
      streamId = id;
      if (stopped) void window.otter.stopStream(id);
    }).catch((err) => {
      if (stopped) return;
      setFollow(null);
      notify('error', `Failed to follow logs for ${name}`, errorMessage(err));
    });
    return () => {
      stopped = true;
      offLine();
      offEnd();
      if (streamId !== null) void window.otter.stopStream(streamId);
    };
  }, [follow, manager, name, notify]);

  useEffect(() => {
    const element = box.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [lines]);

  return (
    <Box>
      <Stack sx={{ flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 2, mb: 1 }}>
        <TextField
          label="Since"
          size="small"
          placeholder="1h"
          value={filters.since}
          disabled={follow !== null}
          onChange={(event) => setFilters({ ...filters, since: event.target.value })}
        />
        <TextField
          label="Until"
          size="small"
          placeholder="10m"
          value={filters.until}
          disabled={follow !== null}
          onChange={(event) => setFilters({ ...filters, until: event.target.value })}
        />
        <FormControlLabel
          control={<Switch checked={filters.timestamps} disabled={follow !== null} onChange={(event) => setFilters({ ...filters, timestamps: event.target.checked })} />}
          label="Timestamps"
        />
        <FormControlLabel
          control={<Switch checked={follow !== null} disabled={loading} onChange={(event) => setFollow(event.target.checked ? filters : null)} />}
          label="Follow"
        />
        <Button startIcon={<RefreshIcon />} onClick={() => void load(filters)} disabled={follow !== null || loading}>
          Reload
        </Button>
        <Typography color="text.secondary" variant="body2" sx={{ ml: 'auto' }}>
          Last {TAIL} lines from <code>otter journal</code>
        </Typography>
      </Stack>
      <Box
        ref={box}
        sx={{
          height: 'calc(100vh - 300px)',
          minHeight: 280,
          overflow: 'auto',
          bgcolor: surfaces.console,
          borderRadius: 1,
          border: 1,
          borderColor: 'divider',
          p: 1.5,
          fontFamily: 'ui-monospace, "JetBrains Mono", "DejaVu Sans Mono", monospace',
          fontSize: 12.5,
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-all',
        }}
      >
        {lines.length === 0 ? (
          <Typography color="text.secondary" variant="body2">
            {loading ? 'Loading…' : 'No log output.'}
          </Typography>
        ) : (
          lines.join('\n')
        )}
      </Box>
    </Box>
  );
}
