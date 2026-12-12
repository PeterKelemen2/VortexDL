<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useTheme } from '@/composables/useTheme'
import { useUserInitials } from '@/composables/useUserInitials'
import { profileImageUrl } from '@/utils/url'
import { BRAND_NAME } from '@/constants/branding'
import BrandMark from '@/components/BrandMark.vue'
import { Download, Settings, LogOut, Sun, Moon, ShieldCheck } from 'lucide-vue-next'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { isDark, toggle: toggleTheme } = useTheme()

const navItems = [
  { label: 'Download', icon: Download, to: { name: 'home' }, name: 'home' },
  { label: 'Settings', icon: Settings, to: { name: 'settings' }, name: 'settings' },
]

const menuOpen = ref(false)
const menuButton = ref(null)
const menuPanel = ref(null)

const avatarUrl = computed(() => profileImageUrl(auth.user?.profile_image, 'avatar'))
const initials = computed(() => useUserInitials(auth.user?.username ?? ''))

async function openMenu() {
  menuOpen.value = true
  await nextTick()
  menuPanel.value?.querySelector('button')?.focus()
}

function closeMenu(returnFocus = true) {
  if (!menuOpen.value) return
  menuOpen.value = false
  if (returnFocus) menuButton.value?.focus()
}

function toggleMenu() {
  if (menuOpen.value) closeMenu()
  else openMenu()
}

function onDocumentPointer(event) {
  if (!menuOpen.value) return
  if (menuPanel.value?.contains(event.target) || menuButton.value?.contains(event.target)) return
  closeMenu(false)
}

function onKeydown(event) {
  if (event.key === 'Escape') closeMenu()
}

async function onLogout() {
  closeMenu(false)
  await auth.logout()
  router.push('/login')
}

onMounted(() => document.addEventListener('pointerdown', onDocumentPointer))
onBeforeUnmount(() => document.removeEventListener('pointerdown', onDocumentPointer))
</script>

<template>
  <header
    class="fixed inset-x-0 top-0 z-30 h-14 border-b border-lead bg-header text-bar-ink"
    @keydown="onKeydown"
  >
    <div class="mx-auto flex h-full max-w-6xl items-center gap-1 px-3 sm:gap-3 sm:px-4">
      <router-link
        :to="{ name: 'home' }"
        class="mr-1 flex items-center gap-2.5 rounded-md py-1 pr-1 text-[1.0625rem] font-extrabold tracking-tight sm:mr-3"
      >
        <BrandMark class="h-6 w-6" />
        <span>{{ BRAND_NAME }}</span>
      </router-link>

      <nav aria-label="Main" class="flex items-center">
        <router-link
          v-for="item in navItems"
          :key="item.name"
          :to="item.to"
          class="tab text-bar-muted hover:text-bar-ink"
          :class="{ 'text-bar-ink!': route.name === item.name }"
          :aria-current="route.name === item.name ? 'page' : undefined"
        >
          <component :is="item.icon" class="h-4 w-4 shrink-0" aria-hidden="true" />
          <span class="max-[389px]:sr-only">{{ item.label }}</span>
        </router-link>
      </nav>

      <div class="relative ml-auto">
        <button
          ref="menuButton"
          type="button"
          class="flex h-11 w-11 items-center justify-center rounded-full"
          :aria-expanded="menuOpen"
          aria-haspopup="true"
          aria-controls="account-menu"
          :aria-label="`Account menu for ${auth.user?.username ?? ''}`"
          @click="toggleMenu"
        >
          <span
            class="relative flex h-8 w-8 items-center justify-center overflow-hidden rounded-full bg-[#2a2c33] text-xs font-bold text-[#f3f1ec] ring-1 ring-white/15"
          >
            <img
              v-if="avatarUrl"
              :src="avatarUrl"
              alt=""
              class="absolute inset-0 h-full w-full object-cover"
            />
            <span v-else>{{ initials }}</span>
          </span>
        </button>

        <Transition
          enter-active-class="transition duration-150 ease-out-expo"
          enter-from-class="opacity-0 -translate-y-1"
          leave-active-class="transition duration-100"
          leave-to-class="opacity-0"
        >
          <div
            v-if="menuOpen"
            id="account-menu"
            ref="menuPanel"
            class="window absolute right-0 top-12 w-64 shadow-[0_12px_32px_rgb(0_0_0/0.35)]"
          >
            <div class="pane-bar flex items-center gap-3 px-3 py-3">
              <div class="min-w-0 flex-1">
                <p class="truncate text-sm font-bold">{{ auth.user?.username }}</p>
                <p class="flex items-center gap-1 text-xs text-bar-muted">
                  <ShieldCheck v-if="auth.isAdmin" class="h-3.5 w-3.5" aria-hidden="true" />
                  {{ auth.isAdmin ? 'Admin' : 'User' }}
                </p>
              </div>
            </div>
            <div class="pane p-1.5 text-ink">
              <button
                type="button"
                class="flex min-h-11 w-full items-center gap-3 rounded-md px-3 text-left text-sm font-semibold hover:bg-sunken"
                @click="toggleTheme"
              >
                <component
                  :is="isDark ? Sun : Moon"
                  class="h-4 w-4 text-muted"
                  aria-hidden="true"
                />
                {{ isDark ? 'Use light theme' : 'Use dark theme' }}
              </button>
              <button
                type="button"
                class="flex min-h-11 w-full items-center gap-3 rounded-md px-3 text-left text-sm font-semibold text-ruby-text hover:bg-sunken"
                @click="onLogout"
              >
                <LogOut class="h-4 w-4" aria-hidden="true" />
                Log out
              </button>
            </div>
          </div>
        </Transition>
      </div>
    </div>
  </header>
</template>
