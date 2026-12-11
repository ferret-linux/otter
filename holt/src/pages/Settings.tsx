import { useState } from 'react';
import Box from '@mui/material/Box';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import PageHeader from '../components/PageHeader';
import { FORM_WIDTH } from '../theme';
import HoltSettings from './settings/HoltSettings';
import OtterSettings from './settings/OtterSettings';

type View = 'holt' | 'otter';

const SUBTITLES: Record<View, string> = {
  holt: 'How Holt looks and behaves',
  otter: "otter's defaults, saved in otter.conf",
};

export default function Settings({ version }: { version: string }) {
  const [view, setView] = useState<View>('holt');
  // Both views stay mounted, so unsaved otter edits survive a look at Holt's.
  const shown = (which: View) => ({ display: view === which ? 'block' : 'none' });
  return (
    <Box sx={{ maxWidth: FORM_WIDTH }}>
      <PageHeader
        title="Settings"
        subtitle={SUBTITLES[view]}
        actions={(
          <ToggleButtonGroup
            aria-label="Settings for"
            exclusive
            size="small"
            value={view}
            onChange={(_event, next: View | null) => next && setView(next)}
          >
            <ToggleButton value="holt">Holt</ToggleButton>
            <ToggleButton value="otter">Otter</ToggleButton>
          </ToggleButtonGroup>
        )}
      />
      <Box sx={shown('holt')}>
        <HoltSettings />
      </Box>
      <Box sx={shown('otter')}>
        <OtterSettings version={version} />
      </Box>
    </Box>
  );
}
