<script setup>
import { ref } from 'vue'
import { useRouter, useRoute } from '@/router/router'
import { useAuthStore } from '@/stores/auth'
import PasswordInput from '@/components/PasswordInput.vue'
import TextInput from '@/components/TextInput.vue'
import AuthFrame from '@/components/AuthFrame.vue'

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
    success.value = 'Signed in. Opening VortexDL…'
    await new Promise((resolve) => setTimeout(resolve, 1000))
    await router.push(redirectTarget())
  } catch (e) {
    error.value = e.message || 'Could not sign in. Check the username and password.'
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <AuthFrame title="Sign in" lead="Use the account an admin made for you.">
    <form class="space-y-4" @submit.prevent="onLogin">
      <TextInput v-model="form.username" label="Username" autocomplete="username" required />
      <PasswordInput
        v-model="form.password"
        label="Password"
        autocomplete="current-password"
        required
      />
      <p
        v-if="error"
        class="rounded-md bg-form-tray px-3 py-2 text-sm font-semibold text-form-error"
        role="alert"
      >
        {{ error }}
      </p>
      <p v-if="success" class="text-sm font-semibold text-ok-text" role="status">{{ success }}</p>
      <button type="submit" :disabled="loading" class="btn btn-primary min-h-12 w-full text-base">
        {{ loading ? 'Signing in…' : 'Sign in' }}
      </button>
    </form>
    <template #footer>No account, or forgot your password? Ask an admin.</template>
  </AuthFrame>
</template>
