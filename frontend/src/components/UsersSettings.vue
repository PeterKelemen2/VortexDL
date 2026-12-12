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
import {
  AlertCircle,
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  KeyRound,
  Loader2,
  Search,
  ShieldCheck,
  UserPlus,
} from 'lucide-vue-next'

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
  passwordMode: 'set', // 'set' | 'generate'
  newPassword: '',
  newPasswordConfirm: '',
  role: '',
})

const actionDetails = {
  editDetails: {
    title: 'Edit user',
    description: 'Change the username of this user.',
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
  actionForm.role = user.role
  actionForm.passwordMode = 'set'
  actionForm.newPassword = ''
  actionForm.newPasswordConfirm = ''
  confirmUsernameInput.value = ''
  generatedPassword.value = ''
  actionError.value = ''
  actionSuccess.value = ''
  pageSuccess.value = ''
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
    if (!username) {
      actionError.value = 'Username cannot be empty.'
      return
    }
    if (username !== user.username) payload.username = username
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
      actionForm.newPassword = ''
      actionForm.newPasswordConfirm = ''
      generatedPassword.value = res?.generated_password ?? ''
      if (generatedPassword.value) {
        // The dialog stays open: the password is shown only once.
        actionSuccess.value = 'Password generated. Copy it now: it is shown only once.'
        confirmUsernameInput.value = ''
        await loadUsers()
        return
      }
      closeModal()
      pageSuccess.value = `Password of ${user.username} updated. They were signed out everywhere.`
      await loadUsers()
      return
    }

    const updated = await api.updateUserByAdmin(user.id, payload)
    // Own account renamed or changed: refresh the signed-in user.
    if (updated.id === auth.user?.id) auth.refreshUser().catch(() => {})
    closeModal()
    pageSuccess.value =
      updated.role !== user.role
        ? `${updated.username} is now ${updated.role === 'admin' ? 'an admin' : 'a user'}. They were signed out everywhere.`
        : `${user.username} was renamed to ${updated.username}.`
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
  role: 'user',
  passwordMode: 'generate', // 'set' | 'generate'
  password: '',
  passwordConfirm: '',
})

