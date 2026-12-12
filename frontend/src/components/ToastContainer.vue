<script setup>
import { CheckCircle2, XCircle, Info, AlertTriangle, X } from 'lucide-vue-next'
import { useToast } from '@/composables/useToast'

const { toasts, dismiss } = useToast()

const icons = {
  success: CheckCircle2,
  error: XCircle,
  info: Info,
  warning: AlertTriangle,
}

const iconClasses = {
  success: 'text-[#9fdb8a]',
  error: 'text-[#ff9c8f]',
  info: 'text-[#9db8f2]',
  warning: 'text-[#f2c25c]',
}
</script>

<template>
  <div
    class="pointer-events-none fixed inset-x-0 bottom-[max(0.75rem,env(safe-area-inset-bottom))] z-100 flex flex-col-reverse items-center gap-2 px-3 sm:inset-x-auto sm:top-16 sm:right-4 sm:bottom-auto sm:flex-col sm:items-end"
    aria-live="polite"
    aria-atomic="true"
  >
    <transition-group
      enter-active-class="duration-300 ease-out-expo"
      enter-from-class="opacity-0 translate-y-2 sm:-translate-y-2"
      enter-to-class="opacity-100 translate-y-0"
      leave-active-class="duration-150 ease-in"
      leave-from-class="opacity-100"
      leave-to-class="opacity-0"
      move-class="duration-200"
    >
      <div
        v-for="toast in toasts"
        :key="toast.id"
        class="bar-night pointer-events-auto w-full max-w-sm rounded-[calc(var(--radius-small)+4px)] bg-[#050506] p-[3px] shadow-[0_12px_32px_rgb(0_0_0/0.35)]"
        :role="toast.type === 'error' ? 'alert' : 'status'"
      >
        <div
          class="pane-bar flex items-start gap-3 rounded-[calc(var(--radius-small)+1px)] py-3 pr-2 pl-3.5"
        >
          <component
            :is="icons[toast.type]"
            class="mt-0.5 h-5 w-5 shrink-0"
            :class="iconClasses[toast.type]"
            aria-hidden="true"
          />
          <div class="min-w-0 flex-1 pt-px">
            <p v-if="toast.title" class="text-sm font-bold">{{ toast.title }}</p>
            <p class="text-sm wrap-break-word">{{ toast.message }}</p>
          </div>
          <button
            type="button"
            class="btn btn-icon btn-sm -my-1.5 shrink-0 text-bar-muted hover:bg-bar-hover hover:text-bar-ink"
            aria-label="Dismiss notification"
            @click="dismiss(toast.id)"
          >
            <X class="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      </div>
    </transition-group>
  </div>
</template>
