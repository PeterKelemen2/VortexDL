import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router from './router'
import { setUnauthorizedHandler } from './utils/api'
import { useAuthStore } from './stores/auth'
import './style.css'

const app = createApp(App)

app.use(createPinia())
app.use(router)

// A 401 from a session call, or the SSE `session_revoked` event: the session
// is gone. Forget the user and go to the login page.
setUnauthorizedHandler(() => {
  const auth = useAuthStore()
  if (!auth.user) return
  auth.clearSession()
  const current = router.currentRoute.value
  if (!current.meta.guestOnly) {
    router.push({
      name: 'login',
      query:
        current.meta.requiresAuth && current.fullPath !== '/'
          ? { redirect: current.fullPath }
          : undefined,
    })
  }
})

// Wait for the initial navigation (and its beforeEach guards, which include
// auth.init()) to complete before mounting. Without this, Vue renders the app
// before the guard has resolved, causing a brief flash of the login page.
router.isReady().then(() => {
  app.mount('#app')
  // Delay overlay removal until after requestAnimationFrame fires. rAF is a
  // macrotask, so it only runs after all pending microtasks have settled —
  // that includes any in-flight navigation redirect chains and Vue re-renders.
  // This means the overlay stays visible until the *final* route is painted.
  requestAnimationFrame(() => {
    const overlay = document.getElementById('loading-overlay')
    if (!overlay) return
    overlay.addEventListener('transitionend', () => overlay.remove(), { once: true })
    overlay.classList.add('fade-out')
  })
})
