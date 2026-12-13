<script setup>
import { computed, ref } from 'vue'
import { useRouter } from '@/router/router'
import { useAuthStore } from '@/stores/auth'
import PasswordInput from '@/components/PasswordInput.vue'
import PasswordStrengthMeter from '@/components/PasswordStrengthMeter.vue'
import TextInput from '@/components/TextInput.vue'
import AuthFrame from '@/components/AuthFrame.vue'
import { usePasswordStrength } from '@/composables/usePasswordStrength'

const router = useRouter()
const auth = useAuthStore()
const form = ref({ username: '', password: '', password_confirm: '' })
const loading = ref(false)
const error = ref('')
const success = ref('')
const confirmFocused = ref(false)
const confirmTouched = ref(false)
const passwordFocused = ref(false)
const { isPasswordValid } = usePasswordStrength(computed(() => form.value.password))

const showConfirmMismatch = computed(
  () =>
    isPasswordValid.value &&
    (confirmFocused.value || confirmTouched.value) &&
    form.value.password_confirm &&
    form.value.password !== form.value.password_confirm,
)
const canSubmit = computed(() => {
  return (
    !loading.value &&
    form.value.username &&
    form.value.password &&
    form.value.password_confirm &&
    form.value.password === form.value.password_confirm &&
    isPasswordValid.value
  )
})

async function onRegister() {
  loading.value = true
  error.value = ''
  success.value = ''
  try {
    if (form.value.password !== form.value.password_confirm) {
      throw new Error('Passwords do not match')
    }
    await auth.register({
      username: form.value.username.trim(),
      password: form.value.password,
    })
    success.value = 'Admin account created. Opening VortexDL…'
    await new Promise((resolve) => setTimeout(resolve, 1000))
    await router.push('/')
  } catch (e) {
    if (e.code === 'registration_closed') {
      // Someone finished the setup first.
      await auth.refreshSetup()
      error.value = 'The admin account already exists. Sign in, or ask an admin for an account.'
    } else if (e.fields) {
      error.value = Object.values(e.fields).join(' ') || e.message
    } else {
      error.value = e.message
    }
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <AuthFrame
    title="Set up VortexDL"
    lead="Create the first account. It becomes the admin, who adds everyone else."
  >
    <form class="space-y-4" @submit.prevent="onRegister">
      <TextInput v-model="form.username" label="Username" autocomplete="username" required />
      <div>
        <PasswordInput
          v-model="form.password"
          label="Password"
          autocomplete="new-password"
          required
          @focus="passwordFocused = true"
          @blur="passwordFocused = false"
        />
        <div
          class="mt-2 overflow-hidden rounded-md bg-pane text-ink transition-[max-height] duration-300 ease-out-expo"
          :class="passwordFocused || form.password ? 'max-h-120' : 'max-h-0'"
        >
          <PasswordStrengthMeter
            :password="form.password"
            help-text="The password must meet every rule below."
            class="px-3 py-3"
          />
        </div>
      </div>
      <div>
        <PasswordInput
          v-model="form.password_confirm"
          label="Repeat the password"
          autocomplete="new-password"
          required
          @focus="confirmFocused = true"
          @blur="confirmTouched = true"
        />
        <p
          v-if="showConfirmMismatch"
          class="mt-2 text-sm font-semibold text-form-error"
          role="alert"
        >
          The passwords do not match.
        </p>
      </div>

      <p
        v-if="error"
        class="rounded-md bg-form-tray px-3 py-2 text-sm font-semibold text-form-error"
        role="alert"
      >
        {{ error }}
      </p>
      <p v-if="success" class="text-sm font-semibold text-ok-text" role="status">{{ success }}</p>
      <button
        type="submit"
        :disabled="!canSubmit"
        class="btn btn-primary min-h-12 w-full text-base"
      >
        {{ loading ? 'Creating the account…' : 'Create admin account' }}
      </button>
    </form>
  </AuthFrame>
</template>
