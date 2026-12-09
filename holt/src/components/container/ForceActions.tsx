import { useState } from 'react';
import IconButton from '@mui/material/IconButton';
import Menu from '@mui/material/Menu';
import MenuItem from '@mui/material/MenuItem';
import MoreVertIcon from '@mui/icons-material/MoreVert';
import Tooltip from '@mui/material/Tooltip';

interface ForceActionsProps {
  canStop: boolean;
  canRestart: boolean;
  busy: boolean;
  onForce: (action: 'stop' | 'restart') => void;
}

export default function ForceActions({ canStop, canRestart, busy, onForce }: ForceActionsProps) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const available = canStop || canRestart;

  return (
    <>
      <Tooltip title="Force actions">
        <span>
          <IconButton
            aria-label="Force actions"
            aria-haspopup="menu"
            aria-expanded={Boolean(anchor)}
            disabled={!available || busy}
            onClick={(event) => setAnchor(event.currentTarget)}
          >
            <MoreVertIcon />
          </IconButton>
        </span>
      </Tooltip>
      <Menu anchorEl={anchor} open={Boolean(anchor)} onClose={() => setAnchor(null)}>
        <MenuItem disabled={!canStop} onClick={() => { setAnchor(null); onForce('stop'); }}>
          Force stop
        </MenuItem>
        <MenuItem disabled={!canRestart} onClick={() => { setAnchor(null); onForce('restart'); }}>
          Force restart
        </MenuItem>
      </Menu>
    </>
  );
}
