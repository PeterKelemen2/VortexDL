// Centralized API client for the Go backend (contract: api/openapi.yaml).
//
// - Same-origin requests only. The session cookie is the only credential and
//   the browser sends it by itself; there are no tokens, no refresh calls and
//   no CSRF header.
// - Errors come back as {"error": {"code", "message", "fields?"}}. They are
//   thrown as an ApiError with status, code, message and fields.
// - A 401 from a call that needs a session means the session ended. The
//   handler set with setUnauthorizedHandler() clears the auth state and goes
//   to the login page.

export class ApiError extends Error {
  constructor(status, code, message, fields = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.fields = fields
  }
}

let unauthorizedHandler = null

export function setUnauthorizedHandler(fn) {
  unauthorizedHandler = fn
}

// Called on a 401 from a session call, and on the SSE `session_revoked` event.
export function notifyUnauthorized() {
  if (typeof unauthorizedHandler === 'function') unauthorizedHandler()
}

function fallbackMessage(status) {
  if (status === 401) return 'Your session has ended. Please log in again.'
  if (status === 403) return 'You are not allowed to do that.'
  if (status === 404) return 'Not found.'
  if (status === 429) return 'Too many requests. Please wait a moment and try again.'
  if (status >= 500) return 'The server had a problem. Please try again.'
  return 'Request failed.'
}

/**
 * @param {string} path  Path on the same origin, for example `/jobs`.
 * @param {object} options
 * @param {string} [options.method]
 * @param {object|FormData} [options.body]
 * @param {boolean} [options.authRedirect]  When false, a 401 is only thrown,
 *   without clearing the session (login, the start-up `/auth/me` probe, ...).
 */
async function request(path, { method = 'GET', body, authRedirect = true } = {}) {
  const opts = {
    method,
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
  }

  if (body instanceof FormData) {
    opts.body = body
  } else if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }

  const res = await fetch(path, opts)

  let data = null
  if (res.status !== 204) {
    try {
      data = await res.json()
    } catch {
      data = null
    }
  }

  if (!res.ok) {
    const err = data?.error ?? {}
    if (import.meta.env.DEV) {
      console.error('[api] error', { path, status: res.status, error: err })
    }
    const error = new ApiError(
      res.status,
      err.code || 'unknown',
      err.message || fallbackMessage(res.status),
      err.fields || null,
    )
    if (res.status === 401 && authRedirect) notifyUnauthorized()
    throw error
  }

  return data
}

function query(params) {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === '') continue
    search.set(key, String(value))
  }
  const qs = search.toString()
  return qs ? `?${qs}` : ''
}

const enc = encodeURIComponent

