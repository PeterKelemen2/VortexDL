<script setup>
import { computed, defineAsyncComponent } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { ContactRound, Users, Shield, ScrollText, Download } from 'lucide-vue-next'

// Each tab loads when it is first opened; three of them are for admins only.
const AccountSettings = defineAsyncComponent(() => import('@/components/AccountSettings.vue'))
const SecuritySettings = defineAsyncComponent(() => import('@/components/SecuritySettings.vue'))
const UsersSettings = defineAsyncComponent(() => import('@/components/UsersSettings.vue'))
const AuditLogSettings = defineAsyncComponent(() => import('@/components/AuditLogSettings.vue'))
const YtdlpSettings = defineAsyncComponent(() => import('@/components/YtdlpSettings.vue'))

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const menuItems = computed(() => {
  const items = [
    {
      id: 'account',
      label: 'Account',
      icon: ContactRound,
      route: 'settings',
      query: { tab: 'account' },
      component: AccountSettings,
      description: 'Manage your profile photo, username and password.',
    },
    {
      id: 'security',
      label: 'Security',
      icon: Shield,
      route: 'settings',
      query: { tab: 'security' },
      component: SecuritySettings,
      description: 'Review your active sessions and sign out other devices.',
    },
  ]

  if (auth.isAdmin) {
    items.push({
      id: 'users',
      label: 'Users',
      icon: Users,
      route: 'settings',
      query: { tab: 'users' },
      component: UsersSettings,
      description: 'Add users, change roles, reset passwords and sign users out.',
    })
    items.push({
      id: 'ytdlp',
      label: 'yt-dlp',
      icon: Download,
      route: 'settings',
      query: { tab: 'ytdlp' },
      component: YtdlpSettings,
      description: 'Installed version, updates and release channel of the downloader.',
    })
    items.push({
      id: 'audit',
      label: 'Audit log',
      icon: ScrollText,
      route: 'settings',
      query: { tab: 'audit' },
      component: AuditLogSettings,
      description: 'Review security-relevant events.',
      wide: true,
    })
  }

  return items
})

const selectedItem = computed(() => {
  const currentTab = String(route.query.tab ?? '')
  return menuItems.value.find((item) => item.id === currentTab) ?? menuItems.value[0]
})

const selectedTab = computed(() => selectedItem.value.id)

function selectMenuItem(item) {
  router.push({ name: item.route, query: item.query })
}
</script>

<template>
  <div class="mx-auto sm:px-4 sm:py-6" :class="selectedItem.wide ? 'max-w-7xl' : 'max-w-6xl'">
    <div class="grid sm:gap-4 lg:grid-cols-[13rem_minmax(0,1fr)] lg:items-start">
      <!-- Section list: a column on desktop, a wrapping strip on phones -->
      <nav
        aria-label="Settings"
        class="window sticky top-14 z-10 max-sm:rounded-none lg:top-[calc(3.5rem+1.5rem)]"
      >
        <div class="pane-bar flex flex-wrap px-1 lg:flex-col lg:flex-nowrap lg:px-2 lg:py-3">
          <h2 class="hidden px-3 pb-2 text-[0.9375rem] font-extrabold text-bar-ink lg:block">
            Settings
          </h2>
          <button
            v-for="item in menuItems"
            :key="item.id"
            type="button"
            class="tab shrink-0 text-bar-muted hover:text-bar-ink lg:w-full lg:justify-start"
            :class="{ 'text-bar-ink! lg:bg-bar-hover lg:after:hidden': selectedTab === item.id }"
            :aria-current="selectedTab === item.id ? 'page' : undefined"
            @click="selectMenuItem(item)"
          >
            <component :is="item.icon" class="h-4 w-4 shrink-0" aria-hidden="true" />
            {{ item.label }}
          </button>
        </div>
      </nav>

      <div class="window min-w-0 content-start max-sm:rounded-none max-sm:pt-0">
        <header class="pane px-5 py-5 sm:px-6">
          <h1 class="text-2xl font-extrabold tracking-[-0.02em] text-ink">
            {{ selectedItem.label }}
          </h1>
          <p class="mt-1 text-sm text-muted">{{ selectedItem.description }}</p>
        </header>
        <component :is="selectedItem.component" />
      </div>
    </div>
  </div>
</template>
