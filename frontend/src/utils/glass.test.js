// Run with: npm test (node --test, no dependencies).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { jobGlass, contrast, saturate, DRAIN, PANE_TEXTS } from './glass.js'

// A small seeded generator, so a failure can be reproduced.
function rng(seed) {
  let s = seed >>> 0
  return () => {
    s = (s * 1664525 + 1013904223) >>> 0
    return s / 2 ** 32
  }
}

function randomPalette(next) {
  const n = 1 + Math.floor(next() * 4)
  return Array.from(
    { length: n },
    () =>
      '#' +
      Math.floor(next() * 0xffffff)
        .toString(16)
        .padStart(6, '0'),
  )
}

const FIXED = [
  ['#6fa33b', '#d8c27a', '#3a5f2a', '#a9cfe6'],
  ['#1b1f4a', '#f2a541', '#c4304b', '#5ec2d6'],
  ['#8a6a4a', '#d9cbb3', '#3d3a36'],
  ['#ffffff', '#000000'],
  ['#ff0000'],
  ['#ffff00', '#00ffff', '#ff00ff', '#00ff00'],
]

const mix = (a, b, t) => a.map((v, i) => Math.round(v * (1 - t) + b[i] * t))

// Every surface text can sit on: the colours, blends between them (finer than
// the solver checks), and the drained pane.
function surfaces(colors) {
  const out = [...colors]
  for (let i = 0; i < colors.length; i++)
    for (let j = i + 1; j < colors.length; j++)
      for (let t = 0.1; t < 1; t += 0.1) out.push(mix(colors[i], colors[j], t))
  return [...out, ...out.map((c) => saturate(c, DRAIN))]
}

for (const dark of [false, true]) {
  const theme = dark ? 'dark' : 'light'
  test(`every text colour reads everywhere on every pane (${theme})`, () => {
    const next = rng(dark ? 7 : 3)
    const palettes = [...FIXED, ...Array.from({ length: 1500 }, () => randomPalette(next))]
    for (const palette of palettes) {
      for (const opts of [{}, { failed: true }, { lit: false }]) {
        const { colors, muted } = jobGlass(palette, dark, opts)
        const texts = muted ? [...PANE_TEXTS[theme], muted] : PANE_TEXTS[theme]
        for (const bg of surfaces(colors)) {
          for (const text of texts) {
            const c = contrast(text, bg)
            assert.ok(
              c >= 4.5,
              `${theme} ${palette} ${JSON.stringify(opts)}: ${text} on ${bg} is ${c.toFixed(2)}`,
            )
          }
        }
      }
    }
  })
}

test('the wash keeps the palette’s hues and real colour', () => {
  const { colors } = jobGlass(['#1b1f4a', '#f2a541', '#c4304b', '#5ec2d6'], true)
  assert.equal(colors.length, 4)
  const spread = ([r, g, b]) => Math.max(r, g, b) - Math.min(r, g, b)
  assert.ok(
    colors.some((c) => spread(c) > 25),
    `too grey: ${JSON.stringify(colors)}`,
  )
})

test('an unlit pane is quieter than a lit one', () => {
  const spread = ([r, g, b]) => Math.max(r, g, b) - Math.min(r, g, b)
  const lit = jobGlass(['#3d7ea6'], false).colors[0]
  const unlit = jobGlass(['#3d7ea6'], false, { lit: false }).colors[0]
  assert.ok(spread(unlit) < spread(lit), `${unlit} vs ${lit}`)
})

test('secondary text takes the pane’s hue', () => {
  const { muted } = jobGlass(['#3d7ea6', '#e8f1f5'], false)
  const [r, , b] = muted
  assert.ok(b > r, `muted ${muted} should lean blue`)
})

test('no palette: the plain pane', () => {
  const g = jobGlass(null, true)
  assert.deepEqual(g.colors, [])
  assert.deepEqual(g.style, {})
})
