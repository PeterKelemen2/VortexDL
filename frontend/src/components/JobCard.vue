<script setup>
import { computed, ref, watch } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { useTheme } from '@/composables/useTheme'
import { useNow } from '@/composables/useNow'
import { api } from '@/utils/api'
import { jobGlass } from '@/utils/glass'
import {
  formatBytes,
  formatDateTime,
  formatDuration,
  formatTimeLeft,
  formatUntil,
} from '@/utils/format'
import {
  Download,
  X,
  Loader2,
  CheckCircle2,
  AlertCircle,
  Ban,
  Clock,
  HardDrive,
  RotateCcw,
  Trash2,
  ChevronDown,
  AlertTriangle,
  Archive,
  Folder,
  Video,
  Music,
} from '@/icons'

const props = defineProps({
  job: { type: Object, required: true },
  // This pane's details are open.
  open: { type: Boolean, default: false },
  // Another pane's details are open.
  dimmed: { type: Boolean, default: false },
})

const emit = defineEmits(['toggle'])

const store = useJobsStore()
const toast = useToast()
const { confirm } = useConfirm()
const { isDark } = useTheme()
const now = useNow()

// JobStage labels (the finer-grained state shown while a job is queued or running).
const STAGE_LABELS = {
  queued: 'Queued',
  waiting_for_ytdlp: 'Waiting for yt-dlp setup',
  downloading: 'Downloading',
  postprocessing: 'Processing',
  moving: 'Moving to folder',
  done: 'Done',
}

const QUALITY_LABELS = {
  best: 'Best quality',
  '2160p': '2160p',
  '1080p': '1080p',
  '720p': '720p',
  '480p': '480p',
  '360p': '360p',
  audio_only: 'Audio',
}
const AUDIO_FORMAT_LABELS = {
  original: 'Original audio',
  mp3: 'MP3',
  aac: 'AAC',
  opus: 'Opus',
  flac: 'FLAC',
  wav: 'WAV',
}
const LOSSY_AUDIO = new Set(['mp3', 'aac', 'opus'])

// JobWarning: problems in a job that still finished, such as skipped playlist entries.
// The server lists up to 20 skipped entries, then adds one warning that counts the rest.
const MAX_LISTED_SKIPS = 20
const warnings = computed(() => props.job.warnings || [])
const warningSummary = computed(() => {
  const list = warnings.value
  if (list.every((w) => w.code === 'entry_skipped')) {
    if (list.length > MAX_LISTED_SKIPS)
      return `More than ${MAX_LISTED_SKIPS} playlist entries were skipped`
    return list.length === 1
      ? '1 playlist entry was skipped'
      : `${list.length} playlist entries were skipped`
  }
  return list.length === 1 ? 'Finished with a warning' : `Finished with ${list.length} warnings`
})

// Until yt-dlp reports a title, the link stands in, without its scheme.
const title = computed(() => {
  if (props.job.title) return props.job.title
  const url = props.job.url || ''
  return url.replace(/^https?:\/\/(www\.)?/i, '').replace(/\/$/, '') || `Download ${props.job.id}`
})

const isActive = computed(() => props.job.status === 'queued' || props.job.status === 'running')
const isRunning = computed(() => props.job.status === 'running')
const isHost = computed(() => props.job.destination && props.job.destination !== 'device')
// Once files are moving into a host folder the job can't be canceled (409 job_finishing).
const canCancel = computed(() => isActive.value && props.job.stage !== 'moving')
const canRetry = computed(
  () => props.job.status === 'canceled' || (props.job.status === 'failed' && failure.value.retry),
)
const canDelete = computed(() => !isActive.value)

const files = computed(() => props.job.files ?? [])
const availableCount = computed(() => files.value.filter((f) => f.available).length)
const canDownload = computed(() => props.job.status === 'finished' && availableCount.value > 0)
const filesGone = computed(
  () => props.job.status === 'finished' && files.value.length > 0 && availableCount.value === 0,
)

// Device files are deleted when they expire; in the last two hours the pane says so.
const EXPIRY_WARNING_MS = 2 * 60 * 60 * 1000
const expiresIn = computed(() =>
  canDownload.value && !isHost.value && props.job.files_expire_at
    ? new Date(props.job.files_expire_at).getTime() - now.value
    : null,
)
const expiresSoon = computed(() => expiresIn.value != null && expiresIn.value < EXPIRY_WARNING_MS)

