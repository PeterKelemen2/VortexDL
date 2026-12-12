<script setup>
import { ref } from 'vue'
import { ChevronDown } from 'lucide-vue-next'
import { useJobsStore } from '@/stores/jobs'

// The less common download options, folded away. Quality and format live in
// DownloadForm.
const params = defineModel({
  type: Object,
  required: true,
})

const store = useJobsStore()

const EXPANDED_KEY = 'dl_params_expanded'

function loadExpanded() {
  try {
    return localStorage.getItem(EXPANDED_KEY) === 'true'
  } catch {
    return false
  }
}

const expanded = ref(loadExpanded())

function toggleExpanded() {
  expanded.value = !expanded.value
  try {
    localStorage.setItem(EXPANDED_KEY, String(expanded.value))
  } catch {
    // storage unavailable
  }
}

const checkboxes = [
  {
    key: 'allow_playlist',
    label: 'Download the whole playlist',
    hint: 'Otherwise only the linked video',
  },
  { key: 'embed_subtitles', label: 'Embed subtitles' },
  { key: 'embed_metadata', label: 'Embed metadata, tags and chapters' },
  { key: 'embed_thumbnail', label: 'Embed the thumbnail' },
]

const activeCount = () =>
  checkboxes.filter((cb) => params.value[cb.key]).length + (store.autoDownload ? 1 : 0)
</script>

<template>
  <div class="rounded-lg bg-[#0e0f12]/25">
    <button
      type="button"
      class="flex min-h-11 w-full items-center justify-between gap-3 rounded-lg px-3 text-sm font-semibold text-white"
      :aria-expanded="expanded"
      aria-controls="download-more-options"
      @click="toggleExpanded()"
    >
      <span>
        More options
        <span v-if="!expanded && activeCount()" class="num font-medium text-[#d3ddf3]">
          · {{ activeCount() }} on
        </span>
      </span>
      <ChevronDown
        class="h-4 w-4 transition-transform duration-200"
        :class="{ 'rotate-180': expanded }"
        aria-hidden="true"
      />
    </button>

    <div v-if="expanded" id="download-more-options" class="space-y-1 px-3 pb-3">
      <label
        v-for="cb in checkboxes"
        :key="cb.key"
        class="m-0! flex min-h-10 cursor-pointer items-center gap-3 text-sm font-medium! text-white!"
      >
        <input v-model="params[cb.key]" type="checkbox" />
        <span>
          {{ cb.label }}
          <span v-if="cb.hint" class="block text-[0.8125rem] font-normal text-[#d3ddf3]">{{
            cb.hint
          }}</span>
        </span>
      </label>
      <label
        class="m-0! flex min-h-10 cursor-pointer items-center gap-3 border-t border-white/15 pt-2 text-sm font-medium! text-white!"
      >
        <input
          type="checkbox"
          :checked="store.autoDownload"
          @change="store.setAutoDownload($event.target.checked)"
        />
        <span>
          Save to this device when finished
          <span class="block text-[0.8125rem] font-normal text-[#d3ddf3]">
            Starts the file download in this browser on its own
          </span>
        </span>
      </label>
    </div>
  </div>
</template>
