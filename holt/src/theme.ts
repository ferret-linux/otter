import { alpha, createTheme } from '@mui/material/styles';

// Holt's buttons are filled (the main action) or tonal (everything else):
// never outlined or bare text. Chips are tinted fills, never outlined.
declare module '@mui/material/Button' {
  interface ButtonPropsVariantOverrides {
    tonal: true;
    outlined: false;
    text: false;
  }
}
declare module '@mui/material/Chip' {
  interface ChipPropsVariantOverrides {
    outlined: false;
  }
}

// Material You (Material Design 3) dark scheme, seeded from the otter teal.
// Every surface is a tone of the same teal-tinted neutral, so elevation is
// shown by tone (a lighter container), never by MUI's grey dark-mode overlay.
export const surfaces = {
  /** Terminals, logs and command output. */
  console: '#101414',
  /** The window background. */
  base: '#191C1C',
  /** Cards, the app bar and the sidebar. */
  container: '#1E2121',
  /** Dialogs, menus and floating panels. */
  high: '#282B2B',
  /** Switch tracks and other inset controls. */
  highest: '#323535',
} as const;

const primary = '#00BCD4';
const onPrimary = '#00363D';
const outline = '#899391';
const outlineVariant = '#414947';

/** Width of form pages (Create, Assemble, Restore, Cleanup, Settings). */
export const FORM_WIDTH = 960;

/** The one corner radius used across Holt. */
export const RADIUS = 8;

/** Shadow of a surface floating over the page: toasts, menus and panels. */
export const floatingShadow = '0 6px 20px rgba(0, 0, 0, 0.4)';

/** Background of a selected item: navigation, list rows, segmented buttons. */
export const selectedTint = alpha(primary, 0.16);

const base = createTheme({
  palette: {
    mode: 'dark',
    primary: { main: primary, contrastText: onPrimary },
    secondary: { main: '#B1CBCE' },
    background: { default: surfaces.base, paper: surfaces.container },
    divider: outlineVariant,
    error: { main: '#FFB4AB' },
    action: { selectedOpacity: 0.16 },
  },
  shape: { borderRadius: RADIUS },
  typography: {
    button: { textTransform: 'none', fontWeight: 500 },
  },
});

const tones = ['primary', 'secondary', 'error', 'warning', 'info', 'success'] as const;

/** A Material You tonal fill: a soft tint of the colour, with the colour as text. */
const tonal = (main: string) => ({
  backgroundColor: alpha(main, 0.16),
  color: main,
  '&:hover': { backgroundColor: alpha(main, 0.24) },
});
const neutral = {
  backgroundColor: surfaces.highest,
  color: base.palette.text.primary,
  '&:hover': { backgroundColor: '#3C3F3F' },
};

