<script setup>
import { onMounted, computed, ref } from 'vue'
import { api } from '@/utils/api'
import { formatBytes } from '@/utils/format'
import { FolderSearch, Download, HardDrive } from 'lucide-vue-next'
import RemoteFolderBrowser from '@/components/RemoteFolderBrowser.vue'

// Admin-only: download to this device, or into a host folder (GET /destinations).
// Model: { destination: 'device' | <destination name>, subfolder: string }
const destination = defineModel({
  type: Object,
  required: true,
})

const destinations = ref([])
const loaded = ref(false)
const loadError = ref('')
const showBrowser = ref(false)

const isHost = computed(() => destination.value.destination !== 'device')
const selected = computed(
  () => destinations.value.find((d) => d.name === destination.value.destination) ?? null,
)

const selectClass =
  'w-full rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-900 dark:text-slate-100 focus:outline-none focus:ring-2 focus:ring-blue-500'

function selectDevice() {
  destination.value.destination = 'device'
}

function selectHost() {
  if (isHost.value) return
  const first = destinations.value.find((d) => d.writable) ?? destinations.value[0]
  if (first) destination.value.destination = first.name
}

function onFolderPicked(path) {
  destination.value.subfolder = path
  showBrowser.value = false
}

onMounted(async () => {
  try {
    destinations.value = (await api.listDestinations()) ?? []
  } catch (e) {
    destinations.value = []
    loadError.value = e.message || 'Failed to load destinations'
  } finally {
    loaded.value = true
  }
  // The remembered destination may have been removed from the config.
  if (isHost.value && !selected.value) {
    destination.value.destination = 'device'
    destination.value.subfolder = ''
  }
})
</script>

<template>
  <div v-if="loaded && (destinations.length > 0 || loadError)" class="space-y-3">
    <p class="block text-sm font-medium text-slate-700 dark:text-slate-300">Destination</p>
    <p v-if="loadError" class="text-sm text-red-600 dark:text-red-400">{{ loadError }}</p>
    <template v-else>
      <div class="grid grid-cols-2 gap-2">
        <button
          type="button"
          @click="selectDevice"
          :class="[
            'flex flex-col items-center gap-1 rounded-lg border px-2 py-3 text-xs font-medium transition',
            !isHost
              ? 'border-blue-500 bg-blue-50 dark:bg-blue-500/10 text-blue-700 dark:text-blue-400'
              : 'border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-400 hover:bg-slate-50 dark:hover:bg-slate-800',
          ]"
        >
          <Download class="w-5 h-5" />
          This device
        </button>
        <button
          type="button"
          @click="selectHost"
          :class="[
            'flex flex-col items-center gap-1 rounded-lg border px-2 py-3 text-xs font-medium transition',
            isHost
              ? 'border-blue-500 bg-blue-50 dark:bg-blue-500/10 text-blue-700 dark:text-blue-400'
              : 'border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-400 hover:bg-slate-50 dark:hover:bg-slate-800',
          ]"
        >
          <HardDrive class="w-5 h-5" />
          Server folder
        </button>
      </div>

      <div v-if="isHost" class="space-y-3 pt-1">
        <div>
          <label class="block text-sm font-medium text-slate-700 dark:text-slate-300 mb-1">
            Folder
          </label>
          <select v-model="destination.destination" :class="selectClass">
            <option v-for="d in destinations" :key="d.name" :value="d.name" :disabled="!d.writable">
              {{ d.name }} ({{ d.path }}) —
              {{ d.writable ? `${formatBytes(d.free_bytes)} free` : 'not writable' }}
            </option>
          </select>
        </div>

        <div>
          <label class="block text-sm font-medium text-slate-700 dark:text-slate-300 mb-1">
            Subfolder (optional)
          </label>
          <div class="flex gap-2">
            <input
              v-model="destination.subfolder"
              type="text"
              placeholder="e.g. music/albums"
              :class="selectClass"
            />
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 shrink-0"
              :disabled="!selected"
              @click="showBrowser = true"
            >
              <FolderSearch class="w-4 h-4" />
              Browse
            </button>
          </div>
          <p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
            Missing folders are created. Existing files are never overwritten.
          </p>
        </div>
      </div>
    </template>

    <RemoteFolderBrowser
      v-if="selected"
      v-model="showBrowser"
      :destination="selected.name"
      :initial-path="destination.subfolder"
      @select="onFolderPicked"
    />
  </div>
</template>