const progress = computed(() => props.job.progress ?? { percent: 0 })
// The share of the whole job that is done. For a playlist the server's percent
// can lag behind the bytes of the current video, so it is worked out from the
// position in the list plus the current video's bytes.
const percent = computed(() => {
  const p = progress.value
  const frac =
    p.total_bytes && p.downloaded_bytes != null ? p.downloaded_bytes / p.total_bytes : null
  let value = p.percent || 0
  if (p.playlist_count > 1 && p.playlist_index) {
    value = ((p.playlist_index - 1 + (frac ?? 0)) / p.playlist_count) * 100
  } else if (frac != null) {
    value = Math.max(value, frac * 100)
  }
  return Math.max(0, Math.min(100, Math.round(value)))
})

// The download's place on the server (a server-folder job only).
const serverLocation = computed(() => store.serverLocation(props.job))

const isAudio = computed(() => props.job.options?.quality === 'audio_only')
// The small copy of the thumbnail; the icon stands in until it exists, and
// if it can't be loaded.
const thumbFailed = ref(false)
watch(
  () => props.job.has_thumbnail,
  () => (thumbFailed.value = false),
)
const showThumb = computed(() => props.job.has_thumbnail && !thumbFailed.value)

const status = computed(() => {
  const job = props.job
  switch (job.status) {
    case 'queued':
      return { label: STAGE_LABELS[job.stage] || 'Queued', icon: Clock, tone: 'text-muted' }
    case 'running': {
      const moving = job.stage === 'moving' || job.stage === 'postprocessing'
      // Before the first bytes, yt-dlp is still reading the page.
      if (job.stage === 'downloading' && !progress.value.downloaded_bytes && !percent.value) {
        return {
          label: job.title ? 'Starting download' : 'Getting video info',
          icon: Loader2,
          tone: 'text-amber-text',
          spin: true,
        }
      }
      return {
        label: STAGE_LABELS[job.stage] || 'Running',
        icon: moving ? Loader2 : Download,
        tone: 'text-amber-text',
        spin: moving,
      }
    }
    case 'finished':
      if (isHost.value)
        return { label: `Saved to ${props.job.destination}`, icon: HardDrive, tone: 'text-ok-text' }
      if (filesGone.value) return { label: 'Expired', icon: Archive, tone: 'text-muted' }
      if (expiresSoon.value)
        return {
          label: `Expires in ${formatTimeLeft(expiresIn.value)}`,
          icon: Clock,
          tone: 'text-amber-text',
        }
      return {
        label: job.files_expire_at ? `Ready until ${formatUntil(job.files_expire_at)}` : 'Ready',
        icon: CheckCircle2,
        tone: 'text-ok-text',
      }
    case 'failed':
      return { label: 'Failed', icon: AlertCircle, tone: 'text-ruby-text' }
    case 'canceled':
      return { label: 'Canceled', icon: Ban, tone: 'text-muted' }
    default:
      return { label: job.status, icon: Clock, tone: 'text-muted' }
  }
})

// What is downloading right now, in one line under the bar.
const progressLine = computed(() => {
  const p = progress.value
  const parts = []
  if (p.playlist_index && p.playlist_count)
    parts.push(`Video ${p.playlist_index} of ${p.playlist_count}`)
  if (p.downloaded_bytes != null && p.total_bytes) {
    parts.push(`${formatBytes(p.downloaded_bytes)} of ${formatBytes(p.total_bytes)}`)
  } else if (p.downloaded_bytes) {
    parts.push(formatBytes(p.downloaded_bytes))
  }
  if (p.speed_bps) parts.push(`${formatBytes(p.speed_bps)}/s`)
  return parts.join(' · ')
})

const timeLeft = computed(() => {
  const p = progress.value
  if (props.job.stage !== 'downloading' || p.eta_seconds == null) return ''
  return `${formatDuration(p.eta_seconds)} left`
})

const totalSize = computed(() => {
  const sum = files.value.reduce((n, f) => n + (f.size_bytes || 0), 0)
  return sum ? formatBytes(sum) : ''
})

const optionsLine = computed(() => {
  const o = props.job.options || {}
  const parts = [QUALITY_LABELS[o.quality] || o.quality]
  if (o.quality === 'audio_only') {
    parts.push(AUDIO_FORMAT_LABELS[o.audio_format] || (o.audio_format || '').toUpperCase())
    if (LOSSY_AUDIO.has(o.audio_format) && o.audio_quality && o.audio_quality !== 'best')
      parts.push(o.audio_quality)
  } else if (o.container && o.container !== 'auto') parts.push(o.container.toUpperCase())
  return parts.filter(Boolean).join(' · ')
})

const metaLine = computed(() =>
  [props.job.uploader, optionsLine.value, props.job.status === 'finished' ? totalSize.value : '']
    .filter(Boolean)
    .join(' · '),
)

