<script setup>
import { ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/utils/api'
import { formatDateTime } from '@/utils/format'
import Modal from '@/components/Modal.vue'

const auth = useAuthStore()
const router = useRouter()

const sessions = ref([])
const loading = ref(false)
const error = ref('')
const successMessage = ref('')
const revokingSessionId = ref(null)
const pendingRevokeSession = ref(null)
const showConfirmModal = ref(false)
const revokingOthers = ref(false)

async function loadSessions() {
  loading.value = true
  error.value = ''
  try {
    sessions.value = await api.getSessions()
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

function openRevokeModal(session) {
  pendingRevokeSession.value = session
  showConfirmModal.value = true
}

async function revokeSession(session) {
  revokingSessionId.value = session.id
  error.value = ''
  successMessage.value = ''

  try {
    if (session.current) {
      // The current session ends with a logout, which also clears the cookie.
      await auth.logout()
      await router.push('/login')
      return
    }
    await api.revokeSession(session.id)
    successMessage.value = 'Session revoked successfully.'
    await loadSessions()
  } catch (e) {
    error.value = e.message
  } finally {
    revokingSessionId.value = null
    pendingRevokeSession.value = null
    showConfirmModal.value = false
  }
}

async function revokeOtherSessions() {
  revokingOthers.value = true
  error.value = ''
  successMessage.value = ''
  try {
    await api.revokeOtherSessions()
    successMessage.value = 'All other sessions were signed out.'
    await loadSessions()
  } catch (e) {
    error.value = e.message
  } finally {
    revokingOthers.value = false
  }
}

async function confirmRevokeSession() {
  if (!pendingRevokeSession.value) return
  await revokeSession(pendingRevokeSession.value)
}

function cancelRevoke() {
  pendingRevokeSession.value = null
  showConfirmModal.value = false
}

onMounted(loadSessions)
</script>

<template>
  <div>
    <div
      class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
    >
      <div
        class="px-5 py-5 sm:px-8 border-b border-slate-200 dark:border-slate-800 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
      >
        <div>
          <p
            class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
          >
            Active sessions
          </p>
          <p class="text-sm text-slate-500 dark:text-slate-400 mt-1.5">
            Devices where you are signed in. Revoke any you no longer use.
          </p>
        </div>
        <button
          type="button"
          class="inline-flex items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-50 shrink-0"
          :disabled="revokingOthers || sessions.length <= 1"
          @click="revokeOtherSessions"
        >
          {{ revokingOthers ? 'Signing out…' : 'Sign out all other sessions' }}
        </button>
      </div>
      <div class="px-5 py-5 sm:px-8">
        <div v-if="loading" class="text-center py-8 text-slate-600 dark:text-slate-400">
          Loading sessions…
        </div>
        <div v-else-if="error" class="text-center text-red-600 dark:text-red-400 font-medium">
          {{ error }}
        </div>
        <div
          v-if="!loading && successMessage"
          class="mb-4 text-center text-green-600 dark:text-green-400 font-medium"
        >
          {{ successMessage }}
        </div>
        <div
          v-if="!loading && !error && sessions.length === 0"
          class="text-center text-gray-600 dark:text-slate-400"
        >
          No active sessions found.
        </div>

        <ul v-else-if="!loading" class="divide-y divide-slate-100 dark:divide-slate-800">
          <li v-for="session in sessions" :key="session.id" class="py-4 first:pt-1 last:pb-0">
            <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div>
                <div class="flex items-center gap-4">
                  <p class="text-lg font-semibold text-gray-900 dark:text-slate-100">
                    {{ session.device_name || 'Unknown device' }}
                  </p>
                  <div class="flex flex-wrap items-center gap-2">
                    <p class="text-sm text-gray-500 dark:text-slate-400">
                      {{ session.ip_address || 'Unknown IP' }}
                    </p>
                    <span
                      v-if="session.current"
                      class="rounded-full bg-green-100 dark:bg-green-900/40 px-2 py-1 text-xs font-semibold text-green-700 dark:text-green-400"
                    >
                      Current session
                    </span>
                  </div>
                </div>
              </div>
              <div class="text-sm text-gray-500 dark:text-slate-400 text-right">
                <p>Signed in: {{ formatDateTime(session.created_at) }}</p>
                <p>Last seen: {{ formatDateTime(session.last_seen_at) }}</p>
                <p>Expires: {{ formatDateTime(session.expires_at) }}</p>
              </div>
            </div>
            <div class="mt-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <p class="text-sm text-gray-600 dark:text-slate-400 wrap-break-word">
                <span class="font-medium">User Agent:</span>
                {{ session.user_agent || 'Not available' }}
              </p>
              <button
                class="inline-flex items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 px-3 py-1.5 text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-50"
                :disabled="revokingSessionId === session.id"
                @click="openRevokeModal(session)"
              >
                <span v-if="revokingSessionId === session.id">Revoking…</span>
                <span v-else>
                  {{ session.current ? 'Sign out this session' : 'Revoke session' }}
                </span>
              </button>
            </div>
          </li>
        </ul>
      </div>
    </div>

    <Modal v-model="showConfirmModal" title="Revoke session" @close="cancelRevoke">
      <div class="space-y-4">
        <p class="text-sm text-slate-700 dark:text-slate-300">
          Are you sure you want to revoke this session?
        </p>
        <p class="text-sm text-slate-600 dark:text-slate-400">
          <strong>Device:</strong> {{ pendingRevokeSession?.device_name || 'Unknown device' }}<br />
          <strong>IP address:</strong> {{ pendingRevokeSession?.ip_address || 'Unknown' }}
        </p>
        <p
          v-if="pendingRevokeSession?.current"
          class="rounded-lg border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/40 px-4 py-3 text-sm text-amber-800 dark:text-amber-300"
        >
          Revoking your current session will sign you out immediately.
        </p>
        <div class="flex flex-col gap-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn bg-white dark:bg-slate-800 text-slate-700 dark:text-slate-200 border border-slate-300 dark:border-slate-600 hover:bg-slate-100 dark:hover:bg-slate-700"
            @click="cancelRevoke"
          >
            Cancel
          </button>
          <button
            type="button"
            class="btn bg-red-600 hover:bg-red-700 dark:bg-red-500 dark:hover:bg-red-600 focus:ring-red-300"
            :disabled="revokingSessionId === pendingRevokeSession?.id"
            @click="confirmRevokeSession"
          >
            {{ revokingSessionId === pendingRevokeSession?.id ? 'Revoking…' : 'Confirm revoke' }}
          </button>
        </div>
      </div>
    </Modal>
  </div>
</template>
