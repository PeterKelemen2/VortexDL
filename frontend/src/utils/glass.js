// Turns a job's thumbnail palette (["#rrggbb", ...] from the server) into the
// style of its glass pane: up to three radial colour fields, and the opacity
// of the frosted layer the text sits on. That opacity is solved per job, so
// every text colour on the pane keeps at least 4.5:1 contrast whatever the
// thumbnail's colours are.

// Must match the tokens in style.css.
const THEMES = {
  light: {
    pane: [248, 247, 244],
    frost: [248, 247, 244],
    fieldAlpha: 0.75,
    tint: 0.16,
    lightness: [0.45, 0.78],
    // ink, muted, and the state colours used on a job pane
    texts: ['#17181c', '#52555d', '#855400', '#a3122a', '#1e6b3a', '#1e4fa8'],
  },
  dark: {
    pane: [32, 34, 40],
    frost: [18, 19, 23],
    fieldAlpha: 0.85,
    tint: 0.4,
    lightness: [0.22, 0.42],
    texts: ['#f3f1ec', '#a9acb4', '#f2c25c', '#ff9c8f', '#9fdb8a', '#9db8f2'],
  },
}

const MIN_CONTRAST = 4.6 // a little over 4.5 for rounding and overlapping fields
const FIELD_SPOTS = [
  '70% 90% at 10% 25%',
  '60% 85% at 88% 15%',
  '70% 75% at 55% 115%',
  '45% 60% at 40% 0%',
]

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

function contrast(a, b) {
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
  if (s === 0) return [l * 255, l * 255, l * 255]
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
// theme, keeping its hue. A true grey stays grey: no hue is invented.
function asGlass(rgb, theme) {
  const [h, s, l] = rgbToHsl(rgb)
  const sat = s < 0.06 ? s : Math.min(0.85, s * 1.5 + 0.1)
  const [lo, hi] = theme.lightness
  return hslToRgb([h, sat, Math.min(hi, Math.max(lo, l))])
}

// Source-over compositing of `top` at `alpha` on `bottom`.
function over(top, alpha, bottom) {
  return top.map((c, i) => c * alpha + bottom[i] * (1 - alpha))
}

// The smallest frost opacity at which every text colour reads on every field colour.
function solveFrost(colors, frost, theme) {
  const texts = theme.texts.map(hexToRgb)
  // Fields overlap, so check each colour at the strength of two stacked fields.
  const peak = 1 - (1 - theme.fieldAlpha) ** 2
  const backdrops = [theme.pane, ...colors.map((c) => over(c, peak, theme.pane))]
  const ok = (alpha) =>
    backdrops.every((b) => {
      const surface = over(frost, alpha, b)
      return texts.every((t) => contrast(t, surface) >= MIN_CONTRAST)
    })
  let lo = 0.3
  let hi = 0.97
  if (ok(lo)) return lo
  for (let i = 0; i < 14; i++) {
    const mid = (lo + hi) / 2
    if (ok(mid)) hi = mid
    else lo = mid
  }
  return hi
}

const cache = new Map()

/**
 * Style for a job pane. Returns null when the job has no usable palette,
 * so the pane falls back to plain seeded glass.
 * @param {string[]|null|undefined} palette
 * @param {boolean} dark
 */
export function glassStyle(palette, dark) {
  const raw = (Array.isArray(palette) ? palette : []).map(hexToRgb).filter(Boolean).slice(0, 4)
  if (raw.length === 0) return null
  const key = `${dark ? 'd' : 'l'}:${raw.join('|')}`
  const hit = cache.get(key)
  if (hit) return hit

  const theme = dark ? THEMES.dark : THEMES.light
  const colors = raw.map((c) => asGlass(c, theme))
  // The frosted layer carries a little of the most colourful colour, so the
  // whole pane reads as its glass (the first colour is often a near-black).
  const vivid = colors.reduce((a, c) => (rgbToHsl(c)[1] > rgbToHsl(a)[1] ? c : a), colors[0])
  const frost = over(vivid, theme.tint, theme.frost).map(Math.round)
  const fields = colors.map(
    ([r, g, b], i) =>
      `radial-gradient(${FIELD_SPOTS[i]}, rgb(${r} ${g} ${b} / ${theme.fieldAlpha}), transparent 72%)`,
  )
  const style = {
    '--glass-fields': fields.join(', '),
    '--frost-rgb': frost.join(' '),
    '--frost-alpha': solveFrost(colors, frost, theme).toFixed(3),
  }
  cache.set(key, style)
  return style
}
