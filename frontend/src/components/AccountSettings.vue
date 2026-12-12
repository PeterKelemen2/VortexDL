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
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Crop,
  ImagePlus,
  Loader2,
  Pencil,
  Trash2,
} from 'lucide-vue-next'

const auth = useAuthStore()

const profileForm = reactive({
  username: auth.user?.username ?? '',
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
const { isPasswordValid } = usePasswordStrength(computed(() => passwordForm.newPassword))
const hasProfileChanges = computed(
  () => profileForm.username.trim() !== (originalUsername.value ?? ''),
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
  () => auth.user?.username,
  (username) => {
    if (username) {
      originalUsername.value = username
      profileForm.username = username
    }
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
  const payload = { current_password: profileForm.currentPassword }
  if (trimmedUsername !== auth.user.username) payload.username = trimmedUsername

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
    profileSuccess.value = 'Profile updated successfully.'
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
    passwordSuccess.value = 'Password updated successfully. Your other sessions were signed out.'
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
  <div class="contents">
    <!-- Profile photo -->
    <section class="pane p-5 sm:p-6" aria-labelledby="account-photo-heading">
      <h2 id="account-photo-heading" class="text-base font-bold text-ink">Profile photo</h2>
      <p class="mt-1 text-sm text-muted">
        Upload a profile image and crop it to choose what appears in your avatar.
      </p>

      <div class="mt-5 flex flex-col gap-5 sm:flex-row sm:items-center">
        <div
          class="group relative h-24 w-24 shrink-0 self-center overflow-hidden rounded-full bg-sunken shadow-[0_0_0_1px_var(--line)] sm:self-auto"
        >
          <div
            v-if="activeProfileImage && profileImageStyle"
            :style="profileImageStyle"
            role="img"
            aria-label="Current profile image"
          />
          <div
            v-else
            class="flex h-full w-full items-center justify-center bg-cobalt text-3xl font-bold text-white"
            aria-hidden="true"
          >
            {{ useUserInitials(auth.user.username) }}
          </div>

          <!-- Mouse shortcut; the "Edit crop" button below is the accessible control. -->
          <button
            v-if="activeProfileImage"
            type="button"
            tabindex="-1"
            aria-hidden="true"
            class="absolute inset-0 flex items-center justify-center bg-black/0 opacity-0 transition duration-200 group-hover:opacity-100 hover:bg-black/40"
            @click="editCurrentCrop"
          >
            <Pencil class="h-6 w-6 text-bar-ink" aria-hidden="true" />
          </button>
        </div>

        <div class="min-w-0 flex-1 space-y-3">
          <div class="flex flex-wrap items-center gap-3">
            <label
              class="btn btn-secondary mb-0 has-[input:focus-visible]:outline-2 has-[input:focus-visible]:outline-offset-2 has-[input:focus-visible]:outline-amber"
            >
              <ImagePlus class="h-4 w-4" aria-hidden="true" />
              Choose photo
              <input
                type="file"
                accept="image/jpeg,image/png,image/webp"
                class="sr-only"
                @change="onProfileImageSelected"
              />
            </label>
            <button
              v-if="activeProfileImage"
              type="button"
              class="btn btn-ghost"
              @click="editCurrentCrop"
            >
              <Crop class="h-4 w-4" aria-hidden="true" />
              Edit crop
            </button>
            <span
              v-if="uploadInProgress"
              class="inline-flex items-center gap-2 text-sm text-muted"
              role="status"
            >
              <Loader2 class="spin h-4 w-4" aria-hidden="true" />
              {{ showCropModal ? 'Saving…' : 'Uploading…' }}
            </span>
          </div>
          <p class="text-[0.8125rem] text-muted">
            JPEG, PNG or WebP. After the upload you choose the square area for your avatar.
          </p>
          <p
            v-if="uploadError"
            class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
            role="alert"
          >
            <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            {{ uploadError }}
          </p>
        </div>
      </div>

      <div
        v-if="recentProfileImages.some((image) => !image.is_active)"
        class="mt-6 border-t border-line pt-5"
      >
        <h3 id="account-recent-heading" class="text-sm font-bold text-ink">Recent photos</h3>
        <ul class="mt-3 flex flex-wrap gap-3" aria-labelledby="account-recent-heading">
          <li v-for="image in recentProfileImages.slice(0, 5)" :key="image.id" class="relative">
            <button
              type="button"
              class="block rounded-full p-1 shadow-[inset_0_0_0_1px_var(--line-strong)] transition hover:bg-sunken"
              :class="{ 'shadow-[inset_0_0_0_2px_var(--amber)]!': image.is_active }"
              :aria-label="
                image.is_active
                  ? 'Current photo'
                  : image.crop
                    ? 'Previous photo'
                    : 'Previous photo, not cropped yet'
              "
              :aria-current="image.is_active ? 'true' : undefined"
              @click="selectImageToActivate(image)"
            >
              <div class="h-16 w-16 overflow-hidden rounded-full bg-sunken">
                <div :style="recentImageStyle(image)" class="h-full w-full" />
              </div>
            </button>
            <span
              v-if="image.is_active"
              class="pointer-events-none absolute right-0 bottom-0 flex h-5 w-5 items-center justify-center rounded-full bg-amber text-bar"
              aria-hidden="true"
            >
              <Check class="h-3.5 w-3.5" stroke-width="3" />
            </span>
          </li>
        </ul>
        <p class="mt-2 text-[0.8125rem] text-muted">
          Select a previous photo to restore or delete it. A photo that was never cropped opens the
          cropper first.
        </p>
      </div>
    </section>

    <!-- Username -->
    <section class="pane p-5 sm:p-6" aria-labelledby="account-username-heading">
      <h2 id="account-username-heading" class="text-base font-bold text-ink">Username</h2>
      <p class="mt-1 text-sm text-muted">
        Update your account name. Your current username is
        <strong class="font-bold text-ink">{{ auth.user?.username }}</strong>.
      </p>

      <div class="mt-5 max-w-md space-y-4">
        <TextInput
          v-model="profileForm.username"
          label="Username"
          autocomplete="username"
          required
        />
        <PasswordInput
          v-model="profileForm.currentPassword"
          label="Current password"
          autocomplete="current-password"
          required
        />

        <div class="pt-1">
          <button
            type="button"
            class="btn btn-primary"
            :disabled="profileSubmitting"
            @click="updateProfile"
          >
            <Loader2 v-if="profileSubmitting" class="spin h-4 w-4" aria-hidden="true" />
            {{ profileSubmitting ? 'Saving…' : 'Save changes' }}
          </button>
        </div>
        <p
          v-if="profileError"
          class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ profileError }}
        </p>
        <p
          v-if="profileSuccess"
          class="flex items-start gap-2 text-sm font-semibold text-ok-text"
          role="status"
        >
          <CheckCircle2 class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ profileSuccess }}
        </p>
      </div>
    </section>

    <!-- Password -->
    <section class="pane p-5 sm:p-6" aria-labelledby="account-password-heading">
      <h2 id="account-password-heading" class="text-base font-bold text-ink">Password</h2>
      <p class="mt-1 text-sm text-muted">
        Choose a strong, unique password. Changes require your current password.
      </p>

      <div class="mt-5 max-w-md space-y-4">
        <PasswordInput
          v-model="passwordForm.currentPassword"
          label="Current password"
          autocomplete="password-current-password"
          required
        />
        <div>
          <PasswordInput
            v-model="passwordForm.newPassword"
            label="New password"
            autocomplete="password-new-password"
            required
            @focus="passwordFocused = true"
            @blur="passwordFocused = false"
          />
          <div
            class="mt-2 overflow-hidden rounded-md bg-sunken transition-[max-height] duration-300 ease-out-expo"
            :class="passwordFocused ? 'max-h-120' : 'max-h-0'"
          >
            <PasswordStrengthMeter
              :password="passwordForm.newPassword"
              help-text="Choose a strong new password that meets the policy."
              class="px-3 py-3"
            />
          </div>
        </div>
        <div>
          <PasswordInput
            v-model="passwordForm.newPasswordConfirm"
            label="Confirm new password"
            autocomplete="password-confirm-new"
            required
            @focus="confirmFocused = true"
            @blur="confirmTouched = true"
          />
          <p
            v-if="showConfirmMismatch"
            class="mt-2 flex items-start gap-2 text-sm font-semibold text-ruby-text"
            role="alert"
          >
            <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            Passwords do not match.
          </p>
        </div>

        <div class="pt-1">
          <button
            type="button"
            class="btn btn-primary"
            :disabled="passwordSubmitting"
            @click="updatePassword"
          >
            <Loader2 v-if="passwordSubmitting" class="spin h-4 w-4" aria-hidden="true" />
            {{ passwordSubmitting ? 'Updating…' : 'Update password' }}
          </button>
        </div>
        <p
          v-if="passwordError"
          class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ passwordError }}
        </p>
        <p
          v-if="passwordSuccess"
          class="flex items-start gap-2 text-sm font-semibold text-ok-text"
          role="status"
        >
          <CheckCircle2 class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          {{ passwordSuccess }}
        </p>
      </div>
    </section>

    <Modal
      :model-value="showCropModal"
      title="Crop profile photo"
      @update:modelValue="setShowCropModal"
      @close="handleCropCancel"
    >
      <ProfileImageCropper
        v-if="currentCropSession"
        :image-url="profileImageUrl(currentCropSession.image, 'master')"
        :initial-crop="currentCropSession.image.crop"
        @save="handleCropSave"
        @cancel="handleCropCancel"
      />
      <p
        v-if="uploadError && showCropModal"
        class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
        role="alert"
      >
        <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ uploadError }}
      </p>
    </Modal>

    <Modal
      :model-value="showActivateModal"
      title="Restore previous photo"
      @update:modelValue="setShowActivateModal"
      @close="cancelActivate"
    >
      <p class="text-sm text-muted">
        Review the selected previous image before restoring it as your current profile photo.
      </p>
      <div
        class="mx-auto aspect-square w-full max-w-72 overflow-hidden rounded-full bg-sunken shadow-[0_0_0_1px_var(--line)]"
      >
        <div
          v-if="selectedImagePreviewStyle"
          :style="selectedImagePreviewStyle"
          role="img"
          aria-label="Selected previous photo"
          class="h-full w-full"
        />
        <div v-else class="flex h-full w-full items-center justify-center text-sm text-muted">
          No image selected.
        </div>
      </div>
      <p
        v-if="activationError"
        class="flex items-start gap-2 text-sm font-semibold text-ruby-text"
        role="alert"
      >
        <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        {{ activationError }}
      </p>
      <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:justify-end">
        <button
          type="button"
          class="btn btn-danger-quiet sm:mr-auto"
          :disabled="activationInProgress"
          @click="deleteSelectedImage"
        >
          <Trash2 class="h-4 w-4" aria-hidden="true" />
          Delete photo
        </button>
        <button type="button" class="btn btn-secondary" @click="cancelActivate">Cancel</button>
        <button
          type="button"
          class="btn btn-primary"
          :disabled="activationInProgress || selectedImageToActivate?.is_active"
          @click="confirmActivateImage"
        >
          <Loader2 v-if="activationInProgress" class="spin h-4 w-4" aria-hidden="true" />
          {{ activationInProgress ? 'Restoring…' : 'Use this photo' }}
        </button>
      </div>
    </Modal>

    <Modal
      :model-value="showUnsavedModal"
      title="Unsaved changes"
      @update:modelValue="setShowUnsavedModal"
      @close="cancelNavigation"
    >
      <p class="text-sm text-ink">
        You have unsaved changes. Are you sure you want to leave and discard them?
      </p>
      <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:justify-end">
        <button type="button" class="btn btn-secondary" @click="cancelNavigation">Stay</button>
        <button type="button" class="btn btn-danger" @click="confirmNavigation">
          Leave anyway
        </button>
      </div>
    </Modal>
  </div>
</template>
