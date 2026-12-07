import { useState } from 'react';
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
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Typography from '@mui/material/Typography';
import PageHeader from '../components/PageHeader';
import ResultList from '../components/ResultList';
import type { ActionEnvelope } from '../types';
import { useNotifications } from '../notifications';
import { envelopeError, errorMessage, runAction } from '../otterJson';
import { FORM_WIDTH } from '../theme';

type Mode = 'create' | 'remove';

// Holt manages rootless containers only. assemble has no --root flag (each
// entry's settings.rootful decides), so rootful boxes are caught in the plan.
const rootfulBoxes = (envelope: ActionEnvelope): string[] =>
  envelope.results.filter((result) => result.rootful).map((result) => result.name);

const rootfulMessage = (names: string[]): string =>
  `Holt only manages rootless containers, but this manifest makes ${names.join(', ')} rootful ` +
  '(settings.rootful). Use the otter CLI for rootful boxes.';

export default function Assemble() {
  const { notify } = useNotifications();
  const [file, setFile] = useState('');
  const [mode, setMode] = useState<Mode>('create');
  const [replace, setReplace] = useState(false);
  const [envelope, setEnvelope] = useState<ActionEnvelope | null>(null);
  const [busy, setBusy] = useState<'plan' | 'apply' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const reset = () => {
    setEnvelope(null);
    setError(null);
  };

  const run = async (apply: boolean) => {
    setBusy(apply ? 'apply' : 'plan');
    setError(null);
    const args = ['assemble', mode, '--json', '--file', file];
    if (!apply) args.push('--no-apply');
    if (mode === 'create' && replace) args.push('--replace');
    try {
      const result = await runAction(args);
      setEnvelope(result);
      const failure = envelopeError(result);
      const rootful = rootfulBoxes(result);
      if (failure) setError(failure);
      else if (rootful.length > 0) setError(rootfulMessage(rootful));
      else if (apply) notify('success', mode === 'create' ? 'Manifest assembled' : 'Manifest containers removed');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const choose = async () => {
    const path = await window.otter.pickFile({
      title: 'Choose a manifest',
      filters: [{ name: 'Otter manifest', extensions: ['toml', 'ini'] }],
    });
    if (path) {
      setFile(path);
      reset();
    }
  };

  const planned =
    envelope?.dry_run === true && envelopeError(envelope) === null && rootfulBoxes(envelope).length === 0;

  return (
    <Box sx={{ maxWidth: FORM_WIDTH }}>
      <PageHeader title="Assemble" subtitle="Create or remove the containers declared in a manifest" />
      <Card variant="outlined">
        <CardContent>
          <Stack sx={{ gap: 2 }}>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <TextField fullWidth size="small" label="Manifest" value={file} slotProps={{ input: { readOnly: true } }} />
              <Button variant="outlined" onClick={() => void choose()} disabled={busy !== null}>
                Choose…
              </Button>
            </Stack>
            <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 2 }}>
              <ToggleButtonGroup
                exclusive
                size="small"
                value={mode}
                onChange={(_event, value: Mode | null) => {
                  if (value) {
                    setMode(value);
                    reset();
                  }
                }}
              >
                <ToggleButton value="create">Create</ToggleButton>
                <ToggleButton value="remove">Remove</ToggleButton>
              </ToggleButtonGroup>
              {mode === 'create' && (
                <FormControlLabel
                  control={<Checkbox checked={replace} onChange={(event) => { setReplace(event.target.checked); reset(); }} />}
                  label="Replace containers that already exist"
                />
              )}
            </Stack>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <Button variant="outlined" onClick={() => void run(false)} disabled={!file || busy !== null}>
                Preview
              </Button>
              <Button
                variant="contained"
                color={mode === 'remove' ? 'error' : 'primary'}
                onClick={() => void run(true)}
                disabled={!planned || busy !== null}
              >
                {mode === 'create' ? 'Create containers' : 'Remove containers'}
              </Button>
            </Stack>
            {busy && <LinearProgress />}
            {error && (
              <Alert severity="error" sx={{ whiteSpace: 'pre-wrap' }}>
                {error}
              </Alert>
            )}
            {envelope && (
              <Box>
                <Typography variant="subtitle2">{envelope.dry_run ? 'Plan' : 'Result'}</Typography>
                <ResultList envelope={envelope} />
              </Box>
            )}
          </Stack>
        </CardContent>
      </Card>
    </Box>
  );
}
