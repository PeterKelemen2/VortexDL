import { h, onUnmounted, shallowRef } from 'vue'

// A small router for the app's few fixed paths, in place of vue-router. It
// keeps the parts of vue-router's API that the app uses: useRouter,
// useRoute, onBeforeRouteLeave, <router-link> and <router-view>.
//
// A route is { path, name, meta } plus either `component` (in the main
// bundle) or `load` (a dynamic import, loaded on the first visit). Paths
// have no parameters. A path that matches no route shows `notFound`.

const START = { name: undefined, path: '/', fullPath: '', query: {}, hash: '', meta: {} }
const current = shallowRef(START)
const leaveGuards = new Set()
let router

// Query values stay readable in the address bar (`?redirect=/settings`),
// as with vue-router.
const encode = (value) =>
  encodeURIComponent(value).replace(/%(2F|3F|3A|3D|40|2C)/gi, decodeURIComponent)

function stringifyQuery(query = {}) {
  return Object.entries(query)
    .filter(([, value]) => value != null)
    .map(([key, value]) => `${encode(key)}=${encode(value)}`)
    .join('&')
}

export function createRouter({ routes, notFound, beforeEach, afterEach }) {
  const byName = new Map(routes.map((route) => [route.name, route]))
  const byPath = new Map(routes.map((route) => [route.path, route]))

  // Where `to` (a path string or { name | path, query, hash }) leads.
  function resolve(to) {
    if (typeof to === 'string') {
      const url = new URL(to, location.href)
      to = { path: url.pathname, query: Object.fromEntries(url.searchParams), hash: url.hash }
    }
    const path = to.name
      ? byName.get(to.name).path
      : (to.path ?? current.value.path).replace(/(.)\/+$/, '$1').toLowerCase()
    const record = byPath.get(path) ?? byName.get(notFound)
    const search = stringifyQuery(to.query)
    const hash = to.hash ?? ''
    return {
      name: record.name,
      path: record.path,
      fullPath: record.path + (search && `?${search}`) + hash,
      query: Object.fromEntries(new URLSearchParams(search)),
      hash,
      meta: record.meta ?? {},
      record,
    }
  }

  // history.state.position counts the app's history entries, so that a
  // cancelled back or forward move can be undone with history.go().
  let position = history.state?.position ?? 0
  let latest = 0
  let ignorePop = false
  let ready
  const readyPromise = new Promise((resolve, reject) => (ready = { resolve, reject }))

  async function navigate(
    to,
    { replace = false, delta = 0, popped = false, left = false, redirects = 0 } = {},
  ) {
    const id = ++latest
    const from = current.value
    const target = resolve(to)
    const initial = from === START
    const stale = () => id !== latest

    function cancel() {
      if (delta) {
        ignorePop = true
        position -= delta
        history.go(-delta)
      }
    }

    // Already there. After back/forward the address bar may still differ, so
    // a redirect from there goes on to replace the entry.
    if (!delta && !popped && target.fullPath === from.fullPath) return

    // Leaving the page: a component may hold the user here (unsaved changes).
    if (!left && target.record !== from.record) {
      for (const guard of leaveGuards) {
        if ((await guard(target, from)) === false) return cancel()
        if (stale()) return
      }
    }

    const result = await beforeEach(target, from)
    if (stale()) return
    if (result === false) return cancel()
    if (result && result !== true) {
      if (redirects > 10) throw new Error(`Redirect loop at ${target.fullPath}`)
      // After back/forward the browser is already on the new entry: replace it.
      return navigate(result, {
        replace: replace || initial || !!delta,
        popped: popped || !!delta,
        left: true,
        redirects: redirects + 1,
      })
    }

    const { record } = target
    if (!record.component) {
      try {
        record.component = (await record.load()).default
      } catch (err) {
        // Usually a new version was deployed and this chunk is gone: load
        // the page the normal way.
        if (initial) throw err
        location.assign(target.fullPath)
        return
      }
      if (stale()) return
    }

    if (!delta) {
      if (replace || initial) history.replaceState({ position }, '', target.fullPath)
      else history.pushState({ position: ++position }, '', target.fullPath)
    }
    current.value = target
    afterEach?.(target, from)
    ready.resolve()
  }

  window.addEventListener('popstate', (event) => {
    if (ignorePop) {
      ignorePop = false
      return
    }
    const next = event.state?.position
    if (next == null) {
      // A #fragment link made this entry; the page stays the same.
      history.replaceState({ position: ++position }, '')
      return
    }
    const delta = next - position
    position = next
    navigate(location.pathname + location.search + location.hash, { delta }).catch(console.error)
  })

  router = {
    currentRoute: current,
    resolve,
    push: (to) => navigate(to),
    replace: (to) => navigate(to, { replace: true }),
    back: () => history.back(),
    isReady: () => readyPromise,
    install(app) {
      app.component('RouterLink', RouterLink)
      app.component('RouterView', RouterView)
      navigate(location.pathname + location.search + location.hash).catch(ready.reject)
    },
  }
  return router
}

export const useRouter = () => router

// The current route. Its properties are reactive: `route.query.tab` in a
// computed or template updates on navigation.
const route = {}
for (const key of Object.keys(START)) {
  Object.defineProperty(route, key, { enumerable: true, get: () => current.value[key] })
}
export const useRoute = () => route

// Runs before navigating to another page while the calling component is
// mounted. Return false (or a promise of false) to stay.
export function onBeforeRouteLeave(guard) {
  leaveGuards.add(guard)
  onUnmounted(() => leaveGuards.delete(guard))
}

const RouterLink = {
  name: 'RouterLink',
  props: { to: { type: [String, Object], required: true } },
  setup(props, { slots }) {
    function onClick(event) {
      const target = event.currentTarget.getAttribute('target')
      if (event.metaKey || event.altKey || event.ctrlKey || event.shiftKey) return
      if (event.defaultPrevented || event.button !== 0 || /\b_blank\b/i.test(target)) return
      event.preventDefault()
      router.push(props.to)
    }
    return () => {
      const target = router.resolve(props.to)
      const active = target.record.name === current.value.name
      return h(
        'a',
        { href: target.fullPath, 'aria-current': active ? 'page' : undefined, onClick },
        slots.default?.(),
      )
    }
  },
}

const RouterView = () => {
  const component = current.value.record?.component
  return component ? h(component) : null
}
