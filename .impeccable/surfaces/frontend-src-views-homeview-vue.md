---
version: 1
slug: "frontend-src-views-homeview-vue"
primary_target: "frontend/src/views/HomeView.vue"
related_targets: ["frontend/src/App.vue","frontend/src/style.css"]
---

# Surface brief: VortexDL app shell and Download page

Scope: the whole signed-in app (shell, Download page with job list), carried later to Settings, Login/Setup, and the 404/403 pages. Mode: Operate. Phone first (household members pasting links); desktop for the admin.

Task: paste a link, choose quality/format/destination, start; then watch every job's state, progress, size, destination, and errors, and save or retry. States that must read: queued (incl. waiting for yt-dlp), downloading, processing, moving to folder, finished (with warnings), ready-until expiry, failed, canceled.

Constraint from the user (pinned): every job carries a low-opacity colour field made from its thumbnail's colours, giving each item an identity, and text contrast must never suffer. Needs backend support: the server takes the thumbnail from yt-dlp's metadata, extracts 3 to 4 colours, and sends them with the job (CSP stays: colours are data, no remote images).

## Direction contract

THESIS: The job list is a leaded window: every download is a pane of glass lit in its own thumbnail's colours. Refuses the category default of grey cards with status badges on a slate dashboard.

OWN-WORLD: Lead-came charcoal frame (#0E0F12 lines, #1B1C21 bars), panes separated by 3px lead gaps with a 1px top highlight. App's own glass: cobalt (#1E4FA8) for the form pane, amber (#E8A317) for the primary action and live progress, ruby (#A3122A) family for errors, clear glass (#F3F1EC) for inputs. Each job pane: 3 radial fields from its thumbnail palette over #2A2C33; text sits on a frosted layer. Figtree, tabular figures. Rounded 3px panes, 8px controls.

STORY: A household member sees one cobalt pane that says "paste here", pastes, taps amber Start, and the new pane appears on top and lights up as it downloads. They recognise each job by its colours before reading it, then save it.

FIRST VIEWPORT: Phone 390 wide: 56px lead header with the four-pane mark, wordmark and avatar. Cobalt form pane: "Download" heading, paste field with Paste button, six-way quality segmented control, format and save-to selects, full-width amber Start download. Lead bar "Your downloads" with quota. Then job panes: the running job's colour field is lit up to its progress and dimmed beyond, with stage, percent, time left, MB, speed, and a bar. Desktop: form pane left, window of jobs right.

FORM: Leaded Light (stained glass), position 6 of the grounded list, re-roll 1. seed:9f5a3de844249c3a. Raises: per-item frosted layer opacity solved for 4.5:1 contrast (acetate manual); state changes restyle a pane in place, layout never jumps (split-flap); progress, size and time drawn to scale (labanotation); opening one pane dims the others (title wall).

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

## Open decisions
- Light theme: the world is dark-first; whether a light variant ships is open.
- How the colour palette is extracted (server side in Go, from the thumbnail yt-dlp reports) and what a job without a thumbnail shows (a neutral textured glass).
