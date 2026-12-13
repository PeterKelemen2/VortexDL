---
name: VortexDL
description: A self-hosted yt-dlp front end for a household, built as a leaded window of lit glass panes.
colors:
  cobalt: "#1e4fa8"
  cobalt-light: "#2a58b2"
  cobalt-deep: "#173e86"
  cobalt-text: "#1e4fa8"
  cobalt-text-night: "#9db8f2"
  amber: "#e8a317"
  amber-hover: "#f0b43a"
  amber-text: "#855400"
  amber-text-night: "#f2c25c"
  ruby: "#a3122a"
  ruby-hover: "#8a0f23"
  ruby-text: "#a3122a"
  ruby-night: "#b3203a"
  ruby-text-night: "#ff9c8f"
  ok-text: "#1e6b3a"
  ok-text-night: "#9fdb8a"
  lead: "#d3d6dc"
  lead-night: "#050506"
  header: "#fcfcfb"
  header-night: "#17181c"
  bar: "#eceef1"
  bar-night: "#17181c"
  bar-ink: "#17181c"
  bar-ink-night: "#f3f1ec"
  bar-muted: "#555860"
  bar-muted-night: "#a9acb4"
  wall: "#e4e6ea"
  wall-night: "#0b0c0e"
  pane: "#f8f7f4"
  pane-night: "#202228"
  pane-sunken: "#eceae5"
  pane-sunken-night: "#18191e"
  clear-glass: "#f3f1ec"
  field: "#ffffff"
  field-night: "#15161a"
  ink: "#17181c"
  ink-night: "#f3f1ec"
  muted: "#52555d"
  muted-night: "#a9acb4"
  faint: "#6a6d75"
  faint-night: "#8c8f97"
  line: "rgb(23 24 28 / 0.12)"
  line-strong: "rgb(23 24 28 / 0.28)"
  field-line: "rgb(23 24 28 / 0.3)"
typography:
  display:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "3.75rem"
    fontWeight: 800
    lineHeight: 1
    letterSpacing: "-0.03em"
    fontFeature: "\"tnum\""
  headline:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1.5rem"
    fontWeight: 800
    lineHeight: 1.33
    letterSpacing: "-0.02em"
  wordmark:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1.0625rem"
    fontWeight: 800
    letterSpacing: "-0.025em"
  title:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1rem"
    fontWeight: 700
    lineHeight: 1.375
    letterSpacing: "-0.01em"
  bar-heading:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 800
  body:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 400
    lineHeight: 1.43
  field:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 400
    lineHeight: 1.4
  button:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 700
    lineHeight: 1.1
  label:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.8125rem"
    fontWeight: 600
  status:
    fontFamily: "Figtree, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.8125rem"
    fontWeight: 700
    fontFeature: "\"tnum\""
rounded:
  pane: "16px"
  window: "20px"
  segment: "9px"
  control: "12px"
  small: "10px"
  full: "9999px"
spacing:
  lead: "4px"
  segment-lead: "3px"
  tight: "8px"
  pane-sm: "16px"
  pane-md: "20px"
  pane-lg: "24px"
components:
  button-primary:
    backgroundColor: "{colors.amber}"
    textColor: "{colors.bar}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: "44px"
  button-primary-hover:
    backgroundColor: "{colors.amber-hover}"
  button-secondary:
    backgroundColor: "transparent"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: "44px"
  button-secondary-hover:
    backgroundColor: "{colors.pane-sunken}"
  button-ghost:
    backgroundColor: "transparent"
    textColor: "{colors.muted}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: "40px"
  button-danger:
    backgroundColor: "{colors.ruby}"
    textColor: "#ffffff"
    rounded: "{rounded.control}"
    height: "44px"
  button-danger-hover:
    backgroundColor: "{colors.ruby-hover}"
  button-danger-quiet:
    backgroundColor: "transparent"
    textColor: "{colors.ruby-text}"
    rounded: "{rounded.control}"
    height: "40px"
  field:
    backgroundColor: "{colors.field}"
    textColor: "{colors.ink}"
    typography: "{typography.field}"
    rounded: "{rounded.control}"
    padding: "8px 12px"
    height: "44px"
  field-on-cobalt:
    backgroundColor: "{colors.clear-glass}"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    height: "44px"
  segment:
    backgroundColor: "rgb(243 241 236 / 0.16)"
    textColor: "#ffffff"
    rounded: "{rounded.segment}"
    height: "40px"
  segment-selected:
    backgroundColor: "{colors.amber}"
    textColor: "{colors.bar}"
  window:
    backgroundColor: "{colors.lead}"
    rounded: "{rounded.window}"
    padding: "{spacing.lead}"
  pane:
    backgroundColor: "{colors.pane}"
    textColor: "{colors.ink}"
    rounded: "{rounded.pane}"
    padding: "{spacing.pane-sm}"
  pane-bar:
    backgroundColor: "{colors.bar}"
    textColor: "{colors.bar-ink}"
    rounded: "{rounded.pane}"
  pane-cobalt:
    backgroundColor: "{colors.cobalt}"
    textColor: "#ffffff"
    rounded: "{rounded.pane}"
    padding: "{spacing.pane-md}"
  header:
    backgroundColor: "{colors.bar}"
    textColor: "{colors.bar-ink}"
    height: "56px"
