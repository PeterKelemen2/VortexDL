<script setup>
import { ref, useAttrs } from 'vue'
import { Eye, EyeOff } from 'lucide-vue-next'

const attrs = useAttrs()
const props = defineProps({
  label: {
    type: String,
    required: true,
  },
  modelValue: {
    type: String,
    default: '',
  },
  autocomplete: {
    type: String,
    default: 'current-password',
  },
  name: {
    type: String,
    default: '',
  },
  id: {
    type: String,
    default: '',
  },
  placeholder: {
    type: String,
    default: '',
  },
  required: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['update:modelValue'])
const showPassword = ref(false)
const generatedId = `password-input-${Math.random().toString(36).slice(2, 9)}`
const inputId = props.id || props.name || generatedId

function updateValue(event) {
  emit('update:modelValue', event.target.value)
}

function togglePassword() {
  showPassword.value = !showPassword.value
}
</script>

<template>
  <div>
    <label :for="inputId">{{ label }}</label>
    <div class="relative">
      <input
        :id="inputId"
        :name="name"
        :type="showPassword ? 'text' : 'password'"
        :autocomplete="autocomplete"
        :placeholder="placeholder"
        :required="required"
        :value="modelValue"
        @input="updateValue"
        v-bind="attrs"
        class="pr-11!"
      />
      <button
        type="button"
        @click="togglePassword"
        class="pw-toggle btn btn-icon btn-sm absolute top-1/2 right-1 min-h-9! w-9! -translate-y-1/2"
        :aria-label="showPassword ? 'Hide password' : 'Show password'"
      >
        <component :is="showPassword ? EyeOff : Eye" class="h-5 w-5" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>
