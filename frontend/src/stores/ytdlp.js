import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api } from '@/utils/api'
import { useAuthStore } from '@/stores/auth'
import { useToast } from '@/composables/useToast'

// yt-dlp version manager state (admins only). Live updates arrive over SSE
// (`ytdlp_install`, `ytdlp_update_available`, `ytdlp_updated`), dispatched
// here by the jobs store, which owns the EventSource.
export const useYtdlpStore = defineStore('ytdlp', () => {
  const auth = useAuthStore()
  const toast = useToast()

  const status = ref(null) // YtdlpStatus
  const loading = ref(false)
  const error = ref('')

  const bannerVisible = computed(() => {
    const s = status.value
    return Boolean(
      s?.managed &&
        s.update_available &&
        s.latest_version &&
        s.dismissed_version !== s.latest_version,
    )
  })

  const bannerFrom = computed(
    () => status.value?.update?.from_version ?? status.value?.active_version ?? '',
  )
  const bannerTo = computed(
    () => status.value?.update?.to_version ?? status.value?.latest_version ?? '',
  )

  async function fetchStatus() {
    if (!auth.isAdmin) return null
    loading.value = true
    try {
      status.value = await api.getYtdlpStatus()
      error.value = ''
    } catch (e) {
      error.value = e.message || 'Failed to load yt-dlp status'
    } finally {
      loading.value = false
    }
    return status.value
  }

  async function install({ version = 'latest', channel, activate = true } = {}) {
    const progress = await api.installYtdlp({ version, channel, activate })
    if (status.value) status.value = { ...status.value, install: progress }
    return progress
  }

  async function activate(version) {
    status.value = await api.activateYtdlp(version)
    return status.value
  }

  async function check() {
    status.value = await api.checkYtdlp()
    return status.value
  }

  async function saveSettings(settings) {
    status.value = await api.updateYtdlpSettings(settings)
    return status.value
  }

  async function dismiss() {
    const version = status.value?.latest_version
    if (!version) return
    await api.dismissYtdlpUpdate(version)
    if (status.value) status.value = { ...status.value, dismissed_version: version }
  }

  // --- SSE handlers ---
  function onInstallEvent(progress) {
    if (status.value) status.value = { ...status.value, install: progress }
    if (progress?.state === 'done' || progress?.state === 'failed') fetchStatus()
  }

  function onUpdateAvailableEvent() {
    fetchStatus()
  }

  function onUpdatedEvent(data) {
    if (data?.to_version) {
      toast.success(
        data.from_version
          ? `yt-dlp updated: ${data.from_version} → ${data.to_version}`
          : `yt-dlp ${data.to_version} is installed`,
      )
    }
    fetchStatus()
  }

  function reset() {
    status.value = null
    error.value = ''
  }

  return {
    status,
    loading,
    error,
    bannerVisible,
    bannerFrom,
    bannerTo,
    fetchStatus,
    install,
    activate,
    check,
    saveSettings,
    dismiss,
    onInstallEvent,
    onUpdateAvailableEvent,
    onUpdatedEvent,
    reset,
  }
})
