<script setup>
import { computed, ref, reactive, watch, onMounted, onBeforeUnmount } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/utils/api'
import { profileImageUrl } from '@/utils/url'
import Modal from '@/components/Modal.vue'
import PasswordInput from '@/components/PasswordInput.vue'
import PasswordStrengthMeter from '@/components/PasswordStrengthMeter.vue'
import TextInput from '@/components/TextInput.vue'
import ProfileImageCropper from '@/components/ProfileImageCropper.vue'
import { usePasswordStrength } from '@/composables/usePasswordStrength'
import { useUserInitials } from '@/composables/useUserInitials'
import { Pencil } from 'lucide-vue-next'

const auth = useAuthStore()

const profileForm = reactive({
  username: auth.user?.username ?? '',
  email: auth.user?.email ?? '',
  currentPassword: '',
})
const passwordForm = reactive({
  currentPassword: '',
  newPassword: '',
  newPasswordConfirm: '',
})

const passwordFocused = ref(false)
const confirmFocused = ref(false)
const confirmTouched = ref(false)
const showUnsavedModal = ref(false)
const pendingRouteLeave = ref(null)
const originalUsername = ref(auth.user?.username ?? '')
const originalEmail = ref(auth.user?.email ?? '')
const { isPasswordValid } = usePasswordStrength(computed(() => passwordForm.newPassword))
const hasProfileChanges = computed(
  () =>
    profileForm.username.trim() !== (originalUsername.value ?? '') ||
    profileForm.email.trim() !== (originalEmail.value ?? ''),
)
const hasPasswordChanges = computed(
  () =>
    Boolean(passwordForm.currentPassword) ||
    Boolean(passwordForm.newPassword) ||
    Boolean(passwordForm.newPasswordConfirm),
)
const hasUnsavedChanges = computed(() => hasProfileChanges.value || hasPasswordChanges.value)
const showConfirmMismatch = computed(
  () =>
    isPasswordValid.value &&
    (confirmFocused.value || confirmTouched.value) &&
    passwordForm.newPasswordConfirm &&
    passwordForm.newPassword !== passwordForm.newPasswordConfirm,
)

// Me.profile_image is the active ProfileImage (or null).
const activeProfileImage = computed(() => auth.user?.profile_image ?? null)

function backgroundStyle(url) {
  if (!url) return null
  return {
    backgroundImage: `url('${url}')`,
    backgroundSize: 'cover',
    backgroundPosition: 'center',
    backgroundRepeat: 'no-repeat',
    width: '100%',
    height: '100%',
  }
}

const profileImageStyle = computed(() =>
  backgroundStyle(profileImageUrl(activeProfileImage.value, 'thumbnail')),
)

const profileError = ref('')
const profileSuccess = ref('')
const passwordError = ref('')
const passwordSuccess = ref('')
const profileSubmitting = ref(false)
const passwordSubmitting = ref(false)
const uploadError = ref('')
const uploadInProgress = ref(false)
const showCropModal = ref(false)
// { mode: 'upload' | 'edit', image: ProfileImage }
const currentCropSession = ref(null)
const recentProfileImages = ref([])
const showActivateModal = ref(false)
const selectedImageToActivate = ref(null)
const activationError = ref('')
const activationInProgress = ref(false)

// Thumbnail for the "recent photos" strip; an uncropped image only has its master.
function recentImageStyle(image) {
  return backgroundStyle(profileImageUrl(image, 'thumbnail') || profileImageUrl(image, 'master'))
}

const selectedImagePreviewStyle = computed(() => {
  const image = selectedImageToActivate.value
  if (!image) return null
  return backgroundStyle(profileImageUrl(image, 'preview') || profileImageUrl(image, 'master'))
})

function errorText(error) {
  if (error?.fields) return Object.values(error.fields).join(' ') || error.message
  return error?.message || 'Something went wrong.'
}

async function loadRecentProfileImages() {
  if (!auth.user) {
    recentProfileImages.value = []
    return
  }

  try {
    recentProfileImages.value = await api.listProfileImages()
  } catch {
    recentProfileImages.value = []
  }
}

// Put the new active image (or null) on the signed-in user.
function setActiveImage(image) {
  if (auth.user) auth.user.profile_image = image
}

function resetProfileFeedback() {
  profileError.value = ''
  profileSuccess.value = ''
}

function resetPasswordFeedback() {
  passwordError.value = ''
  passwordSuccess.value = ''
}

function resetUploadFeedback() {
  uploadError.value = ''
}

