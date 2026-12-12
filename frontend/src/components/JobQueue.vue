<script setup>
import { computed, ref, watch } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import JobCard from '@/components/JobCard.vue'
import { formatBytes, formatTimeLeft } from '@/utils/format'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'

const store = useJobsStore()

const filters = [
  { value: '', label: 'All', empty: 'No downloads yet' },
  { value: 'running', label: 'Active', empty: 'Nothing is downloading right now' },
  { value: 'finished', label: 'Finished', empty: 'No finished downloads' },
  { value: 'failed', label: 'Failed', empty: 'No failed downloads' },
]

// No downloads at all (not just none under a filter): the filters have nothing to filter.
const noJobsAtAll = computed(
  () => !store.statusFilter && store.total === 0 && store.jobs.length === 0 && !store.loading,
)

// Device files waiting on the server, against the quota.
const storage = computed(() => {
  const u = store.usage
  if (!u || !u.device_bytes) return null
  const used = formatBytes(u.device_bytes)
  if (!u.quota_bytes) return { text: `${used} kept`, full: false }
  return {
    text: `${used} of ${formatBytes(u.quota_bytes)}`,
    full: u.device_bytes >= u.quota_bytes * 0.9,
  }
})
const retention = computed(() => {
  const s = store.usage?.retention_seconds
  if (!s) return ''
  return s % 86400 === 0
    ? `${s / 86400 === 1 ? '24 hours' : `${s / 86400} days`}`
    : formatTimeLeft(s * 1000)
})

const totalPages = computed(() => Math.max(1, Math.ceil(store.total / store.pageSize)))
const currentFilter = computed(
  () => filters.find((f) => f.value === store.statusFilter) ?? filters[0],
)

// One pane's details open at a time; the others drain their colour.
const openId = ref(null)
function toggle(id) {
  openId.value = openId.value === id ? null : id
}
watch(
  () => store.jobs.map((j) => j.id),
  (ids) => {
    if (openId.value != null && !ids.includes(openId.value)) openId.value = null
  },
)

function prev() {
  if (store.page > 1) store.setPage(store.page - 1)
}
function next() {
  if (store.page < totalPages.value) store.setPage(store.page + 1)
}
</script>

<template>
  <section class="grid content-start gap-[3px]" aria-labelledby="downloads-heading">
    <div class="pane-bar flex flex-wrap items-center gap-x-3 px-3 pt-2 sm:px-4">
      <h2 id="downloads-heading" class="py-2 text-[0.9375rem] font-extrabold">Your downloads</h2>
      <span
        v-if="storage"
        class="num ml-auto text-xs font-semibold"
        :class="storage.full ? 'text-amber' : 'text-bar-muted'"
        :title="`Files waiting on the server for you${retention ? `, each kept for ${retention}` : ''}`"
      >
        <span class="sr-only">Files waiting on the server:</span>
        {{ storage.text }}
        <template v-if="storage.full"> · nearly full</template>
      </span>
      <span
        class="flex items-center gap-1.5 text-xs font-semibold text-bar-muted"
        :class="{ 'ml-auto': !storage }"
        role="status"
      >
        <span
          class="h-2 w-2 rounded-full"
          :class="store.sseConnected ? 'bg-live' : 'bg-bar-muted'"
          aria-hidden="true"
        />
        {{ store.sseConnected ? 'Live' : 'Reconnecting…' }}
      </span>
      <div
        v-if="!noJobsAtAll"
        class="-mx-3 flex w-[calc(100%+1.5rem)] overflow-x-auto"
        role="group"
        aria-label="Show"
      >
        <button
          v-for="f in filters"
          :key="f.value"
          type="button"
          class="tab text-bar-muted hover:text-bar-ink"
          :class="{ 'text-bar-ink!': store.statusFilter === f.value }"
          :aria-pressed="store.statusFilter === f.value"
          @click="store.setStatusFilter(f.value)"
        >
          {{ f.label }}
        </button>
      </div>
    </div>

    <template v-if="store.loading && store.jobs.length === 0">
      <div v-for="n in 3" :key="n" class="pane h-28 p-2.5" aria-hidden="true">
        <div class="h-full rounded-md bg-sunken motion-safe:animate-pulse" />
      </div>
      <p class="sr-only" role="status">Loading downloads</p>
    </template>

    <!-- First use: an empty pane of clear glass, waiting to be lit. -->
    <div v-else-if="noJobsAtAll" class="pane job-pane">
      <div class="job-transom" aria-hidden="true">
        <span v-for="i in 3" :key="i" class="job-piece job-piece-clear" />
        <span class="job-unlit" style="left: 0" />
      </div>
      <div class="px-5 pt-6 pb-7 sm:px-6">
        <p class="text-base font-bold text-ink">No downloads yet</p>
        <p class="mt-1 max-w-md text-sm text-muted">
          Paste a link and start a download. It shows up here, and its glass takes the colours of
          the video and lights up as the file comes in.
        </p>
        <p v-if="retention" class="mt-3 max-w-md text-sm text-muted">
          Files for this device wait on the server for {{ retention }}, then they are deleted. Save
          them before then.
        </p>
      </div>
    </div>

    <div v-else-if="store.jobs.length === 0" class="pane px-5 py-10 text-center">
      <p class="text-base font-bold text-ink">{{ currentFilter.empty }}</p>
      <button
        type="button"
        class="btn btn-secondary btn-sm mt-4"
        @click="store.setStatusFilter('')"
      >
        Show all downloads
      </button>
    </div>

    <TransitionGroup
      v-else
      tag="div"
      class="grid gap-[3px]"
      enter-active-class="transition duration-500 ease-out-expo"
      enter-from-class="opacity-0 -translate-y-2"
      move-class="transition duration-500 ease-out-expo"
    >
      <JobCard
        v-for="job in store.jobs"
        :key="job.id"
        :job="job"
        :open="openId === job.id"
        :dimmed="openId != null && openId !== job.id"
        @toggle="toggle(job.id)"
      />
    </TransitionGroup>

    <nav
      v-if="totalPages > 1"
      class="pane flex items-center justify-between gap-3 px-3 py-2"
      aria-label="Pages"
    >
      <button type="button" class="btn btn-ghost btn-sm" :disabled="store.page <= 1" @click="prev">
        <ChevronLeft class="h-4 w-4" aria-hidden="true" /> Newer
      </button>
      <span class="num text-[0.8125rem] text-muted">Page {{ store.page }} of {{ totalPages }}</span>
      <button
        type="button"
        class="btn btn-ghost btn-sm"
        :disabled="store.page >= totalPages"
        @click="next"
      >
        Older <ChevronRight class="h-4 w-4" aria-hidden="true" />
      </button>
    </nav>
    <!-- Jobs that finish or fail while the page is open, read out once. -->
    <p class="sr-only" aria-live="polite">{{ store.announcement }}</p>
  </section>
</template>
