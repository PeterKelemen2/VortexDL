<script setup>
import { watch, computed, ref } from 'vue'
import { api } from '@/utils/api'
import Modal from '@/components/Modal.vue'
import { Folder, FolderPlus, ChevronUp, Check, RefreshCw } from 'lucide-vue-next'

// Folder picker for a host destination (admin only):
// GET /destinations/{name}/browse?path= and POST /destinations/{name}/folders.
const open = defineModel({ type: Boolean, required: true })

const props = defineProps({
  destination: { type: String, required: true },
  initialPath: { type: String, default: '' },
})

const emit = defineEmits(['select'])

const currentPath = ref('') // '' is the destination root
const folders = ref([])
const truncated = ref(false)
const browsing = ref(false)
const browseError = ref('')

const newFolderName = ref('')
const creating = ref(false)
const createError = ref('')

const breadcrumbs = computed(() => currentPath.value.split('/').filter(Boolean))

function normalize(path) {
  return (path || '').trim().replace(/^\/+|\/+$/g, '')
}

function join(base, name) {
  return base ? `${base}/${name}` : name
}

async function browse(path) {
  browsing.value = true
  browseError.value = ''
  try {
    const res = await api.browseDestination(props.destination, path)
    currentPath.value = res.path
    folders.value = res.folders
    truncated.value = res.truncated
    return true
  } catch (err) {
    browseError.value = err?.message || 'Failed to browse folder'
    return false
  } finally {
    browsing.value = false
  }
}

function navigateInto(name) {
  browse(join(currentPath.value, name))
}

function navigateUp() {
  const parts = breadcrumbs.value.slice(0, -1)
  browse(parts.join('/'))
}

function navigateTo(index) {
  browse(breadcrumbs.value.slice(0, index + 1).join('/'))
}

async function createFolder() {
  const name = newFolderName.value.trim()
  if (!name) return
  if (name.includes('/') || name === '.' || name === '..') {
    createError.value = 'Enter a single folder name.'
    return
  }
  creating.value = true
  createError.value = ''
  try {
    const res = await api.createDestinationFolder(props.destination, join(currentPath.value, name))
    newFolderName.value = ''
    await browse(res.path)
  } catch (err) {
    if (err?.code === 'folder_creation_disabled') {
      createError.value = 'Creating folders is turned off on this server.'
    } else if (err?.code === 'folder_exists') {
      createError.value = 'A folder or file with that name already exists.'
    } else if (err?.fields) {
      createError.value = Object.values(err.fields).join(' ') || err.message
    } else {
      createError.value = err?.message || 'Failed to create folder'
    }
  } finally {
    creating.value = false
  }
}

function selectCurrent() {
  emit('select', currentPath.value)
}

function retryBrowse() {
  browse(currentPath.value)
}

watch(open, async (value) => {
  if (!value) return
  newFolderName.value = ''
  createError.value = ''
  // Start in the folder typed in the form; fall back to the root if it doesn't exist yet.
  const start = normalize(props.initialPath)
  if (!(await browse(start)) && start) await browse('')
})
</script>

<template>
  <Modal v-model="open" :title="`Choose a folder in ${destination}`">
    <div class="space-y-4">
      <div
        class="flex items-center gap-1 text-xs text-slate-500 dark:text-slate-400 flex-wrap font-mono"
      >
        <button type="button" class="hover:underline" @click="browse('')">{{ destination }}</button>
        <template v-for="(crumb, idx) in breadcrumbs" :key="idx">
          <span>/</span>
          <button type="button" class="hover:underline" @click="navigateTo(idx)">
            {{ crumb }}
          </button>
        </template>
      </div>

      <div
        class="rounded-lg border border-slate-200 dark:border-slate-800 divide-y divide-slate-100 dark:divide-slate-800 max-h-72 overflow-y-auto"
      >
        <button
          v-if="currentPath !== ''"
          type="button"
          class="w-full flex items-center gap-2 px-3 py-2 text-sm text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800"
          @click="navigateUp()"
        >
          <ChevronUp class="w-4 h-4 text-slate-400" />
          ..
        </button>

        <div v-if="browsing" class="px-3 py-6 text-center text-sm text-slate-500">Loading…</div>
        <div
          v-else-if="browseError"
          class="px-3 py-6 text-center text-sm text-red-600 dark:text-red-400"
        >
          <p>{{ browseError }}</p>
          <button
            type="button"
            class="mt-3 inline-flex items-center gap-1.5 rounded-md border border-red-300 dark:border-red-500/40 px-3 py-1.5 text-xs font-medium text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/10 transition-colors"
            @click="retryBrowse"
          >
            <RefreshCw class="w-3.5 h-3.5" />
            Try again
          </button>
        </div>
        <div v-else-if="folders.length === 0" class="px-3 py-6 text-center text-sm text-slate-500">
          No subfolders
        </div>

        <template v-else>
          <button
            v-for="entry in folders"
            :key="entry.name"
            type="button"
            class="w-full flex items-center gap-2 px-3 py-2 text-sm text-left text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-slate-800 cursor-pointer"
            @click="navigateInto(entry.name)"
          >
            <Folder class="w-4 h-4 shrink-0 text-blue-500" />
            <span class="truncate">{{ entry.name }}</span>
          </button>
          <p v-if="truncated" class="px-3 py-2 text-xs text-slate-500">
            Only the first folders are shown. Type the path in the form to pick another one.
          </p>
        </template>
      </div>

      <!-- Not a <form>: this modal renders inside the download form. -->
      <div class="flex gap-2">
        <input
          v-model="newFolderName"
          type="text"
          placeholder="New folder name"
          class="flex-1"
          :disabled="creating"
          @keydown.enter.prevent="createFolder"
        />
        <button
          type="button"
          @click="createFolder"
          class="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-700 shrink-0 disabled:opacity-60"
          :disabled="creating || !newFolderName.trim()"
        >
          <FolderPlus class="w-4 h-4" />
          {{ creating ? 'Creating…' : 'Create' }}
        </button>
      </div>
      <p v-if="createError" class="text-sm text-red-600 dark:text-red-400">{{ createError }}</p>

      <div class="flex items-center justify-between gap-3">
        <p class="text-xs text-slate-500 dark:text-slate-400 truncate">
          Selected: <span class="font-mono">{{ destination }}/{{ currentPath }}</span>
        </p>
        <button
          type="button"
          class="btn bg-blue-600 hover:bg-blue-700 text-white inline-flex items-center gap-1.5"
          :disabled="browsing || !!browseError"
          @click="selectCurrent"
        >
          <Check class="w-4 h-4" />
          Use this folder
        </button>
      </div>
    </div>
  </Modal>
</template>
