import { createRouter, createWebHistory } from 'vue-router'
// Most visits start on home or login, so those two are in the main bundle.
// The other views load when they are first opened.
import LoginView from '@/views/LoginView.vue'
import HomeView from '@/views/HomeView.vue'
import { useAuthStore } from '@/stores/auth'
import { BRAND_NAME } from '@/constants/branding'

const routes = [
  { path: '/', name: 'home', component: HomeView, meta: { title: '', requiresAuth: true } },
  {
    path: '/settings',
    name: 'settings',
    component: () => import('@/views/SettingsView.vue'),
    meta: { title: 'Settings', requiresAuth: true },
  },
  {
    path: '/not-found',
    name: 'not-found',
    component: () => import('@/views/NotFoundView.vue'),
    meta: { title: 'Not Found' },
  },
  {
    path: '/forbidden',
    name: 'forbidden',
    component: () => import('@/views/ForbiddenView.vue'),
    meta: { title: 'Forbidden' },
  },
  {
    path: '/register',
    name: 'register',
    component: () => import('@/views/RegisterView.vue'),
    meta: { title: 'Set up', guestOnly: true },
  },
  {
    path: '/login',
    name: 'login',
    component: LoginView,
    meta: { title: 'Login', guestOnly: true },
  },
  { path: '/:pathMatch(.*)*', redirect: '/not-found' },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// Only allow redirects to internal paths (no protocol-relative or external URLs).
function resolveRedirect(redirectParam) {
  if (
    typeof redirectParam === 'string' &&
    redirectParam.startsWith('/') &&
    !redirectParam.startsWith('//')
  ) {
    return { path: redirectParam }
  }
  return { name: 'home' }
}

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  await auth.init()

  // First run: no user exists yet, so "login" means "create the admin account".
  if (to.name === 'login' && !auth.isAuthenticated && auth.setup.needs_setup) {
    return { name: 'register' }
  }

  // The setup page only exists until the admin account is created. After
  // that, admins add users.
  if (to.name === 'register' && !auth.isAuthenticated && !auth.setup.needs_setup) {
    return { name: 'login' }
  }

  if (to.meta.guestOnly && auth.isAuthenticated) {
    // Honour the ?redirect= param so that a user who was bounced to login
    // (e.g. mid-refresh on F5) ends up back at the page they came from
    // instead of always landing on home.
    return to.query.redirect ? resolveRedirect(to.query.redirect) : { name: 'home' }
  }

  if (to.meta.requiresAuth && !auth.isAuthenticated) {
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined }
  }

  if (to.meta.requiresAdmin && !auth.isAdmin) {
    return { name: 'forbidden' }
  }

  return true
})

router.afterEach((to) => {
  const title =
    to.meta.title && typeof to.name === 'string' ? `${to.meta.title} | ${BRAND_NAME}` : BRAND_NAME
  document.title = title
})

export default router