const api = {
  // --- Setup and auth (public) ---
  getSetupStatus: () => request('/auth/setup', { authRedirect: false }),
  login: (username, password) =>
    request('/auth/login', { method: 'POST', body: { username, password }, authRedirect: false }),
  register: (payload) =>
    request('/auth/register', { method: 'POST', body: payload, authRedirect: false }),
  logout: () => request('/auth/logout', { method: 'POST', authRedirect: false }),

  requestEmailVerification: (email) =>
    request('/auth/verify-email/request', { method: 'POST', body: { email }, authRedirect: false }),
  verifyEmail: (token) =>
    request('/auth/verify-email', { method: 'POST', body: { token }, authRedirect: false }),
  requestPasswordReset: (email) =>
    request('/auth/password-reset/request', {
      method: 'POST',
      body: { email },
      authRedirect: false,
    }),
  resetPassword: (token, newPassword) =>
    request('/auth/password-reset', {
      method: 'POST',
      body: { token, new_password: newPassword },
      authRedirect: false,
    }),

  // --- Account ---
  // `probe` is for the start-up check: a 401 there just means "not logged in".
  getCurrentUser: ({ probe = false } = {}) => request('/auth/me', { authRedirect: !probe }),
  updateCurrentUser: (payload) => request('/auth/me', { method: 'PATCH', body: payload }),
  changePassword: (currentPassword, newPassword) =>
    request('/auth/me/password', {
      method: 'POST',
      body: { current_password: currentPassword, new_password: newPassword },
    }),
  getSessions: () => request('/auth/sessions'),
  revokeSession: (sessionId) => request(`/auth/sessions/${sessionId}`, { method: 'DELETE' }),
  revokeOtherSessions: () => request('/auth/sessions', { method: 'DELETE' }),

  // --- Avatars ---
  listProfileImages: () => request('/auth/me/avatars'),
  uploadProfileImage: (file) => {
    const formData = new FormData()
    formData.append('image', file)
    return request('/auth/me/avatars', { method: 'POST', body: formData })
  },
  cropProfileImage: (imageId, { x, y, size }) =>
    request(`/auth/me/avatars/${imageId}/crop`, { method: 'PUT', body: { x, y, size } }),
  activateProfileImage: (imageId) =>
    request(`/auth/me/avatars/${imageId}/activate`, { method: 'POST' }),
  deleteProfileImage: (imageId) => request(`/auth/me/avatars/${imageId}`, { method: 'DELETE' }),

  // --- Jobs ---
  createDownloadJob: (payload) => request('/jobs/downloads', { method: 'POST', body: payload }),
  listJobs: ({ page = 1, pageSize = 20, status = null } = {}) =>
    request(`/jobs${query({ page, page_size: pageSize, status })}`),
  getJob: (jobId) => request(`/jobs/${jobId}`),
  deleteJob: (jobId) => request(`/jobs/${jobId}`, { method: 'DELETE' }),
  cancelJob: (jobId) => request(`/jobs/${jobId}/cancel`, { method: 'POST' }),
  retryJob: (jobId) => request(`/jobs/${jobId}/retry`, { method: 'POST' }),
  // Plain URLs: the browser fetches them with the cookie (Content-Disposition: attachment).
  jobFileUrl: (jobId, index) => `/jobs/${jobId}/files/${index}`,
  jobArchiveUrl: (jobId) => `/jobs/${jobId}/archive`,
  eventsUrl: '/events',

  // --- Host destinations (admin only) ---
  listDestinations: () => request('/destinations'),
  browseDestination: (name, path = '') =>
    request(`/destinations/${enc(name)}/browse${query({ path })}`),
  createDestinationFolder: (name, path) =>
    request(`/destinations/${enc(name)}/folders`, { method: 'POST', body: { path } }),

  // --- Admin: users ---
  listUsers: ({ page = 1, pageSize = 20, q = '' } = {}) =>
    request(`/admin/users${query({ page, page_size: pageSize, q })}`),
  createUser: (payload) => request('/admin/users', { method: 'POST', body: payload }),
  updateUserByAdmin: (userId, payload) =>
    request(`/admin/users/${userId}`, { method: 'PATCH', body: payload }),
  setUserPasswordByAdmin: (userId, payload) =>
    request(`/admin/users/${userId}/password`, { method: 'POST', body: payload }),
  revokeUserSessionsByAdmin: (userId) =>
    request(`/admin/users/${userId}/sessions`, { method: 'DELETE' }),
  deleteUserByAdmin: (userId, confirmUsername) =>
    request(`/admin/users/${userId}${query({ confirm_username: confirmUsername })}`, {
      method: 'DELETE',
    }),

  // --- Admin: audit log and settings ---
  listAuditLogs: ({ page = 1, pageSize = 50, action = '', userId = null } = {}) =>
    request(`/admin/audit-logs${query({ page, page_size: pageSize, action, user_id: userId })}`),
  getAdminSettings: () => request('/admin/settings'),

  // --- Admin: yt-dlp ---
  getYtdlpStatus: () => request('/admin/ytdlp'),
  listYtdlpReleases: (channel = null) => request(`/admin/ytdlp/releases${query({ channel })}`),
  installYtdlp: ({ version = 'latest', channel = undefined, activate = true } = {}) =>
    request('/admin/ytdlp/install', { method: 'POST', body: { version, channel, activate } }),
  activateYtdlp: (version) =>
    request('/admin/ytdlp/activate', { method: 'POST', body: { version } }),
  checkYtdlp: () => request('/admin/ytdlp/check', { method: 'POST' }),
  updateYtdlpSettings: ({ auto_update, channel }) =>
    request('/admin/ytdlp/settings', { method: 'PUT', body: { auto_update, channel } }),
  dismissYtdlpUpdate: (version) =>
    request('/admin/ytdlp/dismiss', { method: 'POST', body: { version } }),
}

export { api }
