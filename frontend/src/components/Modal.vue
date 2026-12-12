<script setup>
import { onBeforeUnmount, onMounted, computed, watch, ref, nextTick } from 'vue'
import { X } from 'lucide-vue-next'

const props = defineProps({
  modelValue: {
    type: Boolean,
    required: true,
  },
  title: {
    type: String,
    default: '',
  },
})

const emit = defineEmits(['update:modelValue', 'close'])

const isVisible = computed(() => props.modelValue)
const showContainer = ref(props.modelValue)

watch(isVisible, (value) => {
  if (value) {
    showContainer.value = true
  }
})

function close() {
  emit('update:modelValue', false)
  emit('close')
}

const dialog = ref(null)
const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

function handleKeydown(event) {
  if (!isVisible.value) return
  if (event.key === 'Escape') {
    close()
    return
  }
  // Keep Tab inside the dialog while it is open.
  if (event.key === 'Tab' && dialog.value) {
    const items = [...dialog.value.querySelectorAll(FOCUSABLE)].filter(
      (el) => el.offsetParent !== null || el === document.activeElement,
    )
    if (items.length === 0) return
    const first = items[0]
    const last = items[items.length - 1]
    const inside = dialog.value.contains(document.activeElement)
    if (event.shiftKey && (document.activeElement === first || !inside)) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && (document.activeElement === last || !inside)) {
      event.preventDefault()
      first.focus()
    }
  }
}

function onAfterLeave() {
  showContainer.value = false
}

const titleId = `modal-title-${Math.random().toString(36).slice(2, 9)}`
const closeButton = ref(null)
let lastFocused = null

// Move focus into the dialog when it opens, and back where it was when it closes.
watch(isVisible, async (value) => {
  if (value) {
    lastFocused = document.activeElement
    await nextTick()
    closeButton.value?.focus()
  } else if (lastFocused instanceof HTMLElement) {
    lastFocused.focus()
    lastFocused = null
  }
})

onMounted(() => {
  window.addEventListener('keydown', handleKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleKeydown)
})
</script>

<template>
  <Teleport to="body">
    <div
      v-show="showContainer"
      class="fixed inset-0 z-50 flex items-end justify-center sm:items-center sm:p-4"
    >
      <transition
        enter-active-class="duration-300 ease-out-expo"
        enter-from-class="opacity-0"
        enter-to-class="opacity-100"
        leave-active-class="duration-150 ease-in"
        leave-from-class="opacity-100"
        leave-to-class="opacity-0"
      >
        <button
          v-if="isVisible"
          class="absolute inset-0 cursor-default bg-[#050506]/60"
          type="button"
          tabindex="-1"
          aria-label="Close dialog"
          @click="close"
        ></button>
      </transition>

      <transition
        enter-active-class="duration-300 ease-out-expo"
        enter-from-class="opacity-0 translate-y-6"
        enter-to-class="opacity-100 translate-y-0"
        leave-active-class="duration-150 ease-in"
        leave-from-class="opacity-100 translate-y-0"
        leave-to-class="opacity-0 translate-y-4"
        @after-leave="onAfterLeave"
      >
        <div
          v-if="isVisible"
          ref="dialog"
          class="window relative max-h-[92dvh] w-full max-w-2xl grid-rows-[auto_minmax(0,1fr)] rounded-b-none shadow-[0_24px_60px_rgb(0_0_0/0.45)] sm:rounded-md"
          role="dialog"
          aria-modal="true"
          :aria-labelledby="title ? titleId : undefined"
          :aria-label="title ? undefined : 'Dialog'"
          @click.stop
        >
          <div class="pane-bar flex items-center gap-3 py-2 pr-2 pl-5">
            <h2 :id="titleId" class="min-w-0 flex-1 truncate text-base font-bold">
              {{ title }}
            </h2>
            <button
              ref="closeButton"
              type="button"
              class="btn btn-icon btn-sm text-bar-muted hover:bg-bar-hover hover:text-bar-ink"
              aria-label="Close dialog"
              @click="close"
            >
              <X class="h-5 w-5" aria-hidden="true" />
            </button>
          </div>
          <div class="pane space-y-4 overflow-y-auto p-5 sm:p-6">
            <slot />
          </div>
        </div>
      </transition>
    </div>
  </Teleport>
</template>
