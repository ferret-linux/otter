# Holt Settings Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Settings gets a Holt | Otter switch; the Holt view sets theme
mode, accent, Material scheme style, fonts, animations and toasts, and
Holt's whole look follows them live.

**Architecture:** Holt's preferences live in `userData/preferences.json`,
owned by the main process and read synchronously by the preload so the
first render uses them. A `PreferencesProvider` resolves light/dark and
builds the MUI theme from `@material/material-color-utilities` on every
change; components read surfaces and fonts from the theme, never from
constants.

**Tech Stack:** Electron 45, React 19, MUI 9, Vite,
`@material/material-color-utilities` 0.4, `@fontsource/{roboto,fira-code,cascadia-code}`.

**Spec:** `docs/superpowers/specs/2026-12-11-holt-settings-design.md`

## Global Constraints

- Defaults: theme `auto`, accent `#00BCD4`, scheme `neutral`, UI font
  `Roboto`, mono font `Fira Code`, animations on, toasts on.
- Accent presets, in order: Teal `#00BCD4`, Blue `#4C8DF6`, Green
  `#4CAF50`, Purple `#8E6CEF`, Rose `#E8638B`.
- Scheme styles, in this order and with these labels: Neutral, Tonal spot,
  Vibrant, Expressive, Fidelity, Content, Monochrome, Rainbow, Fruit salad.
- Built-in fonts: Roboto (interface); Fira Code, Cascadia Code (mono).
  Marked "Built-in"; system fonts from `fc-list` carry no marker.
- Holt look rules: flat tonal fills, no outlines/stripes/gradients, the
  one 8px radius (`RADIUS`), shadows only on floating layers.
- Tests live in `otter/tests/holt/check.sh` only. Every fix/feature's test
  is seen failing first.
- One commit per task, staged by path, `type(holt): …` lowercase subject,
  body at 72 columns, co-author trailer. Never push, amend or rebase.

## Review Focus

- A hand-edited or partly corrupt `preferences.json` → each bad field
  falls back to its default, good fields kept (Task 1 test).
- A custom accent typed half-way (`#12`, `teal`) → field shows an error
  and nothing is saved until it is a full `#RRGGBB` (Task 6 test).
- A chosen system font that is later uninstalled, or whose name contains
  a quote → the CSS stack still falls back to the built-in font and is
  never broken by the name (Task 4 test).
- No `fc-list` on the machine, or it fails → the pickers list built-ins
  only and no error notification appears (Task 4 test).
- Unsaved edits in the Otter view → survive switching to Holt and back
  (Task 6 test).

---

### Task 1: Preferences storage

**Files:**
- Create: `holt/electron/preferences.ts` (pure: no `electron` import)
- Modify: `holt/electron/main.ts` (IPC beside the console layout handlers,
  ~line 530–590; window `backgroundColor` at line 22)
- Modify: `holt/electron/preload.ts`, `holt/src/types.ts` (`OtterApi`)
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Produces (in `electron/preferences.ts`, imported by `src/` as
  `../electron/preferences` or `../../electron/preferences`):
  - `type ThemeMode = 'auto' | 'light' | 'dark'`
  - `type SchemeStyle = 'neutral' | 'tonalSpot' | 'vibrant' | 'expressive' | 'fidelity' | 'content' | 'monochrome' | 'rainbow' | 'fruitSalad'`
  - `const SCHEME_STYLES: readonly SchemeStyle[]` (order above)
  - `interface Preferences { theme: ThemeMode; accent: string; scheme: SchemeStyle; uiFont: string; monoFont: string; animations: boolean; toasts: boolean }`
  - `const DEFAULT_PREFERENCES: Preferences`
  - `const isHexColor = (value: string): boolean` (`/^#[0-9a-f]{6}$/i`)
  - `function parsePreferences(value: unknown): Preferences` — per field:
    keep if valid, else default. Fonts: non-empty string ≤ 200 chars.
- Produces (preload, `window.otter.preferences`):
  - `initial: Preferences` — read once with
    `ipcRenderer.sendSync('holt:preferences:get-sync')`
  - `set(value: Preferences): Promise<void>` → `holt:preferences:set`

