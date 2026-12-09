import { useState } from 'react';
import Alert from '@mui/material/Alert';
import Box from '@mui/material/Box';
import Button from '@mui/material/Button';
import Chip from '@mui/material/Chip';
import List from '@mui/material/List';
import ListItem from '@mui/material/ListItem';
import ListItemIcon from '@mui/material/ListItemIcon';
import ListItemText from '@mui/material/ListItemText';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import CheckCircleOutlineIcon from '@mui/icons-material/CheckCircleOutlined';
import ErrorOutlineIcon from '@mui/icons-material/ErrorOutlined';
import WarningAmberIcon from '@mui/icons-material/WarningAmber';
import HealthAndSafetyOutlinedIcon from '@mui/icons-material/HealthAndSafetyOutlined';
import type { DoctorReport, Manager } from '../../types';
import { errorMessage, runJson } from '../../otterJson';
import { managerArgs } from '../../boxScope';

interface HealthTabProps {
  name: string;
  manager?: Manager;
}

const icons = {
  ok: <CheckCircleOutlineIcon color="success" />,
  warn: <WarningAmberIcon color="warning" />,
  fail: <ErrorOutlineIcon color="error" />,
};

export default function HealthTab({ name, manager }: HealthTabProps) {
  const [report, setReport] = useState<DoctorReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [running, setRunning] = useState(false);

  const run = async () => {
    setRunning(true);
    setError(null);
    try {
      // doctor runs inside the container; a failing check exits non-zero
      // but still prints the full report.
      setReport(await runJson<DoctorReport>(managerArgs(manager, ['enter', name, '--', 'otter', 'doctor', '--json'])));
    } catch (err) {
      setReport(null);
      setError(errorMessage(err));
    } finally {
      setRunning(false);
    }
  };

  const failed = report?.checks.filter((check) => check.status === 'fail').length ?? 0;

  return (
    <Box>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 2, mb: 2 }}>
        <Button
          variant="contained"
          startIcon={<HealthAndSafetyOutlinedIcon />}
          onClick={() => void run()}
          disabled={running}
        >
          {running ? 'Checking…' : report ? 'Run checks again' : 'Run checks'}
        </Button>
        <Typography color="text.secondary" variant="body2">
          Runs <code>otter doctor</code> inside {name}; a stopped container is started first.
        </Typography>
      </Stack>
      {error && <Alert severity="error">{error}</Alert>}
      {report && (
        <>
          <Alert severity={report.ok ? 'success' : 'error'} sx={{ mb: 1 }}>
            {report.ok ? 'All checks passed.' : `${failed} check${failed === 1 ? '' : 's'} failed.`}
          </Alert>
          <List dense>
            {report.checks.map((check) => (
              <ListItem key={check.id}>
                <ListItemIcon>{icons[check.status]}</ListItemIcon>
                <ListItemText primary={check.id} secondary={check.message} />
                {check.informational && <Chip size="small" label="info" />}
              </ListItem>
            ))}
          </List>
        </>
      )}
    </Box>
  );
}
