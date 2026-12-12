<script setup>
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useToast } from '@/composables/useToast'
import { formatBytes } from '@/utils/format'
import { ArrowUp, Loader2, AlertCircle, X } from 'lucide-vue-next'

// Admin-only notices about yt-dlp: first-run setup progress, a failed setup,
// and the "update available" banner.
const store = useYtdlpStore()
const toast = useToast()
const router = useRouter()
const busy = ref(false)

const status = computed(() => store.status)
const install = computed(() => status.value?.install ?? null)
const installing = computed(
  () => !!install.value && !['done', 'failed'].includes(install.value.state),
)

const setupInProgress = computed(
  () =>
    status.value?.managed &&
    (status.value.state === 'installing' || status.value.state === 'not_installed'),
)
const setupFailed = computed(() => status.value?.managed && status.value.state === 'error')

const progressText = computed(() => {
  const p = install.value
  if (!p) return ''
  const size = p.total_bytes
    ? `${formatBytes(p.downloaded_bytes)} / ${formatBytes(p.total_bytes)}`
    : formatBytes(p.downloaded_bytes)
  return p.state === 'downloading' ? size : p.state
})

const releasesBetween = computed(() => status.value?.update?.releases_between?.length ?? 0)

async function updateNow() {
  busy.value = true
  try {
    await store.install({ version: 'latest' })
  } catch (e) {
    toast.error(e.message || 'Failed to start the yt-dlp install')
  } finally {
    busy.value = false
  }
}

async function dismiss() {
  busy.value = true
  try {
    await store.dismiss()
  } catch (e) {
    toast.error(e.message || 'Failed to dismiss')
  } finally {
    busy.value = false
  }
}

function openSettings() {
  router.push({ name: 'settings', query: { tab: 'ytdlp' } })
}
</script>

<template>
  <div
    v-if="setupInProgress || setupFailed || store.bannerVisible"
    class="mx-auto max-w-6xl px-4 pt-4"
  >
    <!-- First-run setup -->
    <div
      v-if="setupInProgress"
      class="flex items-center gap-3 rounded-xl border border-blue-200 dark:border-blue-900 bg-blue-50 dark:bg-blue-950/40 px-4 py-3 text-sm text-blue-800 dark:text-blue-300"
    >
      <Loader2 class="w-4 h-4 shrink-0 animate-spin" />
      <span>
        Setting up yt-dlp<template v-if="install?.version"> {{ install.version }}</template>
        <template v-if="progressText"> — {{ progressText }}</template>. Downloads wait until it's
        ready.
      </span>
    </div>

    <!-- Setup failed -->
    <div
      v-else-if="setupFailed"
      class="flex flex-col gap-3 rounded-xl border border-red-200 dark:border-red-900 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-800 dark:text-red-300 sm:flex-row sm:items-center"
    >
      <AlertCircle class="w-4 h-4 shrink-0" />
      <span class="flex-1 wrap-break-word">
        yt-dlp setup failed: {{ status.error?.message || 'unknown error' }}
      </span>
      <button
        type="button"
        class="btn bg-red-600 hover:bg-red-700 shrink-0"
        :disabled="busy || installing"
        @click="updateNow"
      >
        {{ installing ? 'Installing…' : 'Retry' }}
      </button>
    </div>

    <!-- Update available -->
    <div
      v-else-if="store.bannerVisible"
      class="flex flex-col gap-3 rounded-xl border border-amber-200 dark:border-amber-900 bg-amber-50 dark:bg-amber-950/40 px-4 py-3 text-sm text-amber-900 dark:text-amber-300 sm:flex-row sm:items-center"
    >
      <ArrowUp class="w-4 h-4 shrink-0" />
      <span class="flex-1">
        yt-dlp update available: {{ store.bannerFrom }} → {{ store.bannerTo }}
        <template v-if="releasesBetween > 1">({{ releasesBetween }} releases)</template>
        <button type="button" class="ml-1 underline hover:no-underline" @click="openSettings">
          Show all versions
        </button>
      </span>
      <span v-if="installing" class="inline-flex items-center gap-1.5 shrink-0">
        <Loader2 class="w-4 h-4 animate-spin" />
        Installing {{ install.version }} — {{ progressText }}
      </span>
      <div v-else class="flex items-center gap-2 shrink-0">
        <button type="button" class="btn" :disabled="busy" @click="updateNow">Update now</button>
        <button
          type="button"
          class="inline-flex items-center gap-1 rounded-lg px-2 py-2 text-amber-800 dark:text-amber-300 hover:bg-amber-100 dark:hover:bg-amber-900/40"
          :disabled="busy"
          title="Dismiss for this version"
          @click="dismiss"
        >
          <X class="w-4 h-4" />
          Dismiss
        </button>
      </div>
    </div>
  </div>
</template>
