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
    class="mx-auto max-w-6xl sm:px-4 sm:pt-6"
  >
    <div class="window rounded-none sm:rounded-md">
      <!-- First-run setup -->
      <div
        v-if="setupInProgress"
        class="pane flex items-center gap-3 px-4 py-3 text-sm text-ink"
        role="status"
      >
        <Loader2 class="spin h-4 w-4 shrink-0 text-cobalt-text" aria-hidden="true" />
        <span>
          Setting up yt-dlp<template v-if="install?.version"> {{ install.version }}</template>
          <span v-if="progressText" class="num"> — {{ progressText }}</span>. Downloads wait until
          it is ready.
        </span>
      </div>

      <!-- Setup failed -->
      <div
        v-else-if="setupFailed"
        class="pane flex flex-col gap-3 px-4 py-3 text-sm text-ink sm:flex-row sm:items-center"
        role="alert"
      >
        <AlertCircle class="h-5 w-5 shrink-0 text-ruby-text" aria-hidden="true" />
        <span class="flex-1 wrap-break-word">
          <strong class="font-bold">yt-dlp could not be set up.</strong>
          {{ status.error?.message || 'Unknown error' }}
        </span>
        <button
          type="button"
          class="btn btn-primary btn-sm shrink-0"
          :disabled="busy || installing"
          @click="updateNow"
        >
          {{ installing ? 'Installing…' : 'Try again' }}
        </button>
      </div>

      <!-- Update available -->
      <div
        v-else-if="store.bannerVisible"
        class="pane flex flex-col gap-3 px-4 py-3 text-sm text-ink sm:flex-row sm:items-center"
      >
        <ArrowUp class="h-5 w-5 shrink-0 text-amber-text" aria-hidden="true" />
        <span class="flex-1">
          <strong class="font-bold">yt-dlp update available:</strong>
          <span class="num"> {{ store.bannerFrom }} → {{ store.bannerTo }}</span>
          <template v-if="releasesBetween > 1"> ({{ releasesBetween }} releases)</template>.
          <button type="button" class="link" @click="openSettings">See all versions</button>
        </span>
        <span v-if="installing" class="num inline-flex shrink-0 items-center gap-1.5" role="status">
          <Loader2 class="spin h-4 w-4" aria-hidden="true" />
          Installing {{ install.version }} — {{ progressText }}
        </span>
        <div v-else class="flex shrink-0 items-center gap-2">
          <button type="button" class="btn btn-primary btn-sm" :disabled="busy" @click="updateNow">
            Update now
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            :disabled="busy"
            title="Hide until the next version"
            @click="dismiss"
          >
            <X class="h-4 w-4" aria-hidden="true" />
            Dismiss
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
