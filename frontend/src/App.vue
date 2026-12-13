<script setup>
import { computed, watch } from 'vue'
import { useRoute } from '@/router/router'
import { useAuthStore } from '@/stores/auth'
import { useJobsStore } from '@/stores/jobs'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useTheme } from '@/composables/useTheme'
import TopBar from '@/components/TopBar.vue'
import ToastContainer from '@/components/ToastContainer.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import YtdlpBanner from '@/components/YtdlpBanner.vue'

const auth = useAuthStore()
const jobs = useJobsStore()
const ytdlp = useYtdlpStore()
const route = useRoute()
const { init: initTheme } = useTheme()

initTheme()

const showShell = computed(() => auth.isAuthenticated && !route.meta.guestOnly)

// One SSE connection per signed-in tab, for every page (job updates, the
// admin yt-dlp events and `session_revoked`). Dropped on logout.
watch(
  () => auth.user?.id ?? null,
  (userId, previousId) => {
    if (previousId != null && userId !== previousId) {
      jobs.reset()
      ytdlp.reset()
    }
    // The `ready` event then loads the job list (and the yt-dlp status for admins).
    if (userId != null) jobs.connectSSE()
  },
  { immediate: true },
)

// Close the stream when the page is left. Chrome keeps a left page alive in
// its back/forward cache, stream included, and over plain HTTP it allows only
// six connections per server: a few reloads used them all and every request
// hung. `pagehide` fires both on unload and on entering that cache.
window.addEventListener('pagehide', () => jobs.disconnectSSE())
// Back from the cache: reconnect. The `ready` event reloads the job list.
window.addEventListener('pageshow', (event) => {
  if (event.persisted && auth.isAuthenticated) jobs.connectSSE()
})
</script>

<template>
  <!-- Block all rendering until auth has been determined (prevents flicker to login on F5) -->
  <template v-if="!auth.initialized">
    <div class="flex min-h-screen items-center justify-center bg-wall" role="status">
      <span class="sr-only">Loading</span>
      <div class="spin h-8 w-8 rounded-full border-4 border-line-strong border-t-amber" />
    </div>
  </template>
  <template v-else-if="showShell">
    <a
      href="#main"
      class="sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-50 focus:rounded-md focus:bg-amber focus:px-3 focus:py-2 focus:font-bold focus:text-[#1b1c21]"
      >Skip to content</a
    >
    <TopBar />
    <main id="main" class="min-h-dvh pt-14">
      <YtdlpBanner v-if="auth.isAdmin" />
      <router-view />
    </main>
  </template>
  <template v-else>
    <router-view />
  </template>
  <ToastContainer />
  <ConfirmDialog />
</template>

<style scoped></style>