- [ ] **Step 1: Write the failing test.** In `check.sh`, compile
  `electron/preferences.ts` alone the way `liveList.ts` is compiled, then a
  node driver asserts:
  - `parsePreferences(undefined)` deep-equals `DEFAULT_PREFERENCES`
  - `parsePreferences({ theme: 'light', accent: 'teal', scheme: 'vibrant', uiFont: '', monoFont: 'Iosevka', animations: 'no', toasts: false })`
    → `{ theme: 'light', accent: '#00BCD4', scheme: 'vibrant', uiFont: 'Roboto', monoFont: 'Iosevka', animations: true, toasts: false }`
  - `parsePreferences({ scheme: 'tonal_spot' }).scheme === 'neutral'`
  - prints `ok   preferences: bad fields fall back to defaults, good ones kept`
- [ ] **Step 2: Run** `bash otter/tests/holt/check.sh` — expect the tsc
  step to fail (file missing).
- [ ] **Step 3: Implement** `electron/preferences.ts`, then in `main.ts`:
  `ipcMain.on('holt:preferences:get-sync', e => e.returnValue = …)` reading
  `userData/preferences.json` synchronously through `parsePreferences`
  (missing/unreadable → defaults); `holt:preferences:set` validates with
  `parsePreferences` and writes atomically through the same serial
  temp-file-and-rename queue the layout uses (extract a shared
  `writeJsonAtomic(target, value)` rather than copying it). Window
  `backgroundColor`: `#111414` when the resolved mode is dark, `#F5FAFA`
  when light (`nativeTheme.shouldUseDarkColors` for `auto`). Add the
  preload API and its `OtterApi` type.
- [ ] **Step 4: Run** `bash otter/tests/holt/check.sh` (new line `ok`) and
  `cd holt && npm run build` (exit 0).
- [ ] **Step 5: Commit** `feat(holt): holt keeps its own preferences file`.

### Task 2: Theme built from a Material scheme

**Files:**
- Modify: `holt/package.json`, `holt/package-lock.json`
  (`npm install @material/material-color-utilities`)
- Modify: `holt/src/theme.ts` (rewrite as a builder)
- Modify consumers of `surfaces` / `selectedTint` / `floatingShadow`:
  `src/notifications.tsx`, `src/components/Sidebar.tsx`,
  `src/pages/Container.tsx`, `src/pages/Verbose.tsx`,
  `src/components/container/LogsTab.tsx`,
  `src/components/console/ConsolePane.tsx`,
  `src/components/console/TerminalView.tsx`
- Modify: `holt/src/global.css` (colours move to the theme)
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Consumes: `Preferences`, `SchemeStyle` (Task 1).
- Produces (in `src/theme.ts`):
  - `type Mode = 'light' | 'dark'`
  - `interface HoltColors { console, base, container, high, highest, hovered, focusedField, errorField, selected, shadow: string }` (all strings)
    exposed as `theme.palette.surface` (module augmentation of
    `Palette`/`PaletteOptions`), so `sx` can say `bgcolor: 'surface.high'`.
  - `function schemeColors(accent: string, style: SchemeStyle, mode: Mode): { primary; onPrimary; secondary; tertiary; error; onSurface; onSurfaceVariant; outline; outlineVariant; surface: HoltColors }`
    (all `#RRGGBB`)
  - `function buildTheme(prefs: Preferences, mode: Mode): Theme`
  - keeps exporting `RADIUS`, `FORM_WIDTH`. `floatingShadow` becomes
    `HoltColors.shadow`: dark `0 6px 20px rgba(0,0,0,0.4)`, light
    `0 6px 20px rgba(0,0,0,0.16)`.

Mapping (spec's Builder's calls): `console`=surfaceContainerLowest,
`base`=surface, `container`=surfaceContainerLow, `high`=surfaceContainerHigh,
`highest`=surfaceContainerHighest; `hovered` = highest mixed with 8%
onSurface; `focusedField` = highest mixed with 10% primary; `errorField` =
highest mixed with 10% error; `selected` = primary at 16% alpha.
`palette.mode`=mode, `text.primary`=onSurface,
`text.secondary`=onSurfaceVariant, `divider`=outlineVariant, `info`=tertiary.
Success/warning: `Blend.harmonize(0xFF4CAF50 / 0xFFFF9800, seed)` then
tone 80 (dark) or 40 (light) in HCT. Scheme classes:
`new Scheme<Style>(Hct.fromInt(argbFromHex(accent)), mode === 'dark', 0)`.
Every hard-coded colour in the component overrides (Accordion hover
`#FFFFFF`, Switch `outline`/`outlineVariant`) comes from the scheme.
Scrollbar and required-asterisk rules move from `global.css` into
`MuiCssBaseline` `styleOverrides` using `outlineVariant`/`outline`/`error`.