// What went wrong, in plain words (yt-dlp's own message goes in Details), and
// whether running the same download again can help. When it can't, Retry is
// not offered: the job is removed, or started again with other options.
const ERRORS = {
  unsupported_url: {
    text: 'This link is not a video or playlist that can be downloaded. Check that it opens the video page itself.',
    retry: false,
  },
  private_address_blocked: {
    text: 'Links to addresses on the local network are blocked, so this one can’t be downloaded.',
    retry: false,
  },
  file_too_large: {
    text: 'The file is bigger than this server allows. Start it again with a lower quality, or ask an admin to raise the limit.',
    retry: false,
  },
  insufficient_space: {
    text: 'The server ran out of free space. Retry once an admin has freed some up.',
    retry: true,
  },
  destination_forbidden: {
    text: 'You can’t save to that server folder. Start it again to this device, or ask an admin.',
    retry: false,
  },
  destination_unavailable: {
    text: 'That server folder is not available right now. Retry later, or ask an admin to check it.',
    retry: true,
  },
  ytdlp_unavailable: {
    text: 'The downloader was not ready. Retry in a minute; an admin can check it in Settings.',
    retry: true,
  },
  format_unavailable: {
    text: 'That quality or format is not available for this video. Start it again with Best.',
    retry: false,
  },
  postprocessing_failed: {
    text: 'The download worked, but converting the file failed. Retry, or start it again with another format.',
    retry: true,
  },
  invalid_job: {
    text: 'The options of this download are not valid. Start it again from the form.',
    retry: false,
  },
}
// yt-dlp's messages, for the generic download_failed code. Most specific first:
// a private video's message also says "Sign in".
const MESSAGE_PATTERNS = [
  [/private video|is private/i, 'This video is private, so it can’t be downloaded.', false],
  [
    /confirm your age|age.restricted|inappropriate for some users/i,
    'This video is age-restricted. The site only shows it to signed-in viewers, and VortexDL can’t sign in to sites.',
    false,
  ],
  [
    /logged-in|sign in|--cookies|login required|members.only/i,
    'This site only lets signed-in viewers download this video, and VortexDL can’t sign in to sites.',
    false,
  ],
  [
    /HTTP Error 404|Not Found|does not exist|has been removed|unavailable/i,
    'Nothing can be downloaded from this link: the video was removed or never existed.',
    false,
  ],
  [
    /HTTP Error 403|Forbidden|HTTP Error 429|Too Many Requests/i,
    'The site refused the download. Retry in a while; if it keeps failing, the site is blocking downloads.',
    true,
  ],
]
const failure = computed(() => {
  const e = props.job.error
  if (!e) return { text: '', retry: true }
  if (ERRORS[e.code]) return ERRORS[e.code]
  const raw = e.message || ''
  for (const [pattern, text, retry] of MESSAGE_PATTERNS) {
    if (pattern.test(raw)) return { text, retry }
  }
  return {
    text: 'The download failed. Retry, or open Details for the downloader’s message.',
    retry: true,
  }
})

const isFailed = computed(() => props.job.status === 'failed')
// How far the transom is lit: a running job up to its progress, a job whose
// files are waiting all the way. Queued, failed, canceled and expired jobs
// are unlit: there is nothing to collect.
const litTo = computed(() => {
  if (isRunning.value) return percent.value
  if (props.job.status === 'finished' && (isHost.value || availableCount.value > 0)) return 100
  return 0
})
const isLit = computed(() => isRunning.value || litTo.value > 0)
const glass = computed(() =>
  jobGlass(props.job.palette, isDark.value, {
    failed: isFailed.value,
    lit: isLit.value,
  }),
)
const destinationLabel = computed(() =>
  isActive.value ? 'Saving to' : props.job.status === 'finished' ? 'Saved to' : 'Save to',
)
const detailsId = computed(() => `job-${props.job.id}-details`)

async function cancel() {
  try {
    await store.cancelJob(props.job.id)
    toast.success('Download canceled')
  } catch (e) {
    toast.error(
      e.code === 'job_finishing'
        ? 'The files are already moving into the folder; the job can no longer be canceled.'
        : e.message || 'Could not cancel the download',
    )
  }
}

async function retry() {
  try {
    await store.retryJob(props.job.id)
    toast.success('Download queued again')
  } catch (e) {
    toast.error(e.message || 'Could not retry the download')
  }
}

