import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api } from '@/utils/api'

// Session state. The session itself is an HttpOnly cookie that JS never sees:
// `GET /auth/me` answers whether one exists.
export const useAuthStore = defineStore('auth', () => {
  const user = ref(null)
  const initialized = ref(false)
  // GET /auth/setup: { needs_setup, registration_open, email_enabled }
  const setup = ref({ needs_setup: false, registration_open: false, email_enabled: false })

  const isAuthenticated = computed(() => !!user.value)
  const isAdmin = computed(() => user.value?.role === 'admin')

  let initPromise = null
  let _transientFailCount = 0

  async function init() {
    if (initialized.value) return
    if (!initPromise) initPromise = _doInit()
    return initPromise
  }

  async function _doInit() {
    try {
      const [setupStatus, me] = await Promise.all([
        api.getSetupStatus(),
        api.getCurrentUser({ probe: true }).catch((err) => {
          // 401: no session. Anything else is a real failure.
          if (err?.status === 401) return null
          throw err
        }),
      ])
      setup.value = setupStatus
      user.value = me
      initialized.value = true
      _transientFailCount = 0
    } catch {
      // Transient failure (network error, AbortError from a rapid F5 reload, 5xx).
      // Do NOT mark initialized — App.vue keeps showing the spinner instead of
      // flashing the login page. Reset initPromise so the next navigation guard
      // retries. After 3 consecutive failures, give up (backend is down) and
      // fall through to the login page.
      _transientFailCount++
      initPromise = null
      if (_transientFailCount >= 3) {
        _transientFailCount = 0
        initialized.value = true
      }
    }
  }

  async function refreshSetup() {
    try {
      setup.value = await api.getSetupStatus()
    } catch {
      // keep the last known value
    }
    return setup.value
  }

  async function refreshUser() {
    user.value = await api.getCurrentUser()
    return user.value
  }

  async function login(username, password) {
    const res = await api.login(username, password)
    user.value = res.user
    initialized.value = true
    initPromise = null
    return res.user
  }

  // Returns the RegisterResponse: { user, logged_in, verification_required }.
  async function register({ username, password, email }) {
    const payload = { username, password }
    if (email) payload.email = email
    const res = await api.register(payload)
    if (res.logged_in) {
      user.value = res.user
      initialized.value = true
      initPromise = null
    }
    await refreshSetup()
    return res
  }

  async function logout() {
    try {
      await api.logout()
    } catch {
      // best effort: the cookie is cleared server-side, the state here anyway
    }
    clearSession()
  }

  // Forget the user without a server call (the session already ended).
  function clearSession() {
    user.value = null
    initPromise = null
    initialized.value = true
    _transientFailCount = 0
  }

  return {
    user,
    initialized,
    setup,
    isAuthenticated,
    isAdmin,
    init,
    refreshSetup,
    refreshUser,
    login,
    register,
    logout,
    clearSession,
  }
})
