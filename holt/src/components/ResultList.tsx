import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import CheckCircleOutlinedIcon from '@mui/icons-material/CheckCircleOutlined';
import ErrorOutlinedIcon from '@mui/icons-material/ErrorOutlined';
import PendingOutlinedIcon from '@mui/icons-material/PendingOutlined';
import RemoveCircleOutlineOutlinedIcon from '@mui/icons-material/RemoveCircleOutlineOutlined';
import type { ActionEnvelope } from '../types';

const statusIcon = (status: string) => {
  switch (status) {
    case 'changed':
      return <CheckCircleOutlinedIcon color="success" />;
    case 'would_change':
      return <PendingOutlinedIcon color="info" />;
    case 'failed':
      return <ErrorOutlinedIcon color="error" />;
    default:
      return <RemoveCircleOutlineOutlinedIcon color="disabled" />;
  }
};

const statusText: Record<string, string> = {
  changed: 'done',
  would_change: 'will change',
  unchanged: 'unchanged',
  skipped: 'skipped',
  failed: 'failed',
};

/** Rows and scope errors of an otter action envelope. */
export default function ResultList({ envelope }: { envelope: ActionEnvelope }) {
  return (
    <List dense>
      {envelope.results.map((result, index) => (
        <ListItem key={`${result.name}-${index}`}>
          <ListItemIcon>{statusIcon(result.status)}</ListItemIcon>
          <ListItemText
            primary={`${result.name} — ${statusText[result.status] ?? result.status}`}
            secondary={[result.action, result.detail].filter(Boolean).join(': ')}
          />
        </ListItem>
      ))}
      {envelope.errors.map((error, index) => (
        <ListItem key={`error-${index}`}>
          <ListItemIcon>{statusIcon('failed')}</ListItemIcon>
          <ListItemText primary={error.status_code} secondary={error.detail} />
        </ListItem>
      ))}
    </List>
  );
}
