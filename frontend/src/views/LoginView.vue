<script setup>
import { ref } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import PasswordInput from '@/components/PasswordInput.vue'
import TextInput from '@/components/TextInput.vue'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const form = ref({ username: '', password: '' })
const loading = ref(false)
const error = ref('')
const success = ref('')

// Only allow redirects to internal paths (no protocol-relative or external URLs).
function redirectTarget() {
  const target = route.query.redirect
  return typeof target === 'string' && target.startsWith('/') && !target.startsWith('//')
    ? target
    : '/'
}

async function onLogin() {
  loading.value = true
  error.value = ''
  success.value = ''
  try {
    await auth.login(form.value.username.trim(), form.value.password)
    success.value = 'Login successful! Redirecting...'
    await new Promise((resolve) => setTimeout(resolve, 1000))
    await router.push(redirectTarget())
  } catch (e) {
    if (e.code === 'email_not_verified') {
      error.value = 'Please verify your email address first. Check your inbox for the link.'
    } else {
      error.value = e.message || 'Login failed.'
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
      <h2>Login</h2>
      <p
        v-if="auth.setup.needs_setup"
        class="mb-5 rounded-lg border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/40 px-4 py-3 text-sm text-amber-800 dark:text-amber-300"
      >
        No account exists yet and sign-up is disabled. Create the first admin on the server with
        <code>vortexdl user create</code>.
      </p>
      <form @submit.prevent="onLogin" class="space-y-5">
        <TextInput v-model="form.username" label="Username" autocomplete="username" required />
        <PasswordInput
          v-model="form.password"
          label="Password"
          autocomplete="current-password"
          required
        />
        <button type="submit" :disabled="loading" class="btn w-full">
          {{ loading ? 'Logging in...' : 'Login' }}
        </button>
        <div v-if="error" class="text-red-600 text-center font-medium">{{ error }}</div>
        <div v-if="success" class="text-green-600 text-center font-medium">{{ success }}</div>
        <div v-if="auth.setup.email_enabled" class="text-center mt-2">
          <router-link to="/forgot-password" class="text-blue-600 hover:underline"
            >Forgot your password?</router-link
          >
        </div>
        <div v-if="auth.setup.registration_open" class="text-center mt-2">
          <router-link to="/register" class="text-blue-600 hover:underline"
            >Don't have an account? Register</router-link
          >
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped></style>