export const theme = createTheme(base, {
  components: {
    // No grey overlay on elevated surfaces: tone does that job.
    MuiPaper: { styleOverrides: { root: { backgroundImage: 'none' } } },
    MuiCard: { defaultProps: { variant: 'outlined' } },
    MuiDialog: {
      styleOverrides: { paper: { backgroundColor: surfaces.high, border: `1px solid ${outlineVariant}` } },
    },
    MuiPopover: { styleOverrides: { paper: { backgroundColor: surfaces.high, border: `1px solid ${outlineVariant}` } } },
    MuiMenu: { styleOverrides: { paper: { backgroundColor: surfaces.high } } },
    MuiAppBar: { styleOverrides: { root: { backgroundColor: surfaces.container } } },
    MuiDrawer: { styleOverrides: { paper: { backgroundColor: surfaces.container, borderRight: 'none' } } },
    MuiButton: {
      defaultProps: { variant: 'tonal', disableElevation: true },
      styleOverrides: { root: { borderRadius: RADIUS } },
      variants: [
        { props: { variant: 'tonal' }, style: { padding: '6px 16px', ...tonal(primary) } },
        { props: { variant: 'tonal', size: 'small' }, style: { padding: '4px 12px', fontSize: '0.8125rem' } },
        { props: { variant: 'tonal', size: 'large' }, style: { padding: '8px 22px', fontSize: '0.9375rem' } },
        ...tones.map((tone) => ({ props: { variant: 'tonal', color: tone }, style: tonal(base.palette[tone].main) })),
        { props: { variant: 'tonal', color: 'inherit' }, style: neutral },
        {
          props: { variant: 'tonal' },
          style: {
            '&.Mui-disabled': { backgroundColor: base.palette.action.disabledBackground, color: base.palette.action.disabled },
          },
        },
      ],
    },
    // Chips are tinted fills: status badges in their colour, filters neutral
    // until selected.
    MuiChip: {
      styleOverrides: { root: { borderRadius: RADIUS, fontWeight: 500 } },
      variants: [
        { props: { color: 'default' }, style: { backgroundColor: surfaces.highest, color: base.palette.text.secondary } },
        { props: { color: 'default', clickable: true }, style: { '&:hover': { backgroundColor: '#3C3F3F' } } },
        ...tones.map((tone) => ({
          props: { color: tone },
          style: {
            backgroundColor: alpha(base.palette[tone].main, 0.16),
            color: base.palette[tone].main,
            '&.MuiChip-clickable:hover': { backgroundColor: alpha(base.palette[tone].main, 0.24) },
          },
        })),
      ],
    },
    // Segmented buttons: one neutral track, the selected segment tinted.
    MuiToggleButtonGroup: {
      styleOverrides: {
        root: { backgroundColor: surfaces.highest, borderRadius: RADIUS, padding: 2, gap: 2 },
        grouped: { border: 0, borderRadius: `${RADIUS - 2}px !important`, margin: 0 },
      },
    },
    MuiToggleButton: {
      styleOverrides: {
        root: {
          border: 0,
          color: base.palette.text.secondary,
          '&.Mui-selected, &.Mui-selected:hover': { backgroundColor: selectedTint, color: primary },
        },
      },
    },
    MuiListItemButton: {
      styleOverrides: {
        root: {
          borderRadius: RADIUS,
          '&.Mui-selected, &.Mui-selected:hover': { backgroundColor: selectedTint },
        },
      },
    },
    MuiTooltip: { styleOverrides: { tooltip: { borderRadius: RADIUS, backgroundColor: surfaces.highest, fontSize: 12 } } },
    MuiAccordion: {
      defaultProps: { elevation: 0, disableGutters: true },
      styleOverrides: {
        root: {
          border: `1px solid ${outlineVariant}`,
          borderRadius: RADIUS,
          '&::before': { display: 'none' },
          '&:first-of-type, &:last-of-type': { borderRadius: RADIUS },
        },
      },
    },
    MuiAlert: { styleOverrides: { root: { borderRadius: RADIUS } } },
    MuiTabs: { styleOverrides: { indicator: { height: 3, borderRadius: '3px 3px 0 0' } } },
    MuiTab: { styleOverrides: { root: { fontWeight: 500 } } },
    // Material You switch: an outlined track with a small thumb that grows
    // and fills when on.
    MuiSwitch: {
      styleOverrides: {
        // FormControlLabel pulls its control 11px left; give that back.
        root: { width: 52, height: 32, padding: 0, margin: '4px 12px 4px 11px', overflow: 'visible' },
        switchBase: {
          padding: 8,
          color: outline,
          '&.Mui-checked': {
            transform: 'translateX(20px)',
            color: onPrimary,
            '& + .MuiSwitch-track': { backgroundColor: primary, borderColor: primary, opacity: 1 },
            '& .MuiSwitch-thumb': { width: 24, height: 24, margin: -4 },
          },
          '&.Mui-disabled': { color: outline },
          '&.Mui-disabled + .MuiSwitch-track': { opacity: 0.12 },
          '&.Mui-disabled .MuiSwitch-thumb': { opacity: 0.38 },
        },
        thumb: { width: 16, height: 16, boxShadow: 'none', transition: 'width 150ms, height 150ms, margin 150ms' },
        track: {
          borderRadius: 16,
          border: `2px solid ${outline}`,
          backgroundColor: surfaces.highest,
          opacity: 1,
          boxSizing: 'border-box',
        },
      },
    },
  },
});