---

# Design System: VortexDL

## Overview

**Creative North Star: "Leaded Light"**

The interface is a leaded window. Content sits on panes of glass, and thin lines of lead separate the panes. The app has its own glass, cobalt for the place where a download starts and amber for the one primary action and for live progress. Each job pane is washed in the colours of its own thumbnail, so a person knows a download by its colour before they read its title. In the light theme the lead is a light grey and the header and bars are light; at night the lead is near-black and the header and bars charcoal.

The system is dense and calm. It is a tool for getting files, not a media app: a pane shows one small picture of its video, beside the title, and otherwise only light. Depth comes from the lead and from inset highlights on the glass, not from stacked cards that float. State changes repaint a pane where it is. The layout does not move. Progress, size and time are shown to scale: the part of a running job's wash that has not downloaded yet fades back to plain pane, and a pane keeps its full colour only while there is something to collect.

The light theme is daylight through clear glass, with the lead still dark. The dark theme is the window at night, with panes lit from inside. Both themes ship, and the user switches between them from the account menu.

**Key Characteristics:**
- 4px lead gaps between 16px-radius panes, inside a 20px-radius lead window: soft, rounded glass.
- Three app glasses: cobalt (start here), amber (do this, it is happening), ruby (it went wrong). Each job adds its own thumbnail glass.
- A soft wash of the job's colours behind the text, with each colour's lightness solved so every text colour reads on it directly.
- Figtree throughout, heavy weights (700 and 800) for headings and actions, tabular figures for every number.
- A header and bars that follow the theme: near-white with a grey line by day, charcoal at night.

## Colors

Charcoal lead and warm clear glass, with three saturated app glasses and one borrowed glass per job.

### Primary
- **Amber Glass** (`amber`): The single primary action on a surface (Start download, Save file, Go to downloads), the progress bar fill, the selected segment, the active-tab underline, the focus ring on dark and cobalt surfaces, the text caret and the text selection. On light panes and the light wall the focus ring is `amber-text` (`--focus`), because amber itself is only about 2:1 there. Text on amber is always the bar charcoal, never white. Amber as text uses `amber-text` (light) or `amber-text-night` (dark).

### Secondary
- **Cobalt Glass** (`cobalt`, and the `form-*` tokens): The form pane where a download starts, and the main pane of the sign-in and setup frames. By day a soft cobalt tint (a radial from `#f2f6fd` at the top left to `#e8eefa`) with the heading in cobalt and charcoal text; at night a quiet navy (`#222d44` to `#1a2232`) with clear-glass text. Fields on it are ordinary fields. Cobalt itself is kept for the heading, links and small accents, never a large saturated block.

### Tertiary
- **Ruby Glass** (`ruby`, `ruby-hover`, `ruby-night`): Destructive actions and failures. Filled ruby is for a confirmed destructive action; elsewhere ruby is text only (`ruby-text`, `ruby-text-night`), as in Failed, Cancel and Log out.
- **Verdigris** (`ok-text`, `ok-text-night`): Text only, for finished states (Ready until, Saved to).

