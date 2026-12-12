<script setup>
import { computed } from 'vue'
import { usePasswordStrength } from '@/composables/usePasswordStrength'
import { Check, X } from 'lucide-vue-next'

const props = defineProps({
  password: {
    type: String,
    default: '',
  },
  minLength: {
    type: Number,
    default: 12,
  },
  minScore: {
    type: Number,
    default: 2,
  },
  label: {
    type: String,
    default: 'Password strength',
  },
  helpText: {
    type: String,
    default: '',
  },
  showCriteria: {
    type: Boolean,
    default: true,
  },
})

const { strengthCriteria, passwordStrengthScore, passwordStrengthLabel, isPasswordValid } =
  usePasswordStrength(
    computed(() => props.password),
    {
      minLength: props.minLength,
      minScore: props.minScore,
    },
  )

const barWidth = computed(() => `${(passwordStrengthScore.value / 3) * 100}%`)
const barColor = computed(() => {
  if (!isPasswordValid.value)
    return passwordStrengthScore.value === 2 ? 'var(--amber)' : 'var(--ruby)'
  return 'var(--ok-text)'
})
</script>

<template>
  <div class="space-y-2">
    <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
      <p class="text-sm font-bold text-ink">{{ label }}</p>
      <span class="text-xs font-bold" :class="isPasswordValid ? 'text-ok-text' : 'text-amber-text'">
        {{ passwordStrengthLabel }}
      </span>
    </div>

    <div class="h-1.5 w-full overflow-hidden rounded-full bg-line" aria-hidden="true">
      <div
        class="h-full rounded-full transition-[width] duration-300 ease-out-expo"
        :style="{ width: barWidth, backgroundColor: barColor }"
      />
    </div>

    <p v-if="helpText" class="text-[0.8125rem] text-muted">{{ helpText }}</p>

    <ul v-if="showCriteria" class="grid gap-1.5 text-[0.8125rem] text-muted">
      <li v-for="(rule, index) in strengthCriteria" :key="index" class="flex items-center gap-2">
        <Check v-if="rule.valid" class="h-4 w-4 shrink-0 text-ok-text" aria-hidden="true" />
        <X v-else class="h-4 w-4 shrink-0 text-faint" aria-hidden="true" />
        <span :class="rule.valid ? 'font-semibold text-ok-text' : ''">
          {{ rule.label }}
          <span class="sr-only">{{ rule.valid ? '(met)' : '(not met yet)' }}</span>
        </span>
      </li>
      <li class="text-faint">
        Very common passwords are refused. A longer passphrase is stronger than symbols.
      </li>
    </ul>
  </div>
</template>
