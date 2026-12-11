import Box from '@mui/material/Box';
import Switch from '@mui/material/Switch';
import Typography from '@mui/material/Typography';

interface SwitchRowProps {
  label: string;
  description: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  /** Shown faded: a setting Holt displays but does not manage. */
  dimmed?: boolean;
}

/** A settings switch row: the name and description, with the switch at the end; the whole row toggles it. */
export default function SwitchRow({ label, description, checked, onChange, disabled = false, dimmed = false }: SwitchRowProps) {
  return (
    <Box
      component="label"
      sx={{
        display: 'flex',
        alignItems: 'center',
        gap: 2,
        mb: 2,
        px: 1.5,
        py: 1,
        borderRadius: 1,
        opacity: dimmed ? 0.6 : 1,
        cursor: disabled ? 'default' : 'pointer',
        transition: 'background-color 150ms',
        '&:hover': { bgcolor: disabled ? undefined : 'action.hover' },
      }}
    >
      <Box sx={{ flex: 1, minWidth: 0 }}>
        <Typography variant="body1">{label}</Typography>
        <Typography variant="caption" color="text.secondary" sx={{ display: 'block' }}>
          {description}
        </Typography>
      </Box>
      <Switch checked={checked} onChange={(event) => onChange(event.target.checked)} disabled={disabled} sx={{ m: 0 }} />
    </Box>
  );
}