### Neutral
- **Lead** (`lead`, `lead-night`): The gaps and outer frame of every window: light grey by day, near-black at night.
- **Header and Bars** (`header`, `bar`, and their `-night` values): The fixed header (near-white with a grey bottom line by day) and the heading bars inside windows and dialogs (light grey by day); both charcoal at night. `bar-ink` and `bar-muted` are their text. Toasts stay charcoal in both themes.
- **Wall** (`wall`, `wall-night`): The page ground outside the windows.
- **Pane** (`pane`, `pane-night`) and **Sunken Pane** (`pane-sunken`, `pane-sunken-night`): Ordinary glass, and its hover and inset state.
- **Clear Glass** (`clear-glass`): Text on the night form pane, the bar text at night, and the fourth pane of the brand mark.
- **Ink, Muted, Faint**: Text on panes. Muted for metadata and progress lines, faint for placeholders and quiet icons only.
- **Line, Line Strong, Field Line**: Translucent charcoal (or translucent clear glass at night) for dividers, outlined buttons and field borders.

### Named Rules
**The Three Glasses Rule.** The app owns exactly three hues: cobalt, amber and ruby. Every other colour on screen comes from a job's thumbnail. Do not add a fourth app hue; a new state uses one of the three or the neutrals.

**The Amber Is Action Rule.** Amber means "do this" or "this is happening now". One amber button per surface. Amber is never decoration.

**The Solved Wash Rule.** A job's colours are the pane's background, with no frosted layer and no strips. Each colour keeps its hue and as much chroma as it can (OKLCH, capped at 0.07 light and 0.065 dark), and its lightness is moved, all colours together, from the theme's richest value (L 0.86 light, 0.36 dark) until every text colour used on a job pane holds at least 4.6:1 on every colour, on the blends between them, and on the drained pane. Secondary text takes the wash's main hue, solved the same way. A new text colour on a job pane must be added to the solver's list before it ships; `npm test` checks thousands of random palettes.

## Typography

**Display Font:** Figtree (with ui-sans-serif, system-ui, sans-serif)
**Body Font:** Figtree (the same family)

**Character:** One self-hosted geometric sans, variable from 400 to 800. Hierarchy comes from weight and size, not from a second family. Headings are heavy and slightly tight; body text stays regular.

### Hierarchy
- **Display** (800, 3.75rem, line-height 1, -0.03em, tabular): The status code on the 404 and 403 pages, in amber text. Nowhere else.
- **Headline** (800, 1.5rem, -0.02em): The one page heading: Download, the sign-in and setup titles, the Settings section title.
- **Wordmark** (800, 1.0625rem, -0.025em): "VortexDL" next to the brand mark in the header and the auth frame.
- **Title** (700, 1rem, line-height 1.375): Job titles (two lines at most), dialog titles, empty-state headings.
- **Bar Heading** (800, 0.9375rem): Headings inside a lead bar, such as "Your downloads".
- **Body** (400, 0.875rem): Descriptions, messages, error text. Long prose stays within 65ch (`max-w-prose`).
- **Field** (400, 0.9375rem, line-height 1.4): Text inside inputs and selects.
- **Button** (700, 0.9375rem; 0.875rem on small buttons).
- **Label** (600, 0.8125rem): Form labels, above the field, sentence case.
- **Status** (700, 0.8125rem, tabular): The status line of a job (stage, percent, time left). Metadata lines use the same size at 400 in muted.

### Named Rules
**The Tabular Figures Rule.** Every number that changes or is compared (percent, time left, sizes, speed, page counts, quotas) uses tabular figures, so live values do not shift the line.

**The Sentence Case Rule.** Labels, buttons, tabs and headings are sentence case. There is no uppercase label style in this system.

## Layout

The app is a fixed 56px charcoal header over the wall, with content in a centred column of at most 72rem (`max-w-6xl`); wide settings sections use 80rem. Below 640px the windows run edge to edge with square corners and no outer padding, so the phone screen reads as one tall window. From 640px the windows get 16px side padding, 24px top padding, 16px between windows, and their 6px corners.

On the Download page at 1024px and above the layout is two columns: the cobalt form window (27rem) on the left, sticky under the header, and the jobs window on the right. Settings uses a 13rem section column on the left (a wrapping strip of tabs on phones) and the section window on the right.

Inside a window, panes stack in a single column with 4px of lead between them. Pane padding is 16px on phones and 20 to 24px on larger screens. Controls are 44px tall (40px for small buttons on fine pointers, always 44px on touch). Gaps between controls are 8px; between groups, 12 to 16px.

