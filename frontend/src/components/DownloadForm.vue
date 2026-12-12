<script setup>
import { computed, reactive, ref, watch } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useAuthStore } from '@/stores/auth'
import { useToast } from '@/composables/useToast'
import DownloadParams from '@/components/DownloadParams.vue'
import DestinationSelector from '@/components/DestinationSelector.vue'
import { Download, Loader2 } from 'lucide-vue-next'

const store = useJobsStore()
const auth = useAuthStore()
const toast = useToast()

const url = ref('')
const submitting = ref(false)

const PARAMS_KEY = 'dl_params'
// Each admin's last destination choice (regular users always download to their device).
const destinationKey = computed(() => `dl_destination:${auth.user?.id ?? 'anon'}`)

// DownloadOptions in api/openapi.yaml. Unknown fields are rejected by the
// server, so only these keys are ever sent.
const defaultParams = () => ({
  quality: 'best',
  audio_format: 'mp3',
  container: 'auto',
  embed_subtitles: false,
  embed_metadata: false,
  embed_thumbnail: false,
  allow_playlist: false,
})

const defaultDestination = () => ({
  destination: 'device',
  subfolder: '',
})

function loadParams() {
  const params = defaultParams()
  try {
    const saved = JSON.parse(localStorage.getItem(PARAMS_KEY) || 'null')
    if (saved && typeof saved === 'object') {
      // Options saved by the old version: write_thumbnail and embed_music_metadata.
      if (saved.write_thumbnail) saved.embed_thumbnail = true
      if (saved.embed_music_metadata) saved.embed_metadata = true
      for (const key of Object.keys(params)) {
        if (key in saved) params[key] = saved[key]
      }
    }
  } catch {
    // ignore corrupt storage
  }
  return params
}

function loadDestination() {
  try {
    const saved = JSON.parse(localStorage.getItem(destinationKey.value) || 'null')
    if (saved && typeof saved.destination === 'string') {
      return { destination: saved.destination, subfolder: saved.subfolder || '' }
    }
  } catch {
    // ignore corrupt storage
  }
  return defaultDestination()
}

const params = reactive(loadParams())
const destination = reactive(loadDestination())

watch(
  params,
  (val) => {
    try {
      localStorage.setItem(PARAMS_KEY, JSON.stringify({ ...val }))
    } catch {
      // storage full or unavailable
    }
  },
  { deep: true },
)

watch(
  destination,
  (val) => {
    if (!auth.isAdmin) return
    try {
      localStorage.setItem(destinationKey.value, JSON.stringify({ ...val }))
    } catch {
      // storage full or unavailable
    }
  },
  { deep: true },
)

function resetForm() {
  // Only clear the URL; params and destination are intentionally kept.
  url.value = ''
}

function normalizeSubfolder(value) {
  return (value || '').trim().replace(/^\/+|\/+$/g, '')
}

async function submit() {
  const trimmed = url.value.trim()
  if (!trimmed) {
    toast.error('Enter a URL to download')
    return
  }
  let parsed
  try {
    parsed = new URL(trimmed)
  } catch {
    toast.error('Enter a valid URL')
    return
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    toast.error('Only http and https URLs are supported')
    return
  }

  const payload = {
    url: trimmed,
    options: { ...params },
    destination: 'device',
  }
  // Host destinations are admin-only; the server re-checks this.
  if (auth.isAdmin && destination.destination && destination.destination !== 'device') {
    payload.destination = destination.destination
    const subfolder = normalizeSubfolder(destination.subfolder)
    if (subfolder) payload.subfolder = subfolder
  }

  submitting.value = true
  try {
    await store.startDownload(payload)
    toast.success('Download queued')
    resetForm()
  } catch (e) {
    if (e.fields) {
      toast.error(Object.values(e.fields).join(' ') || e.message)
    } else {
      toast.error(e.message || 'Failed to queue download')
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <form class="space-y-4" @submit.prevent="submit">
    <div>
      <label class="block text-sm font-medium text-slate-700 dark:text-slate-300 mb-1"
        >Video URL</label
      >
      <input
        v-model="url"
        type="url"
        placeholder="https://…"
        class="w-full rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2.5 text-sm text-slate-900 dark:text-slate-100 focus:outline-none focus:ring-2 focus:ring-blue-500"
      />
    </div>

    <DownloadParams v-model="params" />

    <DestinationSelector v-if="auth.isAdmin" v-model="destination" />

    <button
      type="submit"
      :disabled="submitting"
      class="w-full inline-flex items-center justify-center gap-2 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-60 text-white px-4 py-2.5 text-sm font-semibold transition"
    >
      <component
        :is="submitting ? Loader2 : Download"
        class="w-4 h-4"
        :class="submitting ? 'animate-spin' : ''"
      />
      {{ submitting ? 'Queuing…' : 'Start download' }}
    </button>

    <label
      class="flex items-center gap-2.5 text-sm text-slate-600 dark:text-slate-400 cursor-pointer select-none"
    >
      <input
        type="checkbox"
        :checked="store.autoDownload"
        @change="store.setAutoDownload($event.target.checked)"
        class="h-4 w-4 rounded border-slate-300 dark:border-slate-600 text-blue-600 focus:ring-blue-500"
      />
      Auto-download to browser when finished
    </label>
  </form>
</template>