- [ ] **Step 1: Write the failing test.** In the UI entry of `check.sh`
  import `buildTheme`, `schemeColors`, `DEFAULT_PREFERENCES`; assert:
  - `buildTheme(DEFAULT_PREFERENCES, 'dark').palette.mode === 'dark'` and
    its `palette.surface.base` is darker (lower luminance via MUI
    `getLuminance`) than the `'light'` theme's
  - for each of the 9 `SCHEME_STYLES`, `schemeColors('#00BCD4', s, 'dark')`
    returns `#RRGGBB` strings for every field
  - `schemeColors('#00BCD4','vibrant','dark').primary !== schemeColors('#E8638B','vibrant','dark').primary`
  - `schemeColors('#00BCD4','neutral','dark').primary !== schemeColors('#00BCD4','vibrant','dark').primary`
  - `ok   theme: every scheme style builds light and dark from the accent`
- [ ] **Step 2: Run** `bash otter/tests/holt/check.sh` — FAIL (no export).
- [ ] **Step 3: Implement** the builder; `main.tsx` temporarily renders
  `buildTheme(DEFAULT_PREFERENCES, 'dark')`. Replace every import of
  `surfaces`/`selectedTint`/`floatingShadow` with theme reads
  (`'surface.high'` in `sx`, `theme.palette.surface.*` in style callbacks
  and in `TerminalView` via `useTheme`). Remove `TERMINAL_BACKGROUND`.
- [ ] **Step 4: Run** the suite and `npm run build`; screenshot Home and a
  box page with the scratchpad rig — dark Neutral teal, no layout change.
- [ ] **Step 5: Commit** `feat(holt): holt's colours come from a material scheme of its accent`.

### Task 3: Preferences drive the live theme

**Files:**
- Create: `holt/src/preferences.tsx`
- Modify: `holt/src/main.tsx`, `holt/src/components/console/TerminalView.tsx`
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Consumes: `window.otter.preferences` (Task 1), `buildTheme`, `Mode`
  (Task 2).
- Produces:
  - `function PreferencesProvider({ children }): JSX.Element` — state
    seeded from `window.otter.preferences.initial`; renders
    `ThemeProvider` + `CssBaseline` with `buildTheme(prefs, mode)`.
  - `function usePreferences(): { prefs: Preferences; mode: Mode; update(patch: Partial<Preferences>): void }`
    — `update` sets state and calls `preferences.set`. The context's
    default value is `{ prefs: DEFAULT_PREFERENCES, mode: 'dark', update: () => {} }`
    so components mounted without the provider (existing tests) work.
  - `mode`: `prefs.theme` unless `auto`, then
    `matchMedia('(prefers-color-scheme: dark)')`, following its `change`
    event live.

