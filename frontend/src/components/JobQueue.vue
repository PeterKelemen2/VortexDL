<script setup>
import { computed, ref, watch } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import JobCard from '@/components/JobCard.vue'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'

const store = useJobsStore()

const filters = [
  { value: '', label: 'All', empty: 'No downloads yet' },
  { value: 'running', label: 'Active', empty: 'Nothing is downloading right now' },
  { value: 'finished', label: 'Finished', empty: 'No finished downloads' },
  { value: 'failed', label: 'Failed', empty: 'No failed downloads' },
]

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
        class="ml-auto flex items-center gap-1.5 text-xs font-semibold text-bar-muted"
        role="status"
      >
        <span
          class="h-2 w-2 rounded-full"
          :class="store.sseConnected ? 'bg-[#7fd06a]' : 'bg-[#6a6d75]'"
          aria-hidden="true"
        />
        {{ store.sseConnected ? 'Live' : 'Reconnecting…' }}
      </span>
      <div class="-mx-3 flex w-[calc(100%+1.5rem)] overflow-x-auto" role="group" aria-label="Show">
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

    <div v-else-if="store.jobs.length === 0" class="pane px-5 py-10 text-center">
      <p class="text-base font-bold text-ink">{{ currentFilter.empty }}</p>
      <p v-if="!store.statusFilter" class="mx-auto mt-1 max-w-xs text-sm text-muted">
        Paste a link and start a download. It shows up here with its progress.
      </p>
      <button
        v-else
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
  </section>
</template>
