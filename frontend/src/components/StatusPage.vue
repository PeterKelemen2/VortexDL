<script setup>
import { useRouter } from 'vue-router'
import { ArrowLeft, Download } from 'lucide-vue-next'
import BrandMark from '@/components/BrandMark.vue'
import { BRAND_NAME } from '@/constants/branding'
import { useAuthStore } from '@/stores/auth'

// 404 and 403: one small window with the code, what happened, and the way back.
defineProps({
  code: { type: String, required: true },
  title: { type: String, required: true },
  message: { type: String, required: true },
})

const router = useRouter()
// Signed in, the page sits under the app header, which already shows the name.
const auth = useAuthStore()
</script>

<template>
  <component
    :is="auth.isAuthenticated ? 'div' : 'main'"
    class="flex items-center justify-center px-3 py-10"
    :class="auth.isAuthenticated ? 'min-h-[calc(100dvh-3.5rem)]' : 'min-h-dvh'"
  >
    <div class="window w-full max-w-md">
      <div v-if="!auth.isAuthenticated" class="pane-bar flex items-center gap-2.5 px-4 py-3">
        <BrandMark class="h-6 w-6" />
        <span class="text-[1.0625rem] font-extrabold tracking-tight">{{ BRAND_NAME }}</span>
      </div>
      <section class="pane p-6 sm:p-8" aria-labelledby="status-title">
        <p class="num text-6xl leading-none font-extrabold tracking-[-0.03em] text-amber-text">
          {{ code }}
        </p>
        <h1 id="status-title" class="mt-4 text-xl font-bold text-ink">{{ title }}</h1>
        <p class="mt-2 max-w-prose text-[0.9375rem] text-muted">{{ message }}</p>
        <div class="mt-7 flex flex-wrap gap-2">
          <router-link to="/" class="btn btn-primary">
            <Download class="h-4 w-4" aria-hidden="true" />
            Go to downloads
          </router-link>
          <button type="button" class="btn btn-secondary" @click="router.back()">
            <ArrowLeft class="h-4 w-4" aria-hidden="true" />
            Go back
          </button>
        </div>
      </section>
    </div>
  </component>
</template>
