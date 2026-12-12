<script setup>
import { BRAND_NAME } from '@/constants/branding'
import BrandMark from '@/components/BrandMark.vue'

// The frame of the sign-in and setup pages: a small leaded window.
defineProps({
  title: { type: String, required: true },
  lead: { type: String, default: '' },
})
</script>

<template>
  <main class="flex min-h-dvh items-start justify-center px-3 py-10 sm:items-center sm:py-16">
    <div class="window w-full max-w-md shadow-[0_24px_60px_rgb(0_0_0/0.25)]">
      <div class="pane-bar flex items-center gap-2.5 px-4 py-3">
        <BrandMark class="h-6 w-6" />
        <span class="text-[1.0625rem] font-extrabold tracking-tight">{{ BRAND_NAME }}</span>
      </div>
      <section class="pane pane-cobalt p-5 sm:p-7" aria-labelledby="auth-title">
        <h1 id="auth-title" class="text-2xl font-extrabold tracking-[-0.02em]">{{ title }}</h1>
        <p v-if="lead" class="mt-1 text-sm text-form-muted">{{ lead }}</p>
        <div class="mt-6">
          <slot />
        </div>
      </section>
      <div v-if="$slots.footer" class="pane px-5 py-4 text-sm text-muted sm:px-7">
        <slot name="footer" />
      </div>
    </div>
  </main>
</template>
