import { alpha, createTheme } from '@mui/material/styles';
import type { Theme } from '@mui/material/styles';
import {
  argbFromHex,
  Blend,
  DynamicColor,
  DynamicScheme,
  Hct,
  hexFromArgb,
  MaterialDynamicColors,
  SchemeContent,
  SchemeExpressive,
  SchemeFidelity,
  SchemeFruitSalad,
  SchemeMonochrome,
  SchemeNeutral,
  SchemeRainbow,
  SchemeTonalSpot,
  SchemeVibrant,
} from '@material/material-color-utilities';
import type { Preferences, SchemeStyle } from '../electron/preferences';
import { fontStack } from './fonts';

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

declare module '@mui/material/styles' {
  interface Theme {
    /** The CSS font stack for code, terminals and logs. */
    mono: string;
  }
  interface ThemeOptions {
    mono?: string;
  }
  interface Palette {
    surface: HoltColors;
  }
  interface PaletteOptions {
    surface?: HoltColors;
  }
}

export type Mode = 'light' | 'dark';

/**
 * Holt's surfaces. Every one is a tone of the scheme's neutral, so
 * elevation is shown by tone (a lighter container in dark, a darker one in
 * light), never by MUI's grey overlay or by an outline.
 */
export interface HoltColors {
  /** Terminals, logs and command output. */
  console: string;
  /** The window background. */
  base: string;
  /** The app bar and the sidebar. */
  container: string;
  /** Cards, dialogs and floating panels. */
  high: string;
  /** Fields, menus, toasts and other controls on a card. */
  highest: string;
  /** A control's fill under the pointer, one step above `highest`. */
  hovered: string;
  /** `highest` tinted with the primary colour: a focused field. */
  focusedField: string;
  /** `highest` tinted with the error colour: a field with an error. */
  errorField: string;
  /** Background of a selected item: navigation, list rows, segmented buttons. */
  selected: string;
  /** Shadow of a surface floating over the page: toasts, menus and panels. */
  shadow: string;
}

export interface SchemeColors {
  primary: string;
  onPrimary: string;
  secondary: string;
  tertiary: string;
  error: string;
  success: string;
  warning: string;
  onSurface: string;
  onSurfaceVariant: string;
  outline: string;
  outlineVariant: string;
  surface: HoltColors;
}

/** Width of form pages (Create, Assemble, Restore, Cleanup, Settings). */
export const FORM_WIDTH = 960;

/** The one corner radius used across Holt. */
export const RADIUS = 8;

type SchemeClass = new (source: Hct, isDark: boolean, contrastLevel: number) => DynamicScheme;
const SCHEMES: Record<SchemeStyle, SchemeClass> = {
  neutral: SchemeNeutral,
  tonalSpot: SchemeTonalSpot,
  vibrant: SchemeVibrant,
  expressive: SchemeExpressive,
  fidelity: SchemeFidelity,
  content: SchemeContent,
  monochrome: SchemeMonochrome,
  rainbow: SchemeRainbow,
  fruitSalad: SchemeFruitSalad,
};

/** `base` with `amount` of `over` laid on top, as `#RRGGBB`. */
function mix(base: string, over: string, amount: number): string {
  const a = argbFromHex(base);
  const b = argbFromHex(over);
  const channel = (shift: number) =>
    Math.round(((a >> shift) & 0xff) * (1 - amount) + ((b >> shift) & 0xff) * amount) << shift;
  return hexFromArgb((0xff << 24) | channel(16) | channel(8) | channel(0));
}

/** A fixed status hue nudged toward the accent, at the tone Material uses for `mode`. */
function status(argb: number, seed: number, mode: Mode): string {
  const hct = Hct.fromInt(Blend.harmonize(argb, seed));
  return hexFromArgb(Hct.from(hct.hue, hct.chroma, mode === 'dark' ? 80 : 40).toInt());
}

/** The Material 3 colours Holt uses, from the accent in `style` for `mode`. */
export function schemeColors(accent: string, style: SchemeStyle, mode: Mode): SchemeColors {
  const seed = argbFromHex(accent);
  const scheme = new SCHEMES[style](Hct.fromInt(seed), mode === 'dark', 0);
  const c = (color: DynamicColor) => hexFromArgb(color.getArgb(scheme));
  const M = MaterialDynamicColors;
  const highest = c(M.surfaceContainerHighest);
  const onSurface = c(M.onSurface);
  const primary = c(M.primary);
  const error = c(M.error);
  return {
    primary,
    onPrimary: c(M.onPrimary),
    secondary: c(M.secondary),
    tertiary: c(M.tertiary),
    error,
    success: status(0xff4caf50, seed, mode),
    warning: status(0xffff9800, seed, mode),
    onSurface,
    onSurfaceVariant: c(M.onSurfaceVariant),
    outline: c(M.outline),
    outlineVariant: c(M.outlineVariant),
    surface: {
      console: c(M.surfaceContainerLowest),
      base: c(M.surface),
      container: c(M.surfaceContainerLow),
      high: c(M.surfaceContainerHigh),
      highest,
      hovered: mix(highest, onSurface, 0.08),
      focusedField: mix(highest, primary, 0.1),
      errorField: mix(highest, error, 0.1),
      selected: alpha(primary, 0.16),
      shadow: `0 6px 20px rgba(0, 0, 0, ${mode === 'dark' ? 0.4 : 0.16})`,
    },
  };
}

