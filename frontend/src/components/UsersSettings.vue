<script setup>
import { ref, reactive, computed, onMounted, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/utils/api'
import { resolveBackendUrl } from '@/utils/url'
import { formatDateTime } from '@/utils/format'
import { useUserInitials } from '@/composables/useUserInitials'
import Modal from '@/components/Modal.vue'
import TextInput from '@/components/TextInput.vue'
import PasswordInput from '@/components/PasswordInput.vue'

const auth = useAuthStore()
const users = ref([])
const loadingUsers = ref(false)
const pageError = ref('')
const pageSuccess = ref('')
const currentPage = ref(1)
const pageSize = ref(5)
const totalPages = ref(1)
const totalUsers = ref(0)
const pageDirection = ref('left')
const pageKey = ref(0)
const initialPageLoad = ref(true)
const pageSizeOptions = [5, 10, 20]
const search = ref('')

const ROLES = ['user', 'admin']

// Error codes the admin endpoints return, as messages.
const ERROR_MESSAGES = {
  last_admin: 'This is the last admin. Make another user an admin first.',
  cannot_delete_self: "You can't delete your own account.",
  confirmation_mismatch: "The confirmation doesn't match the user's current username.",
  username_taken: 'That username is already taken.',
  email_taken: 'That email address is already used by another account.',
}

function errorText(error, fallback = 'Failed to complete action.') {
  if (ERROR_MESSAGES[error?.code]) return ERROR_MESSAGES[error.code]
  if (error?.fields) return Object.values(error.fields).join(' ') || error.message
  return error?.message || fallback
}

function getSavedPageSize() {
  if (typeof window === 'undefined') {
    return 5
  }
  const savedValue = Number(window.localStorage.getItem('users-settings-page-size'))
  return pageSizeOptions.includes(savedValue) ? savedValue : 5
}

function savePageSize(value) {
  if (typeof window === 'undefined') {
    return
  }
  window.localStorage.setItem('users-settings-page-size', String(value))
}

pageSize.value = getSavedPageSize()

const transitionName = computed(() => (initialPageLoad.value ? '' : `slide-${pageDirection.value}`))

// --- Per-user actions (edit, password, role, sign out, delete) ---
const modalOpen = ref(false)
const currentAction = ref('')
const currentUser = ref(null)
const actionError = ref('')
const actionSuccess = ref('')
const actionSubmitting = ref(false)
const confirmUsernameInput = ref('')
// Shown once, after the server generated a password.
const generatedPassword = ref('')

const actionForm = reactive({
  username: '',
  email: '',
  passwordMode: 'set', // 'set' | 'generate'
  newPassword: '',
  newPasswordConfirm: '',
  role: '',
})

const actionDetails = {
  editDetails: {
    title: 'Edit user',
    description: 'Change the username or email address of this user.',
  },
  changePassword: {
    title: 'Change password',
    description:
      'Set a new password, or let the server generate one. All of the user’s sessions are signed out.',
  },
  changeRole: {
    title: 'Change role',
    description: 'Assign a new role. A role change signs the user out everywhere.',
  },
  signOut: {
    title: 'Sign out everywhere',
    description: 'End all of this user’s sessions. They have to log in again.',
  },
  deleteUser: {
    title: 'Delete user',
    description:
      'Permanently delete this account with its sessions, jobs, profile images and device downloads. Files saved to server folders stay.',
  },
}

const actionLabel = computed(() => {
  if (currentAction.value === 'deleteUser') return 'Delete user'
  if (currentAction.value === 'signOut') return 'Sign out'
  if (currentAction.value === 'changePassword' && actionForm.passwordMode === 'generate') {
    return 'Generate password'
  }
  return 'Save changes'
})

const isDanger = computed(() => ['deleteUser', 'signOut'].includes(currentAction.value))

function openAction(user, actionType) {
  currentUser.value = user
  currentAction.value = actionType
  actionForm.username = user.username
  actionForm.email = user.email ?? ''
  actionForm.role = user.role
  actionForm.passwordMode = 'set'
  actionForm.newPassword = ''
  actionForm.newPasswordConfirm = ''
  confirmUsernameInput.value = ''
  generatedPassword.value = ''
  actionError.value = ''
  actionSuccess.value = ''
  modalOpen.value = true
}

function closeModal() {
  modalOpen.value = false
  currentAction.value = ''
  currentUser.value = null
  generatedPassword.value = ''
  actionError.value = ''
  actionSuccess.value = ''
  actionSubmitting.value = false
  confirmUsernameInput.value = ''
}

async function loadUsers(page = currentPage.value) {
  loadingUsers.value = true
  pageError.value = ''
  try {
    const response = await api.listUsers({ page, pageSize: pageSize.value, q: search.value.trim() })
    users.value = response.items
    currentPage.value = response.page
    totalUsers.value = response.total
    totalPages.value = Math.max(1, Math.ceil(response.total / response.page_size))
    if (!initialPageLoad.value) {
      pageKey.value += 1
    }
    if (currentPage.value > totalPages.value && response.total > 0) {
      currentPage.value = totalPages.value
      await loadUsers(currentPage.value)
      return
    }
    initialPageLoad.value = false
  } catch (error) {
    pageError.value = errorText(error, 'Unable to load users.')
  } finally {
    loadingUsers.value = false
  }
}

function changePageSize(newSize) {
  pageSize.value = newSize
  savePageSize(newSize)
  currentPage.value = 1
  pageDirection.value = 'left'
  loadUsers(1)
}

let searchTimer = null
watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    currentPage.value = 1
    loadUsers(1)
  }, 350)
})

