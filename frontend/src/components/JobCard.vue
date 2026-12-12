<script setup>
import { computed, ref } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { api } from '@/utils/api'
import { formatBytes, formatDateTime, formatDuration } from '@/utils/format'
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
  ChevronRight,
} from 'lucide-vue-next'

const props = defineProps({
  job: { type: Object, required: true },
})

const store = useJobsStore()
const toast = useToast()
const { confirm } = useConfirm()
const showFiles = ref(false)

// JobStage labels (the finer-grained state shown while a job is queued or running).
const STAGE_LABELS = {
  queued: 'Queued',
  waiting_for_ytdlp: 'Waiting for yt-dlp setup',
  downloading: 'Downloading',
  postprocessing: 'Processing',
  moving: 'Moving to folder',
  done: 'Done',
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

const statusMeta = computed(() => {
  switch (props.job.status) {
    case 'queued':
      return {
        label: STAGE_LABELS[props.job.stage] || 'Queued',
        icon: Clock,
        color: 'text-slate-500',
        badge: 'bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300',
      }
    case 'running':
      return {
        label: STAGE_LABELS[props.job.stage] || 'Running',
        icon: Loader2,
        color: 'text-blue-500',
        badge: 'bg-blue-100 dark:bg-blue-900/40 text-blue-700 dark:text-blue-400',
        spin: true,
      }
    case 'finished':
      return {
        label: 'Finished',
        icon: CheckCircle2,
        color: 'text-green-500',
        badge: 'bg-green-100 dark:bg-green-900/40 text-green-700 dark:text-green-400',
      }
    case 'failed':
      return {
        label: 'Failed',
        icon: AlertCircle,
        color: 'text-red-500',
        badge: 'bg-red-100 dark:bg-red-900/40 text-red-700 dark:text-red-400',
      }
    case 'canceled':
      return {
        label: 'Canceled',
        icon: Ban,
        color: 'text-slate-400',
        badge: 'bg-slate-100 dark:bg-slate-800 text-slate-500',
      }
    default:
      return {
        label: props.job.status,
        icon: Clock,
        color: 'text-slate-500',
        badge: 'bg-slate-100 text-slate-600',
      }
  }
})

const title = computed(() => props.job.title || props.job.url || `Job #${props.job.id}`)

const isActive = computed(() => props.job.status === 'queued' || props.job.status === 'running')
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
const progressDetails = computed(() => {
  const p = progress.value
  const parts = []
  if (p.playlist_index && p.playlist_count)
    parts.push(`item ${p.playlist_index} of ${p.playlist_count}`)
  if (p.downloaded_bytes != null && p.total_bytes) {
    parts.push(`${formatBytes(p.downloaded_bytes)} / ${formatBytes(p.total_bytes)}`)
  } else if (p.downloaded_bytes) {
    parts.push(formatBytes(p.downloaded_bytes))
  }
  if (p.speed_bps) parts.push(`${formatBytes(p.speed_bps)}/s`)
  if (p.eta_seconds != null && props.job.stage === 'downloading') {
    parts.push(`${formatDuration(p.eta_seconds)} left`)
  }
  return parts.join(' · ')
})

const hostTarget = computed(() =>
  isHost.value ? [props.job.destination, props.job.subfolder].filter(Boolean).join('/') : '',
)

async function cancel() {
  try {
    await store.cancelJob(props.job.id)
    toast.success('Job canceled')
  } catch (e) {
    toast.error(
      e.code === 'job_finishing'
        ? 'The files are already moving into the folder; the job can no longer be canceled.'
        : e.message || 'Failed to cancel job',
    )
  }
}

async function retry() {
  try {
    await store.retryJob(props.job.id)
    toast.success('Job re-queued')
  } catch (e) {
    toast.error(e.message || 'Failed to retry job')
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
    toast.success('Job removed')
  } catch (e) {
    toast.error(e.message || 'Failed to remove job')
  }
}

function download() {
  try {
    store.downloadJob(props.job)
  } catch (e) {
    toast.error(e.message || 'Download failed')
  }
}
</script>

<template>
  <div
    class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4"
  >
    <div class="flex items-start gap-3">
      <div
        class="shrink-0 w-16 h-12 rounded-lg overflow-hidden bg-slate-100 dark:bg-slate-800 flex items-center justify-center"
      >
        <component
          :is="statusMeta.icon"
          class="w-5 h-5 text-slate-400"
          :class="statusMeta.spin ? 'animate-spin' : ''"
        />
      </div>

      <div class="flex-1 min-w-0">
        <div class="flex items-start justify-between gap-2">
          <p class="font-medium text-slate-900 dark:text-slate-100 truncate" :title="title">
            {{ title }}
          </p>
          <div class="flex items-center gap-2 shrink-0">
            <button
              v-if="canDownload"
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white px-3 py-1.5 text-sm font-medium"
              :title="files.length > 1 ? 'Download all files as a zip' : 'Download the file'"
              @click="download"
            >
              <Download class="w-4 h-4" />
              {{ files.length > 1 ? 'Download zip' : 'Download' }}
            </button>
            <button
              v-if="canRetry"
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700"
              @click="retry"
            >
              <RotateCcw class="w-4 h-4" />
              Retry
            </button>
            <button
              v-if="isActive"
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-950/40 disabled:opacity-50"
              :disabled="!canCancel"
              @click="cancel"
            >
              <X class="w-4 h-4" />
              Cancel
            </button>
            <button
              v-if="canDelete"
              type="button"
              class="inline-flex items-center rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 p-1.5 text-slate-500 dark:text-slate-400 hover:text-red-600 dark:hover:text-red-400 hover:bg-red-50 dark:hover:bg-red-950/40"
              title="Remove"
              aria-label="Remove"
              @click="remove"
            >
              <Trash2 class="w-4 h-4" />
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-2 mt-1">
          <span
            :class="[
              'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-semibold',
              statusMeta.badge,
            ]"
          >
            <component
              :is="statusMeta.icon"
              class="w-3 h-3"
              :class="statusMeta.spin ? 'animate-spin' : ''"
            />
            {{ statusMeta.label }}
          </span>
          <span v-if="isHost" class="inline-flex items-center gap-1 text-xs text-slate-400 min-w-0">
            <HardDrive class="w-3 h-3 shrink-0" />
            <span class="truncate font-mono">{{ hostTarget }}</span>
          </span>
          <span v-if="job.uploader" class="text-xs text-slate-400 truncate">{{
            job.uploader
          }}</span>
        </div>

        <div v-if="isActive" class="mt-2">
          <div class="flex items-center justify-between gap-2 mb-1">
            <span class="text-xs text-slate-400">{{ progress.percent || 0 }}%</span>
            <span v-if="progressDetails" class="text-xs text-slate-400 truncate">{{
              progressDetails
            }}</span>
          </div>
          <div class="h-1.5 w-full rounded-full bg-slate-100 dark:bg-slate-800 overflow-hidden">
            <div
              class="h-full rounded-full bg-blue-500 transition-all duration-300"
              :style="{ width: `${progress.percent || 0}%` }"
            />
          </div>
        </div>

        <p
          v-if="job.status === 'failed' && job.error"
          class="mt-2 text-xs text-red-600 dark:text-red-400 wrap-break-word"
        >
          {{ job.error.message || job.error.code }}
        </p>

        <details
          v-if="job.status === 'finished' && warnings.length"
          class="mt-2 text-xs text-amber-700 dark:text-amber-400"
        >
          <summary class="cursor-pointer select-none">{{ warningSummary }}</summary>
          <ul class="mt-1 ml-4 list-disc space-y-0.5">
            <li v-for="(w, i) in warnings" :key="i" class="wrap-break-word">
              {{ w.message || w.code }}
            </li>
          </ul>
        </details>

        <p
          v-if="canDownload && !isHost && job.files_expire_at"
          class="mt-2 text-xs text-slate-500 dark:text-slate-400"
        >
          Files are kept on the server until {{ formatDateTime(job.files_expire_at) }}.
        </p>
        <p v-if="filesGone" class="mt-2 text-xs text-slate-500 dark:text-slate-400">
          The downloaded files have expired and were removed from the server.
        </p>

        <!-- Several files (a playlist): list them for single downloads. -->
        <div v-if="job.status === 'finished' && files.length > 1" class="mt-2">
          <button
            type="button"
            class="inline-flex items-center gap-1 text-xs font-medium text-slate-500 dark:text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
            @click="showFiles = !showFiles"
          >
            <component :is="showFiles ? ChevronDown : ChevronRight" class="w-3.5 h-3.5" />
            {{ files.length }} files
          </button>
          <ul v-if="showFiles" class="mt-1 space-y-1">
            <li
              v-for="file in files"
              :key="file.index"
              class="flex items-center justify-between gap-2 text-xs text-slate-600 dark:text-slate-300"
            >
              <span class="truncate" :title="file.relative_path || file.name">
                {{ file.relative_path || file.name }}
              </span>
              <span class="flex items-center gap-2 shrink-0">
                <span class="text-slate-400">{{ formatBytes(file.size_bytes) }}</span>
                <a
                  v-if="file.available"
                  :href="api.jobFileUrl(job.id, file.index)"
                  download
                  class="text-blue-600 dark:text-blue-400 hover:underline"
                >
                  Download
                </a>
                <span v-else class="text-slate-400">expired</span>
              </span>
            </li>
          </ul>
        </div>
      </div>
    </div>
  </div>
</template>