// Upload first: the server applies EXIF orientation and stores a normalised
// master. The cropper then works on that master, so the crop coordinates are
// in master pixels, as PUT /auth/me/avatars/{id}/crop expects.
async function onProfileImageSelected(event) {
  resetUploadFeedback()
  const file = event.target.files?.[0]
  event.target.value = ''
  if (!file) {
    return
  }

  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) {
    uploadError.value = 'Please select a JPEG, PNG or WebP image.'
    return
  }

  uploadInProgress.value = true
  try {
    const uploaded = await api.uploadProfileImage(file)
    currentCropSession.value = { mode: 'upload', image: uploaded }
    showCropModal.value = true
  } catch (error) {
    uploadError.value = errorText(error)
  } finally {
    uploadInProgress.value = false
  }
}

async function handleCropSave(cropData) {
  const session = currentCropSession.value
  if (!session?.image) {
    uploadError.value = 'Unable to crop image: missing image.'
    return
  }

  uploadInProgress.value = true
  try {
    const updatedImage = await api.cropProfileImage(session.image.id, cropData)
    setActiveImage(updatedImage)
    await loadRecentProfileImages()
    showCropModal.value = false
    currentCropSession.value = null
  } catch (error) {
    uploadError.value = errorText(error)
  } finally {
    uploadInProgress.value = false
  }
}

function handleCropCancel() {
  const session = currentCropSession.value
  showCropModal.value = false
  currentCropSession.value = null
  // A new upload that was never cropped can't be used; don't keep it around.
  if (session?.mode === 'upload' && session.image && !session.image.crop) {
    api
      .deleteProfileImage(session.image.id)
      .catch(() => {})
      .finally(loadRecentProfileImages)
  }
}

function openCropper(image) {
  currentCropSession.value = { mode: 'edit', image }
  showCropModal.value = true
}

function editCurrentCrop() {
  if (activeProfileImage.value) openCropper(activeProfileImage.value)
}

function selectImageToActivate(image) {
  // An image that was uploaded but never cropped has to be cropped first.
  if (!image.crop) {
    openCropper(image)
    return
  }
  selectedImageToActivate.value = image
  activationError.value = ''
  showActivateModal.value = true
}

function cancelActivate() {
  showActivateModal.value = false
  selectedImageToActivate.value = null
  activationError.value = ''
}

async function confirmActivateImage() {
  if (!selectedImageToActivate.value) return

  activationInProgress.value = true
  activationError.value = ''

  try {
    const updatedImage = await api.activateProfileImage(selectedImageToActivate.value.id)
    setActiveImage(updatedImage)
    await loadRecentProfileImages()
    cancelActivate()
  } catch (error) {
    activationError.value = errorText(error)
  } finally {
    activationInProgress.value = false
  }
}

async function deleteSelectedImage() {
  const image = selectedImageToActivate.value
  if (!image) return

  activationInProgress.value = true
  activationError.value = ''
  try {
    await api.deleteProfileImage(image.id)
    if (image.is_active || activeProfileImage.value?.id === image.id) setActiveImage(null)
    await loadRecentProfileImages()
    cancelActivate()
  } catch (error) {
    activationError.value = errorText(error)
  } finally {
    activationInProgress.value = false
  }
}

function setShowActivateModal(value) {
  showActivateModal.value = value
  if (!value) {
    cancelActivate()
  }
}

function setShowCropModal(value) {
  showCropModal.value = value
  if (!value) handleCropCancel()
}

function setShowUnsavedModal(value) {
  showUnsavedModal.value = value
  if (!value) cancelNavigation()
}

watch(
  () => [auth.user?.username, auth.user?.email],
  ([username, email]) => {
    if (username) {
      originalUsername.value = username
      profileForm.username = username
    }
    originalEmail.value = email ?? ''
    profileForm.email = email ?? ''
  },
)

watch(
  () => auth.user?.id,
  () => {
    loadRecentProfileImages()
  },
  { immediate: true },
)

function confirmNavigation() {
  if (pendingRouteLeave.value) {
    pendingRouteLeave.value(true)
  }
  pendingRouteLeave.value = null
  showUnsavedModal.value = false
}

function cancelNavigation() {
  if (pendingRouteLeave.value) {
    pendingRouteLeave.value(false)
  }
  pendingRouteLeave.value = null
  showUnsavedModal.value = false
}

function handleBeforeUnload(event) {
  if (hasUnsavedChanges.value) {
    event.preventDefault()
    event.returnValue = ''
  }
}

onMounted(() => {
  window.addEventListener('beforeunload', handleBeforeUnload)
})

onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', handleBeforeUnload)
})

