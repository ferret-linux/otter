import { useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import Autocomplete from '@mui/material/Autocomplete';
import Box from '@mui/material/Box';
import ButtonBase from '@mui/material/ButtonBase';
import Card from '@mui/material/Card';
import CardContent from '@mui/material/CardContent';
import Chip from '@mui/material/Chip';
import FormControl from '@mui/material/FormControl';
import InputLabel from '@mui/material/InputLabel';
import MenuItem from '@mui/material/MenuItem';
import Select from '@mui/material/Select';
import Stack from '@mui/material/Stack';
import TextField from '@mui/material/TextField';
import ToggleButton from '@mui/material/ToggleButton';
import ToggleButtonGroup from '@mui/material/ToggleButtonGroup';
import Typography from '@mui/material/Typography';
import { useTheme } from '@mui/material/styles';
import BrightnessAutoOutlinedIcon from '@mui/icons-material/BrightnessAutoOutlined';
import LightModeOutlinedIcon from '@mui/icons-material/LightModeOutlined';
import DarkModeOutlinedIcon from '@mui/icons-material/DarkModeOutlined';
import CheckIcon from '@mui/icons-material/Check';
import ColorizeOutlinedIcon from '@mui/icons-material/ColorizeOutlined';
import { isHexColor, SCHEME_STYLES } from '../../../electron/preferences';
import type { Preferences, SchemeStyle, ThemeMode } from '../../../electron/preferences';
import type { SystemFont } from '../../../electron/fonts';
import { usePreferences } from '../../preferences';
import { useNotifications } from '../../notifications';
import { errorMessage } from '../../otterJson';
import { schemeColors } from '../../theme';
import { BUILTIN_FONTS, fontStack } from '../../fonts';
import SwitchRow from './SwitchRow';

const PRESETS = [
  { name: 'Teal', hex: '#00BCD4' },
  { name: 'Blue', hex: '#4C8DF6' },
  { name: 'Green', hex: '#4CAF50' },
  { name: 'Purple', hex: '#8E6CEF' },
  { name: 'Rose', hex: '#E8638B' },
];

const STYLE_LABELS: Record<SchemeStyle, string> = {
  neutral: 'Neutral',
  tonalSpot: 'Tonal spot',
  vibrant: 'Vibrant',
  expressive: 'Expressive',
  fidelity: 'Fidelity',
  content: 'Content',
  monochrome: 'Monochrome',
  rainbow: 'Rainbow',
  fruitSalad: 'Fruit salad',
};

const SWATCH = 36;

interface FontOption {
  family: string;
  builtIn: boolean;
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Card sx={{ mb: 2 }}>
      <CardContent>
        <Typography variant="h6" component="h2" sx={{ fontWeight: 500, mb: 2 }}>
          {title}
        </Typography>
        <Stack sx={{ gap: 3 }}>{children}</Stack>
      </CardContent>
    </Card>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Box>
      <Typography variant="subtitle2" color="text.secondary" sx={{ mb: 1 }}>
        {label}
      </Typography>
      {children}
    </Box>
  );
}

/** A round colour swatch; the chosen one carries a check in place of its icon. */
function Swatch({ label, color, selected, onClick, icon, children }: {
  label: string;
  color: string;
  selected: boolean;
  onClick?: () => void;
  icon?: ReactNode;
  /** Always rendered: the custom swatch's colour input must outlive a choice. */
  children?: ReactNode;
}) {
  const theme = useTheme();
  return (
    <ButtonBase
      aria-label={label}
      aria-pressed={selected}
      onClick={onClick}
      component={onClick ? 'button' : 'label'}
      sx={{
        width: SWATCH,
        height: SWATCH,
        borderRadius: '50%',
        bgcolor: color,
        color: theme.palette.getContrastText(color),
        transition: 'transform 150ms',
        '&:hover': { transform: 'scale(1.08)' },
      }}
    >
      {selected ? <CheckIcon fontSize="small" /> : icon}
      {children}
    </ButtonBase>
  );
}

