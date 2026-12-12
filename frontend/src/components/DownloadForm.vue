<script setup>
import { computed, reactive, ref, watch } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useAuthStore } from '@/stores/auth'
import { useToast } from '@/composables/useToast'
import DownloadParams from '@/components/DownloadParams.vue'
import DestinationSelector from '@/components/DestinationSelector.vue'
import { Download, Loader2, ClipboardPaste, CircleAlert } from 'lucide-vue-next'

const store = useJobsStore()
const auth = useAuthStore()
const toast = useToast()

const url = ref('')
// Shown under the link field; cleared as soon as the link changes.
const urlError = ref('')
watch(url, () => (urlError.value = ''))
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

const QUALITIES = [
  { value: 'best', label: 'Best', title: 'Best available' },
  { value: '1080p', label: '1080', title: '1080p' },
  { value: '720p', label: '720', title: '720p' },
  { value: '480p', label: '480', title: '480p' },
  { value: '360p', label: '360', title: '360p' },
  { value: 'audio_only', label: 'Audio', title: 'Audio only' },
]
const AUDIO_FORMATS = [
  { value: 'mp3', label: 'MP3' },
  { value: 'aac', label: 'AAC' },
  { value: 'flac', label: 'FLAC' },
  { value: 'opus', label: 'Opus' },
  { value: 'wav', label: 'WAV' },
]
const CONTAINERS = [
  { value: 'auto', label: 'Automatic' },
  { value: 'mp4', label: 'MP4' },
  { value: 'mkv', label: 'MKV' },
  { value: 'webm', label: 'WebM' },
]
const isAudioOnly = computed(() => params.quality === 'audio_only')

// The Clipboard API needs a secure context (HTTPS or localhost); on plain HTTP
// the button is hidden and people paste with a long press or Ctrl+V.
const canPaste = typeof navigator !== 'undefined' && !!navigator.clipboard?.readText
const urlInput = ref(null)
async function pasteLink() {
  try {
    const text = (await navigator.clipboard.readText()).trim()
    if (text) url.value = text
    else toast.info('The clipboard is empty')
  } catch {
    toast.error('Could not read the clipboard. Paste the link into the field instead.')
  }
  urlInput.value?.focus()
}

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
    urlError.value = 'Paste a link to a video or playlist first.'
    urlInput.value?.focus()
    return
  }
  let parsed
  try {
    parsed = new URL(trimmed)
  } catch {
    urlError.value = 'That doesn’t look like a link. It should start with https://'
    urlInput.value?.focus()
    return
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    urlError.value = 'Only http and https links can be downloaded.'
    urlInput.value?.focus()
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
      toast.error(e.message || 'Could not start the download')
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <form class="mt-3 space-y-3.5" novalidate @submit.prevent="submit">
    <div>
      <label for="download-url">Video or playlist link</label>
      <div class="relative">
        <input
          id="download-url"
          ref="urlInput"
          v-model="url"
          type="url"
          inputmode="url"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          placeholder="https://"
          class="min-h-12! text-base!"
          :class="canPaste ? 'pr-24!' : ''"
          :aria-invalid="urlError ? 'true' : undefined"
          :aria-describedby="urlError ? 'download-url-error' : undefined"
        />
        <button
          v-if="canPaste"
          type="button"
          class="btn btn-sm absolute top-1/2 right-1.5 min-h-9! -translate-y-1/2 bg-[#1b1c21] text-[#f3f1ec] hover:bg-[#2a2c33]"
          @click="pasteLink"
        >
          <ClipboardPaste class="h-4 w-4" aria-hidden="true" />
          Paste
        </button>
      </div>
      <p
        v-if="urlError"
        id="download-url-error"
        class="mt-1.5 flex items-start gap-1.5 text-sm font-semibold text-[#ffd0c9]"
        role="alert"
      >
        <CircleAlert class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ urlError }}
      </p>
    </div>

    <fieldset>
      <legend class="mb-1.5 text-[0.8125rem] font-semibold text-[#e4eaf8]">Quality</legend>
      <div class="seg">
        <label v-for="q in QUALITIES" :key="q.value" :title="q.title">
          <input v-model="params.quality" type="radio" name="quality" :value="q.value" />
          <span aria-hidden="true">{{ q.label }}</span>
          <span class="sr-only">{{ q.title }}</span>
        </label>
      </div>
    </fieldset>

    <div class="grid gap-3" :class="auth.isAdmin ? 'grid-cols-2' : 'grid-cols-1'">
      <div v-if="isAudioOnly">
        <label for="download-audio-format">Audio format</label>
        <select id="download-audio-format" v-model="params.audio_format">
          <option v-for="o in AUDIO_FORMATS" :key="o.value" :value="o.value">{{ o.label }}</option>
        </select>
      </div>
      <div v-else>
        <label for="download-container">Format</label>
        <select id="download-container" v-model="params.container">
          <option v-for="o in CONTAINERS" :key="o.value" :value="o.value">{{ o.label }}</option>
        </select>
      </div>
      <DestinationSelector v-if="auth.isAdmin" v-model="destination" />
    </div>

    <DownloadParams v-model="params" />

    <button type="submit" :disabled="submitting" class="btn btn-primary min-h-12 w-full text-base">
      <component
        :is="submitting ? Loader2 : Download"
        class="h-5 w-5"
        :class="{ spin: submitting }"
        aria-hidden="true"
      />
      {{ submitting ? 'Starting…' : 'Start download' }}
    </button>
  </form>
</template>
