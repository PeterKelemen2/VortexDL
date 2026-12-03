<script setup>
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import PasswordInput from '@/components/PasswordInput.vue'
import PasswordStrengthMeter from '@/components/PasswordStrengthMeter.vue'
import TextInput from '@/components/TextInput.vue'
import { usePasswordStrength } from '@/composables/usePasswordStrength'

const router = useRouter()
const auth = useAuthStore()
const form = ref({ username: '', email: '', password: '', password_confirm: '' })
const loading = ref(false)
const error = ref('')
const success = ref('')
const confirmFocused = ref(false)
const confirmTouched = ref(false)
const passwordFocused = ref(false)
const { isPasswordValid } = usePasswordStrength(computed(() => form.value.password))

// First run: this page creates the admin account.
const isSetup = computed(() => auth.setup.needs_setup)
// The email field is shown only when the server can send mail. It's required
// then, except for the first (admin) account.
const showEmail = computed(() => auth.setup.email_enabled)
const emailRequired = computed(() => auth.setup.email_enabled && !auth.setup.needs_setup)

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
    (!emailRequired.value || form.value.email) &&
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
  const wasSetup = isSetup.value
  try {
    if (form.value.password !== form.value.password_confirm) {
      throw new Error('Passwords do not match')
    }
    const res = await auth.register({
      username: form.value.username.trim(),
      password: form.value.password,
      email: showEmail.value ? form.value.email.trim() : '',
    })
    if (!res.logged_in) {
      success.value = res.verification_required
        ? 'Account created. Check your inbox and click the verification link, then log in.'
        : 'Account created. You can now log in.'
      return
    }
    success.value = wasSetup
      ? 'Admin account created! Redirecting...'
      : 'Registration successful! Redirecting...'
    await new Promise((resolve) => setTimeout(resolve, 1000))
    await router.push('/')
  } catch (e) {
    if (e.code === 'registration_closed') {
      await auth.refreshSetup()
      error.value = 'Registration is closed. Ask an administrator to create an account for you.'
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
  <div
    class="flex min-h-screen items-center justify-center bg-linear-to-br from-blue-100 to-blue-300 dark:bg-none dark:bg-[#0a0e17]"
  >
    <div class="card">
      <h2>{{ isSetup ? 'Create admin account' : 'Register' }}</h2>
      <p v-if="isSetup" class="mb-5 text-sm text-slate-600 dark:text-slate-300">
        Welcome to VortexDL. This first account becomes the administrator.
      </p>
      <form @submit.prevent="onRegister" class="space-y-5">
        <TextInput v-model="form.username" label="Username" autocomplete="username" required />
        <TextInput
          v-if="showEmail"
          v-model="form.email"
          :label="emailRequired ? 'Email' : 'Email (optional)'"
          type="email"
          autocomplete="email"
          :required="emailRequired"
        />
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
            class="overflow-hidden transition-all duration-300 ease-out bg-slate-100 dark:bg-slate-800 rounded-lg mt-2"
            :class="passwordFocused ? 'max-h-[30rem]' : 'max-h-0'"
          >
            <PasswordStrengthMeter
              :password="form.password"
              help-text="Password strength must meet the policy."
              class="px-3 py-3"
            />
          </div>
        </div>
        <div>
          <PasswordInput
            v-model="form.password_confirm"
            label="Confirm Password"
            autocomplete="new-password"
            required
            @focus="confirmFocused = true"
            @blur="confirmTouched = true"
          />
          <div
            v-if="showConfirmMismatch"
            class="text-sm font-semibold text-red-600 dark:text-red-400 mt-2"
          >
            Passwords do not match.
          </div>
        </div>

        <button type="submit" :disabled="!canSubmit" class="btn w-full">
          {{ loading ? 'Creating account...' : isSetup ? 'Create admin account' : 'Register' }}
        </button>
        <div v-if="success" class="text-green-600 dark:text-green-400 text-center font-medium">
          {{ success }}
        </div>
        <div v-if="error" class="text-red-600 dark:text-red-400 text-center font-medium">
          {{ error }}
        </div>
        <div v-if="!isSetup" class="text-center mt-2">
          <router-link to="/login" class="text-blue-600 dark:text-blue-400 hover:underline"
            >Already have an account? Login</router-link
          >
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped></style>