/** Holt's own preferences; each change applies and saves at once. */
export default function HoltSettings() {
  const { prefs, mode, update } = usePreferences();
  const { notify } = useNotifications();
  // Each change applies at once; one that cannot be saved is reported.
  const change = (patch: Partial<Preferences>) => {
    update(patch).catch((err: unknown) => notify('error', 'Could not save Holt settings', errorMessage(err)));
  };
  const theme = useTheme();
  const [systemFonts, setSystemFonts] = useState<SystemFont[]>([]);
  const [hex, setHex] = useState(prefs.accent);

  useEffect(() => {
    void window.otter.fonts().then(setSystemFonts);
  }, []);

  // A preset or the colour picker changes the accent; show it in the field.
  useEffect(() => setHex(prefs.accent), [prefs.accent]);

  const fontOptions = useMemo(() => {
    const listed = (kind: 'ui' | 'mono'): FontOption[] => {
      const builtIn: readonly string[] = BUILTIN_FONTS[kind];
      const taken = new Set(builtIn.map((family) => family.toLowerCase()));
      return [
        ...builtIn.map((family) => ({ family, builtIn: true })),
        ...systemFonts
          .filter((font) => (kind === 'ui' || font.mono) && !taken.has(font.family.toLowerCase()))
          .map((font) => ({ family: font.family, builtIn: false })),
      ];
    };
    return { ui: listed('ui'), mono: listed('mono') };
  }, [systemFonts]);

  /** A style's name after a strip of the tones it gives the current accent. */
  // Every style's tones for the current accent, worked out once per accent.
  const styleColors = useMemo(
    () => Object.fromEntries(SCHEME_STYLES.map((style) => [style, schemeColors(prefs.accent, style, mode)])),
    [prefs.accent, mode],
  );

  const styleLabel = (style: SchemeStyle) => {
    const colors = styleColors[style];
    return (
      <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5 }}>
        <Stack sx={{ flexDirection: 'row', gap: 0.5 }} aria-hidden>
          {[colors.primary, colors.secondary, colors.tertiary, colors.surface.highest].map((dot, index) => (
            <Box key={index} sx={{ width: 12, height: 12, borderRadius: '50%', bgcolor: dot }} />
          ))}
        </Stack>
        {STYLE_LABELS[style]}
      </Stack>
    );
  };

  const custom = !PRESETS.some((preset) => preset.hex.toLowerCase() === prefs.accent.toLowerCase());

  const typeHex = (value: string) => {
    setHex(value);
    if (isHexColor(value)) change({ accent: value.toUpperCase() });
  };

  const fontPicker = (kind: 'ui' | 'mono', label: string) => {
    const key = kind === 'ui' ? 'uiFont' : 'monoFont';
    const options = fontOptions[kind];
    const value = options.find((option) => option.family === prefs[key]) ?? { family: prefs[key], builtIn: false };
    return (
      <Autocomplete
        disableClearable
        options={options}
        value={value}
        onChange={(_event, option) => change({ [key]: option.family })}
        getOptionLabel={(option) => option.family}
        isOptionEqualToValue={(option, chosen) => option.family === chosen.family}
        renderOption={({ key: optionKey, ...props }, option) => (
          <li key={optionKey} {...props}>
            <Box sx={{ flexGrow: 1 }}>{option.family}</Box>
            {option.builtIn && <Chip size="small" color="primary" label="Built-in" />}
          </li>
        )}
        renderInput={(params) => (
          <TextField
            {...params}
            name={kind === 'ui' ? 'ui-font' : 'mono-font'}
            label={label}
            slotProps={{
              ...params.slotProps,
              htmlInput: { ...params.slotProps.htmlInput, style: { fontFamily: fontStack(prefs[key], kind) } },
            }}
          />
        )}
      />
    );
  };

  return (
    <Box>
      <Section title="Appearance">
        <Field label="Theme">
          <ToggleButtonGroup
            aria-label="Theme"
            exclusive
            size="small"
            value={prefs.theme}
            onChange={(_event, next: ThemeMode | null) => next && change({ theme: next })}
            sx={{ '& .MuiToggleButton-root': { gap: 1, px: 2 } }}
          >
            <ToggleButton value="auto"><BrightnessAutoOutlinedIcon fontSize="small" />Automatic</ToggleButton>
            <ToggleButton value="light"><LightModeOutlinedIcon fontSize="small" />Light</ToggleButton>
            <ToggleButton value="dark"><DarkModeOutlinedIcon fontSize="small" />Dark</ToggleButton>
          </ToggleButtonGroup>
        </Field>

        <Field label="Accent colour">
          <Stack sx={{ flexDirection: 'row', alignItems: 'center', gap: 1.5, flexWrap: 'wrap' }}>
            {PRESETS.map((preset) => (
              <Swatch
                key={preset.name}
                label={preset.name}
                color={preset.hex}
                selected={preset.hex.toLowerCase() === prefs.accent.toLowerCase()}
                onClick={() => change({ accent: preset.hex })}
              />
            ))}
            <Swatch
              label="Custom colour"
              color={custom ? prefs.accent : theme.palette.surface.highest}
              selected={custom}
              icon={<ColorizeOutlinedIcon fontSize="small" sx={{ color: 'text.secondary' }} />}
            >
              <input
                type="color"
                value={prefs.accent.toLowerCase()}
                onChange={(event) => change({ accent: event.target.value.toUpperCase() })}
                style={{ position: 'absolute', opacity: 0, width: 0, height: 0, pointerEvents: 'none' }}
              />
            </Swatch>
            <TextField
              size="small"
              name="accent-hex"
              label="Hex"
              value={hex}
              onChange={(event) => typeHex(event.target.value.trim())}
              error={!isHexColor(hex)}
              helperText={isHexColor(hex) ? ' ' : 'Use #RRGGBB'}
              sx={{ width: 140, ml: 1, '& .MuiFormHelperText-root': { position: 'absolute', top: '100%' } }}
            />
          </Stack>
        </Field>

        <Field label="Scheme style">
          <FormControl fullWidth>
            <InputLabel id="scheme-style-label">How the accent colours Holt</InputLabel>
            <Select
              labelId="scheme-style-label"
              value={prefs.scheme}
              onChange={(event) => change({ scheme: event.target.value as SchemeStyle })}
              renderValue={styleLabel}
            >
              {SCHEME_STYLES.map((style) => (
                <MenuItem key={style} value={style}>
                  {styleLabel(style)}
                </MenuItem>
              ))}
            </Select>
          </FormControl>
        </Field>
      </Section>

      <Section title="Fonts">
        {fontPicker('ui', 'Interface font')}
        {fontPicker('mono', 'Mono font')}
      </Section>

      <Section title="Behaviour">
        <Box sx={{ mb: -2 }}>
          <SwitchRow
            label="Animations"
            description="Pages, menus, toasts and buttons move and fade."
            checked={prefs.animations}
            onChange={(animations) => change({ animations })}
          />
          <SwitchRow
            label="Show notification toasts"
            description="Off: notifications only collect in the panel."
            checked={prefs.toasts}
            onChange={(toasts) => change({ toasts })}
          />
        </Box>
      </Section>
    </Box>
  );
}