## Elevation & Depth

Depth is made of lead and light, not of floating cards. A pane is flat glass with a 1px inner highlight along its top edge and a hairline inner edge. The lead around it is what separates it from the next pane. Only things that float over the page (the account menu, toasts, dialogs and the auth frame) cast a soft outer shadow, and they are still windows with lead and panes inside.

### Shadow Vocabulary
- **Pane highlight** (`box-shadow: inset 0 1px 0 var(--pane-hi), inset 0 0 0 1px var(--pane-edge)`): Every ordinary pane.
- **Bar highlight** (`box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.06)`): Lead bars.
- **Cobalt highlight**: retired; the form pane uses the ordinary pane highlight.
- **Amber highlight** (`box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.4)`): The primary button.
- **Float** (`box-shadow: 0 12px 32px rgb(0 0 0 / 0.35)`): Account menu and toasts.
- **Lift** (`box-shadow: 0 24px 60px rgb(0 0 0 / 0.25)` for the auth frame, `0.45` for dialogs): Large floating windows.

### Named Rules
**The Lead Not Shadow Rule.** Panes in a window are separated by 4px of lead, never by margins and drop shadows. An outer shadow is only for a window that floats above the page.

**The Unlit Glass Rule.** Full colour means there are files to collect. A running job's wash is lit up to its progress: beyond it the pane fades (over 3rem) back to the dim colour at 70%, and the edge moves with the percent (0.8s, expo out). A finished job with files waiting (or saved to a server folder) keeps its full wash. Queued, canceled and expired jobs keep a fifth of their chroma, so the list quiets as things expire. A failed pane is washed in pale ruby (dark: deep ruby) instead of its palette.

**The Drain Rule.** When one job's details are open, every other job's wash drains to 10% saturation (a CSS filter on the wash layer, included in the contrast check). Their text stays readable.

## Shapes

The shapes are rounded and nested: 20px for the lead window and 16px for the panes inside it (the window's radius less its 4px padding), so the lead gap reads as an even line around each pane. Controls (buttons, fields, the segmented control's tray) use 12px; small buttons and tabs 10px; segments inside the tray 9px; chips inside a field 8px; notes and small badges 6 to 10px. On phones the windows run edge to edge with square outer corners, while the panes inside stay rounded. The radii live in `@theme` (`--radius-window`, `--radius-pane`, `--radius-control`, `--radius-small`), and Tailwind's `rounded`, `-md`, `-lg` and `-xl` are mapped onto the same scale. Avatars, status dots and the progress bar are fully round. The brand mark is four rounded squares of glass in a lead frame. There are no other silhouettes and no decorative borders: lines are lead gaps, inset hairlines or translucent dividers.

## Components

### Buttons
Heavy-weight, compact, and pressed in by 1px on click.
- **Shape:** rounded (12px), 44px tall, 16px side padding; small 40px (44px on touch), 10px radius, 14px padding; icon-only 40 or 44px square.
- **Primary:** amber glass with charcoal text and the amber top highlight. Hover lightens to `amber-hover`.
- **Secondary:** transparent with a 1px inset `line-strong` ring and ink text. Hover fills with sunken pane.
- **Ghost:** transparent, muted text. Hover fills with sunken pane and turns ink.
- **Danger:** filled ruby with white text, for the confirming button of a destructive dialog.
- **Danger quiet:** ruby text with the secondary ring; on hover it fills ruby with white text. For Cancel on a running job.
- **On the form pane:** ordinary secondary buttons (Browse) and a soft chip for Paste (`form-chip`).
- **Focus:** the global 2px outline in `--focus` at 2px offset: `amber-text` on light surfaces, amber at night. Disabled is 55% opacity.

### Segmented Control
A tray with a 3px gap and 3px padding, 12px radius, and amber on the chosen segment; segments are 40px tall, 9px radius, 0.8125rem bold. On the form pane the tray is a faint cobalt tint with white segments by day, and a dark tray with faintly lit segments at night (`seg-*` tokens). On an ordinary pane (`seg-quiet`) the tray is the lead colour and the segments are pane colour. The focus ring is the `--focus` outline. The Video / Audio switch at the top of the form is the large size (`seg-lg`: 44px, 0.875rem, an icon before the label); the quality or bitrate tray under it follows the choice. A tray that doesn't apply (a bitrate for Original, FLAC or WAV) is disabled at half opacity with a one-line reason under it.

