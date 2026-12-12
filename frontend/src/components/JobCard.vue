<script setup>
import { computed } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { useTheme } from '@/composables/useTheme'
import { api } from '@/utils/api'
import { glassStyle } from '@/utils/glass'
import { formatBytes, formatDateTime, formatDuration, formatUntil } from '@/utils/format'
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
  TriangleAlert,
  Archive,
} from 'lucide-vue-next'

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
  '1080p': '1080p',
  '720p': '720p',
  '480p': '480p',
  '360p': '360p',
  audio_only: 'Audio only',
}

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

const title = computed(() => props.job.title || props.job.url || `Job #${props.job.id}`)

const isActive = computed(() => props.job.status === 'queued' || props.job.status === 'running')
const isRunning = computed(() => props.job.status === 'running')
const isHost = computed(() => props.job.destination && props.job.destination !== 'device')
// Once files are moving into a host folder the job can't be canceled (409 job_finishing).
const canCancel = computed(() => isActive.value && props.job.stage !== 'moving')
const canRetry = computed(() => props.job.status === 'failed' || props.job.status === 'canceled')
const canDelete = computed(() => !isActive.value)

const files = computed(() => props.job.files ?? [])
const availableCount = computed(() => files.value.filter((f) => f.available).length)
const canDownload = computed(() => props.job.status === 'finished' && availableCount.value > 0)
const filesGone = computed(
  () => props.job.status === 'finished' && files.value.length > 0 && availableCount.value === 0,
)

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

const hostTarget = computed(() =>
  isHost.value ? [props.job.destination, props.job.subfolder].filter(Boolean).join('/') : '',
)

const status = computed(() => {
  const job = props.job
  switch (job.status) {
    case 'queued':
      return { label: STAGE_LABELS[job.stage] || 'Queued', icon: Clock, tone: 'text-muted' }
    case 'running': {
      const moving = job.stage === 'moving' || job.stage === 'postprocessing'
      return {
        label: STAGE_LABELS[job.stage] || 'Running',
        icon: moving ? Loader2 : Download,
        tone: 'text-amber-text',
        spin: moving,
      }
    }
    case 'finished':
      if (isHost.value)
        return { label: `Saved to ${hostTarget.value}`, icon: HardDrive, tone: 'text-ok-text' }
      if (filesGone.value) return { label: 'Expired', icon: Archive, tone: 'text-muted' }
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
  if (o.quality === 'audio_only') parts.push((o.audio_format || '').toUpperCase())
  else if (o.container && o.container !== 'auto') parts.push(o.container.toUpperCase())
  return parts.filter(Boolean).join(' · ')
})

const metaLine = computed(() =>
  [props.job.uploader, optionsLine.value, props.job.status === 'finished' ? totalSize.value : '']
    .filter(Boolean)
    .join(' · '),
)

// What went wrong, in plain words. yt-dlp's own message goes in Details.
const ERROR_TEXT = {
  unsupported_url:
    'This link is not a video or playlist that can be downloaded. Check that it opens the video page itself.',
  private_address_blocked:
    'Links to addresses on the local network are blocked, so this one can’t be downloaded.',
  file_too_large:
    'The file is bigger than this server allows. Pick a lower quality, or ask an admin to raise the limit.',
  insufficient_space: 'The server ran out of free space. Ask an admin to free some up.',
  destination_forbidden:
    'You can’t save to that server folder. Save it to this device instead, or ask an admin.',
  destination_unavailable:
    'That server folder is not available right now. Retry later, or ask an admin to check it.',
  ytdlp_unavailable: 'The downloader is not ready yet. An admin can check it in Settings.',
  format_unavailable: 'That quality or format is not available for this video. Try Best.',
  postprocessing_failed:
    'The download worked, but converting the file failed. Retry, or pick another format.',
  invalid_job: 'The options of this download are not valid. Start it again from the form.',
}
const errorText = computed(() => {
  const e = props.job.error
  if (!e) return ''
  if (ERROR_TEXT[e.code]) return ERROR_TEXT[e.code]
  const raw = e.message || ''
  if (/logged-in|sign in|--cookies|login required/i.test(raw))
    return 'This site only lets signed-in viewers download this video, and VortexDL can’t sign in to sites.'
  if (/HTTP Error 403|Forbidden/i.test(raw))
    return 'The site refused the download. Retry in a while; if it keeps failing, the site is blocking downloads.'
  if (/HTTP Error 404|Not Found/i.test(raw))
    return 'Nothing was found at this link. Check the link and start it again.'
  if (/private video|is private/i.test(raw))
    return 'This video is private, so it can’t be downloaded.'
  return 'The download failed. Retry, or open Details for the downloader’s message.'
})

const glass = computed(() => glassStyle(props.job.palette, isDark.value))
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
  const ok = await confirm({
    title: 'Remove download',
    message: isHost.value
      ? 'Remove this job from the list? Files already saved to the server folder stay there.'
      : 'Remove this job and delete its downloaded files from the server?',
    confirmLabel: 'Remove',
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
    :class="{ 'has-glass': glass, 'is-dimmed': dimmed }"
    :style="glass"
    :aria-labelledby="`job-${job.id}-title`"
  >
    <div class="job-fields" aria-hidden="true" />
    <div v-if="isRunning" class="job-unlit" :style="{ left: `${percent}%` }" aria-hidden="true" />

    <div class="job-frost" aria-hidden="true" />
    <div class="job-body px-4 pt-4 pb-3">
      <div class="flex items-center justify-between gap-3 text-[0.8125rem] font-bold">
        <p class="flex min-w-0 items-center gap-1.5" :class="status.tone">
          <component
            :is="status.icon"
            class="h-4 w-4 shrink-0"
            :class="{ spin: status.spin }"
            aria-hidden="true"
          />
          <span class="truncate">{{ status.label }}</span>
          <span v-if="isRunning && job.stage === 'downloading'" class="num">· {{ percent }}%</span>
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
      <p v-if="metaLine" class="num mt-0.5 truncate text-[0.8125rem] text-muted">{{ metaLine }}</p>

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

      <p v-if="job.status === 'failed' && job.error" class="mt-2 text-sm font-medium text-ink">
        {{ errorText }}
      </p>

      <details
        v-if="job.status === 'finished' && warnings.length"
        class="mt-2 text-[0.8125rem] text-amber-text"
      >
        <summary class="flex cursor-pointer items-center gap-1.5 font-semibold select-none">
          <TriangleAlert class="h-4 w-4 shrink-0" aria-hidden="true" />
          {{ warningSummary }}
        </summary>
        <ul class="mt-1 ml-6 list-disc space-y-0.5 text-ink">
          <li v-for="(w, i) in warnings" :key="i" class="wrap-break-word">
            {{ w.message || w.code }}
          </li>
        </ul>
      </details>

      <p v-if="filesGone" class="mt-2 text-[0.8125rem] text-muted">
        The files were removed from the server when they expired.
      </p>

      <div class="mt-3 flex flex-wrap items-center gap-2">
        <button v-if="canDownload" type="button" class="btn btn-primary btn-sm" @click="download">
          <Download class="h-4 w-4" aria-hidden="true" />
          {{ files.length > 1 ? 'Save all (zip)' : 'Save file' }}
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
        <button
          v-if="canDelete"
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
          <dt class="text-muted">Saved to</dt>
          <dd class="truncate text-ink">{{ isHost ? hostTarget : 'This device' }}</dd>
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
