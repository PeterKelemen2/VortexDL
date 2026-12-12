<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '@/utils/api'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useToast } from '@/composables/useToast'
import { formatBytes, formatDateTime } from '@/utils/format'
import { ExternalLink, Loader2, RefreshCw } from 'lucide-vue-next'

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
  <div class="space-y-6">
    <div
      v-if="!status && store.loading"
      class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 px-5 py-8 text-center text-sm text-slate-500"
    >
      Loading…
    </div>
    <div
      v-else-if="!status && store.error"
      class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
    >
      {{ store.error }}
    </div>

    <template v-else-if="status">
      <!-- Status -->
      <div
        class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
      >
        <div class="px-5 py-5 sm:px-8 border-b border-slate-200 dark:border-slate-800">
          <p
            class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
          >
            Status
          </p>
        </div>
        <div class="px-5 py-5 sm:px-8 space-y-4">
          <p
            v-if="!status.managed"
            class="rounded-lg border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-800 px-4 py-3 text-sm text-slate-600 dark:text-slate-300"
          >
            yt-dlp is provided by the server configuration (<code>YTDLP_PATH</code>), so the version
            manager is off.
          </p>

          <dl class="grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-[12rem_1fr]">
            <dt class="text-slate-500 dark:text-slate-400">State</dt>
            <dd class="text-slate-900 dark:text-slate-100">
              {{ STATE_LABELS[status.state] || status.state }}
            </dd>
            <dt class="text-slate-500 dark:text-slate-400">Active version</dt>
            <dd class="text-slate-900 dark:text-slate-100 font-mono">
              {{ status.active_version || '—' }}
              <span
                v-if="status.pinned"
                class="ml-2 rounded-full bg-amber-100 dark:bg-amber-900/40 px-2 py-0.5 text-xs font-semibold text-amber-700 dark:text-amber-300 font-sans"
                title="Auto-install won't replace a pinned version. Using the latest version removes the pin."
              >
                pinned
              </span>
            </dd>
            <template v-if="status.managed">
              <dt class="text-slate-500 dark:text-slate-400">Latest version</dt>
              <dd class="text-slate-900 dark:text-slate-100 font-mono">
                {{ status.latest_version || '—' }}
                <span
                  v-if="status.update_available"
                  class="ml-2 rounded-full bg-blue-100 dark:bg-blue-900/40 px-2 py-0.5 text-xs font-semibold text-blue-700 dark:text-blue-300 font-sans"
                >
                  update available
                </span>
              </dd>
              <dt class="text-slate-500 dark:text-slate-400">Previous version</dt>
              <dd class="text-slate-900 dark:text-slate-100 font-mono">
                {{ status.previous_version || '—' }}
                <button
                  v-if="
                    status.previous_version &&
                    status.installed_versions?.includes(status.previous_version)
                  "
                  type="button"
                  class="ml-2 text-xs font-sans text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-60"
                  :disabled="!!busy || installing"
                  @click="useVersion(status.previous_version)"
                >
                  Roll back
                </button>
              </dd>
              <dt class="text-slate-500 dark:text-slate-400">Last check</dt>
              <dd class="text-slate-900 dark:text-slate-100">
                {{ formatDateTime(status.last_checked_at) }}
              </dd>
              <dt class="text-slate-500 dark:text-slate-400">Next check</dt>
              <dd class="text-slate-900 dark:text-slate-100">
                {{
                  status.next_check_at
                    ? formatDateTime(status.next_check_at)
                    : 'Scheduled checks are off'
                }}
              </dd>
            </template>
          </dl>

          <div
            v-if="install"
            class="rounded-lg border px-4 py-3 text-sm"
            :class="
              install.state === 'failed'
                ? 'border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 text-red-700 dark:text-red-300'
                : 'border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-800 text-slate-700 dark:text-slate-300'
            "
          >
            <p class="flex items-center gap-2">
              <Loader2 v-if="installing" class="w-4 h-4 animate-spin shrink-0" />
              <span>
                {{ installing ? 'Installing' : 'Last install:' }}
                <span class="font-mono">{{ install.version }}</span> — {{ installProgressText }}
                <span class="text-slate-400">({{ formatDateTime(install.started_at) }})</span>
              </span>
            </p>
            <p v-if="install.error" class="mt-1 wrap-break-word">{{ install.error.message }}</p>
          </div>

          <p
            v-if="status.error"
            class="rounded-lg border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300 wrap-break-word"
          >
            {{ status.error.message }}
          </p>

          <div v-if="status.managed" class="flex flex-wrap gap-2">
            <button
              v-if="status.update_available || canRetry"
              type="button"
              class="btn"
              :disabled="!!busy || installing"
              @click="updateNow"
            >
              {{ canRetry && !status.update_available ? 'Retry' : 'Update now' }}
            </button>
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 disabled:opacity-60"
              :disabled="!!busy"
              @click="checkNow"
            >
              <RefreshCw class="w-4 h-4" :class="busy === 'check' ? 'animate-spin' : ''" />
              Check now
            </button>
          </div>
        </div>
      </div>

      <!-- Settings -->
      <div
        v-if="status.managed"
        class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
      >
        <div class="px-5 py-5 sm:px-8 border-b border-slate-200 dark:border-slate-800">
          <p
            class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
          >
            Updates
          </p>
        </div>
        <div class="px-5 py-5 sm:px-8 grid gap-4 sm:grid-cols-2">
          <div>
            <label class="block text-sm font-medium text-slate-700 dark:text-slate-300 mb-1">
              Automatic updates
            </label>
            <select
              v-model="settingsForm.auto_update"
              class="w-full rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-900 dark:text-slate-100"
              :disabled="busy === 'settings'"
              @change="saveSettings"
            >
              <option value="notify">Notify me (banner only)</option>
              <option value="install">Install automatically</option>
              <option value="off">Off (no scheduled checks)</option>
            </select>
          </div>
          <div>
            <label class="block text-sm font-medium text-slate-700 dark:text-slate-300 mb-1">
              Release channel
            </label>
            <select
              v-model="settingsForm.channel"
              class="w-full rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-900 dark:text-slate-100"
              :disabled="busy === 'settings'"
              @change="saveSettings"
            >
              <option value="stable">Stable</option>
              <option value="nightly">Nightly</option>
            </select>
          </div>
        </div>
      </div>

      <!-- Versions -->
      <div
        v-if="status.managed"
        class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
      >
        <div
          class="px-5 py-5 sm:px-8 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-3"
        >
          <div>
            <p
              class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
            >
              Versions
            </p>
            <p v-if="releases" class="text-xs text-slate-500 dark:text-slate-400 mt-1.5">
              {{ releases.channel }} channel, fetched {{ formatDateTime(releases.cached_at) }}
            </p>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 disabled:opacity-60"
            :disabled="releasesLoading"
            @click="loadReleases"
          >
            {{ releasesLoading ? 'Loading…' : releases ? 'Refresh' : 'Show versions' }}
          </button>
        </div>
        <div v-if="releasesError || releases" class="px-5 py-5 sm:px-8">
          <p v-if="releasesError" class="text-sm text-red-600 dark:text-red-400">
            {{ releasesError }}
          </p>
          <ul v-else class="divide-y divide-slate-100 dark:divide-slate-800">
            <li
              v-for="release in releases.items"
              :key="release.version"
              class="py-3 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between"
            >
              <div class="min-w-0">
                <p class="text-sm text-slate-900 dark:text-slate-100">
                  <span class="font-mono">{{ release.version }}</span>
                  <span
                    v-if="release.active"
                    class="ml-2 rounded-full bg-green-100 dark:bg-green-900/40 px-2 py-0.5 text-xs font-semibold text-green-700 dark:text-green-400"
                    >active</span
                  >
                  <span
                    v-else-if="release.installed"
                    class="ml-2 rounded-full bg-slate-100 dark:bg-slate-800 px-2 py-0.5 text-xs font-semibold text-slate-600 dark:text-slate-300"
                    >installed</span
                  >
                  <span
                    v-if="release.active && status.pinned"
                    class="ml-1 rounded-full bg-amber-100 dark:bg-amber-900/40 px-2 py-0.5 text-xs font-semibold text-amber-700 dark:text-amber-300"
                    >pinned</span
                  >
                </p>
                <p class="text-xs text-slate-500 dark:text-slate-400 truncate">
                  {{ release.title }} · {{ formatDateTime(release.published_at) }} ·
                  <a
                    :href="release.notes_url"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex items-center gap-0.5 text-blue-600 dark:text-blue-400 hover:underline"
                  >
                    Release notes <ExternalLink class="w-3 h-3" />
                  </a>
                </p>
              </div>
              <div class="shrink-0">
                <button
                  v-if="release.installed && !release.active"
                  type="button"
                  class="inline-flex items-center rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 disabled:opacity-60"
                  :disabled="!!busy || installing"
                  @click="useVersion(release.version)"
                >
                  Use
                </button>
                <button
                  v-else-if="!release.installed"
                  type="button"
                  class="inline-flex items-center rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 disabled:opacity-60"
                  :disabled="!!busy || installing"
                  @click="installVersion(release)"
                >
                  {{
                    installing && install?.version === release.version ? 'Installing…' : 'Install'
                  }}
                </button>
              </div>
            </li>
          </ul>
        </div>
      </div>
    </template>
  </div>
</template>
