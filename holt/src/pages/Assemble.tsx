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

export default function Assemble() {
  const { notify } = useNotifications();
  const [file, setFile] = useState('');
  const [boxes, setBoxes] = useState('');
  const [mode, setMode] = useState<Mode>('create');
  const [replace, setReplace] = useState(false);
  const [envelope, setEnvelope] = useState<ActionEnvelope | null>(null);
  const [previewInput, setPreviewInput] = useState<string>();
  const [busy, setBusy] = useState<'plan' | 'apply' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const reset = () => {
    setEnvelope(null);
    setPreviewInput(undefined);
    setError(null);
  };

  const run = async (apply: boolean) => {
    setBusy(apply ? 'apply' : 'plan');
    reset();
    try {
      const source = file.trim();
      const remote = /^https?:\/\//i.test(source);
      const input = remote ? (apply ? previewInput : await window.otter.fetchManifest(source)) : undefined;
      if (remote && input === undefined) throw new Error('Preview the manifest before applying it.');
      const args = ['assemble', mode, '--json', '--rootless-only', '--file', remote ? '-' : source];
      if (!apply) args.push('--no-apply');
      if (mode === 'create' && replace) args.push('--replace');
      const names = [...new Set(boxes.trim().split(/[\s,]+/).filter(Boolean))];
      if (names.length > 0) args.push('--', ...names);
      const result = await runAction(args, input);
      setEnvelope(result);
      const failure = envelopeError(result);
      if (failure) setError(failure);
      else if (apply) notify('success', mode === 'create' ? 'Manifest assembled' : 'Manifest containers removed');
      else setPreviewInput(input);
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
    envelope?.dry_run === true && envelopeError(envelope) === null;

  return (
    <Box sx={{ maxWidth: FORM_WIDTH }}>
      <PageHeader title="Assemble" subtitle="Create or remove the containers declared in a manifest" />
      <Card variant="outlined">
        <CardContent>
          <Stack sx={{ gap: 2 }}>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <TextField
                fullWidth
                size="small"
                label="Manifest path or URL"
                value={file}
                disabled={busy !== null}
                onChange={(event) => { setFile(event.target.value); reset(); }}
              />
              <Button onClick={() => void choose()} disabled={busy !== null}>
                Choose…
              </Button>
            </Stack>
            <TextField
              size="small"
              label="Box names"
              value={boxes}
              disabled={busy !== null}
              onChange={(event) => { setBoxes(event.target.value); reset(); }}
              helperText="Separate names with spaces or commas. Leave blank to select every box."
            />
            <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 2 }}>
              <ToggleButtonGroup
                exclusive
                size="small"
                value={mode}
                disabled={busy !== null}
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
                  control={<Checkbox checked={replace} disabled={busy !== null} onChange={(event) => { setReplace(event.target.checked); reset(); }} />}
                  label="Replace containers that already exist"
                />
              )}
            </Stack>
            <Stack sx={{ flexDirection: 'row', gap: 1 }}>
              <Button onClick={() => void run(false)} disabled={!file.trim() || busy !== null}>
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