const tones = ['primary', 'secondary', 'error', 'warning', 'info', 'success'] as const;

/** A Material You tonal fill: a soft tint of the colour, with the colour as text. */
const tonal = (main: string) => ({
  backgroundColor: alpha(main, 0.16),
  color: main,
  '&:hover': { backgroundColor: alpha(main, 0.24) },
});

/** The preferences that shape the theme. */
export type Look = Pick<Preferences, 'accent' | 'scheme' | 'uiFont' | 'monoFont' | 'animations'>;

/** Holt's MUI theme for `prefs` in `mode`. */
export function buildTheme(prefs: Look, mode: Mode): Theme {
  const colors = schemeColors(prefs.accent, prefs.scheme, mode);
  const { surface: surfaces, primary, onPrimary, outline, outlineVariant } = colors;
  const base = createTheme({
    // Animations off: every MUI transition is instant.
    ...(prefs.animations ? {} : { transitions: { create: () => 'none' } }),
    palette: {
      mode,
      primary: { main: primary, contrastText: onPrimary },
      secondary: { main: colors.secondary },
      info: { main: colors.tertiary },
      success: { main: colors.success },
      warning: { main: colors.warning },
      error: { main: colors.error },
      text: { primary: colors.onSurface, secondary: colors.onSurfaceVariant },
      background: { default: surfaces.base, paper: surfaces.container },
      divider: outlineVariant,
      action: { selectedOpacity: 0.16 },
      surface: surfaces,
    },
    shape: { borderRadius: RADIUS },
    typography: {
      fontFamily: fontStack(prefs.uiFont, 'ui'),
      button: { textTransform: 'none', fontWeight: 500 },
    },
    mono: fontStack(prefs.monoFont, 'mono'),
  });
  const neutral = {
    backgroundColor: surfaces.highest,
    color: base.palette.text.primary,
    '&:hover': { backgroundColor: surfaces.hovered },
  };
  const floating = { backgroundColor: surfaces.highest, boxShadow: surfaces.shadow };
  const selectedTint = surfaces.selected;

  return createTheme(base, {
    components: {
      // Only these rules style Holt's scrollbars: once an element sets
      // scrollbar-width or scrollbar-color, Chromium ignores them and draws
      // its native bar, light and with arrow buttons.
      MuiCssBaseline: {
        styleOverrides: {
          '::-webkit-scrollbar': { width: 10, height: 10 },
          '::-webkit-scrollbar-track, ::-webkit-scrollbar-corner': { background: 'transparent' },
          '::-webkit-scrollbar-thumb': {
            backgroundColor: outlineVariant,
            borderRadius: RADIUS,
            border: '2px solid transparent',
            backgroundClip: 'content-box',
          },
          '::-webkit-scrollbar-thumb:hover': { backgroundColor: outline },
          '.MuiFormLabel-asterisk': { color: colors.error },
          // Animations off also stops Holt's own keyframes (page, toast, panel),
          // but not busy indicators: they show state, and stand empty without
          // their animation.
          ...(prefs.animations
            ? {}
            : {
                '*:not(.MuiLinearProgress-bar, [class*="MuiCircularProgress"]), *::before, *::after': {
                  animation: 'none !important',
                  transition: 'none !important',
                },
              }),
        },
      },
      MuiButtonBase: { defaultProps: { disableRipple: !prefs.animations } },
      // No grey overlay on elevated surfaces: tone does that job.
      MuiPaper: { styleOverrides: { root: { backgroundImage: 'none' } } },
      // Material 3 filled cards: a tone above the page, no outline, no shadow.
      MuiCard: {
        defaultProps: { elevation: 0 },
        styleOverrides: { root: { backgroundColor: surfaces.high, borderRadius: RADIUS } },
      },
      MuiCardActions: { styleOverrides: { root: { padding: '8px 16px 16px' } } },
      MuiDialog: {
        styleOverrides: { paper: { backgroundColor: surfaces.high, boxShadow: surfaces.shadow, borderRadius: RADIUS } },
      },
      MuiDialogTitle: { styleOverrides: { root: { fontWeight: 500 } } },
      MuiDialogActions: { styleOverrides: { root: { padding: '8px 24px 20px', gap: 8 } } },
      MuiPopover: { styleOverrides: { paper: floating } },
      MuiMenu: { styleOverrides: { paper: floating, list: { padding: 4 } } },
      MuiMenuItem: {
        styleOverrides: {
          root: {
            borderRadius: RADIUS - 2,
            minHeight: 40,
            '&.Mui-selected, &.Mui-selected:hover, &.Mui-selected.Mui-focusVisible': { backgroundColor: selectedTint },
          },
        },
      },
      MuiAutocomplete: {
        styleOverrides: {
          paper: { ...floating, marginTop: 4 },
          listbox: {
            padding: 4,
            '& .MuiAutocomplete-option': { borderRadius: RADIUS - 2, minHeight: 40 },
            '& .MuiAutocomplete-option[aria-selected="true"], & .MuiAutocomplete-option[aria-selected="true"].Mui-focused': {
              backgroundColor: selectedTint,
            },
          },
        },
      },
      // Fields are filled and rounded on every corner, with no outline or
      // underline: focus tints the fill with the primary colour.
      MuiTextField: { defaultProps: { variant: 'filled' } },
      MuiFormControl: { defaultProps: { variant: 'filled' } },
      MuiSelect: { defaultProps: { variant: 'filled' } },
      MuiFilledInput: {
        defaultProps: { disableUnderline: true },
        styleOverrides: {
          root: {
            borderRadius: RADIUS,
            backgroundColor: surfaces.highest,
            transition: 'background-color 150ms',
            '&:hover': { backgroundColor: surfaces.hovered },
            '&.Mui-focused': { backgroundColor: surfaces.focusedField },
            '&.Mui-error': { backgroundColor: surfaces.errorField },
            '&.Mui-disabled': { backgroundColor: alpha(surfaces.highest, 0.5) },
          },
        },
      },
      MuiInputLabel: {
        styleOverrides: {
          root: { color: base.palette.text.secondary, '&.Mui-focused': { color: primary } },
        },
      },
      MuiFormHelperText: { styleOverrides: { root: { marginLeft: 12, marginRight: 12 } } },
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
          { props: { color: 'default', clickable: true }, style: { '&:hover': { backgroundColor: surfaces.hovered } } },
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
          // With the track's 2px padding, a small segmented button stands as
          // tall as a small button beside it.
          sizeSmall: { padding: '2px 12px', fontSize: '0.8125rem' },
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
      // Icon buttons share the one corner radius instead of MUI's circle.
      MuiIconButton: { styleOverrides: { root: { borderRadius: RADIUS } } },
      MuiTooltip: { styleOverrides: { tooltip: { borderRadius: RADIUS, backgroundColor: surfaces.highest, color: colors.onSurface, fontSize: 12 } } },
      // An expander is a flat row that tints under the pointer.
      MuiAccordion: {
        defaultProps: { elevation: 0, disableGutters: true },
        styleOverrides: {
          root: {
            backgroundColor: 'transparent',
            borderRadius: RADIUS,
            '&::before': { display: 'none' },
            '&:first-of-type, &:last-of-type': { borderRadius: RADIUS },
          },
        },
      },
      MuiAccordionSummary: {
        styleOverrides: {
          root: {
            borderRadius: RADIUS,
            paddingLeft: 16,
            paddingRight: 16,
            transition: 'background-color 150ms',
            '&:hover': { backgroundColor: alpha(colors.onSurface, 0.05) },
          },
          content: { fontWeight: 500 },
        },
      },
      MuiAccordionDetails: { styleOverrides: { root: { padding: '8px 0 0' } } },
      MuiLinearProgress: {
        styleOverrides: {
          root: { borderRadius: RADIUS, height: 6, backgroundColor: surfaces.highest },
          bar: { borderRadius: RADIUS },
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
              '& + .MuiSwitch-track': { backgroundColor: primary, opacity: 1 },
              '& .MuiSwitch-thumb': { width: 24, height: 24, margin: -4 },
            },
            '&.Mui-disabled': { color: outline },
            '&.Mui-disabled + .MuiSwitch-track': { opacity: 0.38 },
            '&.Mui-disabled .MuiSwitch-thumb': { opacity: 0.38 },
          },
          thumb: { width: 16, height: 16, boxShadow: 'none', transition: 'width 150ms, height 150ms, margin 150ms' },
          track: {
            borderRadius: 16,
            backgroundColor: outlineVariant,
            opacity: 1,
            transition: 'background-color 150ms',
          },
        },
      },
    },
  });
}
