<script setup>
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from '@/router/router'
import { useJobsStore } from '@/stores/jobs'
import { useAuthStore } from '@/stores/auth'
import { useToast } from '@/composables/useToast'
import DownloadParams from '@/components/DownloadParams.vue'
import DestinationSelector from '@/components/DestinationSelector.vue'
import { Download, Loader2, ClipboardPaste, AlertCircle, Video, Music } from '@/icons'

const store = useJobsStore()
const auth = useAuthStore()
const toast = useToast()
const route = useRoute()
const router = useRouter()

const url = ref('')
// Shown under the link field; cleared as soon as the link changes.
const urlError = ref('')
watch(url, () => (urlError.value = ''))
const submitting = ref(false)

const PARAMS_KEY = 'dl_params'
// The last video quality, so switching to Audio and back keeps it.
const VIDEO_QUALITY_KEY = 'dl_video_quality'
// Each admin's last destination choice (regular users always download to their device).
const destinationKey = computed(() => `dl_destination:${auth.user?.id ?? 'anon'}`)

// DownloadOptions in api/openapi.yaml. Unknown fields are rejected by the
// server, so only these keys are ever sent.
const defaultParams = () => ({
  quality: 'best',
  audio_format: 'mp3',
  audio_quality: 'best',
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

const MEDIA_TYPES = [
  { value: 'video', label: 'Video', icon: Video },
  { value: 'audio', label: 'Audio', icon: Music },
]
const VIDEO_QUALITIES = [
  { value: 'best', label: 'Best', title: 'Best available' },
  { value: '2160p', label: '2160p', title: '2160p (4K)' },
  { value: '1080p', label: '1080p', title: '1080p' },
  { value: '720p', label: '720p', title: '720p' },
  { value: '480p', label: '480p', title: '480p' },
  { value: '360p', label: '360p', title: '360p' },
]
const AUDIO_QUALITIES = [
  { value: 'best', label: 'Best', title: 'Best quality' },
  { value: '320k', label: '320k', title: '320 kbit/s' },
  { value: '256k', label: '256k', title: '256 kbit/s' },
  { value: '192k', label: '192k', title: '192 kbit/s' },
  { value: '128k', label: '128k', title: '128 kbit/s' },
]
const AUDIO_FORMATS = [
  {
    value: 'original',
    label: 'Original',
    hint: 'The site’s own audio, not converted, so nothing is lost. Usually Opus or AAC.',
  },
  { value: 'mp3', label: 'MP3', hint: 'Plays on everything.' },
  { value: 'aac', label: 'AAC (M4A)', hint: 'Smaller than MP3 at the same quality.' },
  { value: 'opus', label: 'Opus', hint: 'Small and clear; some older players can’t play it.' },
  { value: 'flac', label: 'FLAC', hint: 'Lossless, so the files are large.' },
  { value: 'wav', label: 'WAV', hint: 'Uncompressed: very large files.' },
]
// Only these are encoded at a bitrate; the others keep the source as it is.
const LOSSY_AUDIO = new Set(['mp3', 'aac', 'opus'])
const CONTAINERS = [
  {
    value: 'auto',
    label: 'Automatic',
    hint: 'As the site sends it: usually MP4, sometimes WebM or MKV.',
  },
  { value: 'mp4', label: 'MP4', hint: 'Plays on phones, TVs and browsers.' },
  { value: 'mkv', label: 'MKV', hint: 'Keeps every audio and subtitle track. For media players.' },
  { value: 'webm', label: 'WebM', hint: 'For browsers; some TVs and Apple devices can’t play it.' },
]
function loadVideoQuality() {
  try {
    const saved = localStorage.getItem(VIDEO_QUALITY_KEY)
    if (VIDEO_QUALITIES.some((q) => q.value === saved)) return saved
  } catch {
    // storage unavailable
  }
  return 'best'
}
const videoQuality = ref(params.quality === 'audio_only' ? loadVideoQuality() : params.quality)
watch(
  () => params.quality,
  (q) => {
    if (q === 'audio_only') return
    videoQuality.value = q
    try {
      localStorage.setItem(VIDEO_QUALITY_KEY, q)
    } catch {
      // storage unavailable
    }
  },
  { immediate: true },
)
// Video or Audio. Audio is quality "audio_only" in the API.
const mediaType = computed({
  get: () => (params.quality === 'audio_only' ? 'audio' : 'video'),
  set: (type) => {
    params.quality = type === 'audio' ? 'audio_only' : videoQuality.value
  },
})
const isAudioOnly = computed(() => mediaType.value === 'audio')
const usesBitrate = computed(() => LOSSY_AUDIO.has(params.audio_format))
const formatHint = computed(() =>
  isAudioOnly.value
    ? AUDIO_FORMATS.find((o) => o.value === params.audio_format)?.hint
    : CONTAINERS.find((o) => o.value === params.container)?.hint,
)

// Shared text often wraps the link: "Title https://…", or a link without its
// scheme. Take the first link out of it, and add https:// when it is missing.
function extractLink(text) {
  const t = (text || '').trim()
  const tidy = (u) => {
    let out = u.replace(/[.,;:!?'"»”]+$/, '')
    if (out.endsWith(')') && !out.includes('(')) out = out.slice(0, -1)
    return out
  }
  const full = t.match(/https?:\/\/[^\s<>"'«“]+/i)
  if (full) return tidy(full[0])
  const bare = t.match(/(?:^|\s)((?:[a-z0-9-]+\.)+[a-z]{2,}(?::\d+)?(?:\/[^\s<>"'«“]*)?)/i)
  if (bare) return 'https://' + tidy(bare[1])
  return t
}

function onPaste(event) {
  const text = event.clipboardData?.getData('text') ?? ''
  const link = extractLink(text)
  if (link && link !== text.trim()) {
    event.preventDefault()
    url.value = link
  }
}

// The Clipboard API needs a secure context (HTTPS or localhost); on plain HTTP
// the button is hidden and people paste with a long press or Ctrl+V.
const canPaste = typeof navigator !== 'undefined' && !!navigator.clipboard?.readText
const urlInput = ref(null)
async function pasteLink() {
  try {
    const text = (await navigator.clipboard.readText()).trim()
    if (text) url.value = extractLink(text)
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

// A link shared to VortexDL (the web app's share target) or opened as
// /?url=…: put it in the field and leave the rest to the person.
const submitButton = ref(null)
onMounted(async () => {
  const q = route.query
  const shared = [q.url, q.text, q.title].find((v) => typeof v === 'string' && v.trim())
  if (!shared) return
  const link = extractLink(shared)
  router.replace({ query: {} })
  if (!link) return
  url.value = link
  await nextTick()
  submitButton.value?.focus()
})

async function submit() {
  const trimmed = extractLink(url.value)
  if (trimmed !== url.value.trim()) url.value = trimmed
  if (!trimmed) {
    urlError.value = 'Paste a link to a video or playlist first.'
    urlInput.value?.focus()
    return
  }
  let parsed
  try {
    parsed = new URL(trimmed)
  } catch {
    urlError.value =
      'That doesn’t look like a link. Copy the link of the video page and paste it here.'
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
          @paste="onPaste"
        />
        <button
          v-if="canPaste"
          type="button"
          class="btn btn-sm absolute top-1/2 right-1.5 min-h-9! -translate-y-1/2 rounded-lg! bg-form-chip text-form-ink hover:bg-form-chip-hover"
          @click="pasteLink"
        >
          <ClipboardPaste class="h-4 w-4" aria-hidden="true" />
          Paste
        </button>
      </div>
      <p
        v-if="urlError"
        id="download-url-error"
        class="mt-1.5 flex items-start gap-1.5 text-sm font-semibold text-form-error"
        role="alert"
      >
        <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ urlError }}
      </p>
    </div>

    <fieldset>
      <legend class="sr-only">Download</legend>
      <div class="seg seg-lg">
        <label v-for="t in MEDIA_TYPES" :key="t.value">
          <input v-model="mediaType" type="radio" name="media-type" :value="t.value" />
          <component :is="t.icon" class="h-4.5 w-4.5" aria-hidden="true" />
          {{ t.label }}
        </label>
      </div>
    </fieldset>

    <fieldset v-if="!isAudioOnly">
      <legend class="mb-1.5 text-[0.8125rem] font-semibold text-form-ink">Quality</legend>
      <div class="seg">
        <label v-for="q in VIDEO_QUALITIES" :key="q.value" :title="q.title">
          <input v-model="params.quality" type="radio" name="quality" :value="q.value" />
          {{ q.label }}
        </label>
      </div>
    </fieldset>
    <fieldset
      v-else
      :disabled="!usesBitrate"
      :aria-describedby="usesBitrate ? undefined : 'download-bitrate-hint'"
    >
      <legend class="mb-1.5 text-[0.8125rem] font-semibold text-form-ink">Bitrate</legend>
      <div class="seg">
        <label v-for="q in AUDIO_QUALITIES" :key="q.value" :title="q.title">
          <input
            v-model="params.audio_quality"
            type="radio"
            name="audio-quality"
            :value="q.value"
          />
          {{ q.label }}
        </label>
      </div>
      <p
        v-if="!usesBitrate"
        id="download-bitrate-hint"
        class="mt-1 text-[0.8125rem] text-pretty text-form-muted"
      >
        Only MP3, AAC and Opus are encoded at a bitrate.
      </p>
    </fieldset>

    <div
      class="grid items-start gap-3"
      :class="auth.isAdmin ? 'grid-cols-1 min-[26rem]:grid-cols-2' : 'grid-cols-1'"
    >
      <div>
        <template v-if="isAudioOnly">
          <label for="download-audio-format">Audio format</label>
          <select
            id="download-audio-format"
            v-model="params.audio_format"
            aria-describedby="download-format-hint"
          >
            <option v-for="o in AUDIO_FORMATS" :key="o.value" :value="o.value">
              {{ o.label }}
            </option>
          </select>
        </template>
        <template v-else>
          <label for="download-container">Format</label>
          <select
            id="download-container"
            v-model="params.container"
            aria-describedby="download-format-hint"
          >
            <option v-for="o in CONTAINERS" :key="o.value" :value="o.value">{{ o.label }}</option>
          </select>
        </template>
        <p id="download-format-hint" class="mt-1 text-[0.8125rem] text-pretty text-form-muted">
          {{ formatHint }}
        </p>
      </div>
      <DestinationSelector v-if="auth.isAdmin" v-model="destination" />
    </div>

    <DownloadParams v-model="params" />

    <button
      ref="submitButton"
      type="submit"
      :disabled="submitting"
      class="btn btn-primary min-h-12 w-full text-base"
    >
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
