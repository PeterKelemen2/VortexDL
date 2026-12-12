<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '@/utils/api'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useToast } from '@/composables/useToast'
import { formatBytes, formatDateTime } from '@/utils/format'
import {
  AlertCircle,
  ArrowUpCircle,
  CheckCircle2,
  ExternalLink,
  HardDrive,
  Info,
  Loader2,
  Pin,
  RefreshCw,
  RotateCcw,
} from 'lucide-vue-next'

// Admin-only yt-dlp version manager: status, update/retry, check, auto-update
// settings and the version list. Release notes are links only; their content
// is never rendered here.
const store = useYtdlpStore()
const toast = useToast()

const status = computed(() => store.status)
const install = computed(() => status.value?.install ?? null)
const installing = computed(
  () => !!install.value && !['done', 'failed'].includes(install.value.state),
)

const busy = ref('') // name of the running action
const releases = ref(null) // YtdlpReleaseList
const releasesLoading = ref(false)
const releasesError = ref('')
const settingsForm = ref({ auto_update: 'notify', channel: 'stable' })

const STATE_LABELS = {
  ready: 'Ready',
  installing: 'Installing',
  not_installed: 'Not installed',
  error: 'Error',
}
const INSTALL_STATE_LABELS = {
  downloading: 'Downloading',
  verifying: 'Verifying checksum and signature',
  testing: 'Testing',
  done: 'Done',
  failed: 'Failed',
}

const installProgressText = computed(() => {
  const p = install.value
  if (!p) return ''
  const size = p.total_bytes
    ? `${formatBytes(p.downloaded_bytes)} / ${formatBytes(p.total_bytes)}`
    : formatBytes(p.downloaded_bytes)
  return `${INSTALL_STATE_LABELS[p.state] || p.state}${p.state === 'downloading' ? ` — ${size}` : ''}`
})

const canRetry = computed(
  () => status.value?.state === 'error' || install.value?.state === 'failed',
)

watch(
  status,
  (s) => {
    if (s) settingsForm.value = { auto_update: s.auto_update, channel: s.channel }
  },
  { immediate: true },
)

async function run(name, fn, successMessage) {
  busy.value = name
  try {
    await fn()
    if (successMessage) toast.success(successMessage)
  } catch (e) {
    toast.error(e.message || 'Action failed')
  } finally {
    busy.value = ''
  }
}

function updateNow() {
  return run('install', () => store.install({ version: 'latest' }), 'Install started')
}

function checkNow() {
  return run(
    'check',
    async () => {
      const s = await store.check()
      if (releases.value) await loadReleases()
      toast.info(
        s.update_available ? `Update available: ${s.latest_version}` : 'yt-dlp is up to date',
      )
    },
    '',
  )
}

async function saveSettings() {
  await run(
    'settings',
    async () => {
      const channelChanged = settingsForm.value.channel !== status.value?.channel
      await store.saveSettings({ ...settingsForm.value })
      if (channelChanged && releases.value) await loadReleases()
    },
    'Settings saved',
  )
  // On failure, show the saved values again.
  if (status.value) {
    settingsForm.value = { auto_update: status.value.auto_update, channel: status.value.channel }
  }
}

function useVersion(version) {
  return run(
    `use:${version}`,
    async () => {
      await store.activate(version)
      if (releases.value) await loadReleases()
    },
    `Now using yt-dlp ${version}`,
  )
}

function installVersion(release) {
  return run(
    `install:${release.version}`,
    () => store.install({ version: release.version, channel: release.channel, activate: false }),
    `Installing yt-dlp ${release.version}`,
  )
}

async function loadReleases() {
  releasesLoading.value = true
  releasesError.value = ''
  try {
    releases.value = await api.listYtdlpReleases(settingsForm.value.channel)
  } catch (e) {
    releasesError.value = e.message || 'Failed to load releases'
  } finally {
    releasesLoading.value = false
  }
}

// Refresh the list when an install finishes, so "installed" flags are current.
watch(
  () => install.value?.state,
  (state, previous) => {
    if (releases.value && state !== previous && (state === 'done' || state === 'failed')) {
      loadReleases()
    }
  },
)

onMounted(() => {
  store.fetchStatus()
})
</script>

