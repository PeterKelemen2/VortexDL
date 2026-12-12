<script setup>
import { ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/utils/api'
import { formatDateTime } from '@/utils/format'
import Modal from '@/components/Modal.vue'
import { AlertCircle, AlertTriangle, CheckCircle2, Loader2, LogOut } from 'lucide-vue-next'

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
  <div class="contents">
    <section class="pane" aria-labelledby="sessions-heading">
      <div class="flex flex-col gap-4 p-5 sm:flex-row sm:items-start sm:justify-between sm:p-6">
        <div class="min-w-0">
          <h2 id="sessions-heading" class="text-base font-bold text-ink">Active sessions</h2>
          <p class="mt-1 text-sm text-muted">
            Devices where you are signed in. Revoke any you no longer use.
          </p>
        </div>
        <button
          type="button"
          class="btn btn-sm btn-danger-quiet shrink-0 self-start"
          :disabled="revokingOthers || sessions.length <= 1"
          @click="revokeOtherSessions"
        >
          <Loader2 v-if="revokingOthers" class="spin h-4 w-4" aria-hidden="true" />
          <LogOut v-else class="h-4 w-4" aria-hidden="true" />
          {{ revokingOthers ? 'Signing out…' : 'Sign out all other sessions' }}
        </button>
      </div>

      <div class="px-5 sm:px-6" :class="{ 'pb-5 sm:pb-6': loading || error || successMessage }">
        <p v-if="loading" class="flex items-center gap-2 py-4 text-sm text-muted" role="status">
          <Loader2 class="spin h-4 w-4 shrink-0" aria-hidden="true" />
          Loading sessions…
        </p>
        <p
          v-else-if="error"
          class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ error }}
        </p>
        <p
          v-if="!loading && successMessage"
          class="flex items-start gap-2 text-sm font-semibold text-ok-text"
          :class="{ 'mt-3': error }"
          role="status"
        >
          <CheckCircle2 class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ successMessage }}
        </p>
      </div>

      <p
        v-if="!loading && !error && sessions.length === 0"
        class="border-t border-line px-5 py-5 text-sm text-muted sm:px-6"
      >
        No active sessions found.
      </p>

      <ul v-else-if="!loading" class="divide-y divide-line border-t border-line">
        <li v-for="session in sessions" :key="session.id" class="px-5 py-4 sm:px-6">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                <h3 class="min-w-0 text-[0.9375rem] font-bold wrap-break-word text-ink">
                  {{ session.device_name || 'Unknown device' }}
                </h3>
                <span
                  v-if="session.current"
                  class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold text-ok-text"
                >
                  <CheckCircle2 class="h-3.5 w-3.5" aria-hidden="true" />
                  Current session
                </span>
              </div>
              <p class="num mt-0.5 text-sm wrap-break-word text-muted">
                {{ session.ip_address || 'Unknown IP' }}
              </p>
            </div>
            <dl class="grid shrink-0 grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[0.8125rem]">
              <dt class="text-muted">Signed in</dt>
              <dd class="num text-ink">{{ formatDateTime(session.created_at) }}</dd>
              <dt class="text-muted">Last seen</dt>
              <dd class="num text-ink">{{ formatDateTime(session.last_seen_at) }}</dd>
              <dt class="text-muted">Expires</dt>
              <dd class="num text-ink">{{ formatDateTime(session.expires_at) }}</dd>
            </dl>
          </div>
          <div class="mt-3 flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
            <p class="min-w-0 text-[0.8125rem] wrap-break-word text-muted">
              <span class="font-semibold text-ink">User agent:</span>
              {{ session.user_agent || 'Not available' }}
            </p>
            <button
              type="button"
              class="btn btn-sm btn-danger-quiet shrink-0 self-start sm:self-auto"
              :disabled="revokingSessionId === session.id"
              @click="openRevokeModal(session)"
            >
              <template v-if="revokingSessionId === session.id">
                <Loader2 class="spin h-4 w-4" aria-hidden="true" />
                Revoking…
              </template>
              <template v-else>
                {{ session.current ? 'Sign out this session' : 'Revoke session' }}
              </template>
            </button>
          </div>
        </li>
      </ul>
    </section>

    <Modal v-model="showConfirmModal" title="Revoke session" @close="cancelRevoke">
      <p class="text-sm text-ink">Are you sure you want to revoke this session?</p>
      <dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
        <dt class="font-semibold text-muted">Device</dt>
        <dd class="min-w-0 wrap-break-word text-ink">
          {{ pendingRevokeSession?.device_name || 'Unknown device' }}
        </dd>
        <dt class="font-semibold text-muted">IP address</dt>
        <dd class="num min-w-0 wrap-break-word text-ink">
          {{ pendingRevokeSession?.ip_address || 'Unknown' }}
        </dd>
      </dl>
      <p
        v-if="pendingRevokeSession?.current"
        class="flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-amber-text"
      >
        <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        Revoking your current session will sign you out immediately.
      </p>
      <div class="flex flex-wrap justify-end gap-3 pt-1">
        <button type="button" class="btn btn-secondary" @click="cancelRevoke">Cancel</button>
        <button
          type="button"
          class="btn btn-danger"
          :disabled="revokingSessionId === pendingRevokeSession?.id"
          @click="confirmRevokeSession"
        >
          <Loader2
            v-if="revokingSessionId === pendingRevokeSession?.id"
            class="spin h-4 w-4"
            aria-hidden="true"
          />
          {{ revokingSessionId === pendingRevokeSession?.id ? 'Revoking…' : 'Revoke session' }}
        </button>
      </div>
    </Modal>
  </div>
</template>
