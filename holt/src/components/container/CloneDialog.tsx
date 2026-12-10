import { useEffect, useId, useState } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import Checkbox from '@mui/material/Checkbox';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import FormControlLabel from '@mui/material/FormControlLabel';
import FormGroup from '@mui/material/FormGroup';
import FormLabel from '@mui/material/FormLabel';
import LinearProgress from '@mui/material/LinearProgress';
import Radio from '@mui/material/Radio';
import RadioGroup from '@mui/material/RadioGroup';
import TextField from '@mui/material/TextField';
import Typography from '@mui/material/Typography';
import type { InspectInfo, Manager } from '../../types';
import { errorMessage } from '../../otterJson';
import { managerArgs } from '../../boxScope';

interface CloneDialogProps {
  info: InspectInfo;
  manager?: Manager;
  open: boolean;
  onClose: () => void;
  onCloned: (name: string) => void;
}

type CloneFrom = 'box' | 'image';
type HomeChoice = 'new' | 'reuse' | 'shared' | 'path';

const NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/;

// cloneArgs builds the otter clone command line for the dialog's choices.
function cloneArgs(
  source: string,
  target: string,
  from: CloneFrom,
  home: HomeChoice,
  homePath: string,
  duplicate: boolean,
  includeExports: boolean,
  stop: boolean,
): string[] {
  const args = ['clone', '--json', '--as', target, '--from', from];
  if (home === 'reuse') args.push('--reuse-home');
  if (home === 'shared') args.push('--shared-home');
  if (home === 'path') args.push('--home', homePath);
  if (duplicate) args.push('--duplicate-home');
  if (includeExports) args.push('--include-exports');
  if (stop) args.push('--stop');
  args.push(source);
  return args;
}

export default function CloneDialog({ info, manager, open, onClose, onCloned }: CloneDialogProps) {
  const fromLabel = useId();
  const homeLabel = useId();
  const [target, setTarget] = useState(`${info.name}-clone`);
  const [from, setFrom] = useState<CloneFrom>('box');
  const [home, setHome] = useState<HomeChoice>(info.custom_home ? 'new' : 'shared');
  const [homePath, setHomePath] = useState('');
  const [duplicate, setDuplicate] = useState(false);
  const [includeExports, setIncludeExports] = useState(false);
  const [stop, setStop] = useState(false);
  const [busy, setBusy] = useState(false);
  const [step, setStep] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const running = info.state !== 'stopped' && info.state !== 'created';
  const needsStop = from === 'box' && running;
  // Only a custom home can be copied; your real home never is.
  const canDuplicate = info.custom_home && (home === 'new' || home === 'path');

  useEffect(() => (busy ? window.otter.onRunStep(setStep) : undefined), [busy]);

  const clone = async () => {
    setBusy(true);
    setError(null);
    try {
      // clone --json streams one {"message": …} line per step, then one
      // line describing the clone.
      await window.otter.runStream(
        'otter',
        managerArgs(manager, cloneArgs(
          info.name, target, from, home, homePath.trim(), duplicate && canDuplicate, includeExports, needsStop && stop,
        )),
      );
      onCloned(target);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
      setStep(null);
    }
  };

  const validName = NAME.test(target) && target !== info.name;
  const validHome = home !== 'path' || homePath.trim().startsWith('/');
  const ready = validName && validHome && (!needsStop || stop);

  return (
    <Dialog open={open} onClose={busy ? undefined : onClose} fullWidth maxWidth="sm">
      <DialogTitle>Clone {info.name}</DialogTitle>
      <DialogContent>
        <DialogContentText sx={{ mb: 2 }}>
          The clone inherits the volumes, resource limits, and isolation settings from {info.name}.
        </DialogContentText>
        <TextField
          fullWidth
          label="New container name"
          value={target}
          onChange={(event) => setTarget(event.target.value)}
          error={!validName}
          helperText={validName ? ' ' : 'Use letters, digits, ".", "_" or "-", and a name different from the source.'}
          disabled={busy}
        />
        <FormLabel id={fromLabel} sx={{ mt: 1, display: 'block' }}>Start from</FormLabel>
        <RadioGroup aria-labelledby={fromLabel} value={from} onChange={(event) => setFrom(event.target.value as CloneFrom)}>
          <FormControlLabel
            value="box"
            control={<Radio />}
            label="A copy of the container as it is now"
            disabled={busy}
          />
          <FormControlLabel
            value="image"
            control={<Radio />}
            label="A fresh container from its image (first-time setup runs again)"
            disabled={busy}
          />
        </RadioGroup>
        {needsStop && (
          <FormGroup>
            <FormControlLabel
              control={<Checkbox checked={stop} onChange={(event) => setStop(event.target.checked)} />}
              label={`Stop ${info.name} while copying, and start it again after`}
              disabled={busy}
            />
          </FormGroup>
        )}
        {needsStop && !stop && (
          <Alert severity="warning" sx={{ mb: 1 }}>
            {info.name} is running. A copy needs it stopped while it is copied.
          </Alert>
        )}
        <FormLabel id={homeLabel} sx={{ mt: 1, display: 'block' }}>Home</FormLabel>
        <RadioGroup aria-labelledby={homeLabel} value={home} onChange={(event) => setHome(event.target.value as HomeChoice)}>
          {info.custom_home && (
            <FormControlLabel value="new" control={<Radio />} label="A new folder next to its home" disabled={busy} />
          )}
          {info.custom_home && (
            <FormControlLabel
              value="reuse"
              control={<Radio />}
              label={`Share its home (${info.home})`}
              disabled={busy}
            />
          )}
          <FormControlLabel value="shared" control={<Radio />} label="Your real home" disabled={busy} />
          <FormControlLabel value="path" control={<Radio />} label="This folder:" disabled={busy} />
        </RadioGroup>
        {home === 'path' && (
          <TextField
            fullWidth
            size="small"
            label="Home folder"
            value={homePath}
            onChange={(event) => setHomePath(event.target.value)}
            error={!validHome}
            helperText={validHome ? ' ' : 'Use an absolute path.'}
            disabled={busy}
          />
        )}
        <FormGroup>
          {canDuplicate && (
            <FormControlLabel
              control={<Checkbox checked={duplicate} onChange={(event) => setDuplicate(event.target.checked)} />}
              label="Copy its home into the new folder"
              disabled={busy}
            />
          )}
          <FormControlLabel
            control={
              <Checkbox checked={includeExports} onChange={(event) => setIncludeExports(event.target.checked)} />
            }
            label="Export its apps and binaries again"
            disabled={busy}
          />
        </FormGroup>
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
        <Button color="inherit" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button variant="contained" onClick={() => void clone()} disabled={busy || !ready}>
          Clone
        </Button>
      </DialogActions>
    </Dialog>
  );
}