async function submitAction() {
  if (!currentUser.value) return
  actionError.value = ''
  actionSuccess.value = ''

  const confirmUsername = confirmUsernameInput.value.trim()
  if (currentAction.value !== 'signOut' && !confirmUsername) {
    actionError.value = 'Type the username to confirm.'
    return
  }

  const user = currentUser.value
  const payload = { confirm_username: confirmUsername }

  if (currentAction.value === 'editDetails') {
    const username = actionForm.username.trim()
    const email = actionForm.email.trim()
    if (!username) {
      actionError.value = 'Username cannot be empty.'
      return
    }
    if (username !== user.username) payload.username = username
    if (email !== (user.email ?? '')) payload.email = email || null
    if (Object.keys(payload).length === 1) {
      actionError.value = 'No changes were made.'
      return
    }
  }

  if (currentAction.value === 'changePassword') {
    if (actionForm.passwordMode === 'generate') {
      payload.generate = true
    } else {
      if (!actionForm.newPassword) {
        actionError.value = 'Enter a new password.'
        return
      }
      if (actionForm.newPassword !== actionForm.newPasswordConfirm) {
        actionError.value = 'Password confirmation does not match.'
        return
      }
      payload.new_password = actionForm.newPassword
    }
  }

  if (currentAction.value === 'changeRole') {
    if (!actionForm.role || actionForm.role === user.role) {
      actionError.value = 'Choose a different role.'
      return
    }
    payload.role = actionForm.role
  }

  actionSubmitting.value = true
  try {
    if (currentAction.value === 'deleteUser') {
      await api.deleteUserByAdmin(user.id, confirmUsername)
      closeModal()
      pageSuccess.value = `User ${user.username} deleted.`
      await loadUsers()
      return
    }

    if (currentAction.value === 'signOut') {
      await api.revokeUserSessionsByAdmin(user.id)
      closeModal()
      pageSuccess.value = `${user.username} was signed out everywhere.`
      await loadUsers()
      return
    }

    if (currentAction.value === 'changePassword') {
      const res = await api.setUserPasswordByAdmin(user.id, payload)
      generatedPassword.value = res?.generated_password ?? ''
      actionSuccess.value = generatedPassword.value
        ? 'Password generated. Copy it now: it is shown only once.'
        : 'Password updated. The user was signed out everywhere.'
      actionForm.newPassword = ''
      actionForm.newPasswordConfirm = ''
    } else {
      const updated = await api.updateUserByAdmin(user.id, payload)
      currentUser.value = updated
      actionSuccess.value = 'User updated successfully.'
      // Own account renamed or changed: refresh the signed-in user.
      if (updated.id === auth.user?.id) auth.refreshUser().catch(() => {})
    }
    confirmUsernameInput.value = ''
    await loadUsers()
  } catch (error) {
    actionError.value = errorText(error)
  } finally {
    actionSubmitting.value = false
  }
}

