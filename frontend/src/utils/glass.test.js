// Run with: npm test (node --test, no dependencies).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { jobGlass, contrast, PANE_TEXTS } from './glass.js'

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

for (const dark of [false, true]) {
  const theme = dark ? 'dark' : 'light'
  test(`every text colour reads on every pane (${theme})`, () => {
    const next = rng(dark ? 7 : 3)
    const palettes = [...FIXED, ...Array.from({ length: 3000 }, () => randomPalette(next))]
    for (const palette of palettes) {
      for (const failed of [false, true]) {
        const { bg, muted } = jobGlass(palette, dark, { failed })
        if (muted) assert.ok(contrast(muted, bg) >= 4.5, `${theme} ${palette}: muted on ${bg}`)
        for (const text of PANE_TEXTS[theme]) {
          const c = contrast(text, bg)
          assert.ok(
            c >= 4.5,
            `${theme} ${palette} failed=${failed}: ${text} on ${bg} is ${c.toFixed(2)}`,
          )
        }
      }
    }
  })
}

test('the colours go to the transom at full strength', () => {
  const { pieces } = jobGlass(['#1b1f4a', '#f2a541', '#c4304b', '#5ec2d6'], true)
  assert.equal(pieces.length, 4)
  for (const p of pieces) assert.match(p, /^rgb\(\d+ \d+ \d+\)$/)
})

test('the body is tinted when the palette allows it', () => {
  const { bg } = jobGlass(['#3d7ea6', '#e8f1f5'], false)
  assert.notDeepEqual(bg, [248, 247, 244])
})

test('a job keeps its hue across themes', () => {
  const palette = ['#1b1f4a', '#f2a541', '#c4304b', '#5ec2d6']
  const hue = ([r, g, b]) => Math.atan2(Math.sqrt(3) * (g - b), 2 * r - g - b)
  const light = jobGlass(palette, false).bg
  const dark = jobGlass(palette, true).bg
  const diff = Math.abs(hue(light) - hue(dark))
  assert.ok(Math.min(diff, 2 * Math.PI - diff) < 0.6, `light ${light} vs dark ${dark}`)
})

test('no palette: clear glass, plain pane', () => {
  const g = jobGlass(null, true)
  assert.equal(g.pieces, null)
  assert.deepEqual(g.style, {})
})
