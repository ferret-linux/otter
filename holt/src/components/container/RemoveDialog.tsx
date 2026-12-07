import { useState } from 'react';
import Button from '@mui/material/Button';
import Checkbox from '@mui/material/Checkbox';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import FormControlLabel from '@mui/material/FormControlLabel';
import FormGroup from '@mui/material/FormGroup';
import type { InspectInfo } from '../../types';
import { envelopeError, errorMessage, runAction } from '../../otterJson';

interface RemoveDialogProps {
  info: InspectInfo;
  open: boolean;
  onClose: () => void;
  onRemoved: () => void;
}

export default function RemoveDialog({ info, open, onClose, onRemoved }: RemoveDialogProps) {
  const [force, setForce] = useState(
    info.state === 'running' || info.state === 'paused' || info.state === 'starting',
  );
  const [prune, setPrune] = useState(true);
  const [removeHome, setRemoveHome] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const remove = async () => {
    setBusy(true);
    setError(null);
    const args = ['remove', '--json'];
    if (force) args.push('--force');
    if (prune) args.push('--prune');
    if (removeHome && info.custom_home) args.push('--rm-home');
    if (info.locked) args.push('--bypass-lock');
    args.push(info.name);
    try {
      const failure = envelopeError(await runAction(args));
      if (failure) {
        setError(failure);
        return;
      }
      // Shells into a removed container are dead weight; close them.
      await window.otter.term.killFor(info.name);
      onRemoved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onClose={busy ? undefined : onClose}>
      <DialogTitle>Remove {info.name}?</DialogTitle>
      <DialogContent>
        <DialogContentText sx={{ mb: 1 }}>
          This deletes the container, everything installed in it, its desktop entry, and the apps and
          binaries it exported. The image is kept.
          {info.locked && ' The container is locked; removing it overrides the lock.'}
        </DialogContentText>
        <FormGroup>
          <FormControlLabel
            control={<Checkbox checked={force} onChange={(event) => setForce(event.target.checked)} />}
            label="Force (stop it first if it is running)"
          />
          <FormControlLabel
            control={<Checkbox checked={prune} onChange={(event) => setPrune(event.target.checked)} />}
            label="Also clean up export leftovers"
          />
          {info.custom_home && (
            <FormControlLabel
              control={<Checkbox checked={removeHome} onChange={(event) => setRemoveHome(event.target.checked)} />}
              label={`Also delete the custom home (${info.home})`}
            />
          )}
        </FormGroup>
        {error && (
          <DialogContentText color="error" sx={{ mt: 1, whiteSpace: 'pre-wrap' }}>
            {error}
          </DialogContentText>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button color="error" variant="contained" onClick={() => void remove()} disabled={busy}>
          {busy ? 'Removing…' : 'Remove'}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