async function remove() {
  let consequence = ''
  if (isHost.value && props.job.status === 'finished')
    consequence = ` The files saved to ${serverLocation.value} stay there.`
  else if (canDownload.value)
    consequence =
      ' Its files are deleted from the server, so save them first if you still need them.'
  const ok = await confirm({
    title: 'Remove this download?',
    message: `“${title.value}” leaves the list.${consequence}`,
    confirmLabel: 'Remove download',
    tone: 'danger',
  })
  if (!ok) return
  try {
    await store.deleteJob(props.job.id)
    toast.success('Download removed')
  } catch (e) {
    toast.error(e.message || 'Could not remove the download')
  }
}

function download() {
  try {
    store.downloadJob(props.job)
  } catch (e) {
    toast.error(e.message || 'Could not start the file download')
  }
}
</script>

<template>
  <article
    class="pane job-pane"
    :class="{ 'has-wash': glass.style['--wash'], 'is-dimmed': dimmed }"
    :style="glass.style"
    :aria-labelledby="`job-${job.id}-title`"
  >
    <!-- The thumbnail's colours, behind the text (solved for contrast in utils/glass.js). -->
    <div class="job-wash" aria-hidden="true" />
    <div v-if="isRunning" class="job-unlit" :style="{ left: `${litTo}%` }" aria-hidden="true" />

    <div class="job-body px-4 pt-4 pb-3">
      <div class="flex items-start gap-3">
        <div class="job-thumb" :class="{ 'is-quiet': !isLit }" aria-hidden="true">
          <img
            v-if="showThumb"
            :src="api.jobThumbnailUrl(job.id)"
            alt=""
            loading="lazy"
            decoding="async"
            @error="thumbFailed = true"
          />
          <component :is="isAudio ? Music : Video" v-else class="h-6 w-6" />
        </div>
        <div class="min-w-0 flex-1">
          <div class="flex items-center justify-between gap-3 text-[0.8125rem] font-bold">
            <p class="flex min-w-0 items-center gap-1.5" :class="status.tone">
              <component
                :is="status.icon"
                class="h-4 w-4 shrink-0"
                :class="{ spin: status.spin }"
                aria-hidden="true"
              />
              <span class="num truncate">{{ status.label }}</span>
              <span v-if="isRunning && job.stage === 'downloading'" class="num"
                >· {{ percent }}%</span
              >
            </p>
            <p v-if="timeLeft" class="num shrink-0 text-ink">{{ timeLeft }}</p>
          </div>

          <h3
            :id="`job-${job.id}-title`"
            class="mt-1 line-clamp-2 text-base leading-snug font-bold wrap-break-word text-ink"
            :title="title"
          >
            {{ title }}
          </h3>
          <p v-if="metaLine" class="num mt-0.5 truncate text-[0.8125rem] text-muted">
            {{ metaLine }}
          </p>
          <p
            v-if="isHost"
            class="mt-0.5 flex min-w-0 items-center gap-1.5 text-[0.8125rem] text-muted"
            :title="serverLocation"
          >
            <Folder class="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span class="sr-only">{{ destinationLabel }}</span>
            <!-- Cut from the start, so the file or folder name stays visible. -->
            <span class="truncate text-left [direction:rtl]"><bdi>{{ serverLocation }}</bdi></span>
          </p>
        </div>
      </div>

      <div v-if="isActive" class="mt-3">
        <div
          class="h-1.5 overflow-hidden rounded-full bg-line"
          role="progressbar"
          :aria-valuenow="percent"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-label="`Progress of ${title}`"
        >
          <div
            class="h-full rounded-full bg-amber transition-[width] duration-700 ease-out-expo"
            :style="{ width: `${percent}%` }"
          />
        </div>
        <p v-if="progressLine" class="num mt-1.5 truncate text-[0.8125rem] text-muted">
          {{ progressLine }}
        </p>
      </div>

      <p v-if="isFailed && job.error" class="mt-2 text-sm font-medium text-ink">
        {{ failure.text }}
      </p>

      <details
        v-if="job.status === 'finished' && warnings.length"
        class="mt-1 text-[0.8125rem] text-ink"
      >
        <summary
          class="-mx-1 flex min-h-11 cursor-pointer items-center gap-1.5 rounded-md px-1 font-semibold select-none"
        >
          <AlertTriangle class="h-4 w-4 shrink-0" aria-hidden="true" />
          {{ warningSummary }}
        </summary>
        <ul class="mb-1 ml-6 list-disc space-y-0.5">
          <li v-for="(w, i) in warnings" :key="i" class="wrap-break-word">
            {{ w.message || w.code }}
          </li>
        </ul>
      </details>

      <p v-if="filesGone" class="mt-2 text-[0.8125rem] text-muted">
        The files were removed from the server when they expired.
      </p>

      <div class="mt-3 flex flex-wrap items-center gap-2">
        <!-- In a server folder the files are already where they belong: a copy is optional. -->
        <button
          v-if="canDownload"
          type="button"
          class="btn btn-sm"
          :class="isHost ? 'btn-secondary' : 'btn-primary'"
          @click="download"
        >
          <Download class="h-4 w-4" aria-hidden="true" />
          <template v-if="isHost">{{
            files.length > 1 ? 'Save a copy (zip)' : 'Save a copy'
          }}</template>
          <template v-else>{{ files.length > 1 ? 'Save all (zip)' : 'Save file' }}</template>
        </button>
        <button v-if="canRetry" type="button" class="btn btn-secondary btn-sm" @click="retry">
          <RotateCcw class="h-4 w-4" aria-hidden="true" />
          Retry
        </button>
        <button
          v-if="isActive"
          type="button"
          class="btn btn-danger-quiet btn-sm"
          :disabled="!canCancel"
          :title="canCancel ? undefined : 'The files are already moving into the folder'"
          @click="cancel"
        >
          <X class="h-4 w-4" aria-hidden="true" />
          Cancel
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-sm ml-auto"
          :aria-expanded="open"
          :aria-controls="detailsId"
          @click="emit('toggle')"
        >
          Details
          <ChevronDown
            class="h-4 w-4 transition-transform duration-200"
            :class="{ 'rotate-180': open }"
            aria-hidden="true"
          />
        </button>
        <!-- A failure that won't go away on retry: removing it is the way out. -->
        <button
          v-if="canDelete && isFailed && !canRetry"
          type="button"
          class="btn btn-secondary btn-sm order-first"
          @click="remove"
        >
          <Trash2 class="h-4 w-4" aria-hidden="true" />
          Remove
        </button>
        <button
          v-else-if="canDelete"
          type="button"
          class="btn btn-ghost btn-sm btn-icon hover:text-ruby-text!"
          :aria-label="`Remove ${title}`"
          title="Remove"
          @click="remove"
        >
          <Trash2 class="h-4 w-4" aria-hidden="true" />
        </button>
      </div>

      <div v-if="open" :id="detailsId" class="mt-3 border-t border-line pt-3 text-[0.8125rem]">
        <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
          <dt class="text-muted">Link</dt>
          <dd class="truncate text-ink" :title="job.source_url || job.url">
            {{ job.source_url || job.url }}
          </dd>
          <dt class="text-muted">Options</dt>
          <dd class="text-ink">{{ optionsLine || '—' }}</dd>
          <dt class="text-muted">{{ destinationLabel }}</dt>
          <dd class="text-ink wrap-break-word">{{ isHost ? serverLocation : 'This device' }}</dd>
          <template v-if="job.duration_seconds">
            <dt class="text-muted">Length</dt>
            <dd class="num text-ink">{{ formatDuration(job.duration_seconds) }}</dd>
          </template>
          <dt class="text-muted">Added</dt>
          <dd class="num text-ink">{{ formatDateTime(job.created_at) }}</dd>
          <template v-if="job.finished_at">
            <dt class="text-muted">Finished</dt>
            <dd class="num text-ink">{{ formatDateTime(job.finished_at) }}</dd>
          </template>
          <template v-if="canDownload && !isHost && job.files_expire_at">
            <dt class="text-muted">Kept until</dt>
            <dd class="num text-ink">{{ formatDateTime(job.files_expire_at) }}</dd>
          </template>
          <template v-if="job.error?.message">
            <dt class="text-muted">Error</dt>
            <dd class="text-ink wrap-break-word">{{ job.error.message }}</dd>
          </template>
          <template v-if="job.ytdlp_version">
            <dt class="text-muted">yt-dlp</dt>
            <dd class="num text-ink">{{ job.ytdlp_version }}</dd>
          </template>
        </dl>

        <ul v-if="files.length > 0" class="mt-3 divide-y divide-line border-t border-line">
          <li
            v-for="file in files"
            :key="file.index"
            class="flex min-h-11 items-center justify-between gap-3 py-1"
          >
            <span class="min-w-0 truncate text-ink" :title="file.relative_path || file.name">
              {{ file.relative_path || file.name }}
            </span>
            <span class="flex shrink-0 items-center gap-3">
              <span class="num text-muted">{{ formatBytes(file.size_bytes) }}</span>
              <a
                v-if="file.available"
                :href="api.jobFileUrl(job.id, file.index)"
                download
                class="link"
                :aria-label="`Save ${file.name}`"
              >
                Save
              </a>
              <span v-else class="text-muted">Expired</span>
            </span>
          </li>
        </ul>
      </div>
    </div>
  </article>
</template>
