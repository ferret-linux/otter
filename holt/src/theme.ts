import { alpha, createTheme } from '@mui/material/styles';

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

/** Background of a selected item: navigation, list rows, segmented buttons. */
export const selectedTint = alpha(primary, 0.16);

export const theme = createTheme({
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
      defaultProps: { disableElevation: true },
      styleOverrides: { root: { borderRadius: RADIUS, paddingLeft: 16, paddingRight: 16 } },
    },
    MuiChip: { styleOverrides: { root: { borderRadius: RADIUS, fontWeight: 500 } } },
    MuiToggleButton: {
      styleOverrides: {
        root: {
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