// --- Create user ---
const createOpen = ref(false)
const createSubmitting = ref(false)
const createError = ref('')
const createdUser = ref(null)
const createForm = reactive({
  username: '',
  email: '',
  role: 'user',
  passwordMode: 'generate', // 'set' | 'generate'
  password: '',
  passwordConfirm: '',
})

function openCreate() {
  createForm.username = ''
  createForm.email = ''
  createForm.role = 'user'
  createForm.passwordMode = 'generate'
  createForm.password = ''
  createForm.passwordConfirm = ''
  createError.value = ''
  createdUser.value = null
  generatedPassword.value = ''
  createOpen.value = true
}

function closeCreate() {
  createOpen.value = false
  createdUser.value = null
  generatedPassword.value = ''
}

async function submitCreate() {
  createError.value = ''
  const username = createForm.username.trim()
  if (!username) {
    createError.value = 'Enter a username.'
    return
  }
  const payload = { username, role: createForm.role }
  const email = createForm.email.trim()
  if (email) payload.email = email
  if (createForm.passwordMode === 'generate') {
    payload.generate_password = true
  } else {
    if (!createForm.password) {
      createError.value = 'Enter a password.'
      return
    }
    if (createForm.password !== createForm.passwordConfirm) {
      createError.value = 'Password confirmation does not match.'
      return
    }
    payload.password = createForm.password
  }

  createSubmitting.value = true
  try {
    const res = await api.createUser(payload)
    createdUser.value = res.user
    generatedPassword.value = res.generated_password ?? ''
    createForm.password = ''
    createForm.passwordConfirm = ''
    pageSuccess.value = `User ${res.user.username} created.`
    await loadUsers()
    if (!generatedPassword.value) closeCreate()
  } catch (error) {
    createError.value = errorText(error, 'Failed to create the user.')
  } finally {
    createSubmitting.value = false
  }
}

const copied = ref(false)
async function copyGeneratedPassword() {
  try {
    await navigator.clipboard.writeText(generatedPassword.value)
    copied.value = true
    setTimeout(() => (copied.value = false), 2000)
  } catch {
    // Clipboard unavailable (plain HTTP on some browsers): the user can select the text.
  }
}

function goToPage(page) {
  if (page < 1 || page > totalPages.value || page === currentPage.value) {
    return
  }
  pageDirection.value = page > currentPage.value ? 'left' : 'right'
  loadUsers(page)
}

function previousPage() {
  goToPage(currentPage.value - 1)
}

function nextPage() {
  goToPage(currentPage.value + 1)
}

onMounted(async () => {
  if (!auth.isAdmin) return
  await loadUsers()
})
</script>

