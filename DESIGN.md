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
  lead: "#2a2c33"
  lead-night: "#050506"
  bar: "#1b1c21"
  bar-night: "#17181c"
  bar-ink: "#f3f1ec"
  bar-muted: "#b4b6bd"
  bar-muted-night: "#a9acb4"
  wall: "#d9dce1"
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
  pane: "3px"
  window: "6px"
  segment: "6px"
  control: "8px"
  full: "9999px"
spacing:
  lead: "3px"
  segment-lead: "2px"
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

The interface is a leaded window. Content sits on panes of glass, and thin lines of lead separate the panes. The app has its own glass, cobalt for the place where a download starts and amber for the one primary action and for live progress. Each job pane is lit in the colours of its own thumbnail, so a person knows a download by its colour before they read its title. The lead header and the lead bars are the same dark charcoal in both themes. Only the glass and the wall behind the window change with the theme.

The system is dense and calm. It is a tool for getting files, not a media app, so the panes never show pictures, only light. Depth comes from the lead and from inset highlights on the glass, not from stacked cards that float. State changes repaint a pane where it is. The layout does not move. Progress, size and time are shown to scale: the unlit part of a running pane is the part that has not downloaded yet.

The light theme is daylight through clear glass, with the lead still dark. The dark theme is the window at night, with panes lit from inside. Both themes ship, and the user switches between them from the account menu.

**Key Characteristics:**
- 3px lead gaps between 3px-radius panes, inside a 6px-radius lead window.
- Three app glasses: cobalt (start here), amber (do this, it is happening), ruby (it went wrong). Each job adds its own thumbnail glass.
- A frosted layer over every job's colours, with its opacity solved per job for text contrast.
- Figtree throughout, heavy weights (700 and 800) for headings and actions, tabular figures for every number.
- A charcoal lead header that stays the same in light and dark.

## Colors

Charcoal lead and warm clear glass, with three saturated app glasses and one borrowed glass per job.

### Primary
- **Amber Glass** (`amber`): The single primary action on a surface (Start download, Save file, Go to downloads), the progress bar fill, the selected segment, the active-tab underline, the focus ring, the text caret and the text selection. Text on amber is always the bar charcoal, never white. Amber as text uses `amber-text` (light) or `amber-text-night` (dark).

### Secondary
- **Cobalt Glass** (`cobalt`, `cobalt-light`, `cobalt-deep`): The form pane where a download starts, and the main pane of the sign-in and setup frames. It is a radial gradient from `cobalt-light` at the top left through `cobalt` to `cobalt-deep`. Links use `cobalt-text` (light) or `cobalt-text-night` (dark), underlined.

### Tertiary
- **Ruby Glass** (`ruby`, `ruby-hover`, `ruby-night`): Destructive actions and failures. Filled ruby is for a confirmed destructive action; elsewhere ruby is text only (`ruby-text`, `ruby-text-night`), as in Failed, Cancel and Log out.
- **Verdigris** (`ok-text`, `ok-text-night`): Text only, for finished states (Ready until, Saved to).

### Neutral
- **Lead** (`lead`, `lead-night`): The gaps and outer frame of every window, and the gaps between segments.
- **Bar Charcoal** (`bar`, `bar-night`): The fixed header, the heading bars inside windows, toasts and dialog title bars. `bar-ink` and `bar-muted` are its text.
- **Wall** (`wall`, `wall-night`): The page ground outside the windows.
- **Pane** (`pane`, `pane-night`) and **Sunken Pane** (`pane-sunken`, `pane-sunken-night`): Ordinary glass, and its hover and inset state.
- **Clear Glass** (`clear-glass`): Fields inside the cobalt pane, the bar text, and the fourth pane of the brand mark.
- **Ink, Muted, Faint**: Text on panes. Muted for metadata and progress lines, faint for placeholders and quiet icons only.
- **Line, Line Strong, Field Line**: Translucent charcoal (or translucent clear glass at night) for dividers, outlined buttons and field borders.

### Named Rules
**The Three Glasses Rule.** The app owns exactly three hues: cobalt, amber and ruby. Every other colour on screen comes from a job's thumbnail. Do not add a fourth app hue; a new state uses one of the three or the neutrals.

**The Amber Is Action Rule.** Amber means "do this" or "this is happening now". One amber button per surface. Amber is never decoration.

**The Solved Frost Rule.** Text never sits directly on a job's colour fields. It sits on a frosted layer tinted with the job's most saturated colour, and the layer's opacity is the smallest value at which every text colour used on a job pane holds at least 4.6:1 against every field colour at double strength. A new text colour on a job pane must be added to that solver before it ships.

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

Inside a window, panes stack in a single column with 3px of lead between them. Pane padding is 16px on phones and 20 to 24px on larger screens. Controls are 44px tall (40px for small buttons on fine pointers, always 44px on touch). Gaps between controls are 8px; between groups, 12 to 16px.

## Elevation & Depth

Depth is made of lead and light, not of floating cards. A pane is flat glass with a 1px inner highlight along its top edge and a hairline inner edge. The lead around it is what separates it from the next pane. Only things that float over the page (the account menu, toasts, dialogs and the auth frame) cast a soft outer shadow, and they are still windows with lead and panes inside.

### Shadow Vocabulary
- **Pane highlight** (`box-shadow: inset 0 1px 0 var(--pane-hi), inset 0 0 0 1px var(--pane-edge)`): Every ordinary pane.
- **Bar highlight** (`box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.06)`): Lead bars.
- **Cobalt highlight** (`box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.18), inset 0 0 0 1px rgb(255 255 255 / 0.05)`): The cobalt pane.
- **Amber highlight** (`box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.4)`): The primary button.
- **Float** (`box-shadow: 0 12px 32px rgb(0 0 0 / 0.35)`): Account menu and toasts.
- **Lift** (`box-shadow: 0 24px 60px rgb(0 0 0 / 0.25)` for the auth frame, `0.45` for dialogs): Large floating windows.