### Tabs and Navigation
- **Header:** fixed charcoal bar, 56px, with the four-pane mark, the wordmark, nav tabs and a round avatar button that opens the account menu (a small window).
- **Tabs:** 44px tall, 0.875rem semibold, muted (or `bar-muted` on bars). Hover and current turn ink (or `bar-ink`). The current tab gets a 2px amber underline inset 12px from each side. The same tab serves page nav, job filters (pressed state) and the settings section list, where the desktop column shows the current item as a 10% white fill instead of the underline.

### Inputs / Fields
- **Style:** white field (`field-night` at night), 1px `field-line` border, 12px radius, 44px tall, 0.9375rem text, faint placeholders.
- **Focus:** the border and a 1px ring turn the focus colour (`--focus`).
- **On the form pane:** the same fields as everywhere else.
- **Disabled:** 60% opacity. Checkboxes and radios use amber as the accent colour.

### Window, Pane and Bar
- **Window:** a grid of panes on a lead ground, 4px gap and padding, 20px radius (square on phones).
- **Pane:** ordinary glass, 16px radius, highlight shadow.
- **Bar:** a charcoal pane holding a heading, a live indicator or tabs.
- **Form pane:** the soft cobalt tint (navy at night); cobalt heading by day, `form-muted` for hints and leads.

### Job Pane (signature)
Each download is a pane washed in its thumbnail's colours. The first (most representative) colour fills the pane; the others sit as large radial fields at the top right, bottom left and bottom centre, fading into it. Lightness and chroma are solved per job (see the Solved Wash Rule): pale washes by day, deep tones at night, a true grey staying grey. A job with no palette is the plain pane. Inside: a 16:9 thumbnail frame on the left (6.5rem, 8.5rem from 40rem; a video or music icon until the thumbnail exists; desaturated like the wash when the pane is quiet or drained), and beside it the status line (icon, stage, percent, time left, in the state colour), the title (the link without its scheme until yt-dlp reports a title), a metadata line in the wash's hue (uploader, options, size), for a server-folder job its path on the server (cut from the start so the name stays visible), a 6px round progress bar in amber on `line`, a progress line, and a row of small buttons with Details and Remove at the end. Saving to this device is the amber Save file; a job saved to a server folder offers a secondary "Save a copy". A failure that retrying can't fix offers Remove instead of Retry. In its last two hours a device file's status reads "Expires in 40 min" in amber text. New panes slide in from 8px above over 0.5s; state changes repaint the pane in place.

### Toasts and Dialogs
Toasts are small charcoal bars in a near-black frame in both themes, top right on desktop and bottom centre on phones (above the safe area, clear of the job being read), with an icon in the state colour. Dialogs are windows: a charcoal title bar with a close button, then a pane. On phones a dialog rises from the bottom with square bottom corners. Tab stays inside an open dialog, and a confirmation names the job and the consequence ("Remove download", not "OK").

## Do's and Don'ts

### Do:
- **Do** build every new surface as a window: panes in a grid with 4px lead between them, a bar for its heading, radii from the rounded scale.
- **Do** use one amber button per surface, with charcoal text.
- **Do** give every changing number tabular figures.
- **Do** add any new text colour used on a job pane to the wash solver's list in both themes, and run `npm test`.
- **Do** keep touch targets at 44px and focus visible as the 2px `--focus` outline (amber on dark surfaces, amber text on light ones).
- **Do** keep separators light grey in the light theme; dark lines belong to the night theme only.

### Don't:
- **Don't** show any picture in a job pane except its one small thumbnail (served by VortexDL itself; the app loads no remote images). The job's identity is still its colour.
- **Don't** put a job's colours in strips, bands or edges; they are the pane's background, solved for contrast.
- **Don't** give full colour to a pane that has nothing to collect.
- **Don't** add a fourth app hue, or use amber, cobalt or ruby as decoration.
- **Don't** separate panes with margins and drop shadows; outer shadows are only for floating windows.
- **Don't** let a state change move the layout; repaint the pane where it is.
- **Don't** use uppercase or letter-spaced labels above headings.
- **Don't** make it look like a streaming app: no poster grids, no thumbnail rows, no play-button affordances.