function openCreate() {
  createForm.username = ''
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
  <div class="contents">
    <section class="pane p-5 sm:p-6" aria-labelledby="users-heading">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
        <div class="min-w-0">
          <h2 id="users-heading" class="text-base font-bold text-ink">User management</h2>
          <p class="mt-1 text-sm text-muted">
            Add accounts, change roles, update usernames or passwords, and delete users.
          </p>
        </div>
        <div v-if="auth.isAdmin" class="flex flex-wrap items-end gap-2 sm:shrink-0">
          <div class="relative min-w-0 flex-1 sm:w-56 sm:flex-none">
            <label for="users-search" class="sr-only">Search usernames</label>
            <Search
              class="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-faint"
              aria-hidden="true"
            />
            <input
              id="users-search"
              v-model="search"
              type="search"
              placeholder="Search usernames…"
              class="pl-9!"
            />
          </div>
          <button type="button" class="btn btn-primary shrink-0" @click="openCreate">
            <UserPlus class="h-4 w-4" aria-hidden="true" />
            Add user
          </button>
        </div>
      </div>

      <p
        v-if="pageError"
        class="mt-4 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ruby-text"
        role="alert"
      >
        <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ pageError }}
      </p>
      <p
        v-if="pageSuccess"
        class="mt-4 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ok-text"
        role="status"
      >
        <CheckCircle2 class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ pageSuccess }}
      </p>

      <p
        v-if="!auth.isAdmin"
        class="mt-4 flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-amber-text"
      >
        <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        You do not have permission to manage users.
      </p>
    </section>

    <template v-if="auth.isAdmin">
      <section class="pane min-w-0 overflow-hidden" aria-label="Users">
        <p
          v-if="loadingUsers && users.length === 0"
          class="flex items-center justify-center gap-2 px-5 py-10 text-sm text-muted"
          role="status"
        >
          <Loader2 class="spin h-4 w-4" aria-hidden="true" />
          Loading users…
        </p>

        <div v-else-if="users.length === 0" class="px-5 py-10 text-center">
          <p class="text-base font-bold text-ink">No users found.</p>
          <p v-if="search.trim()" class="mt-1 text-sm text-muted">
            No username matches “{{ search.trim() }}”. Try another search.
          </p>
        </div>

        <transition v-else :name="transitionName" mode="out-in">
          <div :key="pageKey">
            <!-- Phones: one row per user, actions below -->
            <ul class="divide-y divide-line sm:hidden">
              <li v-for="user in users" :key="user.id" class="px-4 py-4">
                <div class="flex items-center gap-3">
                  <span
                    class="flex h-9 w-9 shrink-0 items-center justify-center overflow-hidden rounded-full bg-cobalt text-xs font-bold text-white"
                    aria-hidden="true"
                  >
                    <img
                      v-if="user.avatar_url"
                      :src="resolveBackendUrl(user.avatar_url, user.updated_at)"
                      alt=""
                      class="h-full w-full object-cover"
                    />
                    <span v-else>{{ useUserInitials(user.username) }}</span>
                  </span>
                  <div class="min-w-0 flex-1">
                    <p class="truncate text-[0.9375rem] font-bold text-ink">{{ user.username }}</p>
                    <p class="text-[0.8125rem] text-muted">
                      <span class="num">{{ user.active_sessions }}</span> active session{{
                        user.active_sessions === 1 ? '' : 's'
                      }}
                      · last seen <span class="num">{{ formatDateTime(user.last_seen_at) }}</span>
                    </p>
                  </div>
                  <span
                    class="inline-flex shrink-0 items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold capitalize"
                    :class="user.role === 'admin' ? 'text-cobalt-text' : 'text-muted'"
                  >
                    <ShieldCheck
                      v-if="user.role === 'admin'"
                      class="h-3.5 w-3.5"
                      aria-hidden="true"
                    />
                    {{ user.role }}
                  </span>
                </div>
                <div class="mt-3 grid grid-cols-2 gap-2">
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    :aria-label="`Edit ${user.username}`"
                    @click="openAction(user, 'editDetails')"
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    :aria-label="`Change password of ${user.username}`"
                    @click="openAction(user, 'changePassword')"
                  >
                    Change password
                  </button>
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    :aria-label="`Change role of ${user.username}`"
                    @click="openAction(user, 'changeRole')"
                  >
                    Change role
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger-quiet btn-sm"
                    :aria-label="`Sign out ${user.username} everywhere`"
                    @click="openAction(user, 'signOut')"
                  >
                    Sign out
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger-quiet btn-sm col-span-2"
                    :aria-label="`Delete ${user.username}`"
                    @click="openAction(user, 'deleteUser')"
                  >
                    Delete
                  </button>
                </div>
              </li>
            </ul>

            <!-- Wider screens: a table -->
            <div class="hidden overflow-x-auto sm:block">
              <table class="min-w-full">
                <thead>
                  <tr class="border-b border-line">
                    <th scope="col" class="px-4 py-3 text-left text-xs font-bold text-muted">
                      Username
                    </th>
                    <th scope="col" class="px-4 py-3 text-left text-xs font-bold text-muted">
                      Role
                    </th>
                    <th scope="col" class="px-4 py-3 text-left text-xs font-bold text-muted">
                      Sessions
                    </th>
                    <th scope="col" class="px-4 py-3 text-right text-xs font-bold text-muted">
                      Actions
                    </th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-line">
                  <tr v-for="user in users" :key="user.id" class="hover:bg-sunken">
                    <td class="px-4 py-3 text-sm text-ink">
                      <span class="inline-flex items-center gap-2 font-semibold">
                        <span
                          class="inline-flex h-7 w-7 shrink-0 items-center justify-center overflow-hidden rounded-full bg-cobalt text-[10px] font-bold text-white"
                          aria-hidden="true"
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
                    <td class="px-4 py-3 text-sm">
                      <span
                        class="inline-flex items-center gap-1 rounded bg-sunken px-1.5 py-0.5 text-xs font-bold capitalize"
                        :class="user.role === 'admin' ? 'text-cobalt-text' : 'text-muted'"
                      >
                        <ShieldCheck
                          v-if="user.role === 'admin'"
                          class="h-3.5 w-3.5"
                          aria-hidden="true"
                        />
                        {{ user.role }}
                      </span>
                    </td>
                    <td
                      class="num px-4 py-3 text-sm text-muted"
                      :title="`Last seen: ${formatDateTime(user.last_seen_at)}`"
                    >
                      {{ user.active_sessions }}
                    </td>
                    <td class="px-4 py-3 text-right text-sm">
                      <div class="flex flex-wrap justify-end gap-1.5">
                        <button
                          type="button"
                          class="btn btn-secondary btn-sm"
                          :aria-label="`Edit ${user.username}`"
                          @click="openAction(user, 'editDetails')"
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          class="btn btn-secondary btn-sm"
                          :aria-label="`Password of ${user.username}`"
                          @click="openAction(user, 'changePassword')"
                        >
                          Password
                        </button>
                        <button
                          type="button"
                          class="btn btn-secondary btn-sm"
                          :aria-label="`Role of ${user.username}`"
                          @click="openAction(user, 'changeRole')"
                        >
                          Role
                        </button>
                        <button
                          type="button"
                          class="btn btn-danger-quiet btn-sm"
                          :aria-label="`Sign out ${user.username} everywhere`"
                          @click="openAction(user, 'signOut')"
                        >
                          Sign out
                        </button>
                        <button
                          type="button"
                          class="btn btn-danger-quiet btn-sm"
                          :aria-label="`Delete ${user.username}`"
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
      </section>

      <nav
        class="pane flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
        aria-label="User pages"
      >
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
          <p class="num text-[0.8125rem] text-muted">
            Page {{ currentPage }} of {{ totalPages }} · {{ totalUsers }} user{{
              totalUsers === 1 ? '' : 's'
            }}
            in total
          </p>
          <div class="flex items-center gap-2">
            <label for="users-page-size" class="mb-0 font-normal text-muted">Users per page</label>
            <select
              id="users-page-size"
              v-model.number="pageSize"
              class="num w-auto"
              @change="changePageSize(pageSize)"
            >
              <option v-for="size in pageSizeOptions" :key="size" :value="size">
                {{ size }}
              </option>
            </select>
          </div>
        </div>
        <div class="flex items-center justify-between gap-2 sm:justify-end">
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            :disabled="currentPage <= 1"
            @click="previousPage"
          >
            <ChevronLeft class="h-4 w-4" aria-hidden="true" />
            Previous
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            :disabled="currentPage >= totalPages"
            @click="nextPage"
          >
            Next
            <ChevronRight class="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      </nav>
    </template>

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
        <p class="text-[0.9375rem] text-ink">
          {{ actionDetails[currentAction]?.description }}
        </p>

        <div v-if="currentAction === 'editDetails'">
          <TextInput v-model="actionForm.username" label="Username" autocomplete="off" required />
        </div>

        <div v-if="currentAction === 'changePassword'" class="space-y-4">
          <fieldset>
            <legend class="mb-1.5 text-[0.8125rem] font-semibold text-ink">New password</legend>
            <div class="seg seg-quiet">
              <label>
                <input v-model="actionForm.passwordMode" type="radio" value="set" />
                Set a password
              </label>
              <label>
                <input v-model="actionForm.passwordMode" type="radio" value="generate" />
                Generate one
              </label>
            </div>
          </fieldset>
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

        <div v-if="currentAction === 'changeRole'">
          <label for="user-action-role">Role</label>
          <select id="user-action-role" v-model="actionForm.role" class="capitalize">
            <option v-for="role in ROLES" :key="role" :value="role">{{ role }}</option>
          </select>
        </div>

        <div v-if="currentAction !== 'signOut' && !generatedPassword">
          <TextInput
            id="user-action-confirm"
            v-model="confirmUsernameInput"
            label="Confirm username"
            autocomplete="off"
            placeholder="Type the user's current username to confirm"
            aria-describedby="user-action-confirm-hint"
            required
          />
          <p id="user-action-confirm-hint" class="mt-1 text-[0.8125rem] text-muted">
            This action requires typing the exact username
            <strong class="font-bold text-ink">{{ currentUser.username }}</strong>.
          </p>
        </div>

        <div v-if="generatedPassword" class="space-y-2 rounded-md bg-sunken p-3 text-sm text-ink">
          <p class="flex items-start gap-2">
            <KeyRound class="mt-0.5 h-4 w-4 shrink-0 text-amber-text" aria-hidden="true" />
            <span>
              New password for <strong class="font-bold">{{ currentUser.username }}</strong>
              (shown once):
            </span>
          </p>
          <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
            <code
              class="min-w-0 flex-1 rounded-md bg-field px-3 py-2 font-mono break-all select-all"
              >{{ generatedPassword }}</code
            >
            <button
              type="button"
              class="btn btn-secondary btn-sm shrink-0"
              @click="copyGeneratedPassword"
            >
              <component :is="copied ? Check : Copy" class="h-4 w-4" aria-hidden="true" />
              <span aria-live="polite">{{ copied ? 'Copied' : 'Copy' }}</span>
            </button>
          </div>
        </div>

        <p
          v-if="actionError"
          class="flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ actionError }}
        </p>
        <p
          v-if="actionSuccess"
          class="flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ok-text"
          role="status"
        >
          <CheckCircle2 class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ actionSuccess }}
        </p>

        <div class="flex flex-col-reverse gap-2 pt-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn btn-secondary"
            :disabled="actionSubmitting"
            @click="closeModal"
          >
            {{ actionSuccess ? 'Close' : 'Cancel' }}
          </button>
          <button
            v-if="!generatedPassword"
            type="button"
            class="btn"
            :class="isDanger ? 'btn-danger' : 'btn-primary'"
            :disabled="actionSubmitting"
            @click="submitAction"
          >
            <Loader2 v-if="actionSubmitting" class="spin h-4 w-4" aria-hidden="true" />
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
          <div>
            <label for="user-create-role">Role</label>
            <select id="user-create-role" v-model="createForm.role" class="capitalize">
              <option v-for="role in ROLES" :key="role" :value="role">{{ role }}</option>
            </select>
          </div>
          <fieldset>
            <legend class="mb-1.5 text-[0.8125rem] font-semibold text-ink">Password</legend>
            <div class="seg seg-quiet">
              <label>
                <input v-model="createForm.passwordMode" type="radio" value="generate" />
                Generate a password
              </label>
              <label>
                <input v-model="createForm.passwordMode" type="radio" value="set" />
                Set a password
              </label>
            </div>
          </fieldset>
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
          class="space-y-2 rounded-md bg-sunken p-3 text-sm text-ink"
        >
          <p class="flex items-start gap-2">
            <KeyRound class="mt-0.5 h-4 w-4 shrink-0 text-amber-text" aria-hidden="true" />
            <span>
              Account <strong class="font-bold">{{ createdUser.username }}</strong> created. Its
              password is shown only once:
            </span>
          </p>
          <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
            <code
              class="min-w-0 flex-1 rounded-md bg-field px-3 py-2 font-mono break-all select-all"
              >{{ generatedPassword }}</code
            >
            <button
              type="button"
              class="btn btn-secondary btn-sm shrink-0"
              @click="copyGeneratedPassword"
            >
              <component :is="copied ? Check : Copy" class="h-4 w-4" aria-hidden="true" />
              <span aria-live="polite">{{ copied ? 'Copied' : 'Copy' }}</span>
            </button>
          </div>
        </div>

        <p
          v-if="createError"
          class="flex items-start gap-2 rounded-md bg-sunken px-3 py-2 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ createError }}
        </p>

        <div class="flex flex-col-reverse gap-2 pt-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn btn-secondary"
            :disabled="createSubmitting"
            @click="closeCreate"
          >
            {{ createdUser ? 'Done' : 'Cancel' }}
          </button>
          <button
            v-if="!createdUser"
            type="button"
            class="btn btn-primary"
            :disabled="createSubmitting"
            @click="submitCreate"
          >
            <Loader2 v-if="createSubmitting" class="spin h-4 w-4" aria-hidden="true" />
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