<template>
  <div>
    <div
      class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden"
    >
      <div
        class="px-5 py-5 sm:px-6 border-b border-slate-200 dark:border-slate-800 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
      >
        <div>
          <p
            class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500"
          >
            User management
          </p>
          <p class="text-sm text-slate-500 dark:text-slate-400 mt-1.5">
            Add accounts, change roles, update usernames or passwords, and delete users.
          </p>
        </div>
        <div v-if="auth.isAdmin" class="flex gap-2 shrink-0">
          <input
            v-model="search"
            type="search"
            placeholder="Search users…"
            class="rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500 sm:w-48"
          />
          <button type="button" class="btn shrink-0" @click="openCreate">Add user</button>
        </div>
      </div>
      <div class="px-5 py-5 sm:px-6">
        <div
          v-if="pageError"
          class="mb-4 rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
        >
          {{ pageError }}
        </div>
        <div
          v-if="pageSuccess"
          class="mb-4 rounded-2xl border border-emerald-200 dark:border-emerald-800 bg-emerald-50 dark:bg-emerald-950/40 px-4 py-3 text-sm text-emerald-700 dark:text-emerald-300"
        >
          {{ pageSuccess }}
        </div>

        <div
          v-if="!auth.isAdmin"
          class="rounded-2xl border border-yellow-200 dark:border-yellow-800 bg-yellow-50 dark:bg-yellow-950/40 px-4 py-3 text-sm text-yellow-800 dark:text-yellow-300"
        >
          You do not have permission to manage users.
        </div>

        <div v-else>
          <div
            v-if="loadingUsers && users.length === 0"
            class="text-center py-8 text-slate-600 dark:text-slate-400"
          >
            Loading users…
          </div>

          <div
            v-else-if="users.length === 0"
            class="rounded-2xl border border-gray-200 dark:border-slate-700 bg-gray-50 dark:bg-slate-800 p-6 text-center text-slate-600 dark:text-slate-400"
          >
            No users found.
          </div>

          <transition :name="transitionName" mode="out-in">
            <div :key="pageKey" class="space-y-4">
              <div class="space-y-4 sm:hidden">
                <div
                  v-for="user in users"
                  :key="user.id"
                  class="rounded-3xl border border-gray-200 dark:border-slate-700 bg-white dark:bg-slate-800 p-4 shadow-sm"
                >
                  <div class="flex flex-col gap-3">
                    <div class="flex items-start justify-between gap-4">
                      <div class="flex items-center gap-3 min-w-0">
                        <div
                          class="h-8 w-8 shrink-0 overflow-hidden rounded-full bg-blue-400 flex items-center justify-center text-xs font-bold text-white"
                        >
                          <img
                            v-if="user.avatar_url"
                            :src="resolveBackendUrl(user.avatar_url, user.updated_at)"
                            alt=""
                            class="h-full w-full object-cover"
                          />
                          <span v-else>{{ useUserInitials(user.username) }}</span>
                        </div>
                        <div class="min-w-0">
                          <p class="text-base font-semibold text-slate-900 dark:text-slate-100">
                            {{ user.username }}
                          </p>
                          <p class="text-sm text-slate-500 dark:text-slate-400 break-words">
                            {{ user.email || '—' }}
                          </p>
                        </div>
                      </div>
                      <span
                        class="whitespace-nowrap rounded-full bg-slate-100 dark:bg-slate-700 px-3 py-1 text-xs font-semibold uppercase tracking-wide text-slate-700 dark:text-slate-300"
                      >
                        {{ user.role }}
                      </span>
                    </div>
                    <p class="text-xs text-slate-500 dark:text-slate-400">
                      {{ user.active_sessions }} active session{{
                        user.active_sessions === 1 ? '' : 's'
                      }}
                      · last seen {{ formatDateTime(user.last_seen_at) }}
                    </p>
                    <div class="grid grid-cols-2 gap-2">
                      <button
                        type="button"
                        class="w-full rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-700 px-3 py-2 text-left text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-600"
                        @click="openAction(user, 'editDetails')"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        class="w-full rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-700 px-3 py-2 text-left text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-600"
                        @click="openAction(user, 'changePassword')"
                      >
                        Change password
                      </button>
                      <button
                        type="button"
                        class="w-full rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-700 px-3 py-2 text-left text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-600"
                        @click="openAction(user, 'changeRole')"
                      >
                        Change role
                      </button>
                      <button
                        type="button"
                        class="w-full rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-700 px-3 py-2 text-left text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-600"
                        @click="openAction(user, 'signOut')"
                      >
                        Sign out
                      </button>
                      <button
                        type="button"
                        class="w-full rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-3 py-2 text-left text-sm font-medium text-red-700 dark:text-red-400 transition hover:bg-red-100 dark:hover:bg-red-950/60"
                        @click="openAction(user, 'deleteUser')"
                      >
                        Delete
                      </button>
                    </div>
                  </div>
                </div>
              </div>

              <div
                class="hidden sm:block overflow-auto rounded-xl border border-slate-200 dark:border-slate-700"
              >
                <table class="min-w-full divide-y divide-gray-200 dark:divide-slate-700">
                  <thead class="bg-gray-50 dark:bg-slate-800">
                    <tr>
                      <th
                        class="px-4 py-3 text-left text-sm font-semibold text-slate-700 dark:text-slate-300"
                      >
                        Username
                      </th>
                      <th
                        class="px-4 py-3 text-left text-sm font-semibold text-slate-700 dark:text-slate-300"
                      >
                        Email
                      </th>
                      <th
                        class="px-4 py-3 text-left text-sm font-semibold text-slate-700 dark:text-slate-300"
                      >
                        Role
                      </th>
                      <th
                        class="px-4 py-3 text-left text-sm font-semibold text-slate-700 dark:text-slate-300"
                      >
                        Sessions
                      </th>
                      <th
                        class="px-4 py-3 text-right text-sm font-semibold text-slate-700 dark:text-slate-300"
                      >
                        Actions
                      </th>
                    </tr>
                  </thead>
                  <tbody
                    class="divide-y divide-gray-200 dark:divide-slate-700 bg-white dark:bg-slate-900"
                  >
                    <tr v-for="user in users" :key="user.id">
                      <td class="px-4 py-3 text-sm text-slate-700 dark:text-slate-200">
                        <span class="inline-flex items-center gap-2">
                          <span
                            class="h-6 w-6 shrink-0 overflow-hidden rounded-full bg-blue-400 inline-flex items-center justify-center text-[10px] font-bold text-white"
                          >
                            <img
                              v-if="user.avatar_url"
                              :src="resolveBackendUrl(user.avatar_url, user.updated_at)"
                              alt=""
                              class="h-full w-full object-cover"
                            />
                            <span v-else>{{ useUserInitials(user.username) }}</span>
                          </span>
                          {{ user.username }}
                        </span>
                      </td>
                      <td
                        class="px-4 py-3 text-sm text-slate-500 dark:text-slate-400 wrap-break-word"
                      >
                        {{ user.email || '—' }}
                      </td>
                      <td class="px-4 py-3 text-sm text-slate-700 dark:text-slate-200">
                        {{ user.role }}
                      </td>
                      <td
                        class="px-4 py-3 text-sm text-slate-500 dark:text-slate-400"
                        :title="`Last seen: ${formatDateTime(user.last_seen_at)}`"
                      >
                        {{ user.active_sessions }}
                      </td>
                      <td class="px-4 py-3 text-sm text-right text-slate-700 dark:text-slate-200">
                        <div class="flex flex-wrap justify-end gap-2">
                          <button
                            type="button"
                            class="inline-flex items-center rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700"
                            @click="openAction(user, 'editDetails')"
                          >
                            Edit
                          </button>
                          <button
                            type="button"
                            class="inline-flex items-center rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700"
                            @click="openAction(user, 'changePassword')"
                          >
                            Password
                          </button>
                          <button
                            type="button"
                            class="inline-flex items-center rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700"
                            @click="openAction(user, 'changeRole')"
                          >
                            Role
                          </button>
                          <button
                            type="button"
                            class="inline-flex items-center rounded-xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700"
                            @click="openAction(user, 'signOut')"
                          >
                            Sign out
                          </button>
                          <button
                            type="button"
                            class="inline-flex items-center rounded-xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-3 py-1 text-xs font-medium text-red-700 dark:text-red-400 transition hover:bg-red-100 dark:hover:bg-red-950/60"
                            @click="openAction(user, 'deleteUser')"
                          >
                            Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
          </transition>

          <div
            class="mt-4 flex flex-col gap-3 border-t border-gray-200 dark:border-slate-700 pt-4 sm:flex-row sm:items-center sm:justify-between"
          >
            <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4">
              <p class="text-sm text-slate-600 dark:text-slate-400">
                Showing page {{ currentPage }} of {{ totalPages }} — {{ totalUsers }} user{{
                  totalUsers === 1 ? '' : 's'
                }}
                total.
              </p>
              <div class="flex items-center gap-2">
                <label class="text-sm font-medium text-slate-700 dark:text-slate-300"
                  >Page size</label
                >
                <select
                  v-model.number="pageSize"
                  @change="changePageSize(pageSize)"
                  class="rounded-2xl border border-gray-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500"
                >
                  <option v-for="size in pageSizeOptions" :key="size" :value="size">
                    {{ size }}
                  </option>
                </select>
              </div>
            </div>
            <div class="flex items-center gap-2">
              <button
                type="button"
                class="inline-flex items-center justify-center rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-60"
                :disabled="currentPage <= 1"
                @click="previousPage"
              >
                Previous
              </button>
              <button
                type="button"
                class="inline-flex items-center justify-center rounded-2xl border border-slate-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-3 py-2 text-sm font-medium text-slate-700 dark:text-slate-200 transition hover:bg-slate-50 dark:hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-60"
                :disabled="currentPage >= totalPages"
                @click="nextPage"
              >
                Next
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Per-user action -->
    <Modal
      :model-value="modalOpen"
      :title="actionDetails[currentAction]?.title || 'Manage user'"
      @update:modelValue="
        (value) => {
          modalOpen = value
          if (!value) closeModal()
        }
      "
      @close="closeModal"
    >
      <div v-if="currentUser" class="space-y-4">
        <p class="text-sm text-slate-600 dark:text-slate-400">
          {{ actionDetails[currentAction]?.description }}
        </p>

        <div v-if="currentAction === 'editDetails'" class="space-y-4">
          <TextInput v-model="actionForm.username" label="Username" autocomplete="off" required />
          <TextInput
            v-model="actionForm.email"
            label="Email (empty removes it)"
            type="email"
            autocomplete="off"
          />
        </div>

        <div v-if="currentAction === 'changePassword'" class="space-y-4">
          <div class="flex gap-4 text-sm text-slate-700 dark:text-slate-300">
            <label class="inline-flex items-center gap-2 cursor-pointer">
              <input v-model="actionForm.passwordMode" type="radio" value="set" class="h-4 w-4" />
              Set a password
            </label>
            <label class="inline-flex items-center gap-2 cursor-pointer">
              <input
                v-model="actionForm.passwordMode"
                type="radio"
                value="generate"
                class="h-4 w-4"
              />
              Generate one
            </label>
          </div>
          <template v-if="actionForm.passwordMode === 'set'">
            <PasswordInput
              v-model="actionForm.newPassword"
              label="New password (at least 12 characters)"
              autocomplete="new-password"
              required
            />
            <PasswordInput
              v-model="actionForm.newPasswordConfirm"
              label="Confirm password"
              autocomplete="new-password"
              required
            />
          </template>
        </div>

        <div v-if="currentAction === 'changeRole'" class="space-y-4">
          <label class="block text-sm font-medium text-slate-700 dark:text-slate-300">Role</label>
          <select
            v-model="actionForm.role"
            class="w-full rounded-2xl border border-gray-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-4 py-3 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500"
          >
            <option v-for="role in ROLES" :key="role" :value="role">{{ role }}</option>
          </select>
        </div>

        <div v-if="currentAction !== 'signOut' && !generatedPassword" class="space-y-2">
          <TextInput
            v-model="confirmUsernameInput"
            label="Confirm username"
            autocomplete="off"
            placeholder="Type the user's current username to confirm"
            required
          />
          <p class="text-sm text-slate-500 dark:text-slate-400">
            This action requires typing the exact username
            <strong>{{ currentUser.username }}</strong>.
          </p>
        </div>

        <div
          v-if="generatedPassword"
          class="rounded-2xl border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/40 px-4 py-3 text-sm text-amber-900 dark:text-amber-200 space-y-2"
        >
          <p>New password for <strong>{{ currentUser.username }}</strong> (shown once):</p>
          <div class="flex items-center gap-2">
            <code
              class="flex-1 select-all break-all rounded-lg bg-white dark:bg-slate-900 px-3 py-2 font-mono"
              >{{ generatedPassword }}</code
            >
            <button type="button" class="btn shrink-0" @click="copyGeneratedPassword">
              {{ copied ? 'Copied' : 'Copy' }}
            </button>
          </div>
        </div>

        <div
          v-if="actionError"
          class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
        >
          {{ actionError }}
        </div>
        <div
          v-if="actionSuccess"
          class="rounded-2xl border border-emerald-200 dark:border-emerald-800 bg-emerald-50 dark:bg-emerald-950/40 px-4 py-3 text-sm text-emerald-700 dark:text-emerald-300"
        >
          {{ actionSuccess }}
        </div>

        <div class="flex flex-col gap-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn bg-white dark:bg-slate-800 text-slate-700 dark:text-slate-200 border border-slate-300 dark:border-slate-600 hover:bg-slate-50 dark:hover:bg-slate-700"
            @click="closeModal"
            :disabled="actionSubmitting"
          >
            {{ actionSuccess ? 'Close' : 'Cancel' }}
          </button>
          <button
            v-if="!generatedPassword"
            type="button"
            :class="[
              'btn',
              isDanger
                ? 'bg-red-600 hover:bg-red-700'
                : 'bg-primary text-white hover:bg-primary-dark',
            ]"
            :disabled="actionSubmitting"
            @click="submitAction"
          >
            {{ actionSubmitting ? 'Saving…' : actionLabel }}
          </button>
        </div>
      </div>
    </Modal>

    <!-- Create user -->
    <Modal
      :model-value="createOpen"
      title="Add user"
      @update:modelValue="
        (value) => {
          if (!value) closeCreate()
        }
      "
      @close="closeCreate"
    >
      <div class="space-y-4">
        <template v-if="!createdUser">
          <TextInput v-model="createForm.username" label="Username" autocomplete="off" required />
          <TextInput
            v-model="createForm.email"
            label="Email (optional)"
            type="email"
            autocomplete="off"
          />
          <div>
            <label class="block text-sm font-medium text-slate-700 dark:text-slate-300">Role</label>
            <select
              v-model="createForm.role"
              class="w-full rounded-2xl border border-gray-200 dark:border-slate-600 bg-white dark:bg-slate-800 px-4 py-3 text-sm text-slate-700 dark:text-slate-200 outline-none transition focus:border-slate-400 dark:focus:border-slate-500"
            >
              <option v-for="role in ROLES" :key="role" :value="role">{{ role }}</option>
            </select>
          </div>
          <div class="flex gap-4 text-sm text-slate-700 dark:text-slate-300">
            <label class="inline-flex items-center gap-2 cursor-pointer">
              <input
                v-model="createForm.passwordMode"
                type="radio"
                value="generate"
                class="h-4 w-4"
              />
              Generate a password
            </label>
            <label class="inline-flex items-center gap-2 cursor-pointer">
              <input v-model="createForm.passwordMode" type="radio" value="set" class="h-4 w-4" />
              Set a password
            </label>
          </div>
          <template v-if="createForm.passwordMode === 'set'">
            <PasswordInput
              v-model="createForm.password"
              label="Password (at least 12 characters)"
              autocomplete="new-password"
              required
            />
            <PasswordInput
              v-model="createForm.passwordConfirm"
              label="Confirm password"
              autocomplete="new-password"
              required
            />
          </template>
        </template>

        <div
          v-if="createdUser && generatedPassword"
          class="rounded-2xl border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/40 px-4 py-3 text-sm text-amber-900 dark:text-amber-200 space-y-2"
        >
          <p>
            Account <strong>{{ createdUser.username }}</strong> created. Its password is shown only
            once:
          </p>
          <div class="flex items-center gap-2">
            <code
              class="flex-1 select-all break-all rounded-lg bg-white dark:bg-slate-900 px-3 py-2 font-mono"
              >{{ generatedPassword }}</code
            >
            <button type="button" class="btn shrink-0" @click="copyGeneratedPassword">
              {{ copied ? 'Copied' : 'Copy' }}
            </button>
          </div>
        </div>

        <div
          v-if="createError"
          class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
        >
          {{ createError }}
        </div>

        <div class="flex flex-col gap-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn bg-white dark:bg-slate-800 text-slate-700 dark:text-slate-200 border border-slate-300 dark:border-slate-600 hover:bg-slate-50 dark:hover:bg-slate-700"
            :disabled="createSubmitting"
            @click="closeCreate"
          >
            {{ createdUser ? 'Done' : 'Cancel' }}
          </button>
          <button
            v-if="!createdUser"
            type="button"
            class="btn bg-primary text-white hover:bg-primary-dark"
            :disabled="createSubmitting"
            @click="submitCreate"
          >
            {{ createSubmitting ? 'Creating…' : 'Create user' }}
          </button>
        </div>
      </div>
    </Modal>
  </div>
</template>

<style scoped>
.slide-left-enter-active,
.slide-left-leave-active,
.slide-right-enter-active,
.slide-right-leave-active {
  transition:
    transform 0.25s ease,
    opacity 0.25s ease;
}

.slide-left-enter-from,
.slide-right-leave-to {
  opacity: 0;
  transform: translateX(100%);
}

.slide-left-enter-to,
.slide-right-leave-from {
  opacity: 1;
  transform: translateX(0);
}

.slide-left-leave-from,
.slide-right-enter-to {
  opacity: 1;
  transform: translateX(0);
}

.slide-left-leave-to,
.slide-right-enter-from {
  opacity: 0;
  transform: translateX(-100%);
}
</style>
