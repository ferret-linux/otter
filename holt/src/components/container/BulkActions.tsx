import { useId, useState } from 'react';
import Alert from '@mui/material/Alert';
import Button from '@mui/material/Button';
import CircularProgress from '@mui/material/CircularProgress';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import Menu from '@mui/material/Menu';
import MenuItem from '@mui/material/MenuItem';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import ResultList from '../ResultList';
import { isManager, managerArgs } from '../../boxScope';
import { errorMessage, runAction } from '../../otterJson';
import type { ActionEnvelope, Manager } from '../../types';

const actions = [
  { label: 'Start all', args: ['start', '--all'] },
  { label: 'Stop all', args: ['stop', '--all'] },
  { label: 'Pause all', args: ['pause', '--all'] },
  { label: 'Restart all', args: ['restart', '--all'] },
  { label: 'Upgrade all', args: ['upgrade', '--all'] },
  { label: 'Upgrade running containers', args: ['upgrade', '--running'] },
  { label: 'Lock all', args: ['lock', '--all'] },
  { label: 'Unlock all', args: ['unlock', '--all'] },
  { label: 'Pin all to app menu', args: ['entry', '--all'] },
  { label: 'Unpin all from app menu', args: ['entry', '--all', '--delete'] },
  { label: 'Remove all', args: ['remove', '--all', '--rm-home=false'] },
];

interface BulkActionsProps {
  disabled: boolean;
  managers?: Manager[];
  onRemoved: (name: string, manager?: Manager) => void;
}

export default function BulkActions({ disabled, managers, onRemoved }: BulkActionsProps) {
  const menuId = useId();
  const titleId = useId();
  const descriptionId = useId();
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const [open, setOpen] = useState(false);
  const [action, setAction] = useState<(typeof actions)[number] | null>(null);
  const [manager, setManager] = useState<Manager | ''>('');
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<ActionEnvelope | string | null>(null);
  const removing = action?.args[0] === 'remove';

  const selectAction = (next: (typeof actions)[number]) => {
    setAnchor(null);
    setAction(next);
    setManager('');
    setOutcome(null);
    setOpen(true);
  };

  const run = async () => {
    if (!action || busy || outcome !== null || (managers && !manager)) return;
    setBusy(true);
    const targetManager = manager || undefined;
    try {
      const result = await runAction(managerArgs(targetManager, [...action.args, '--json']));
      setOutcome(result);
      if (removing) {
        for (const row of result.results) {
          if (row.status === 'changed') onRemoved(row.name, targetManager);
        }
      }
    } catch (err) {
      setOutcome(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const scope = managers ? (manager || 'the selected engine') : 'the configured engine';

  return (
    <>
      <Button
        size="small"
        endIcon={<ExpandMoreIcon />}
        aria-haspopup="menu"
        aria-controls={anchor ? menuId : undefined}
        aria-expanded={Boolean(anchor)}
        disabled={disabled}
        sx={{ whiteSpace: 'nowrap' }}
        onClick={(event) => setAnchor(event.currentTarget)}
      >
        Bulk actions
      </Button>
      <Menu
        anchorEl={anchor}
        open={Boolean(anchor)}
        onClose={() => setAnchor(null)}
        slotProps={{ list: { id: menuId, 'aria-label': 'Bulk actions' }, paper: { elevation: 0 } }}
      >
        {actions.map((item) => (
          <MenuItem
            key={item.label}
            divider={item.args[0] === 'entry' && item.args.includes('--delete')}
            sx={item.args[0] === 'remove' ? { color: 'error.main' } : undefined}
            onClick={() => selectAction(item)}
          >
            {item.label}
          </MenuItem>
        ))}
      </Menu>
      <Dialog
        open={open}
        onClose={busy ? undefined : () => setOpen(false)}
        aria-labelledby={titleId}
        aria-describedby={outcome === null ? descriptionId : undefined}
        slotProps={{ paper: { elevation: 0 } }}
        fullWidth
        maxWidth="xs"
      >
        <DialogTitle id={titleId}>{action?.label}{outcome === null ? '?' : ''}</DialogTitle>
        <DialogContent sx={{ overflowWrap: 'anywhere' }}>
          {outcome === null && (
            <>
              <DialogContentText id={descriptionId}>
                Applies to {action?.args.includes('--running') ? 'running containers' : 'all containers'} on {scope},
                including any hidden by search.{removing && ' Custom homes are kept.'}
              </DialogContentText>
              {managers && (
                <TextField
                  select
                  fullWidth
                  size="small"
                  label="Engine"
                  value={manager}
                  disabled={busy}
                  sx={{ mt: 2 }}
                  onChange={(event) => setManager(isManager(event.target.value) ? event.target.value : '')}
                >
                  {managers.map((name) => <MenuItem key={name} value={name}>{name}</MenuItem>)}
                </TextField>
              )}
            </>
          )}
          {busy && (
            <Stack direction="row" spacing={1} role="status" sx={{ mt: 2, alignItems: 'center' }}>
              <CircularProgress size={16} />
              <DialogContentText>Waiting for Otter…</DialogContentText>
            </Stack>
          )}
          {typeof outcome === 'string' && <Alert severity="error">{outcome}</Alert>}
          {outcome && typeof outcome !== 'string' && (
            outcome.results.length || outcome.errors.length
              ? <ResultList envelope={outcome} />
              : <DialogContentText>{outcome.ok ? 'No containers matched.' : 'Otter could not complete this action.'}</DialogContentText>
          )}
        </DialogContent>
        <DialogActions>
          <Button color="inherit" disabled={busy} onClick={() => setOpen(false)}>
            {outcome === null ? 'Cancel' : 'Close'}
          </Button>
          {outcome === null && (
            <Button
              color={removing ? 'error' : 'primary'}
              disabled={busy || Boolean(managers && !manager)}
              onClick={() => void run()}
            >
              {action?.label}
            </Button>
          )}
        </DialogActions>
      </Dialog>
    </>
  );
}
