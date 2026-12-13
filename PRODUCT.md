# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

A household: a handful of people on one home network. Most of them use VortexDL from a phone, usually right after they find a video in another app: they copy or share the link, paste it, pick a quality and go. One of them is the admin. The admin sets the server up, manages the accounts and yt-dlp, and saves files into media-library folders on the server, mostly from a desktop browser.

## Product Purpose

A self-hosted web front end for yt-dlp. Paste a link (one video or a whole playlist), choose quality and format, and the file either downloads to your device or, for admins, lands in a folder on the server. Success: a casual user goes from a copied link to a running download in a few seconds on a phone, and can see what is happening to every job without asking the admin.

## Positioning

It runs on your own server, for the people in your home: no ads, no accounts with a third party, files go straight to your device or your media library. yt-dlp is installed, verified and kept up to date by the app itself.

## Operating Context

- Links arrive from phone apps (share sheet, copy link) and from desktop browsers.
- Jobs run on the server; progress arrives live over Server-Sent Events. Finished device downloads wait on the server for 24 h (configurable) and download as one file or a zip. Each user has a quota.
- Admins pick a destination folder (from `DESTINATIONS`, e.g. Videos=/media/videos) and a subfolder; existing files are never overwritten.
- Admin screens: users, audit log, yt-dlp versions (update banner, pin, roll back), sessions.
- First run: a setup page creates the first admin. After that there is no sign-up; admins add users.

## Capabilities and Constraints

- Download options: video or audio; for video a quality (best, 2160p, 1080p, 720p, 480p, 360p) and container (MP4, MKV, WebM); for audio a format (original, MP3, AAC, Opus, FLAC, WAV) and bitrate (best, 320k, 256k, 192k, 128k), optional embedded subtitles, metadata and thumbnail.
- Job states: queued (including "Waiting for yt-dlp setup"), running (downloading, processing, moving to folder), finished (possibly with warnings such as skipped playlist entries), failed, canceled. Cancel, retry, delete.
- Accounts: cookie sessions, session list with sign-out, admin password reset, profile photos. No email, no 2FA.
- Decided (2026-12-12, not built yet): each job gets an identity from its thumbnail's colours. The server reads the thumbnail that yt-dlp reports, extracts a few colours, and sends them with the job; the UI shows them as a low-opacity field behind the item. Text contrast must not suffer. The UI still loads no remote images.
- Stack: Vue 3, vue-router, Pinia, Tailwind CSS v4, built with Vite and embedded in a single Go binary. Keep Vue and Tailwind.
- CSP: no inline `<script>` or `<style>`; images only from `'self'` and `data:`. Fonts must be self-hosted.
- Lightness matters: few dependencies, small bundle (see docs/frontend-slimming-plan.md).

## Brand Commitments

- The name **VortexDL** stays. Nothing else about the current look (tornado icon, blue/slate palette, themes) is binding.
- It must not look or feel like a media or streaming app (not Netflix, not YouTube). It is a tool for getting files, not for watching them.

## Evidence on Hand

- Decided (2026-12-13, 0.2.1): each job shows a small copy of its thumbnail beside the title. The server keeps a re-encoded JPEG of the thumbnail it already reads for the colours and serves it itself, so the UI still loads no remote images. Server-folder jobs show where they were saved on the server.
- No testimonials, user counts or benchmarks exist. Do not invent any.

## Product Principles

1. Link to download in seconds on a phone: the paste field and the start action come first.
2. Show the truth about every job: state, progress, size, where the file goes, and what went wrong, in plain words.
3. Casual users see only what they need; admin power stays available but out of their way.
4. It is your server: calm, trustworthy, no hype.

## Accessibility & Inclusion

Target WCAG 2.2 AA: text and control contrast, visible focus, full keyboard use on desktop, touch targets of at least 44 px on phones, status not shown by colour alone, and reduced-motion support.
