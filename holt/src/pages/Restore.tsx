import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Checkbox from '@mui/material/Checkbox';
import FormControlLabel from '@mui/material/FormControlLabel';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import PageHeader from '../components/PageHeader';
import ResultList from '../components/ResultList';
import { ARCHIVE_FILTERS } from '../components/container/BackupDialog';
import type { ActionEnvelope } from '../types';
import { useNotifications } from '../notifications';
import { envelopeError, errorMessage, runAction, runJson } from '../otterJson';
import { FORM_WIDTH } from '../theme';

interface ArchiveMetadata {
  format: string;
  archive_version: number;
  created_at: string;
  container: string;
  image: string;
  manager: string;
  rootful: boolean;
  locked: boolean;
  custom_home: string;
  home_included: boolean;
  app_exports: number;
  binary_exports: number;
  archive_bytes: number;
  restore_staging_bytes: number;
}

export default function Restore() {
  const navigate = useNavigate();
  const { notify } = useNotifications();
  const [archive, setArchive] = useState('');
  const [name, setName] = useState('');
  const [replace, setReplace] = useState(false);
  const [replaceHome, setReplaceHome] = useState(false);
  const [plan, setPlan] = useState<ActionEnvelope | null>(null);
  const [metadata, setMetadata] = useState<ArchiveMetadata | null>(null);
  const [busy, setBusy] = useState<'inspect' | 'plan' | 'apply' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const args = (apply: boolean): string[] => {
    const list = ['restore', '--json'];
    if (!apply) list.push('--no-apply');
    if (name.trim()) list.push('--name', name.trim());
    if (replace) list.push('--replace');
    if (replaceHome) list.push('--replace-home');
    list.push(archive);
    return list;
  };

  const run = async (apply: boolean) => {
    setBusy(apply ? 'apply' : 'plan');
    setError(null);
    try {
      const envelope = await runAction(args(apply));
      const failure = envelopeError(envelope);
      if (!apply) {
        setPlan(envelope);
        if (failure) setError(failure);
        return;
      }
      if (failure) {
        setPlan(envelope);
        setError(failure);
        return;
      }
      const restored = envelope.results[0]?.name || name.trim();
      notify('success', `Restored ${restored}`);
      // The page stays alive; start fresh so the next visit doesn't offer to
      // restore the same archive again.
      setArchive('');
      setMetadata(null);
      setName('');
      setReplace(false);
      setReplaceHome(false);
      setPlan(null);
      navigate(restored ? `/container/${encodeURIComponent(restored)}` : '/');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const choose = async () => {
    const path = await window.otter.pickFile({ title: 'Choose a backup archive', filters: ARCHIVE_FILTERS });
    if (path) {
      setArchive(path);
      setMetadata(null);
      setPlan(null);
      setError(null);
    }
  };

  const inspect = async () => {
    setBusy('inspect');
    setError(null);
    setMetadata(null);
    try {
      setMetadata(await runJson<ArchiveMetadata>(['restore', '--inspect', '--json', archive]));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const planOk = plan !== null && envelopeError(plan) === null;
  const metadataRows = metadata && [
    ['Container', metadata.container],
    ['Image', metadata.image],
    ['Manager', `${metadata.manager} (${metadata.rootful ? 'rootful' : 'rootless'})`],
    ['Created', new Date(metadata.created_at).toLocaleString()],
    ['Format', `${metadata.format}, version ${metadata.archive_version}`],
    ['Locked', metadata.locked ? 'Yes' : 'No'],
    ['Custom home', metadata.custom_home || 'None'],
    ['Home files included', metadata.home_included ? 'Yes' : 'No'],
    ['Exports', `${metadata.app_exports} apps, ${metadata.binary_exports} binaries`],
    ['Archive size', `${metadata.archive_bytes.toLocaleString()} bytes`],
    ['Restore staging size', `${metadata.restore_staging_bytes.toLocaleString()} bytes`],
  ];

  return (
    <Box sx={{ maxWidth: FORM_WIDTH }}>
      <PageHeader title="Restore" subtitle="Bring a container back from an otter backup archive" />
      <Card variant="outlined">
        <CardContent>
          <Stack sx={{ gap: 2 }}>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <TextField fullWidth size="small" label="Archive" value={archive} slotProps={{ input: { readOnly: true } }} />
              <Button onClick={() => void choose()} disabled={busy !== null}>
                Choose…
              </Button>
            </Stack>
            <TextField
              size="small"
              label="Restore as (optional)"
              helperText="Leave empty to use the name stored in the archive."
              value={name}
              onChange={(event) => {
                setName(event.target.value);
                setPlan(null);
              }}
            />
            <Box>
              <FormControlLabel
                control={<Checkbox checked={replace} onChange={(event) => { setReplace(event.target.checked); setPlan(null); }} />}
                label="Replace an existing container with the same name"
              />
              <FormControlLabel
                control={<Checkbox checked={replaceHome} onChange={(event) => { setReplaceHome(event.target.checked); setPlan(null); }} />}
                label="Replace a non-empty custom home"
              />
            </Box>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <Button onClick={() => void inspect()} disabled={!archive || busy !== null}>
                Inspect archive
              </Button>
              <Button onClick={() => void run(false)} disabled={!archive || busy !== null}>
                Preview
              </Button>
              <Button variant="contained" onClick={() => void run(true)} disabled={!planOk || busy !== null}>
                Restore
              </Button>
            </Stack>
            {busy && <LinearProgress />}
            {error && (
              <Alert severity="error" sx={{ whiteSpace: 'pre-wrap' }}>
                {error}
              </Alert>
            )}
            {metadataRows && (
              <Box component="dl" sx={{ display: 'grid', gridTemplateColumns: 'auto minmax(0, 1fr)', gap: 1, m: 0 }}>
                {metadataRows.map(([label, value]) => (
                  <Box key={label} sx={{ display: 'contents' }}>
                    <Typography component="dt" variant="body2" color="text.secondary">{label}</Typography>
                    <Typography component="dd" variant="body2" sx={{ m: 0, overflowWrap: 'anywhere' }}>{value}</Typography>
                  </Box>
                ))}
              </Box>
            )}
            {plan && (
              <Box>
                <Typography variant="subtitle2">{plan.dry_run ? 'Plan' : 'Result'}</Typography>
                <ResultList envelope={plan} />
              </Box>
            )}
          </Stack>
        </CardContent>
      </Card>
    </Box>
  );
}
