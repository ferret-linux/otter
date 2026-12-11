# Holt settings: a Holt page beside otter's

## Intent

Holt's Settings page only edits otter's configuration. The maintainer wants
Holt itself to be personal the way a Pixel is: choose the accent colour and
how strongly it tints the app, light or dark, the fonts, and turn off
motion and pop-up toasts. The look must stay flat Material 3 (see the Holt
look rules: no outlines, stripes or gradients, 8px corners everywhere).

## Goals

- Settings has a segmented switch at the top, **Holt | Otter**, the same
  control as Home's "Configured engine | All engines". Holt is shown
  first.
- **Otter** is today's page, unchanged.
- **Holt** offers:
  1. **Animations** on or off.
  2. **Notification toasts** on or off. Off: no toast appears; every
     notification still lands in the notification panel and its badge.
  3. **Fonts:** an interface font and a mono font.
  4. **Accent colour:** five presets and a custom colour.
  5. **Scheme style:** how the accent tints Holt. All nine Material styles:
     Neutral (default), Tonal spot, Vibrant, Expressive, Fidelity, Content,
     Monochrome, Rainbow, Fruit salad.
  6. **Theme:** Automatic (follows the desktop, live), Light, Dark. Holt
     gains a light theme.

## Non-goals

- No per-page or per-box theming, no theme import/export.
- No change to otter's settings or how they are saved.

## Anti-goals

- A light theme that is a hand-tuned afterthought, or colours that only
  roughly follow Material: everything comes from Material's own colour
  system.
- The default theme flashing before the chosen one on start.
- Outlines, stripes or gradients creeping back in for the new controls.

## Approaches

1. **Material's colour library, theme rebuilt from settings (chosen).**
   `@material/material-color-utilities` (Apache-2.0, the code Android uses
   for dynamic colour) turns the accent and scheme style into the full
   Material 3 colour set for light or dark. Holt maps it onto MUI's theme
   and rebuilds the theme whenever a setting or the desktop's light/dark
   preference changes. All nine styles come for free.
2. The same library with MUI's CSS-variable colour schemes holding light
   and dark at once. Smoother light/dark flips, but more machinery, and an
   accent or style change still rebuilds the theme. Rejected: complexity
   for little gain.
3. Hand-rolled colour maths. No dependency, but styles would be guesses
   and the light theme hand-tuned. Rejected: works against a real Material
   look.

## Decided by the maintainer

- Approach 1.
- Default scheme style: **Neutral**. All nine styles are offered.
- Fonts: some ship inside Holt and carry a **Built-in** marker: Roboto
  (interface), Fira Code and Cascadia Code (mono). The user's installed
  fonts, from `fc-list`, are listed too, without the marker. Roboto is
  the interface default.

## Builder's calls (proposed, correctable)

- **Defaults:** theme Automatic, accent otter teal `#00BCD4`, style
  Neutral, interface Roboto, mono Fira Code, animations on, toasts on.
- **Accent presets:** Teal `#00BCD4`, Blue `#4C8DF6`, Green `#4CAF50`,
  Purple `#8E6CEF`, Rose `#E8638B`. Shown as round swatches; the sixth
  swatch opens a colour picker for a custom colour (with a hex field).
- **Storage:** Holt's own `preferences.json` in its config folder
  (Electron `userData`, beside `consoleLayout.json`), read and written by
  the main process, validated on read; anything missing or invalid falls
  back to its default. Not otter's config.
- **No flash:** the preload reads preferences synchronously once at
  start, so the first render already uses them; the window's background
  colour is picked from the resolved light/dark mode.
- **Applying:** Holt settings apply and save immediately, no Save button
  (the Otter view keeps its Save row).
- **Theme mapping:** `surfaces` (console, base, container, high, highest)
  become Material's surface container tones of the chosen scheme
  (lowest, surface, low, high, highest) and are read from the theme, not
  imported as constants. Primary, secondary, error, outline and text come
  from the scheme. Success and warning keep fixed green/orange hues,
  harmonised toward the accent and toned for light or dark. Scrollbars and
  any other CSS colours use CSS variables set from the theme.
- **Terminals and logs** follow the theme (light in light mode), including
  xterm's colours, updated live.
- **Fonts:** the main process runs `fc-list : family spacing` once per
  request; families with monospace spacing are offered in the mono picker,
  all families in the interface picker. Built-ins are listed first with
  their marker; no `fc-list` means only built-ins. Pickers are searchable
  dropdowns; each picker's field renders in the chosen font. Mono applies
  to terminals, logs, Verbose and the monospace snippets in Registry and
  Create, from one theme value instead of the scattered font stacks.
- **Animations off:** MUI transitions and ripples are off and Holt's own
  keyframes (page fade, toast rise, panel open) do not run.
- **Holt view layout:** cards like the Otter view: *Appearance* (Theme as
  a segmented control, Accent swatches, Scheme style select with a small
  preview strip of the resulting tones), *Fonts*, *Behaviour*
  (animations, toasts as switch rows).

## Left to the builder

Exact component split, IPC channel names, the preview strip's design,
and test layout (tests go in `otter/tests/holt/check.sh`).
