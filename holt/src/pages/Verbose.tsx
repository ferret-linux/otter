import { useEffect, useRef, useState } from 'react';
import Box from '@mui/material/Box';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Typography from '@mui/material/Typography';
import Button from '@mui/material/Button';
import DeleteSweepOutlinedIcon from '@mui/icons-material/DeleteSweepOutlined';
import type { LogEntry } from '../types';
import PageHeader from '../components/PageHeader';
import { surfaces } from '../theme';

const MONO = 'Menlo, Consolas, "Liberation Mono", monospace';

const formatTime = (ts: number): string =>
  new Date(ts).toLocaleTimeString([], { hour12: false });

const renderStatus = (e: LogEntry) => {
  if (e.status === 'running') {
    return <Box component="span" sx={{ color: 'primary.main' }}>running…</Box>;
  }
  const ok = e.status === 'ok';
  return (
    <Box component="span" sx={{ color: ok ? 'success.main' : 'error.main' }}>
      {ok ? 'ok' : `err ${e.exitCode ?? 'sig'}`} · {e.durationMs}ms
    </Box>
  );
};

export default function Verbose() {
  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [loaded, setLoaded] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let active = true;
    const unsubscribe = window.otter.onLog((entry) => {
      setEntries((prev) => {
        const idx = prev.findIndex((e) => e.id === entry.id);
        if (idx === -1) return [...prev, entry];
        const next = prev.slice();
        next[idx] = entry;
        return next;
      });
    });
    // The log keeps the newest 300 commands and 50 MB of output; the main
    // process says which old ones it dropped.
    const offDrop = window.otter.onLogDrop((ids) => {
      const gone = new Set(ids);
      setEntries((prev) => prev.filter((entry) => !gone.has(entry.id)));
    });
    window.otter
      .getLog()
      .then((log) => {
        if (!active) return;
        setEntries((prev) => {
          const byId = new Map(log.map((entry) => [entry.id, entry]));
          for (const entry of prev) byId.set(entry.id, entry);
          return Array.from(byId.values()).sort((a, b) => a.id - b.id);
        });
      })
      .catch(() => {})
      .finally(() => {
        if (active) setLoaded(true);
      });
    return () => {
      active = false;
      unsubscribe();
      offDrop();
    };
  }, []);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
    if (nearBottom) el.scrollTop = el.scrollHeight;
  }, [entries]);

  const clear = async () => {
    await window.otter.clearLog();
    setEntries([]);
  };

  return (
    <Box>
      <PageHeader
        title="Verbose"
        subtitle="Every otter command Holt ran, with its output. The newest 300 commands and 50 MB are kept."
        actions={
          <Button
            startIcon={<DeleteSweepOutlinedIcon />}
            disabled={entries.length === 0}
            onClick={() => void clear()}
          >
            Clear
          </Button>
        }
      />

      <Card variant="outlined">
        <CardContent sx={{ p: 0, '&:last-child': { pb: 0 } }}>
          <Box
            ref={scrollRef}
            sx={{
              height: 'calc(100vh - 230px)',
              minHeight: 280,
              overflow: 'auto',
              p: 2,
              fontFamily: MONO,
              fontSize: 13,
              lineHeight: 1.6,
              bgcolor: surfaces.console,
            }}
          >
            {loaded && entries.length === 0 && (
              <Typography variant="body2" sx={{ color: 'text.disabled', fontFamily: MONO }}>
                No otter commands logged yet.
              </Typography>
            )}

            {entries.map((e) => (
              <Box key={e.id} sx={{ mb: 2, whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                <Box sx={{ display: 'flex', gap: 1 }}>
                  <Box component="span" sx={{ color: 'primary.main' }}>$</Box>
                  <Box component="span" sx={{ color: 'text.primary' }}>
                    {[e.command, ...e.args].join(' ')}
                  </Box>
                  <Box component="span" sx={{ color: 'text.disabled' }}>
                    {formatTime(e.ts)}
                  </Box>
                </Box>
                {e.input !== undefined && (
                  <Box component="div" sx={{ color: 'text.disabled' }}>
                    │ {e.input}
                  </Box>
                )}
                {e.stdout && (
                  <Box component="div" sx={{ color: 'text.secondary' }}>
                    {e.stdout.trim()}
                  </Box>
                )}
                {e.stderr && (
                  <Box component="div" sx={{ color: 'error.main' }}>
                    {e.stderr.trim()}
                  </Box>
                )}
                <Box component="div" sx={{ color: 'text.disabled' }}>
                  {renderStatus(e)}
                </Box>
              </Box>
            ))}
          </Box>
        </CardContent>
      </Card>
    </Box>
  );
}