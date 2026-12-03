<script setup>
import { onMounted } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useAuthStore } from '@/stores/auth'
import DownloadForm from '@/components/DownloadForm.vue'
import JobQueue from '@/components/JobQueue.vue'

const store = useJobsStore()
const auth = useAuthStore()

// The SSE connection lives in App.vue for the whole session; its `ready`
// event reloads the list too.
onMounted(() => {
  store.fetchJobs().catch(() => {})
})
</script>

<template>
  <div class="bg-slate-50 dark:bg-slate-950 min-h-[calc(100vh-4rem)]">
    <div class="mx-auto max-w-6xl px-4 py-8 lg:py-10">
      <div class="mb-7">
        <h1 class="text-xl font-bold text-slate-900 dark:text-slate-100">Download</h1>
        <p class="text-sm text-slate-500 dark:text-slate-400 mt-1">
          Paste a URL, choose your options, and download to this device{{
            auth.isAdmin ? ' or to a folder on the server' : ''
          }}.
        </p>
      </div>

      <div class="grid grid-cols-1 lg:grid-cols-2 gap-8 lg:items-start">
        <div>
          <DownloadForm />
        </div>
        <div class="lg:sticky lg:top-8 h-[calc(100vh-15rem)]">
          <JobQueue />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped></style>
