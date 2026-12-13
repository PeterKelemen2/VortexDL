import { defineStore } from '@/stores/defineStore'
import { ref } from 'vue'
import { api, notifyUnauthorized } from '@/utils/api'
import { useAuthStore } from '@/stores/auth'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useToast } from '@/composables/useToast'

// Trigger a browser download of a same-origin URL. The response carries
// `Content-Disposition: attachment`, so the page doesn't navigate; the
// session cookie goes with the request. Nothing is buffered in memory.
function triggerDownload(url) {
  const a = document.createElement('a')
  a.href = url
  a.download = ''
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

export const useJobsStore = defineStore(() => {
  const auth = useAuthStore()
  const toast = useToast()

  const jobs = ref([])
  const total = ref(0)
  const page = ref(1)
  const pageSize = ref(20)
  const statusFilter = ref('')
  const loading = ref(false)
  const sseConnected = ref(false)
  // Device storage and its limits (GET /jobs/usage); null until loaded.
  const usage = ref(null)
  // Host destinations (GET /destinations, admins only), for the Save to
  // choice and the server paths on job panes; null until loaded.
  const destinations = ref(null)
  let destinationsRequest = null
  // The latest job that finished or failed while the page was open, for the
  // screen-reader announcement in the job list.
  const announcement = ref('')

  const AUTO_DOWNLOAD_KEY = 'dl_auto_download'
  const autoDownload = ref(localStorage.getItem(AUTO_DOWNLOAD_KEY) === 'true')
  // Jobs already auto-downloaded in this tab, so a repeated `job_update`
  // for a finished job doesn't download it twice. Cleared on retry.
  const autoDownloaded = new Set()

  function setAutoDownload(val) {
    autoDownload.value = val
    try {
      localStorage.setItem(AUTO_DOWNLOAD_KEY, String(val))
    } catch {
      // storage unavailable
    }
  }

  let eventSource = null
  let reconnectTimer = null
  let reconnectAttempts = 0
  // Reconnect backoff bounds (milliseconds).
  const SSE_BASE_DELAY = 1000
  const SSE_MAX_DELAY = 30000
  // True once the current stream has sent `ready` (and so loaded the list).
  let streamReady = false
  // While a page waits for `ready` to load the list: the timer that loads it
  // anyway if `ready` doesn't come, for example behind a proxy that buffers
  // the stream.
  let deferredLoad = null
  const READY_WAIT = 3000

  async function fetchJobs() {
    loading.value = true
    try {
      const res = await api.listJobs({
        page: page.value,
        pageSize: pageSize.value,
        status: statusFilter.value || null,
      })
      jobs.value = res.items
      total.value = res.total
    } finally {
      loading.value = false
    }
    fetchUsage()
  }

  // Loads the list for a page that just opened. A stream that is still
  // opening loads it on `ready`, which has to happen after the stream is
  // subscribed so no update falls in between; loading it here too would
  // only send the same request twice.
  function loadJobs() {
    if (eventSource && !streamReady) {
      deferredLoad ??= setTimeout(runDeferredLoad, READY_WAIT)
      return Promise.resolve()
    }
    return fetchJobs()
  }

  // Loads the list now if a page is still waiting for `ready` to do it.
  function runDeferredLoad() {
    if (!cancelDeferredLoad()) return
    fetchJobs().catch(() => {})
  }

  function cancelDeferredLoad() {
    if (!deferredLoad) return false
    clearTimeout(deferredLoad)
    deferredLoad = null
    return true
  }

  async function fetchUsage() {
    try {
      usage.value = await api.getJobUsage()
    } catch {
      // Not essential: the bar just leaves the storage line out.
    }
  }

  // Loads the destinations once; later calls reuse them unless refresh is
  // set (free space changes). Errors are thrown to the caller.
  function fetchDestinations(refresh = false) {
    if (destinations.value && !refresh) return Promise.resolve(destinations.value)
    destinationsRequest ??= api
      .listDestinations()
      .then((list) => (destinations.value = list ?? []))
      .finally(() => (destinationsRequest = null))
    return destinationsRequest
  }

  // Where a host job's download is on the server: the file itself when
  // there is one, otherwise the folder (a playlist's own folder once it has
  // finished). An absolute path when the destination's path is known, else
  // the destination name and the path inside it.
  function serverLocation(job) {
    if (!job || job.destination === 'device') return ''
    const files = job.files ?? []
    const first = files[0]?.relative_path
    let inside = job.subfolder ?? ''
    if (first) inside = files.length === 1 ? first : first.split('/').slice(0, -1).join('/')
    const root = destinations.value?.find((d) => d.name === job.destination)?.path
    if (!root) return [job.destination, inside].filter(Boolean).join('/')
    return inside ? `${root.replace(/\/+$/, '')}/${inside}` : root
  }

  async function startDownload(payload) {
    const job = await api.createDownloadJob(payload)
    // Prepend if we're on the first page so the user sees it immediately.
    if (page.value === 1 && !jobs.value.some((j) => j.id === job.id)) {
      jobs.value = [job, ...jobs.value].slice(0, pageSize.value)
      total.value += 1
    }
    return job
  }

  async function cancelJob(jobId) {
    const updated = await api.cancelJob(jobId)
    _mergeJob(updated)
    return updated
  }

  async function retryJob(jobId) {
    const updated = await api.retryJob(jobId)
    _mergeJob(updated)
    return updated
  }

  async function deleteJob(jobId) {
    await api.deleteJob(jobId)
    const before = jobs.value.length
    jobs.value = jobs.value.filter((j) => j.id !== jobId)
    if (jobs.value.length !== before) total.value = Math.max(0, total.value - 1)
    autoDownloaded.delete(jobId)
    fetchUsage()
  }

  function availableFiles(job) {
    return (job?.files ?? []).filter((f) => f.available)
  }

  // One file: that file. Several (a playlist): the zip archive.
  function downloadJob(job) {
    const files = availableFiles(job)
    if (files.length === 0) throw new Error('The files of this job are no longer available.')
    triggerDownload(
      job.files.length === 1 ? api.jobFileUrl(job.id, files[0].index) : api.jobArchiveUrl(job.id),
    )
  }

  function downloadFile(jobId, index) {
    triggerDownload(api.jobFileUrl(jobId, index))
  }

  function _mergeJob(job) {
    const idx = jobs.value.findIndex((j) => j.id === job.id)
    const previous = idx !== -1 ? jobs.value[idx] : null
    if (idx !== -1) {
      jobs.value[idx] = { ...jobs.value[idx], ...job }
    } else if (page.value === 1 && (!statusFilter.value || statusFilter.value === job.status)) {
      jobs.value = [job, ...jobs.value].slice(0, pageSize.value)
    }

    if (job.status === 'queued' || job.status === 'running') {
      autoDownloaded.delete(job.id)
    }

    if (previous && previous.status !== job.status) {
      const name = job.title || previous.title || 'A download'
      if (job.status === 'finished') {
        announcement.value = `Finished: ${name}`
        if (job.destination === 'device') fetchUsage()
      } else if (job.status === 'failed') {
        announcement.value = `Failed: ${name}`
      }
    }

    // Auto-download: when a device job turns finished with files to fetch.
    if (
      autoDownload.value &&
      job.status === 'finished' &&
      job.destination === 'device' &&
      previous?.status !== 'finished' &&
      !autoDownloaded.has(job.id) &&
      availableFiles(job).length > 0
    ) {
      autoDownloaded.add(job.id)
      try {
        downloadJob(job)
      } catch {
        toast.error('Automatic download failed. Use the download button to retry.')
      }
    }
  }

  function _parse(evt) {
    try {
      return JSON.parse(evt.data)
    } catch {
      return null
    }
  }

  function connectSSE() {
    if (eventSource || !auth.isAuthenticated) return
    // Same-origin EventSource: the session cookie goes with it, no token in the URL.
    eventSource = new EventSource(api.eventsUrl)

    eventSource.addEventListener('open', () => {
      sseConnected.value = true
    })

    // First event on every connection. The server doesn't replay missed
    // events, so reload what we show.
    eventSource.addEventListener('ready', () => {
      sseConnected.value = true
      streamReady = true
      reconnectAttempts = 0
      cancelDeferredLoad()
      fetchJobs().catch(() => {})
      if (auth.isAdmin) useYtdlpStore().fetchStatus()
    })

    eventSource.addEventListener('job_update', (evt) => {
      const job = _parse(evt)
      if (job?.id) _mergeJob(job)
    })

    eventSource.addEventListener('ytdlp_install', (evt) => {
      useYtdlpStore().onInstallEvent(_parse(evt))
    })
    eventSource.addEventListener('ytdlp_update_available', (evt) => {
      useYtdlpStore().onUpdateAvailableEvent(_parse(evt))
    })
    eventSource.addEventListener('ytdlp_updated', (evt) => {
      useYtdlpStore().onUpdatedEvent(_parse(evt))
    })

    eventSource.addEventListener('session_revoked', async () => {
      disconnectSSE()
      // The stream's session ended, but this browser may already hold a newer
      // one: changing your own password rotates the session cookie. Sign out
      // only if the current cookie is no good either.
      try {
        await api.getCurrentUser({ probe: true })
      } catch (e) {
        if (e?.status === 401) {
          toast.info('Your session was signed out.')
          notifyUnauthorized()
        } else {
          _scheduleReconnect()
        }
        return
      }
      reconnectAttempts = 0
      connectSSE()
    })

    eventSource.addEventListener('error', () => {
      sseConnected.value = false
      // A page waiting for `ready` gets its list now, not after the retry.
      runDeferredLoad()
      // Take over from the browser's own retry so we control the backoff and
      // can notice an ended session (an EventSource that gets a 401 just stops).
      disconnectSSE()
      _scheduleReconnect()
    })
  }

  function _scheduleReconnect() {
    if (reconnectTimer || !auth.isAuthenticated) return
    // Exponential backoff with full jitter to avoid a reconnect stampede
    // when the server restarts and many clients reconnect at once.
    const exponential = Math.min(SSE_MAX_DELAY, SSE_BASE_DELAY * 2 ** reconnectAttempts)
    const delay = Math.max(500, Math.random() * exponential)
    reconnectAttempts += 1
    reconnectTimer = setTimeout(async () => {
      reconnectTimer = null
      if (!auth.isAuthenticated) return
      try {
        // A 401 here goes through the api's unauthorized handler, which logs out.
        await api.getCurrentUser()
      } catch (e) {
        if (e?.status === 401) return
        // Server unreachable: keep trying.
        _scheduleReconnect()
        return
      }
      connectSSE()
    }, delay)
  }

  function disconnectSSE() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    if (eventSource) {
      eventSource.close()
      eventSource = null
    }
    streamReady = false
    sseConnected.value = false
  }

  function setPage(value) {
    page.value = value
    return fetchJobs()
  }

  function setStatusFilter(value) {
    statusFilter.value = value
    page.value = 1
    return fetchJobs()
  }

  // On logout: drop everything that belonged to the previous user.
  function reset() {
    disconnectSSE()
    cancelDeferredLoad()
    reconnectAttempts = 0
    jobs.value = []
    total.value = 0
    usage.value = null
    destinations.value = null
    announcement.value = ''
    page.value = 1
    statusFilter.value = ''
    autoDownloaded.clear()
  }

  return {
    jobs,
    total,
    page,
    pageSize,
    statusFilter,
    loading,
    sseConnected,
    usage,
    destinations,
    fetchDestinations,
    serverLocation,
    announcement,
    autoDownload,
    setAutoDownload,
    fetchJobs,
    loadJobs,
    startDownload,
    cancelJob,
    retryJob,
    deleteJob,
    downloadJob,
    downloadFile,
    availableFiles,
    connectSSE,
    disconnectSSE,
    setPage,
    setStatusFilter,
    reset,
  }
})
