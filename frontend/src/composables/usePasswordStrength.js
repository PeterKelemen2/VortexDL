import { computed, isRef } from 'vue'

// Mirrors the server's policy (NIST 800-63B): 12 to 128 characters and no
// character-class rules. The server also rejects very common passwords
// (`password_too_common`); that error comes back from the API. The other
// criteria are shown as hints and only affect the strength score.
export function usePasswordStrength(password, options = {}) {
  const passwordRef = isRef(password) ? password : computed(() => password ?? '')
  const minLength = options.minLength ?? 12
  const maxLength = options.maxLength ?? 128

  const strengthCriteria = computed(() => {
    const value = passwordRef.value || ''
    return [
      {
        label: `At least ${minLength} characters`,
        valid: value.length >= minLength,
        mandatory: true,
      },
      {
        label: `At most ${maxLength} characters`,
        valid: value.length <= maxLength,
        mandatory: true,
      },
      { label: 'An uppercase letter', valid: /[A-Z]/.test(value), mandatory: false },
      { label: 'A lowercase letter', valid: /[a-z]/.test(value), mandatory: false },
      { label: 'A number', valid: /\d/.test(value), mandatory: false },
      { label: 'A special character', valid: /[^A-Za-z0-9]/.test(value), mandatory: false },
    ]
  })

  const isPasswordValid = computed(() =>
    strengthCriteria.value.filter((item) => item.mandatory).every((item) => item.valid),
  )

  // 0 = not allowed, 1 = weak, 2 = acceptable, 3 = strong.
  const passwordStrengthScore = computed(() => {
    if (!isPasswordValid.value) return 0
    const value = passwordRef.value || ''
    const classes = strengthCriteria.value.filter((item) => !item.mandatory && item.valid).length
    let score = 1
    if (classes >= 3 || value.length >= 16) score += 1
    if (classes >= 3 && value.length >= 16) score += 1
    return score
  })

  const passwordStrengthLabel = computed(() => {
    const value = passwordRef.value || ''
    if (!value) return 'Enter password'
    if (value.length < minLength) return `Use at least ${minLength} characters`
    if (value.length > maxLength) return `Use at most ${maxLength} characters`
    const score = passwordStrengthScore.value
    if (score === 1) return 'Weak'
    if (score === 2) return 'Acceptable'
    return 'Strong'
  })

  return {
    strengthCriteria,
    passwordStrengthScore,
    passwordStrengthLabel,
    isPasswordValid,
  }
}