Terminal: `TerminalView` sets `term.options.theme` (background =
`surface.console`, foreground = `text.primary`, cursor = primary,
selection = primary at 30%) and, in light mode, a light ANSI palette
(black `#1F2328`, red `#C62828`, green `#2E7D32`, yellow `#8D6E00`, blue
`#1565C0`, magenta `#8E24AA`, cyan `#00838F`, white `#6E7781`, bright
variants one step darker; dark mode keeps xterm's defaults), re-applied
when the theme changes without recreating the terminal.

- [ ] **Step 1: Write the failing test.** Mount `<PreferencesProvider>`
  with a stub `window.otter.preferences = { initial: {...DEFAULT_PREFERENCES, theme: 'auto'}, set }`
  and a stubbed `window.matchMedia` whose listener the test can fire;
  a probe child records `usePreferences().mode` and
  `getComputedStyle(document.body).backgroundColor`. Assert: starts
  `dark`; firing the media change to light → `light` and the body colour
  changes; `update({ theme: 'dark' })` → `dark` and `set` called once with
  `theme: 'dark'`. Print `ok   preferences: automatic follows the desktop live; changes save`.
- [ ] **Step 2: Run** — FAIL (no module).
- [ ] **Step 3: Implement** the provider and wire `main.tsx`; terminal
  theming as above.
- [ ] **Step 4: Run** suite + build; rig screenshot with
  `preferences.json` set to `{"theme":"light"}` — Home, a box page, the
  console (light terminal).
- [ ] **Step 5: Commit** `feat(holt): holt follows its theme, accent and style preferences, with a light theme`.

### Task 4: Fonts — built-ins and the user's fonts

**Files:**
- Create: `holt/electron/fonts.ts` (pure parser)
- Create: `holt/src/fonts.ts` (built-in list and CSS stacks)
- Modify: `holt/package.json`, lockfile (`@fontsource/fira-code`,
  `@fontsource/cascadia-code`, 400 weight imported in `main.tsx`)
- Modify: `holt/electron/main.ts`, `preload.ts`, `src/types.ts`
- Modify: `src/theme.ts` (typography + `theme.mono`), and mono consumers:
  `TerminalView.tsx`, `LogsTab.tsx:142`, `Verbose.tsx:12`,
  `Registry.tsx:299`, `Create.tsx:186,235`
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Produces (`electron/fonts.ts`):
  `interface SystemFont { family: string; mono: boolean }`,
  `function parseFcList(text: string): SystemFont[]` — input lines are
  `family|spacing` from `fc-list --format '%{family[0]}|%{spacing}\n'`;
  mono when spacing ≥ 90; de-duplicated case-insensitively keeping the
  first spelling (a family is mono if any of its lines is), blank
  families dropped, sorted case-insensitively.
- Produces (preload): `window.otter.fonts(): Promise<SystemFont[]>` —
  main runs `fc-list` once per call; spawn error or non-zero exit → `[]`.
- Produces (`src/fonts.ts`):
  `const BUILTIN_FONTS = { ui: ['Roboto'], mono: ['Fira Code', 'Cascadia Code'] } as const`,
  `function fontStack(family: string, kind: 'ui' | 'mono'): string` —
  quotes the family with `"` and `\` stripped, then falls back to
  `Roboto, sans-serif` or `"Fira Code", monospace`.
- Produces (theme): `typography.fontFamily = fontStack(prefs.uiFont,'ui')`,
  `theme.mono = fontStack(prefs.monoFont,'mono')` (augment `Theme`/
  `ThemeOptions` with `mono: string`).

- [ ] **Step 1: Write the failing tests.**
  - node driver (compiled alone like Task 1):
    `parseFcList('Fira Code|100\nNoto Sans|\nFira Code|100\n|0\nDejaVu Sans Mono|100\nnoto sans|0\n')`
    deep-equals `[{family:'DejaVu Sans Mono',mono:true},{family:'Fira Code',mono:true},{family:'Noto Sans',mono:false}]`;
    `parseFcList('')` → `[]`. Prints
    `ok   fonts: fc-list families parse, mono marked, duplicates merged`.
  - UI entry: `fontStack('My "Odd" Font','mono') === '"My Odd Font", "Fira Code", monospace'`;
    `buildTheme({...DEFAULT_PREFERENCES, uiFont: 'Gone Font'}, 'dark').typography.fontFamily`
    ends with `Roboto, sans-serif`. Prints
    `ok   fonts: any font name is quoted safely and falls back to a built-in`.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement**; replace the five scattered mono stacks with
  `theme.mono`; TerminalView updates `term.options.fontFamily` on change
  and refits.
- [ ] **Step 4: Run** suite + build; rig check that `fc-list` missing
  from the fake PATH gives `[]` (call `window.otter.fonts()` via CDP).
- [ ] **Step 5: Commit** `feat(holt): holt's interface and mono fonts are choosable, with built-ins`.

### Task 5: Animations and toasts can be turned off

**Files:**
- Modify: `holt/src/theme.ts`, `holt/src/notifications.tsx`
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Consumes: `usePreferences` (Task 3), `buildTheme` (Task 2).
- Behaviour: `prefs.animations === false` → `buildTheme` sets
  `transitions.create = () => 'none'`, `MuiButtonBase.defaultProps.disableRipple = true`,
  and a `MuiCssBaseline` rule `'*, *::before, *::after': { animation: 'none !important', transition: 'none !important' }`.
  `prefs.toasts === false` → `notify` still records into the panel list
  and badge, but never sets the toast.

- [ ] **Step 1: Write the failing tests** (UI entry):
  - mount `<Notifier />` inside a provider whose stub preferences have
    `toasts: false`; `notify('error','Hidden')` → no `[role="status"]`;
    the notification panel's count/badge reflects 1 entry. Print
    `ok   notifications: toasts off still records into the panel`.
  - with `animations: false`, a mounted `.holt-page` element's computed
    `animationName` is `none` and a `Button` renders no `.MuiTouchRipple-root`.
    Print `ok   animations: off stops holt's and MUI's motion`.
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** suite + build.
- [ ] **Step 5: Commit** `feat(holt): animations and notification toasts can be turned off`.

### Task 6: Settings page — Holt | Otter

**Files:**
- Create: `holt/src/pages/settings/OtterSettings.tsx` (today's
  `Settings.tsx` body, moved unchanged minus its `PageHeader`)
- Create: `holt/src/pages/settings/HoltSettings.tsx`
- Modify: `holt/src/pages/Settings.tsx` (header + switch + both views)
- Test: `otter/tests/holt/check.sh`

**Interfaces:**
- Consumes: `usePreferences`, `SCHEME_STYLES`, `schemeColors`,
  `BUILTIN_FONTS`, `fontStack`, `window.otter.fonts`, `isHexColor`.
- Layout:
  - `Settings.tsx`: `PageHeader`, then a small `ToggleButtonGroup`
    (`aria-label="Settings for"`, values `holt` / `otter`, labels "Holt" /
    "Otter", Holt selected first). Both views stay mounted; the inactive
    one is `display: none`, so unsaved Otter edits survive.
  - `HoltSettings.tsx`, three `Card`s like the Otter view:
    - **Appearance:** Theme (`ToggleButtonGroup` Automatic / Light /
      Dark); Accent (5 round 36px swatches with `aria-label` = preset name,
      selected one shows a check; a sixth "Custom" swatch wraps a hidden
      `<input type="color">`, and when custom is active a filled hex
      `TextField` `label="Hex"` shows, saving only when `isHexColor`, else
      `error` + helper "Use #RRGGBB"); Scheme style (`Select`, each
      `MenuItem` shows the label and a strip of four 12px dots:
      primary, secondary, tertiary, surface.highest from `schemeColors`
      for the current accent and mode).
    - **Fonts:** Interface font and Mono font, each an `Autocomplete`
      (built-ins first, then system fonts — all for interface, `mono`
      ones for mono); option shows the family and, for built-ins, a small
      `Chip` "Built-in"; the input renders in the chosen font.
    - **Behaviour:** switch rows "Animations" and "Show notification
      toasts" (helper: "Off: notifications only collect in the panel.")
      in the same row style as the Otter view.

- [ ] **Step 1: Write the failing test** (UI entry, stub
  `window.otter.preferences`, `window.otter.fonts = () => Promise.resolve([{family:'Noto Sans',mono:false},{family:'Iosevka',mono:true}])`,
  and `run` answering `settings --json` with the rig fixture shape):
  - mount `<Settings />` in `PreferencesProvider`; the group
    `[aria-label="Settings for"]` exists and "Holt" is pressed
  - click "Light" → `set` last called with `theme: 'light'`
  - click swatch `Rose` → `accent: '#E8638B'`
  - type `#12` into Hex → `set` not called again, field has `aria-invalid="true"`;
    type `#123456` → `accent: '#123456'`
  - open the Mono font list → options include "Fira Code" with a
    "Built-in" chip and "Iosevka" without one, and not "Noto Sans"
  - switch to Otter, edit a field, switch to Holt and back → the edit is
    still there
  - print `ok   settings: holt view saves each choice; otter edits survive the switch`
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** suite + build; rig screenshots of the Holt view in
  dark and light, the scheme menu open, the mono font list open.
- [ ] **Step 5: Commit** `feat(holt): settings has a holt view beside otter's`.
