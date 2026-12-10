import { useState } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Checkbox from '@mui/material/Checkbox';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import FormControlLabel from '@mui/material/FormControlLabel';
import LinearProgress from '@mui/material/LinearProgress';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import type { InspectInfo, Manager } from '../../types';
import { envelopeError, errorMessage, runAction } from '../../otterJson';
import { managerArgs } from '../../boxScope';

interface BackupDialogProps {
  info: InspectInfo;
  manager?: Manager;
  open: boolean;
  onClose: () => void;
  onDone: (path: string) => void;
}

export const ARCHIVE_FILTERS = [{ name: 'Otter backup', extensions: ['ocb', 'ocx', 'ocl'] }];

export default function BackupDialog({ info, manager, open, onClose, onDone }: BackupDialogProps) {
  const [output, setOutput] = useState('');
  const [noHome, setNoHome] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const stopped = info.state === 'stopped' || info.state === 'created';

  const choose = async () => {
    const path = await window.otter.pickFile({
      title: `Back up ${info.name}`,
      save: true,
      defaultPath: `${info.name}.ocb`,
      filters: ARCHIVE_FILTERS,
    });
    if (path) setOutput(path);
  };

  const backup = async () => {
    setBusy(true);
    setError(null);
    const args = ['backup', '--json', '--output', output];
    if (noHome && info.custom_home) args.push('--no-home');
    args.push(info.name);
    try {
      const failure = envelopeError(await runAction(managerArgs(manager, args)));
      if (failure) setError(failure);
      else onDone(output);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onClose={busy ? undefined : onClose} fullWidth maxWidth="sm">
      <DialogTitle>Back up {info.name}</DialogTitle>
      <DialogContent>
        <DialogContentText sx={{ mb: 2 }}>
          Writes a portable archive of the container that <code>otter restore</code> can bring back on
          any machine. The format follows the file extension: .ocb, .ocx or .ocl.
        </DialogContentText>
        {!stopped && (
          <Alert severity="warning" sx={{ mb: 2 }}>
            Stop {info.name} first; otter refuses to back up a running container.
          </Alert>
        )}
        <Stack sx={{ flexDirection: 'row', gap: 1 }}>
          <TextField fullWidth size="small" label="Archive" value={output} slotProps={{ input: { readOnly: true } }} />
          <Button onClick={() => void choose()} disabled={busy}>
            Choose…
          </Button>
        </Stack>
        {info.custom_home && (
          <FormControlLabel
            sx={{ mt: 1 }}
            control={<Checkbox checked={noHome} onChange={(event) => setNoHome(event.target.checked)} />}
            label="Leave out the custom home"
          />
        )}
        {busy && <LinearProgress sx={{ mt: 2 }} />}
        {error && (
          <Alert severity="error" sx={{ mt: 2, whiteSpace: 'pre-wrap' }}>
            {error}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button color="inherit" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button variant="contained" onClick={() => void backup()} disabled={busy || !output || !stopped}>
          Back up
        </Button>
      </DialogActions>
    </Dialog>
  );
}
