// Turns a job's thumbnail palette (["#rrggbb", ...] from the server) into its
// glass. The colours go into the transom, a strip of glass pieces set in lead
// across the top of the job pane, at full strength: no text sits there. The
// pane under it, where the text is, takes a small tint of the job's most
// colourful colour. That tint is solved per job and checked, so every text
// colour on the pane keeps at least 4.5:1 contrast whatever the thumbnail is.

// Must match the tokens in style.css.
const THEMES = {
  light: {
    pane: [248, 247, 244],
    // How strong the body tint may get, before the contrast check.
    maxTint: 0.14,
    // The lightness band of a transom piece.
    lightness: [0.4, 0.68],
    ruby: [163, 18, 42],
    // ink, muted, and the state colours used on a job pane
    texts: ['#17181c', '#52555d', '#855400', '#a3122a', '#1e6b3a', '#1e4fa8'],
  },
  dark: {
    pane: [32, 34, 40],
    maxTint: 0.2,
    lightness: [0.32, 0.56],
    ruby: [179, 32, 58],
    texts: ['#f3f1ec', '#a9acb4', '#f2c25c', '#ff9c8f', '#9fdb8a', '#9db8f2'],
  },
}

export const MIN_CONTRAST = 4.6 // a little over 4.5, for rounding
const TINT_STEP = 0.01

function hexToRgb(hex) {
  const m = /^#?([0-9a-f]{6})$/i.exec(String(hex).trim())
  if (!m) return null
  const n = parseInt(m[1], 16)
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255]
}

function channel(c) {
  const s = c / 255
  return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
}

function luminance([r, g, b]) {
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
}

export function contrast(a, b) {
  const la = luminance(a)
  const lb = luminance(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}

function rgbToHsl([r, g, b]) {
  const R = r / 255
  const G = g / 255
  const B = b / 255
  const max = Math.max(R, G, B)
  const min = Math.min(R, G, B)
  const l = (max + min) / 2
  if (max === min) return [0, 0, l]
  const d = max - min
  const s = l > 0.5 ? d / (2 - max - min) : d / (max + min)
  let h
  if (max === R) h = (G - B) / d + (G < B ? 6 : 0)
  else if (max === G) h = (B - R) / d + 2
  else h = (R - G) / d + 4
  return [h / 6, s, l]
}

function hslToRgb([h, s, l]) {
  if (s === 0) return [l * 255, l * 255, l * 255].map(Math.round)
  const q = l < 0.5 ? l * (1 + s) : l + s - l * s
  const p = 2 * l - q
  const f = (t) => {
    if (t < 0) t += 1
    if (t > 1) t -= 1
    if (t < 1 / 6) return p + (q - p) * 6 * t
    if (t < 1 / 2) return q
    if (t < 2 / 3) return p + (q - p) * (2 / 3 - t) * 6
    return p
  }
  return [f(h + 1 / 3) * 255, f(h) * 255, f(h - 1 / 3) * 255].map(Math.round)
}

// Thumbnails are often greyish or very dark. Strengthen each colour's
// saturation and bring its lightness into a band that reads as glass on this
// theme, keeping its hue, so a job has the same hues in both themes. A true
// grey stays grey: no hue is invented.
function asGlass(rgb, theme) {
  const [h, s, l] = rgbToHsl(rgb)
  const sat = s < 0.06 ? s : Math.min(0.85, s * 1.5 + 0.1)
  const [lo, hi] = theme.lightness
  return hslToRgb([h, sat, Math.min(hi, Math.max(lo, l))])
}

// Source-over compositing of `top` at `alpha` on `bottom`, rounded to what a
// browser paints.
function over(top, alpha, bottom) {
  return top.map((c, i) => Math.round(c * alpha + bottom[i] * (1 - alpha)))
}

function readable(surface, texts) {
  return texts.every((t) => contrast(t, surface) >= MIN_CONTRAST)
}

// The strongest tint of `color` over the pane at which every text colour still
// reads. The plain pane always passes (the tokens are chosen for it), so the
// result is always checked, never a guess.
function solveTint(color, theme) {
  const texts = theme.texts.map(hexToRgb)
  for (let t = theme.maxTint; t > 0; t -= TINT_STEP) {
    const surface = over(color, t, theme.pane)
    if (readable(surface, texts)) return surface
  }
  return theme.pane
}

// Secondary text on a tinted pane: the tint's own hue, softly saturated, at the
// first lightness that reads (lighter on dark panes, darker on light ones), so
// it belongs to the pane instead of being a neutral grey.
function mutedOn(surface, tint, theme, dark) {
  const [h, s] = rgbToHsl(tint)
  const sat = s < 0.06 ? 0 : Math.min(s, dark ? 0.32 : 0.4)
  for (let i = 0; i <= 60; i++) {
    const l = dark ? 0.5 + i * 0.008 : 0.46 - i * 0.007
    const muted = hslToRgb([h, sat, l])
    if (contrast(muted, surface) >= MIN_CONTRAST) return muted
  }
  return hexToRgb(theme.texts[0])
}

const cache = new Map()

/**
 * The glass of a job pane.
 * - pieces: the transom's colours as CSS colours, the most representative
 *   first; null when the job has no usable palette (the transom is clear glass).
 * - bg: the [r, g, b] of the pane under the text.
 * - muted: the [r, g, b] of secondary text on a tinted pane, else null.
 * - style: CSS custom properties for the pane.
 * @param {string[]|null|undefined} palette
 * @param {boolean} dark
 * @param {{ failed?: boolean, lit?: boolean }} [opts] a failed job's pane is
 *   tinted ruby; an unlit one (nothing to collect) isn't tinted at all
 */
export function jobGlass(palette, dark, { failed = false, lit = true } = {}) {
  const raw = (Array.isArray(palette) ? palette : []).map(hexToRgb).filter(Boolean).slice(0, 4)
  const key = `${dark ? 'd' : 'l'}:${failed ? 'f' : ''}${lit ? 'l' : ''}:${raw.join('|')}`
  const hit = cache.get(key)
  if (hit) return hit

  const theme = dark ? THEMES.dark : THEMES.light
  const pieces = raw.length ? raw.map((c) => asGlass(c, theme)) : null
  let tint = null
  if (failed) {
    tint = theme.ruby
  } else if (raw.length && lit) {
    // The thumbnail's most representative colour that has a real hue (the
    // palette comes most representative first), else its most colourful one.
    // Chosen before the theme adjusts lightness, so a job carries the same
    // hue in both themes.
    const hsl = raw.map(rgbToHsl)
    let i = hsl.findIndex(([, s, l]) => s >= 0.3 && l >= 0.12 && l <= 0.9)
    if (i < 0) i = hsl.reduce((best, c, j) => (c[1] > hsl[best][1] ? j : best), 0)
    tint = pieces[i]
  }
  const bg = tint ? solveTint(tint, theme) : theme.pane
  const muted = tint ? mutedOn(bg, tint, theme, dark) : null

  const result = {
    pieces: pieces && pieces.map(([r, g, b]) => `rgb(${r} ${g} ${b})`),
    bg,
    muted,
    style: tint
      ? { '--job-bg': `rgb(${bg.join(' ')})`, '--job-muted': `rgb(${muted.join(' ')})` }
      : {},
  }
  cache.set(key, result)
  return result
}

/** The text colours a job pane uses, per theme (for tests). */
export const PANE_TEXTS = {
  light: THEMES.light.texts.map(hexToRgb),
  dark: THEMES.dark.texts.map(hexToRgb),
}
