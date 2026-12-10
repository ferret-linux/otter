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
import type { ActionEnvelope, InspectInfo, Manager } from '../../types';
import { envelopeError, errorMessage, runAction } from '../../otterJson';
import ResultList from '../ResultList';
import { managerArgs } from '../../boxScope';

interface RemoveDialogProps {
  info: InspectInfo;
  manager?: Manager;
  open: boolean;
  onClose: () => void;
  onRemoved: () => void;
}

export default function RemoveDialog({ info, manager, open, onClose, onRemoved }: RemoveDialogProps) {
  const [force, setForce] = useState(
    info.state === 'running' || info.state === 'paused' || info.state === 'starting',
  );
  const [prune, setPrune] = useState(true);
  const [removeHome, setRemoveHome] = useState(false);
  const [busy, setBusy] = useState<'preview' | 'remove' | null>(null);
  const [preview, setPreview] = useState<ActionEnvelope | null>(null);
  const [error, setError] = useState<string | null>(null);

  const resetPreview = () => {
    setPreview(null);
    setError(null);
  };

  const run = async (apply: boolean) => {
    setBusy(apply ? 'remove' : 'preview');
    setPreview(null);
    setError(null);
    const args = ['remove', '--json'];
    if (!apply) args.push('--no-apply');
    if (force) args.push('--force');
    if (prune) args.push('--prune');
    args.push(`--rm-home=${removeHome && Boolean(info.custom_home)}`);
    if (info.locked) args.push('--bypass-lock');
    args.push(info.name);
    try {
      const result = await runAction(managerArgs(manager, args));
      if (!apply) setPreview(result);
      const failure = envelopeError(result);
      if (failure) {
        setError(failure);
        return;
      }
      if (!apply) return;
      // Shells into a removed container are dead weight; close them.
      await window.otter.term.killFor(info.name, manager);
      onRemoved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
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
            control={<Checkbox checked={force} disabled={busy !== null} onChange={(event) => { setForce(event.target.checked); resetPreview(); }} />}
            label="Force (stop it first if it is running)"
          />
          <FormControlLabel
            control={<Checkbox checked={prune} disabled={busy !== null} onChange={(event) => { setPrune(event.target.checked); resetPreview(); }} />}
            label="Also clean up export leftovers"
          />
          {info.custom_home && (
            <FormControlLabel
              control={<Checkbox checked={removeHome} disabled={busy !== null} onChange={(event) => { setRemoveHome(event.target.checked); resetPreview(); }} />}
              label={`Also delete the custom home (${info.home})`}
            />
          )}
        </FormGroup>
        {preview && <ResultList envelope={preview} />}
        {error && (
          <DialogContentText color="error" sx={{ mt: 1, whiteSpace: 'pre-wrap' }}>
            {error}
          </DialogContentText>
        )}
      </DialogContent>
      <DialogActions>
        <Button color="inherit" onClick={onClose} disabled={busy !== null}>
          Cancel
        </Button>
        <Button onClick={() => void run(false)} disabled={busy !== null}>
          {busy === 'preview' ? 'Previewing…' : 'Preview'}
        </Button>
        <Button color="error" variant="contained" onClick={() => void run(true)} disabled={busy !== null}>
          {busy === 'remove' ? 'Removing…' : 'Remove'}
        </Button>
      </DialogActions>
    </Dialog>
  );
}
