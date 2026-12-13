<script setup>
import { onMounted } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useAuthStore } from '@/stores/auth'
import DownloadForm from '@/components/DownloadForm.vue'
import JobQueue from '@/components/JobQueue.vue'

const store = useJobsStore()
const auth = useAuthStore()

// The SSE connection lives in App.vue for the whole session. On page load
// its `ready` event loads the list; coming back from another page, this does.
onMounted(() => {
  store.loadJobs().catch(() => {})
})
</script>

<template>
  <div
    class="mx-auto grid max-w-6xl sm:gap-4 sm:px-4 sm:py-6 lg:grid-cols-[27rem_minmax(0,1fr)] lg:items-start"
  >
    <div
      class="window max-sm:rounded-none lg:sticky lg:top-[calc(3.5rem+1.5rem)] lg:max-h-[calc(100dvh-3.5rem-3rem)] lg:overflow-y-auto"
    >
      <section class="pane pane-cobalt px-4 pt-3.5 pb-4 sm:p-5" aria-labelledby="download-heading">
        <h1 id="download-heading" class="text-2xl font-extrabold tracking-[-0.02em]">Download</h1>
        <p class="mt-0.5 text-sm text-form-muted">
          Paste a link, then save the file here{{ auth.isAdmin ? ' or to a server folder' : '' }}.
        </p>
        <DownloadForm />
      </section>
    </div>

    <div class="window max-sm:rounded-none max-sm:pt-0">
      <JobQueue />
    </div>
  </div>
</template>
