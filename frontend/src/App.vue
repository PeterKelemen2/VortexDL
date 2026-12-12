<script setup>
import { ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useJobsStore } from '@/stores/jobs'
import { useYtdlpStore } from '@/stores/ytdlp'
import { useTheme } from '@/composables/useTheme'
import TopBar from '@/components/TopBar.vue'
import SideBar from '@/components/SideBar.vue'
import ToastContainer from '@/components/ToastContainer.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import YtdlpBanner from '@/components/YtdlpBanner.vue'

const auth = useAuthStore()
const jobs = useJobsStore()
const ytdlp = useYtdlpStore()
const route = useRoute()
const { init: initTheme } = useTheme()

initTheme()

const sidebarOpen = ref(false)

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
    <div class="min-h-screen flex items-center justify-center bg-slate-100 dark:bg-slate-950">
      <div class="w-8 h-8 rounded-full border-4 border-slate-300 border-t-blue-500 animate-spin" />
    </div>
  </template>
  <template v-else-if="showShell">
    <TopBar :hidden="sidebarOpen" @open-sidebar="sidebarOpen = true" />
    <SideBar :is-open="sidebarOpen" @close="sidebarOpen = false" />
    <!-- Page content — padded to clear the mobile top bar -->
    <main class="min-h-screen pt-14 bg-slate-100 dark:bg-slate-950">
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
