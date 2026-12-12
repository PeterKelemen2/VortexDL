<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import { api } from '@/utils/api'
import { formatTimestamp } from '@/utils/format'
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
  'user.username_changed',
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
  <div class="contents">
    <section class="pane p-5 sm:p-6" aria-labelledby="audit-filter-heading">
      <h2 id="audit-filter-heading" class="text-base font-bold text-ink">Events</h2>
      <p class="mt-1 text-sm text-muted">Append-only record of security-relevant events.</p>
      <div class="mt-4 grid gap-3 sm:grid-cols-[minmax(0,16rem)_9rem]">
        <div>
          <label for="audit-action-filter">Action</label>
          <select id="audit-action-filter" v-model="actionFilter">
            <option value="">All actions</option>
            <option v-for="action in ACTIONS" :key="action" :value="action">{{ action }}</option>
          </select>
        </div>
        <div>
          <label for="audit-user-filter">User ID</label>
          <input
            id="audit-user-filter"
            v-model="userIdFilter"
            type="number"
            min="1"
            inputmode="numeric"
            placeholder="Any user"
            class="num"
          />
        </div>
      </div>
    </section>

    <section class="pane min-w-0 overflow-hidden" aria-label="Audit events">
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
          <span class="num whitespace-nowrap">{{ formatTimestamp(value) }}</span>
        </template>
        <template #cell-action="{ value }">
          <code class="font-mono text-[0.8125rem] whitespace-nowrap">{{ value }}</code>
        </template>
        <template #cell-actor="{ row }">
          {{ actorText(row) }}
          <span
            v-if="row.actor_type !== 'user' && (row.actor_username || row.actor_id != null)"
            class="text-xs text-faint"
            >({{ row.actor_type }})</span
          >
        </template>
        <template #cell-target="{ row }">{{ targetText(row) }}</template>
        <template #cell-ip_address="{ value }">
          <span class="num font-mono text-[0.8125rem]">{{ value || '—' }}</span>
        </template>
        <template #cell-details="{ value }">
          <span class="text-xs text-muted wrap-break-word">{{ detailsText(value) }}</span>
        </template>
      </DataTable>
    </section>
  </div>
</template>

<style scoped></style>