<template>
  <div class="contents">
    <section v-if="!status && store.loading" class="pane px-5 py-10">
      <p class="flex items-center justify-center gap-2 text-sm text-muted" role="status">
        <Loader2 class="spin h-4 w-4" aria-hidden="true" />
        Loading yt-dlp status…
      </p>
    </section>
    <section v-else-if="!status && store.error" class="pane p-5 sm:p-6">
      <p class="flex items-start gap-2 text-sm font-semibold text-ruby-text" role="alert">
        <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ store.error }}
      </p>
    </section>

    <template v-else-if="status">
      <!-- Status -->
      <section class="pane p-5 sm:p-6" aria-labelledby="ytdlp-status-heading">
        <h2 id="ytdlp-status-heading" class="text-base font-bold text-ink">Status</h2>

        <p
          v-if="!status.managed"
          class="mt-3 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm text-ink"
        >
          <Info class="mt-0.5 h-4 w-4 shrink-0 text-cobalt-text" aria-hidden="true" />
          <span>
            yt-dlp is provided by the server configuration (<code class="font-mono text-[0.8125rem]"
              >YTDLP_PATH</code
            >), so the version manager is off.
          </span>
        </p>

        <dl class="mt-3 divide-y divide-line text-sm">
          <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
            <dt class="text-muted">State</dt>
            <dd class="font-semibold text-ink">
              {{ STATE_LABELS[status.state] || status.state }}
            </dd>
          </div>
          <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
            <dt class="text-muted">Active version</dt>
            <dd class="flex flex-wrap items-center gap-2 text-ink">
              <span class="num font-mono">{{ status.active_version || '—' }}</span>
              <span
                v-if="status.pinned"
                class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-amber-text"
                title="Auto-install won't replace a pinned version. Using the latest version removes the pin."
              >
                <Pin class="h-3.5 w-3.5" aria-hidden="true" />
                Pinned
              </span>
            </dd>
          </div>
          <template v-if="status.managed">
            <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
              <dt class="text-muted">Latest version</dt>
              <dd class="flex flex-wrap items-center gap-2 text-ink">
                <span class="num font-mono">{{ status.latest_version || '—' }}</span>
                <span
                  v-if="status.update_available"
                  class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-cobalt-text"
                >
                  <ArrowUpCircle class="h-3.5 w-3.5" aria-hidden="true" />
                  Update available
                </span>
              </dd>
            </div>
            <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
              <dt class="text-muted sm:self-center">Previous version</dt>
              <dd class="flex flex-wrap items-center gap-2 text-ink">
                <span class="num font-mono">{{ status.previous_version || '—' }}</span>
                <button
                  v-if="
                    status.previous_version &&
                    status.installed_versions?.includes(status.previous_version)
                  "
                  type="button"
                  class="btn btn-secondary btn-sm"
                  :disabled="!!busy || installing"
                  @click="useVersion(status.previous_version)"
                >
                  <Loader2
                    v-if="busy === `use:${status.previous_version}`"
                    class="spin h-4 w-4"
                    aria-hidden="true"
                  />
                  <RotateCcw v-else class="h-4 w-4" aria-hidden="true" />
                  Roll back
                </button>
              </dd>
            </div>
            <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
              <dt class="text-muted">Last check</dt>
              <dd class="num text-ink">{{ formatDateTime(status.last_checked_at) }}</dd>
            </div>
            <div class="grid gap-0.5 py-2.5 sm:grid-cols-[12rem_minmax(0,1fr)] sm:gap-6">
              <dt class="text-muted">Next check</dt>
              <dd class="num text-ink">
                {{
                  status.next_check_at
                    ? formatDateTime(status.next_check_at)
                    : 'Scheduled checks are off'
                }}
              </dd>
            </div>
          </template>
        </dl>

        <div
          v-if="install"
          class="mt-3 rounded-md bg-sunken px-3 py-2 text-sm"
          :class="install.state === 'failed' ? 'text-ruby-text' : 'text-ink'"
        >
          <p class="flex items-start gap-2">
            <Loader2 v-if="installing" class="spin mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <AlertCircle
              v-else-if="install.state === 'failed'"
              class="mt-0.5 h-4 w-4 shrink-0"
              aria-hidden="true"
            />
            <CheckCircle2 v-else class="mt-0.5 h-4 w-4 shrink-0 text-ok-text" aria-hidden="true" />
            <span>
              {{ installing ? 'Installing' : 'Last install:' }}
              <span class="num font-mono">{{ install.version }}</span> —
              <span class="num">{{ installProgressText }}</span>
              {{ ' '
              }}<span class="num" :class="install.state === 'failed' ? '' : 'text-muted'"
                >({{ formatDateTime(install.started_at) }})</span
              >
            </span>
          </p>
          <p v-if="install.error" class="mt-1 pl-6 font-semibold wrap-break-word">
            {{ install.error.message }}
          </p>
        </div>

        <p
          v-if="status.error"
          class="mt-3 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ruby-text wrap-break-word"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          <span class="min-w-0">{{ status.error.message }}</span>
        </p>

        <div v-if="status.managed" class="mt-4 flex flex-wrap gap-2 border-t border-line pt-4">
          <button
            v-if="status.update_available || canRetry"
            type="button"
            class="btn btn-primary"
            :disabled="!!busy || installing"
            @click="updateNow"
          >
            <Loader2 v-if="busy === 'install'" class="spin h-4 w-4" aria-hidden="true" />
            {{ canRetry && !status.update_available ? 'Retry' : 'Update now' }}
          </button>
          <button type="button" class="btn btn-secondary" :disabled="!!busy" @click="checkNow">
            <RefreshCw class="h-4 w-4" :class="busy === 'check' ? 'spin' : ''" aria-hidden="true" />
            Check now
          </button>
        </div>
      </section>

      <!-- Settings -->
      <section
        v-if="status.managed"
        class="pane p-5 sm:p-6"
        aria-labelledby="ytdlp-updates-heading"
      >
        <h2 id="ytdlp-updates-heading" class="text-base font-bold text-ink">Updates</h2>
        <p class="mt-1 text-sm text-muted">Changes are saved as soon as you pick an option.</p>
        <div class="mt-4 grid gap-4 sm:grid-cols-2">
          <div>
            <label for="ytdlp-auto-update">Automatic updates</label>
            <select
              id="ytdlp-auto-update"
              v-model="settingsForm.auto_update"
              :disabled="busy === 'settings'"
              @change="saveSettings"
            >
              <option value="notify">Notify me (banner only)</option>
              <option value="install">Install automatically</option>
              <option value="off">Off (no scheduled checks)</option>
            </select>
          </div>
          <div>
            <label for="ytdlp-channel">Release channel</label>
            <select
              id="ytdlp-channel"
              v-model="settingsForm.channel"
              :disabled="busy === 'settings'"
              @change="saveSettings"
            >
              <option value="stable">Stable</option>
              <option value="nightly">Nightly</option>
            </select>
          </div>
        </div>
      </section>

      <!-- Versions -->
      <section
        v-if="status.managed"
        class="pane p-5 sm:p-6"
        aria-labelledby="ytdlp-versions-heading"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0">
            <h2 id="ytdlp-versions-heading" class="text-base font-bold text-ink">Versions</h2>
            <p v-if="releases" class="mt-1 text-sm text-muted">
              <span class="capitalize">{{ releases.channel }}</span> channel, fetched
              <span class="num">{{ formatDateTime(releases.cached_at) }}</span>
            </p>
            <p v-else class="mt-1 text-sm text-muted">
              Install another release, or switch to one that is already installed.
            </p>
          </div>
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="releasesLoading"
            @click="loadReleases"
          >
            <Loader2 v-if="releasesLoading" class="spin h-4 w-4" aria-hidden="true" />
            <RefreshCw v-else-if="releases" class="h-4 w-4" aria-hidden="true" />
            {{ releasesLoading ? 'Loading…' : releases ? 'Refresh' : 'Show versions' }}
          </button>
        </div>

        <template v-if="releasesError || releases">
          <p
            v-if="releasesError"
            class="mt-4 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ruby-text"
            role="alert"
          >
            <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            {{ releasesError }}
          </p>
          <ul v-else class="mt-4 divide-y divide-line border-t border-line">
            <li
              v-for="release in releases.items"
              :key="release.version"
              class="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between"
            >
              <div class="min-w-0">
                <p class="flex flex-wrap items-center gap-1.5 text-sm text-ink">
                  <span class="num font-mono font-semibold">{{ release.version }}</span>
                  <span
                    v-if="release.active"
                    class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-ok-text"
                  >
                    <CheckCircle2 class="h-3.5 w-3.5" aria-hidden="true" />
                    Active
                  </span>
                  <span
                    v-else-if="release.installed"
                    class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-muted"
                  >
                    <HardDrive class="h-3.5 w-3.5" aria-hidden="true" />
                    Installed
                  </span>
                  <span
                    v-if="release.active && status.pinned"
                    class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-amber-text"
                  >
                    <Pin class="h-3.5 w-3.5" aria-hidden="true" />
                    Pinned
                  </span>
                </p>
                <p class="mt-0.5 truncate text-[0.8125rem] text-muted">
                  {{ release.title }} ·
                  <span class="num">{{ formatDateTime(release.published_at) }}</span> ·
                  <a
                    :href="release.notes_url"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="link inline-flex items-center gap-0.5"
                  >
                    Release notes
                    <ExternalLink class="h-3 w-3" aria-hidden="true" />
                    <span class="sr-only">(opens in a new tab)</span>
                  </a>
                </p>
              </div>
              <div class="shrink-0">
                <button
                  v-if="release.installed && !release.active"
                  type="button"
                  class="btn btn-secondary btn-sm"
                  :aria-label="`Use ${release.version}`"
                  :disabled="!!busy || installing"
                  @click="useVersion(release.version)"
                >
                  <Loader2
                    v-if="busy === `use:${release.version}`"
                    class="spin h-4 w-4"
                    aria-hidden="true"
                  />
                  Use
                </button>
                <button
                  v-else-if="!release.installed"
                  type="button"
                  class="btn btn-secondary btn-sm"
                  :aria-label="`Install ${release.version}`"
                  :disabled="!!busy || installing"
                  @click="installVersion(release)"
                >
                  <Loader2
                    v-if="
                      busy === `install:${release.version}` ||
                      (installing && install?.version === release.version)
                    "
                    class="spin h-4 w-4"
                    aria-hidden="true"
                  />
                  {{
                    installing && install?.version === release.version ? 'Installing…' : 'Install'
                  }}
                </button>
              </div>
            </li>
          </ul>
        </template>
      </section>
    </template>
  </div>
</template>