### Named Rules
**The Lead Not Shadow Rule.** Panes in a window are separated by 3px of lead, never by margins and drop shadows. An outer shadow is only for a window that floats above the page.

**The Unlit Glass Rule.** A running job is lit up to its progress. The part not yet downloaded is covered with the dim colour at 66% opacity, and its edge moves with the percent (0.8s, expo out).

**The Drain Rule.** When one job's details are open, every other job's colours drain to 10% saturation. Their text does not change.

## Shapes

Two radii carry the window: 6px for the lead window and 3px for the panes inside it, so the lead gap reads as a constant line around each pane. Controls (buttons, fields, the segmented control's frame) use 8px; segments inside it use 6px. Avatars, status dots and the progress bar are fully round. The brand mark is four rounded squares of glass in a lead frame. There are no other silhouettes and no decorative borders: lines are lead gaps, inset hairlines or translucent dividers.

## Components

### Buttons
Heavy-weight, compact, and pressed in by 1px on click.
- **Shape:** gently rounded (8px), 44px tall, 16px side padding; small 40px (44px on touch) with 12px padding; icon-only 40 or 44px square.
- **Primary:** amber glass with charcoal text and the amber top highlight. Hover lightens to `amber-hover`.
- **Secondary:** transparent with a 1px inset `line-strong` ring and ink text. Hover fills with sunken pane.
- **Ghost:** transparent, muted text. Hover fills with sunken pane and turns ink.
- **Danger:** filled ruby with white text, for the confirming button of a destructive dialog.
- **Danger quiet:** ruby text with the secondary ring; on hover it fills ruby with white text. For Cancel on a running job.
- **On dark:** clear-glass text with a 40% clear-glass ring, for buttons on bars and on cobalt.
- **Focus:** the global 2px amber outline at 2px offset. Disabled is 55% opacity.

### Segmented Control
Lead between segments and amber on the chosen one. The frame is the lead colour with a 2px gap and 2px padding, 8px radius; segments are 40px tall, 6px radius, 0.8125rem bold. On cobalt the segments are translucent clear glass with white text; the quiet variant on ordinary panes uses pane glass and ink. The selected segment is amber with charcoal text. Used for quality choice.

### Tabs and Navigation
- **Header:** fixed charcoal bar, 56px, with the four-pane mark, the wordmark, nav tabs and a round avatar button that opens the account menu (a small window).
- **Tabs:** 44px tall, 0.875rem semibold, muted (or `bar-muted` on bars). Hover and current turn ink (or `bar-ink`). The current tab gets a 2px amber underline inset 12px from each side. The same tab serves page nav, job filters (pressed state) and the settings section list, where the desktop column shows the current item as a 10% white fill instead of the underline.

### Inputs / Fields
- **Style:** white field (`field-night` at night), 1px `field-line` border, 8px radius, 44px tall, 0.9375rem text, faint placeholders.
- **Focus:** the border turns amber with a 3px amber glow at 35% (60% on cobalt).
- **On cobalt:** clear-glass fields with no border, charcoal text.
- **Disabled:** 60% opacity. Checkboxes and radios use amber as the accent colour.

### Window, Pane and Bar
- **Window:** a grid of panes on a lead ground, 3px gap and padding, 6px radius.
- **Pane:** ordinary glass, 3px radius, highlight shadow.
- **Bar:** a charcoal pane holding a heading, a live indicator or tabs.
- **Cobalt pane:** the app's own glass; white headline, `#e4eaf8` labels.

### Job Pane (signature)
Each download is a pane of glass in its thumbnail's colours. Up to four radial colour fields from the job's palette sit behind a frosted layer. Each colour's saturation is raised and its lightness is clamped into a band that reads as glass in the current theme; a true grey stays grey. The frost covers the whole pane evenly and carries a little of the most saturated colour (16% light, 40% dark), so the whole pane reads as that job's glass. A job with no palette shows neutral diagonal stripes (`seed-a` and `seed-b`, 12px). Inside: the status line (icon, stage, percent, time left, in the state colour), the title, a muted metadata line, a 6px round progress bar in amber on `line`, a muted progress line, and a row of small buttons with Details and Remove at the end. New panes slide in from 8px above over 0.5s; state changes repaint the pane in place.

### Toasts and Dialogs
Toasts are small charcoal bars in a lead frame, top right on desktop and top centre on phones, with an icon in the state colour. Dialogs are windows: a charcoal title bar with a close button, then a pane. On phones a dialog rises from the bottom with square bottom corners.

## Do's and Don'ts

### Do:
- **Do** build every new surface as a window: panes in a grid with 3px lead between them, a charcoal bar for its heading.
- **Do** use one amber button per surface, with charcoal text.
- **Do** give every changing number tabular figures.
- **Do** add any new text colour used on a job pane to the frost solver's list in both themes.
- **Do** keep touch targets at 44px and focus visible as the 2px amber outline.
- **Do** keep the header and bars charcoal in both themes; change only glass and wall with the theme.

### Don't:
- **Don't** show thumbnails or any pictures in a job pane; the job's identity is its colour, and the app loads no remote images.
- **Don't** put text straight on a job's colour fields without the solved frost layer.
- **Don't** add a fourth app hue, or use amber, cobalt or ruby as decoration.
- **Don't** separate panes with margins and drop shadows; outer shadows are only for floating windows.
- **Don't** let a state change move the layout; repaint the pane where it is.
- **Don't** use uppercase or letter-spaced labels above headings.
- **Don't** make it look like a streaming app: no poster grids, no thumbnail rows, no play-button affordances.
