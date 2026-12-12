<script setup>
import { watch, computed, ref } from 'vue'
import { api } from '@/utils/api'
import Modal from '@/components/Modal.vue'
import {
  AlertCircle,
  Check,
  ChevronRight,
  ChevronUp,
  Folder,
  FolderPlus,
  Loader2,
  RefreshCw,
} from 'lucide-vue-next'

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

// Ties the "New folder" label and error to the input.
const newFolderId = `new-folder-${Math.random().toString(36).slice(2, 9)}`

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
      <nav aria-label="Folder path">
        <ol class="flex flex-wrap items-center gap-x-0.5 font-mono text-[0.8125rem] text-muted">
          <li>
            <button
              type="button"
              class="inline-flex min-h-9 items-center rounded-md px-1.5 font-semibold text-cobalt-text hover:bg-sunken"
              :aria-current="breadcrumbs.length === 0 ? 'location' : undefined"
              @click="browse('')"
            >
              {{ destination }}
            </button>
          </li>
          <li
            v-for="(crumb, idx) in breadcrumbs"
            :key="idx"
            class="inline-flex min-w-0 items-center gap-x-0.5"
          >
            <span aria-hidden="true">/</span>
            <button
              type="button"
              class="inline-flex min-h-9 min-w-0 items-center rounded-md px-1.5 font-semibold text-cobalt-text hover:bg-sunken"
              :aria-current="idx === breadcrumbs.length - 1 ? 'location' : undefined"
              @click="navigateTo(idx)"
            >
              <span class="truncate">{{ crumb }}</span>
            </button>
          </li>
        </ol>
      </nav>

      <div class="max-h-72 divide-y divide-line overflow-y-auto border-y border-line">
        <button
          v-if="currentPath !== ''"
          type="button"
          class="flex min-h-11 w-full items-center gap-2 px-3 text-left text-sm font-semibold text-muted hover:bg-sunken hover:text-ink"
          @click="navigateUp()"
        >
          <ChevronUp class="h-4 w-4 shrink-0" aria-hidden="true" />
          Up one level
        </button>

        <p
          v-if="browsing"
          class="flex items-center justify-center gap-2 px-3 py-8 text-sm text-muted"
          role="status"
        >
          <Loader2 class="spin h-4 w-4" aria-hidden="true" />
          Loading folders…
        </p>
        <div v-else-if="browseError" class="px-3 py-6 text-center">
          <p
            class="inline-flex items-start gap-2 text-left text-sm font-semibold text-ruby-text"
            role="alert"
          >
            <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            {{ browseError }}
          </p>
          <div class="mt-3">
            <button type="button" class="btn btn-secondary btn-sm" @click="retryBrowse">
              <RefreshCw class="h-4 w-4" aria-hidden="true" />
              Try again
            </button>
          </div>
        </div>
        <p v-else-if="folders.length === 0" class="px-3 py-8 text-center text-sm text-muted">
          This folder has no subfolders.
        </p>

        <template v-else>
          <button
            v-for="entry in folders"
            :key="entry.name"
            type="button"
            class="flex min-h-11 w-full items-center gap-2 px-3 text-left text-sm text-ink hover:bg-sunken"
            @click="navigateInto(entry.name)"
          >
            <Folder class="h-4 w-4 shrink-0 text-cobalt-text" aria-hidden="true" />
            <span class="min-w-0 flex-1 truncate">{{ entry.name }}</span>
            <ChevronRight class="h-4 w-4 shrink-0 text-faint" aria-hidden="true" />
          </button>
          <p v-if="truncated" class="px-3 py-2 text-[0.8125rem] text-muted">
            Only the first folders are shown. Type the path in the form to pick another one.
          </p>
        </template>
      </div>

      <!-- Not a <form>: this modal renders inside the download form. -->
      <div>
        <label :for="newFolderId">New folder</label>
        <div class="flex gap-2">
          <input
            :id="newFolderId"
            v-model="newFolderName"
            type="text"
            placeholder="Folder name"
            class="min-w-0 flex-1"
            :disabled="creating"
            :aria-invalid="createError ? 'true' : undefined"
            :aria-describedby="createError ? `${newFolderId}-error` : undefined"
            @keydown.enter.prevent="createFolder"
          />
          <button
            type="button"
            class="btn btn-secondary shrink-0"
            :disabled="creating || !newFolderName.trim()"
            @click="createFolder"
          >
            <Loader2 v-if="creating" class="spin h-4 w-4" aria-hidden="true" />
            <FolderPlus v-else class="h-4 w-4" aria-hidden="true" />
            {{ creating ? 'Creating…' : 'Create' }}
          </button>
        </div>
        <p
          v-if="createError"
          :id="`${newFolderId}-error`"
          class="mt-1.5 flex items-start gap-1.5 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ createError }}
        </p>
      </div>

      <div
        class="flex flex-col gap-3 border-t border-line pt-4 sm:flex-row sm:items-center sm:justify-between"
      >
        <p class="min-w-0 text-[0.8125rem] text-muted">
          Selected:
          <span class="font-mono break-all text-ink">{{ destination }}/{{ currentPath }}</span>
        </p>
        <button
          type="button"
          class="btn btn-primary shrink-0"
          :disabled="browsing || !!browseError"
          @click="selectCurrent"
        >
          <Check class="h-4 w-4" aria-hidden="true" />
          Use this folder
        </button>
      </div>
    </div>
  </Modal>
</template>