onBeforeRouteLeave(() => {
  // Leaving because the session ended: don't hold the user on this page.
  if (!hasUnsavedChanges.value || !auth.isAuthenticated) {
    return true
  }

  showUnsavedModal.value = true
  return new Promise((resolve) => {
    pendingRouteLeave.value = resolve
  })
})

async function updateProfile() {
  resetProfileFeedback()
  if (!auth.user) {
    profileError.value = 'Unable to update profile: not authenticated.'
    return
  }

  const trimmedUsername = profileForm.username.trim()
  const trimmedEmail = profileForm.email.trim()
  const payload = { current_password: profileForm.currentPassword }
  if (trimmedUsername !== auth.user.username) payload.username = trimmedUsername
  // An empty email field removes the address.
  if (trimmedEmail !== (auth.user.email ?? '')) payload.email = trimmedEmail || null

  if (Object.keys(payload).length === 1) {
    profileError.value = 'No changes were made.'
    return
  }
  if (!profileForm.currentPassword) {
    profileError.value = 'Enter your current password to save changes.'
    return
  }

  profileSubmitting.value = true
  try {
    const updatedUser = await api.updateCurrentUser(payload)
    auth.user = updatedUser
    originalUsername.value = updatedUser.username
    originalEmail.value = updatedUser.email ?? ''
    profileSuccess.value =
      'email' in payload && updatedUser.email && !updatedUser.email_verified
        ? 'Profile updated. Check your inbox to verify the new email address.'
        : 'Profile updated successfully.'
    profileForm.currentPassword = ''
  } catch (e) {
    profileError.value =
      e.code === 'wrong_password' ? 'Your current password is incorrect.' : errorText(e)
  } finally {
    profileSubmitting.value = false
  }
}

async function updatePassword() {
  resetPasswordFeedback()
  if (!passwordForm.newPassword) {
    passwordError.value = 'Enter a new password.'
    return
  }
  if (passwordForm.newPassword !== passwordForm.newPasswordConfirm) {
    passwordError.value = 'Passwords do not match.'
    return
  }

  passwordSubmitting.value = true
  try {
    await api.changePassword(passwordForm.currentPassword, passwordForm.newPassword)
    passwordSuccess.value =
      'Password updated successfully. Your other sessions were signed out.'
    passwordForm.currentPassword = ''
    passwordForm.newPassword = ''
    passwordForm.newPasswordConfirm = ''
  } catch (e) {
    passwordError.value =
      e.code === 'wrong_password' ? 'Your current password is incorrect.' : errorText(e)
  } finally {
    passwordSubmitting.value = false
  }
}
</script>

