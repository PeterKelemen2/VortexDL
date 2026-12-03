// Same-origin media URLs (for example `/media/avatars/3/avatar`) with an
// optional cache-busting version, so a re-cropped avatar under the same URL
// is fetched again.
export function resolveBackendUrl(path, version = null) {
  if (!path) {
    return ''
  }
  return version ? `${path}${path.includes('?') ? '&' : '?'}v=${encodeURIComponent(version)}` : path
}

// One variant URL of a ProfileImage. `avatar`, `thumbnail` and `preview`
// exist only after a crop; `master` always exists. Returns '' when missing.
export function profileImageUrl(image, variant = 'avatar') {
  const url = image?.urls?.[variant]
  return url ? resolveBackendUrl(url, image.updated_at) : ''
}
