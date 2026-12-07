import { useEffect, useState } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import LinearProgress from '@mui/material/LinearProgress';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import type { InspectInfo } from '../../types';
import { errorMessage } from '../../otterJson';

interface CloneDialogProps {
  info: InspectInfo;
  open: boolean;
  onClose: () => void;
  onCloned: (name: string) => void;
}

const NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/;

export default function CloneDialog({ info, open, onClose, onCloned }: CloneDialogProps) {
  const [target, setTarget] = useState(`${info.name}-clone`);
  const [busy, setBusy] = useState(false);
  const [step, setStep] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const stopped = info.state === 'stopped' || info.state === 'created';

  useEffect(() => (busy ? window.otter.onRunStep(setStep) : undefined), [busy]);

  const clone = async () => {
    setBusy(true);
    setError(null);
    try {
      // create --json streams one {"message": …} line per step.
      await window.otter.runStream('otter', ['create', '--json', '--clone', info.name, target]);
      onCloned(target);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
      setStep(null);
    }
  };

  const valid = NAME.test(target) && target !== info.name;

  return (
    <Dialog open={open} onClose={busy ? undefined : onClose} fullWidth maxWidth="sm">
      <DialogTitle>Clone {info.name}</DialogTitle>
      <DialogContent>
        <DialogContentText sx={{ mb: 2 }}>
          The container is committed to a new image and a fresh container is created from it, with the
          same packages and files. The original is kept.
        </DialogContentText>
        {!stopped && (
          <Alert severity="warning" sx={{ mb: 2 }}>
            Stop {info.name} before cloning it; otter only clones stopped containers.
          </Alert>
        )}
        <TextField
          fullWidth
          label="New container name"
          value={target}
          onChange={(event) => setTarget(event.target.value)}
          error={!valid}
          helperText={valid ? ' ' : 'Use letters, digits, ".", "_" or "-", and a name different from the source.'}
          disabled={busy}
        />
        {busy && (
          <>
            <LinearProgress sx={{ mt: 1 }} />
            <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
              {step ?? 'Cloning…'}
            </Typography>
          </>
        )}
        {error && (
          <Alert severity="error" sx={{ mt: 2, whiteSpace: 'pre-wrap' }}>
            {error}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button variant="contained" onClick={() => void clone()} disabled={busy || !valid || !stopped}>
          Clone
        </Button>
      </DialogActions>
    </Dialog>
  );
}
