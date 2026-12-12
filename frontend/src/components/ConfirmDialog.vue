<script setup>
import { computed } from 'vue'
import Modal from '@/components/Modal.vue'
import { useConfirm } from '@/composables/useConfirm'

const { state, handleConfirm, handleCancel } = useConfirm()

const isOpen = computed({
  get: () => state.value.open,
  set: (value) => {
    if (!value) handleCancel()
  },
})

const confirmButtonClass = computed(() =>
  state.value.tone === 'danger' ? 'btn-danger' : 'btn-primary',
)
</script>

<template>
  <Modal v-model="isOpen" :title="state.title" @close="handleCancel">
    <p class="max-w-prose text-[0.9375rem] text-ink">{{ state.message }}</p>
    <div class="mt-6 flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
      <button type="button" class="btn btn-secondary" @click="handleCancel">
        {{ state.cancelLabel }}
      </button>
      <button type="button" class="btn" :class="confirmButtonClass" @click="handleConfirm">
        {{ state.confirmLabel }}
      </button>
    </div>
  </Modal>
</template>
