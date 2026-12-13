<script setup>
import { onMounted, computed, ref } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { formatBytes } from '@/utils/format'
import { FolderSearch } from '@/icons'
import RemoteFolderBrowser from '@/components/RemoteFolderBrowser.vue'

// Admin-only: download to this device, or into a host folder (GET /destinations).
// Model: { destination: 'device' | <destination name>, subfolder: string }
const destination = defineModel({
  type: Object,
  required: true,
})

const store = useJobsStore()
const destinations = computed(() => store.destinations ?? [])
const loaded = ref(false)
const loadError = ref('')
const showBrowser = ref(false)

const isHost = computed(() => destination.value.destination !== 'device')
const selected = computed(
  () => destinations.value.find((d) => d.name === destination.value.destination) ?? null,
)

function onFolderPicked(path) {
  destination.value.subfolder = path
  showBrowser.value = false
}

onMounted(async () => {
  try {
    await store.fetchDestinations(true)
  } catch (e) {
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
  <div v-if="loaded && (destinations.length > 0 || loadError)" class="contents">
    <div>
      <label for="download-destination">Save to</label>
      <select
        id="download-destination"
        v-model="destination.destination"
        :disabled="!!loadError"
        :aria-describedby="loadError ? 'download-destination-error' : undefined"
      >
        <option value="device">This device</option>
        <option v-for="d in destinations" :key="d.name" :value="d.name" :disabled="!d.writable">
          {{ d.name }} ·
          {{ d.writable ? `${formatBytes(d.free_bytes)} free` : 'not writable' }}
        </option>
      </select>
      <p
        v-if="loadError"
        id="download-destination-error"
        class="mt-1 text-[0.8125rem] font-semibold text-form-error"
      >
        Server folders could not be loaded: {{ loadError }}
      </p>
    </div>

    <div v-if="isHost && selected" class="min-[26rem]:col-span-2">
      <label for="download-subfolder">
        Subfolder in {{ selected.name }}
        <span class="font-normal text-form-muted">(optional)</span>
      </label>
      <div class="flex gap-2">
        <input
          id="download-subfolder"
          v-model="destination.subfolder"
          type="text"
          placeholder="e.g. music/albums"
          aria-describedby="download-subfolder-hint"
        />
        <button type="button" class="btn btn-secondary shrink-0" @click="showBrowser = true">
          <FolderSearch class="h-4 w-4" aria-hidden="true" />
          Browse
        </button>
      </div>
      <p id="download-subfolder-hint" class="mt-1 text-[0.8125rem] text-form-muted">
        {{ selected.path }}. Missing folders are created; existing files are never overwritten.
      </p>
    </div>

    <RemoteFolderBrowser
      v-if="selected"
      v-model="showBrowser"
      :destination="selected.name"
      :initial-path="destination.subfolder"
      @select="onFolderPicked"
    />
  </div>
</template>
