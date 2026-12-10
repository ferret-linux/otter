import { useCallback, useState } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Checkbox from '@mui/material/Checkbox';
import Chip from '@mui/material/Chip';
import FormControlLabel from '@mui/material/FormControlLabel';
import LinearProgress from '@mui/material/LinearProgress';
import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemText from '@mui/material/ListItemText';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import PageHeader from '../components/PageHeader';
import { useNotifications } from '../notifications';
import { errorMessage, runJson } from '../otterJson';
import useOtterEvents from '../useOtterEvents';
import { FORM_WIDTH } from '../theme';

/** `otter cleanup --json` */
interface CleanupReport {
  items: { category: string; scope: string; path?: string; reason: string; action: string }[];
  problems: { severity: string; category: string; scope: string; path?: string; message: string; hard: boolean }[];
  scopes: { manager: string; root: boolean; state: string }[];
  removed: number;
}

export default function Cleanup() {
  const { notify } = useNotifications();
  const [images, setImages] = useState(false);
  const [allManagers, setAllManagers] = useState(false);
  const [scanPaths, setScanPaths] = useState('');
  // The last scan: what a clean up would remove.
  const [report, setReport] = useState<CleanupReport | null>(null);
  // What the last clean up did, and what it couldn't remove.
  const [applied, setApplied] = useState<CleanupReport | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const forget = useCallback(() => {
    setReport(null);
    setApplied(null);
  }, []);

  // The page stays mounted, so a change made elsewhere makes the scan stale.
  useOtterEvents(forget);

  const run = async (apply: boolean) => {
    setBusy(true);
    setError(null);
    forget();
    const args = ['cleanup', '--json'];
    if (images) args.push('--images');
    if (allManagers) args.push('--all-managers');
    for (const path of scanPaths.split('\n').map((line) => line.trim()).filter(Boolean)) {
      args.push('--scan-path', path);
    }
    try {
      if (apply) {
        const result = await runJson<CleanupReport>(args);
        setApplied(result);
        notify('success', `Cleanup removed ${result.removed} item${result.removed === 1 ? '' : 's'}`);
      }
      setReport(await runJson<CleanupReport>([...args, '--no-apply']));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  // A fresh scan repeats the clean up's own warnings; show each once.
  const problems = [...(applied?.problems.filter((problem) => problem.hard) ?? []), ...(report?.problems ?? [])]
    .filter((problem, index, all) =>
      all.findIndex((other) => other.message === problem.message && other.path === problem.path) === index);

  return (
    <Box sx={{ maxWidth: FORM_WIDTH }}>
      <PageHeader title="Cleanup" subtitle="Remove leftovers otter no longer needs: stale exports, icons and images" />
      <Card variant="outlined">
        <CardContent>
          <Stack sx={{ gap: 2 }}>
            <FormControlLabel
              control={<Checkbox checked={images} disabled={busy} onChange={(event) => { setImages(event.target.checked); forget(); }} />}
              label="Also delete otter images no container uses"
            />
            <FormControlLabel
              control={<Checkbox checked={allManagers} disabled={busy} onChange={(event) => { setAllManagers(event.target.checked); forget(); }} />}
              label="Scan all installed container managers"
            />
            <TextField
              label="Additional export paths"
              helperText="Enter one directory per line."
              multiline
              minRows={2}
              disabled={busy}
              value={scanPaths}
              onChange={(event) => { setScanPaths(event.target.value); forget(); }}
            />
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <Button onClick={() => void run(false)} disabled={busy}>
                Scan
              </Button>
              <Button
                variant="contained"
                color="error"
                onClick={() => void run(true)}
                disabled={busy || !report || report.items.length === 0}
              >
                Clean up {report && report.items.length > 0 ? `${report.items.length} item${report.items.length === 1 ? '' : 's'}` : ''}
              </Button>
            </Stack>
            {busy && <LinearProgress />}
            {error && (
              <Alert severity="error" sx={{ whiteSpace: 'pre-wrap' }}>
                {error}
              </Alert>
            )}
            {applied && (
              <Alert severity="success">
                Removed {applied.removed} item{applied.removed === 1 ? '' : 's'}.
              </Alert>
            )}
            {problems.map((problem, index) => (
              <Alert key={`problem-${index}`} severity={problem.hard ? 'error' : 'warning'}>
                {problem.message}
                {problem.path ? ` (${problem.path})` : ''}
              </Alert>
            ))}
            {report && report.items.length === 0 && <Alert severity="info">Nothing to clean up.</Alert>}
            {report && report.items.length > 0 && (
              <Box>
                <Typography variant="subtitle2">Will remove</Typography>
                <List dense>
                  {report.items.map((item, index) => (
                    <ListItem key={`${item.path ?? item.category}-${index}`}>
                      <Chip size="small" label={item.category} sx={{ mr: 1.5 }} />
                      <ListItemText primary={item.path || item.category} secondary={item.reason} />
                    </ListItem>
                  ))}
                </List>
              </Box>
            )}
          </Stack>
        </CardContent>
      </Card>
    </Box>
  );
}