<template>
  <div>
    <div
      class="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden divide-y divide-slate-200 dark:divide-slate-800"
    >
      <div class="px-5 py-6 sm:px-8">
        <p
          class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500 mb-3"
        >
          Profile photo
        </p>
        <p class="text-sm text-slate-500 dark:text-slate-400 mb-5">
          Upload a profile image and crop it to choose what appears in your avatar.
        </p>
        <div class="grid gap-5 sm:grid-cols-[auto_1fr] sm:items-center">
          <div class="flex items-center justify-center">
            <div
              class="relative group h-24 w-24 overflow-hidden rounded-full border border-slate-200 bg-slate-100"
            >
              <div
                v-if="activeProfileImage && profileImageStyle"
                :style="profileImageStyle"
                aria-label="Current profile image"
              />
              <div
                v-else
                class="flex h-full w-full items-center justify-center bg-blue-400 text-white text-3xl font-semibold"
              >
                {{ useUserInitials(auth.user.username) }}
              </div>

              <button
                v-if="activeProfileImage"
                type="button"
                @click="editCurrentCrop"
                class="absolute inset-0 flex items-center justify-center bg-slate-950/0 opacity-0 transition duration-200 hover:bg-slate-950/30 group-hover:opacity-100 group/edit"
                aria-label="Edit crop"
              >
                <Pencil
                  class="h-6 w-6 m-3 text-white transition-transform group-hover/edit:scale-110"
                />
              </button>
            </div>
          </div>

          <div class="space-y-4">
            <div class="flex flex-wrap gap-3">
              <label class="btn cursor-pointer">
                Choose photo
                <input
                  type="file"
                  accept="image/jpeg,image/png,image/webp"
                  class="hidden"
                  @change="onProfileImageSelected"
                />
              </label>
              <span
                v-if="uploadInProgress"
                class="inline-flex items-center rounded-2xl bg-slate-100 dark:bg-slate-800 px-4 py-3 text-sm text-slate-700 dark:text-slate-300"
              >
                {{ showCropModal ? 'Saving…' : 'Uploading…' }}
              </span>
            </div>
            <p class="text-sm text-slate-600 dark:text-slate-400">
              JPEG, PNG or WebP. After the upload you choose the square area for your avatar.
            </p>
            <p
              v-if="uploadError"
              class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
            >
              {{ uploadError }}
            </p>
          </div>
        </div>

        <div v-if="recentProfileImages.some((image) => !image.is_active)" class="mt-6">
          <p
            class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500 mb-3"
          >
            Recent photos
          </p>
          <div class="flex gap-3 pb-1">
            <button
              v-for="image in recentProfileImages.slice(0, 5)"
              :key="image.id"
              type="button"
              class="shrink-0 rounded-full border p-1 transition hover:border-slate-400 dark:hover:border-slate-500"
              :class="
                image.is_active
                  ? 'border-primary ring-2 ring-primary/20'
                  : 'border-slate-200 dark:border-slate-600'
              "
              @click="selectImageToActivate(image)"
            >
              <div class="relative h-16 w-16 overflow-hidden rounded-full bg-slate-100">
                <div :style="recentImageStyle(image)" class="h-full w-full" />
              </div>
            </button>
          </div>
          <p class="text-xs text-slate-500 mt-2">
            Click a previous image to restore or delete it. An image without a crop opens the
            cropper.
          </p>
        </div>
      </div>

      <div class="px-5 py-6 sm:px-8">
        <div class="grid gap-x-8 gap-y-6 lg:grid-cols-[14rem_1fr]">
          <div>
            <p
              class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500 mb-2"
            >
              Username &amp; email
            </p>
            <p class="text-sm text-slate-500 dark:text-slate-400 leading-relaxed">
              Update your account name or email address. Your current username is
              <strong class="text-slate-700 dark:text-slate-200">{{ auth.user?.username }}</strong
              >. Leave the email empty to remove it.
            </p>
          </div>
          <div class="space-y-4">
            <TextInput
              v-model="profileForm.username"
              label="Username"
              autocomplete="username"
              required
            />
            <TextInput
              v-model="profileForm.email"
              label="Email (optional)"
              type="email"
              autocomplete="email"
            />
            <p
              v-if="auth.user?.email && !auth.user?.email_verified"
              class="text-xs text-amber-600 dark:text-amber-400 -mt-2"
            >
              This email address isn't verified yet.
            </p>
            <PasswordInput
              v-model="profileForm.currentPassword"
              label="Current password"
              autocomplete="current-password"
              required
            />

            <div class="flex justify-end pt-1">
              <button
                type="button"
                class="btn"
                :disabled="profileSubmitting"
                @click="updateProfile"
              >
                {{ profileSubmitting ? 'Saving…' : 'Save changes' }}
              </button>
            </div>
            <div
              v-if="profileError"
              class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
            >
              {{ profileError }}
            </div>
            <div
              v-if="profileSuccess"
              class="rounded-2xl border border-emerald-200 dark:border-emerald-800 bg-emerald-50 dark:bg-emerald-950/40 px-4 py-3 text-sm text-emerald-700 dark:text-emerald-300"
            >
              {{ profileSuccess }}
            </div>
          </div>
        </div>
      </div>

      <div class="px-5 py-6 sm:px-8">
        <div class="grid gap-x-8 gap-y-6 lg:grid-cols-[14rem_1fr]">
          <div>
            <p
              class="text-xs font-semibold uppercase tracking-widest text-slate-400 dark:text-slate-500 mb-2"
            >
              Password
            </p>
            <p class="text-sm text-slate-500 dark:text-slate-400 leading-relaxed">
              Choose a strong, unique password. Changes require your current password.
            </p>
          </div>
          <div class="space-y-4">
            <PasswordInput
              v-model="passwordForm.currentPassword"
              label="Current password"
              autocomplete="password-current-password"
              required
            />
            <PasswordInput
              v-model="passwordForm.newPassword"
              label="New password"
              autocomplete="password-new-password"
              required
              @focus="passwordFocused = true"
              @blur="passwordFocused = false"
            />
            <div
              class="overflow-hidden transition-all duration-300 ease-out bg-slate-100 dark:bg-slate-800 rounded-lg mt-2"
              :class="passwordFocused ? 'max-h-120' : 'max-h-0'"
            >
              <PasswordStrengthMeter
                :password="passwordForm.newPassword"
                help-text="Choose a strong new password that meets the policy."
                class="px-3 py-3"
              />
            </div>
            <PasswordInput
              v-model="passwordForm.newPasswordConfirm"
              label="Confirm new password"
              autocomplete="password-confirm-new"
              required
              @focus="confirmFocused = true"
              @blur="confirmTouched = true"
            />
            <div v-if="showConfirmMismatch" class="text-sm font-semibold text-red-600 mt-2">
              Passwords do not match.
            </div>

            <div class="flex justify-end pt-1">
              <button
                type="button"
                class="btn"
                :disabled="passwordSubmitting"
                @click="updatePassword"
              >
                {{ passwordSubmitting ? 'Updating…' : 'Update password' }}
              </button>
            </div>
            <div
              v-if="passwordError"
              class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
            >
              {{ passwordError }}
            </div>
            <div
              v-if="passwordSuccess"
              class="rounded-2xl border border-emerald-200 dark:border-emerald-800 bg-emerald-50 dark:bg-emerald-950/40 px-4 py-3 text-sm text-emerald-700 dark:text-emerald-300"
            >
              {{ passwordSuccess }}
            </div>
          </div>
        </div>
      </div>
    </div>

    <Modal
      :model-value="showCropModal"
      title="Crop profile photo"
      @update:modelValue="setShowCropModal"
      @close="handleCropCancel"
    >
      <template #default>
        <ProfileImageCropper
          v-if="currentCropSession"
          :image-url="profileImageUrl(currentCropSession.image, 'master')"
          :initial-crop="currentCropSession.image.crop"
          @save="handleCropSave"
          @cancel="handleCropCancel"
        />
        <p
          v-if="uploadError && showCropModal"
          class="mt-3 rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
        >
          {{ uploadError }}
        </p>
      </template>
    </Modal>

    <Modal
      :model-value="showActivateModal"
      title="Restore previous photo"
      @update:modelValue="setShowActivateModal"
      @close="cancelActivate"
    >
      <div class="space-y-4">
        <p class="text-sm text-slate-600">
          Review the selected previous image before restoring it as your current profile photo.
        </p>
        <div
          class="mx-auto h-72 w-72 overflow-hidden rounded-full border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800"
        >
          <div
            v-if="selectedImagePreviewStyle"
            :style="selectedImagePreviewStyle"
            class="h-full w-full"
          />
          <div
            v-else
            class="flex h-full w-full items-center justify-center text-slate-500 dark:text-slate-400"
          >
            No image selected.
          </div>
        </div>
        <p
          v-if="activationError"
          class="rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm text-red-700 dark:text-red-300"
        >
          {{ activationError }}
        </p>
        <div class="flex flex-col gap-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="inline-flex justify-center rounded-2xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-950/40 px-4 py-3 text-sm font-semibold text-red-700 dark:text-red-400 transition hover:bg-red-100 dark:hover:bg-red-950/60 disabled:cursor-not-allowed disabled:opacity-60 sm:mr-auto"
            :disabled="activationInProgress"
            @click="deleteSelectedImage"
          >
            Delete photo
          </button>
          <button
            type="button"
            class="inline-flex justify-center rounded-2xl bg-slate-100 dark:bg-slate-800 px-4 py-3 text-sm font-semibold text-slate-900 dark:text-slate-200 transition hover:bg-slate-200 dark:hover:bg-slate-700"
            @click="cancelActivate"
          >
            Cancel
          </button>
          <button
            type="button"
            class="inline-flex justify-center rounded-2xl bg-primary px-4 py-3 text-sm font-semibold text-white transition hover:bg-primary-dark disabled:cursor-not-allowed disabled:opacity-60"
            :disabled="activationInProgress || selectedImageToActivate?.is_active"
            @click="confirmActivateImage"
          >
            {{ activationInProgress ? 'Restoring…' : 'Use this photo' }}
          </button>
        </div>
      </div>
    </Modal>

    <Modal
      :model-value="showUnsavedModal"
      title="Unsaved changes"
      @update:modelValue="setShowUnsavedModal"
      @close="cancelNavigation"
    >
      <div class="space-y-4">
        <p class="text-sm text-slate-700 dark:text-slate-300">
          You have unsaved changes. Are you sure you want to leave and discard them?
        </p>
        <div class="flex flex-col gap-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="btn bg-white dark:bg-slate-800 text-slate-700 dark:text-slate-200 border border-slate-300 dark:border-slate-600 hover:bg-slate-100 dark:hover:bg-slate-700"
            @click="cancelNavigation"
          >
            Stay
          </button>
          <button
            type="button"
            class="btn bg-primary text-white hover:bg-primary-dark"
            @click="confirmNavigation"
          >
            Leave anyway
          </button>
        </div>
      </div>
    </Modal>
  </div>
</template>
