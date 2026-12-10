import type { ReactNode } from 'react';
import Box from '@mui/material/Box';
import Stack from '@mui/material/Stack';
import Typography from '@mui/material/Typography';
import Tooltip from '@mui/material/Tooltip';
import IconButton from '@mui/material/IconButton';
import CircularProgress from '@mui/material/CircularProgress';
import RefreshIcon from '@mui/icons-material/Refresh';

interface PageHeaderProps {
  title: string;
  subtitle: string;
  loading?: boolean;
  onRefresh?: () => void;
  wrap?: boolean;
  /** Page-level actions shown on the right, before Refresh. */
  actions?: ReactNode;
}

export default function PageHeader({
  title,
  subtitle,
  loading = false,
  onRefresh,
  wrap = false,
  actions,
}: PageHeaderProps) {
  return (
    <Stack
      sx={{
        flexDirection: 'row',
        flexWrap: wrap ? 'wrap' : 'nowrap',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: 2,
        mb: 2,
      }}
    >
      <Box>
        <Typography variant="h5" component="h1" sx={{ fontWeight: 500 }}>
          {title}
        </Typography>
        <Typography color="text.secondary" variant="body2">
          {subtitle}
        </Typography>
      </Box>
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1 }}>
        {actions}
        {onRefresh && (
          <Tooltip title="Refresh">
            <span>
              <IconButton onClick={onRefresh} disabled={loading} aria-label="Refresh list">
                {loading ? <CircularProgress size={20} /> : <RefreshIcon />}
              </IconButton>
            </span>
          </Tooltip>
        )}
      </Stack>
    </Stack>
  );
}
