// Turns a job's thumbnail palette (["#rrggbb", ...] from the server) into the
// background of its pane: a soft wash of its colours, behind the text.
//
// There is no frosted layer between the colours and the text. Instead each
// colour keeps its hue and as much chroma as it can, and its lightness (in
// OKLCH) is moved until every text colour used on a job pane reads on it at
// 4.5:1 or more: pale washes in the light theme, deep tones in the dark one.
// The blends between neighbouring colours, and the drained (desaturated)
// pane, are checked too, so contrast holds everywhere on the pane.

// Must match the tokens in style.css.
const THEMES = {
  light: {
    pane: [248, 247, 244],
    // Lightness is searched from `from` towards `to`: the first that reads wins.
    from: 0.86,
    to: 0.985,
    chroma: 0.07,
    // ink, muted, and the state colours used on a job pane
    texts: ['#17181c', '#52555d', '#855400', '#a3122a', '#1e6b3a', '#1e4fa8'],
    ruby: { l: 0.935, c: 0.03, h: 17 },
    muted: { from: 0.5, step: -0.01, c: 0.05 },
  },
  dark: {
    pane: [32, 34, 40],
    from: 0.36,
    to: 0.16,
    chroma: 0.065,
    texts: ['#f3f1ec', '#a9acb4', '#f2c25c', '#ff9c8f', '#9fdb8a', '#9db8f2'],
    ruby: { l: 0.27, c: 0.045, h: 17 },
    muted: { from: 0.7, step: 0.01, c: 0.045 },
  },
}

export const MIN_CONTRAST = 4.6 // a little over 4.5, for rounding
const STEP = 0.005
// Unlit panes (nothing to collect) keep a fifth of their chroma.
const UNLIT_CHROMA = 0.2
// The Drain: CSS saturate() amount on the other panes while one is open.
export const DRAIN = 0.1

// Where the second to fourth colours sit on the pane, as radial fields.
const FIELD_SPOTS = ['90% 140% at 100% 0%', '70% 120% at 0% 100%', '60% 110% at 70% 110%']

// ---- sRGB, WCAG contrast ----

function hexToRgb(hex) {
  const m = /^#?([0-9a-f]{6})$/i.exec(String(hex).trim())
  if (!m) return null
  const n = parseInt(m[1], 16)
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255]
}

const toLinear = (c) => {
  const s = c / 255
  return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
}
const fromLinear = (v) => {
  const s = v <= 0.0031308 ? v * 12.92 : 1.055 * v ** (1 / 2.4) - 0.055
  return Math.round(Math.min(1, Math.max(0, s)) * 255)
}

function luminance([r, g, b]) {
  return 0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b)
}

