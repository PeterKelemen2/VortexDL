<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import { api } from '@/utils/api'
import { formatDateTime } from '@/utils/format'
import DataTable from '@/components/DataTable.vue'
import { useToast } from '@/composables/useToast'

const toast = useToast()

const rows = ref([])
const loading = ref(false)
const page = ref(1)
const pageSize = ref(50)
const total = ref(0)
const actionFilter = ref('')
const userIdFilter = ref('')

// AuditAction in api/openapi.yaml. The server only accepts these values.
const ACTIONS = [
  'user.login',
  'user.login_failed',
  'user.logout',
  'user.register',
  'user.password_changed',
  'user.password_reset',
  'user.username_changed',
  'user.email_changed',
  'user.email_verified',
  'user.sessions_revoked',
  'admin.user_created',
  'admin.user_updated',
  'admin.user_role_changed',
  'admin.user_password_set',
  'admin.user_sessions_revoked',
  'admin.user_deleted',
  'destination.folder_created',
  'job.completed_to_destination',
  'ytdlp.checked',
  'ytdlp.installed',
  'ytdlp.install_failed',
  'ytdlp.activated',
  'ytdlp.settings_changed',
]

const totalPages = computed(() => Math.max(1, Math.ceil(total.value / pageSize.value)))

const columns = [
  { key: 'created_at', label: 'Time', width: '200px' },
  { key: 'action', label: 'Action' },
  { key: 'actor', label: 'Actor' },
  { key: 'target', label: 'Target' },
  { key: 'ip_address', label: 'IP address' },
  { key: 'details', label: 'Details' },
]

function actorText(row) {
  if (row.actor_username) return row.actor_username
  if (row.actor_id != null) return `#${row.actor_id}`
  return row.actor_type
}

function targetText(row) {
  if (!row.target_type) return '—'
  return row.target_id != null ? `${row.target_type} ${row.target_id}` : row.target_type
}

function detailsText(details) {
  if (!details || typeof details !== 'object' || Object.keys(details).length === 0) return '—'
  return Object.entries(details)
    .map(([key, value]) => `${key}: ${typeof value === 'object' ? JSON.stringify(value) : value}`)
    .join(', ')
}

async function load() {
  loading.value = true
  try {
    const userId = Number.parseInt(String(userIdFilter.value).trim(), 10)
    const data = await api.listAuditLogs({
      page: page.value,
      pageSize: pageSize.value,
      action: actionFilter.value,
      userId: Number.isInteger(userId) && userId > 0 ? userId : null,
    })
    rows.value = data.items
    total.value = data.total
  } catch (e) {
    toast.error(e?.message || 'Failed to load audit log')
  } finally {
    loading.value = false
  }
}

watch([page, pageSize], load)

watch(actionFilter, () => {
  if (page.value === 1) load()
  else page.value = 1
})

let filterTimer = null
watch(userIdFilter, () => {
  if (filterTimer) clearTimeout(filterTimer)
  filterTimer = setTimeout(() => {
    if (page.value === 1) load()
    else page.value = 1
  }, 350)
})

onMounted(load)
</script>

<template>
  <div
    class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
  >
    <div
      class="px-5 py-5 sm:px-6 border-b border-slate-200 dark:border-slate-800 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
    >
      <div>
        <p
          class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
        >
          Audit log
        </p>
        <p class="text-sm text-slate-500 dark:text-slate-400 mt-1.5">
          Append-only record of security-relevant events.
        </p>
      </div>
      <div class="flex flex-col gap-2 sm:flex-row">
        <select
          v-model="actionFilter"
          class="rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500 sm:w-56"
        >
          <option value="">All actions</option>
          <option v-for="action in ACTIONS" :key="action" :value="action">{{ action }}</option>
        </select>
        <input
          v-model="userIdFilter"
          type="number"
          min="1"
          placeholder="User ID"
          class="rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500 sm:w-28"
        />
      </div>
    </div>

    <div class="px-5 py-5 sm:px-6">
      <DataTable
        :columns="columns"
        :rows="rows"
        :loading="loading"
        :page="page"
        :total-pages="totalPages"
        :page-size="pageSize"
        :page-size-options="[20, 50, 100, 200]"
        empty-text="No audit events recorded."
        @update:page="(p) => (page = p)"
        @update:page-size="
          (s) => {
            pageSize = s
            page = 1
          }
        "
      >
        <template #cell-created_at="{ value }">
          <span class="whitespace-nowrap">{{ formatDateTime(value) }}</span>
        </template>
        <template #cell-action="{ value }">
          <code class="text-xs">{{ value }}</code>
        </template>
        <template #cell-actor="{ row }">
          {{ actorText(row) }}
          <span
            v-if="row.actor_type !== 'user' && (row.actor_username || row.actor_id != null)"
            class="text-xs text-slate-400"
            >({{ row.actor_type }})</span
          >
        </template>
        <template #cell-target="{ row }">{{ targetText(row) }}</template>
        <template #cell-ip_address="{ value }">{{ value || '—' }}</template>
        <template #cell-details="{ value }">
          <span class="text-xs wrap-break-word">{{ detailsText(value) }}</span>
        </template>
      </DataTable>
    </div>
  </div>
</template>

<style scoped></style>
