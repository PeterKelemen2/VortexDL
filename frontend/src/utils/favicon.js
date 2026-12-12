// utils/favicon.js
import { createApp, defineComponent, h } from 'vue'

// Renders a Lucide icon to SVG and uses it as the favicon. It's a data: URL,
// not a blob: URL, because the CSP's img-src allows only 'self' and data:.
export async function setLucideFavicon(lucideIcon, { color = 'white', size = 32 } = {}) {
  const wrapper = defineComponent({
    render: () => h(lucideIcon, { size, color, strokeWidth: 2 }),
  })

  const app = createApp(wrapper)
  const container = document.createElement('div')
  app.mount(container)

  const svgEl = container.querySelector('svg')
  if (!svgEl) return

  svgEl.setAttribute('width', size)
  svgEl.setAttribute('height', size)

  const svgString = svgEl.outerHTML
  app.unmount()

  const href = `data:image/svg+xml,${encodeURIComponent(svgString)}`

  let link = document.querySelector("link[rel~='icon']")
  if (!link) {
    link = document.createElement('link')
    link.rel = 'icon'
    document.head.appendChild(link)
  }
  link.href = href
}