export function contrast(a, b) {
  const la = luminance(a)
  const lb = luminance(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}

// ---- OKLCH ----

function rgbToOklch([r, g, b]) {
  const R = toLinear(r)
  const G = toLinear(g)
  const B = toLinear(b)
  const l = Math.cbrt(0.4122214708 * R + 0.5363325363 * G + 0.0514459929 * B)
  const m = Math.cbrt(0.2119034982 * R + 0.6806995451 * G + 0.1073969566 * B)
  const s = Math.cbrt(0.0883024619 * R + 0.2817188376 * G + 0.6299787005 * B)
  const L = 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s
  const A = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s
  const Bb = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s
  const h = (Math.atan2(Bb, A) * 180) / Math.PI
  return { l: L, c: Math.hypot(A, Bb), h: h < 0 ? h + 360 : h }
}

// Linear sRGB of an OKLCH colour; may be out of gamut.
function oklchToLinear({ l, c, h }) {
  const a = c * Math.cos((h * Math.PI) / 180)
  const b = c * Math.sin((h * Math.PI) / 180)
  const L = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const M = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const S = (l - 0.0894841775 * a - 1.291485548 * b) ** 3
  return [
    4.0767416621 * L - 3.3077115913 * M + 0.2309699292 * S,
    -1.2684380046 * L + 2.6097574011 * M - 0.3413193965 * S,
    -0.0041960863 * L - 0.7034186147 * M + 1.707614701 * S,
  ]
}

// An OKLCH colour as sRGB, reducing chroma until it fits the gamut.
function oklchToRgb(color) {
  let c = color.c
  for (let i = 0; i < 40; i++) {
    const lin = oklchToLinear({ ...color, c })
    if (lin.every((v) => v >= -0.0005 && v <= 1.0005)) return lin.map(fromLinear)
    c *= 0.9
  }
  return oklchToLinear({ ...color, c: 0 }).map(fromLinear)
}

// ---- checks ----

function mix(a, b, t) {
  return a.map((v, i) => Math.round(v * (1 - t) + b[i] * t))
}

// CSS saturate(s) on an sRGB colour (the filter's matrix, on encoded values).
export function saturate([r, g, b], s) {
  const m = [
    [0.213 + 0.787 * s, 0.715 - 0.715 * s, 0.072 - 0.072 * s],
    [0.213 - 0.213 * s, 0.715 + 0.285 * s, 0.072 - 0.072 * s],
    [0.213 - 0.213 * s, 0.715 - 0.715 * s, 0.072 + 0.928 * s],
  ]
  return m.map((row) =>
    Math.round(Math.min(255, Math.max(0, row[0] * r + row[1] * g + row[2] * b))),
  )
}

// Every colour that can appear behind text on the pane: each colour, the
// blends between any two of them (the fields fade into each other and into
// the base), and all of those drained.
function surfaces(colors) {
  const out = [...colors]
  for (let i = 0; i < colors.length; i++) {
    for (let j = i + 1; j < colors.length; j++) {
      for (const t of [0.25, 0.5, 0.75]) out.push(mix(colors[i], colors[j], t))
    }
  }
  return [...out, ...out.map((c) => saturate(c, DRAIN))]
}

function readsOn(texts, colors) {
  return surfaces(colors).every((bg) => texts.every((t) => contrast(t, bg) >= MIN_CONTRAST))
}

// ---- the wash ----

// Move every colour's lightness, in step, from the theme's richest value
// towards its quietest, until every text reads on all of them.
function solveWash(lchs, theme) {
  const texts = theme.texts.map(hexToRgb)
  const dir = theme.to > theme.from ? 1 : -1
  for (let shift = 0; shift <= Math.abs(theme.to - theme.from) + 1e-9; shift += STEP) {
    const colors = lchs.map((x) => {
      // Each colour starts at its own lightness if that is already quieter.
      const start = dir > 0 ? Math.max(theme.from, x.l) : Math.min(theme.from, x.l)
      const l = Math.min(1, Math.max(0, start + dir * shift))
      return oklchToRgb({ l, c: x.c, h: x.h })
    })
    if (readsOn(texts, colors)) return colors
  }
  return lchs.map(() => theme.pane)
}

// Secondary text in the wash's main hue, at the first lightness that reads
// on the whole pane, so it belongs to the pane instead of being a grey.
function solveMuted(hue, colors, theme) {
  const { from, step, c } = theme.muted
  const all = surfaces(colors)
  for (let l = from; l > 0 && l < 1; l += step) {
    const muted = oklchToRgb({ l, c, h: hue })
    if (all.every((bg) => contrast(muted, bg) >= MIN_CONTRAST)) return muted
  }
  return hexToRgb(theme.texts[0])
}

const css = ([r, g, b]) => `rgb(${r} ${g} ${b})`

const cache = new Map()

/**
 * The background of a job pane.
 * - colors: the [r, g, b] colours on the pane (for tests); empty without a palette.
 * - muted: the [r, g, b] of secondary text, or null for the theme's own.
 * - style: CSS custom properties for the pane (empty without a palette).
 * @param {string[]|null|undefined} palette
 * @param {boolean} dark
 * @param {{ failed?: boolean, lit?: boolean }} [opts] a failed pane is washed in
 *   ruby; an unlit one (nothing to collect) keeps only a trace of its colours
 */
export function jobGlass(palette, dark, { failed = false, lit = true } = {}) {
  const raw = (Array.isArray(palette) ? palette : []).map(hexToRgb).filter(Boolean).slice(0, 4)
  const key = `${dark ? 'd' : 'l'}:${failed ? 'f' : ''}${lit ? 'l' : ''}:${raw.join('|')}`
  const hit = cache.get(key)
  if (hit) return hit

  const theme = dark ? THEMES.dark : THEMES.light
  let lchs
  if (failed) {
    lchs = [theme.ruby]
  } else {
    lchs = raw.map(rgbToOklch).map((x) => ({
      l: x.l,
      // Near-greys stay grey: no hue is invented.
      c: x.c < 0.02 ? x.c : Math.min(theme.chroma, x.c * 1.4) * (lit ? 1 : UNLIT_CHROMA),
      h: x.h,
    }))
  }

  let result = { colors: [], muted: null, style: {} }
  if (lchs.length) {
    const colors = solveWash(lchs, theme)
    // The main hue: the first colour with real chroma, else the first.
    const main = lchs.find((x) => x.c >= 0.03) ?? lchs[0]
    const muted = main.c >= 0.02 ? solveMuted(main.h, colors, theme) : null
    const [base, ...rest] = colors
    const fields = rest.map(
      (c, i) => `radial-gradient(${FIELD_SPOTS[i]}, ${css(c)}, ${css(c)} 15%, transparent 70%)`,
    )
    result = {
      colors,
      muted,
      style: {
        '--wash': [...fields, css(base)].join(', '),
        ...(muted ? { '--job-muted': css(muted) } : {}),
      },
    }
  }
  cache.set(key, result)
  return result
}

/** The text colours a job pane uses, per theme (for tests). */
export const PANE_TEXTS = {
  light: THEMES.light.texts.map(hexToRgb),
  dark: THEMES.dark.texts.map(hexToRgb),
}
