// Small display helpers shared by the job list, folder browser and yt-dlp pages.

export function formatBytes(bytes) {
  if (bytes == null || Number.isNaN(Number(bytes))) return ''
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = Number(bytes)
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i += 1
  }
  return `${value.toFixed(value < 10 && i > 0 ? 1 : 0)} ${units[i]}`
}

// Whole days from today to `date` in local time (0 today, 1 tomorrow, -1 yesterday).
function dayOffset(date, now = new Date()) {
  const day = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  return Math.round((day(date) - day(now)) / 86400000)
}

function timeOfDay(date) {
  return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

// "14:30 today", "09:15 yesterday", "12 Dec, 14:30", or with the year when it
// isn't this year. No seconds: one format for every date a person reads.
export function formatDateTime(value) {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return String(value)
  const offset = dayOffset(date)
  if (offset === 0) return `${timeOfDay(date)} today`
  if (offset === -1) return `${timeOfDay(date)} yesterday`
  if (offset === 1) return `${timeOfDay(date)} tomorrow`
  return date.toLocaleString([], {
    day: 'numeric',
    month: 'short',
    year: date.getFullYear() === new Date().getFullYear() ? undefined : 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

// The exact moment, with seconds: for the audit log, where order matters.
export function formatTimestamp(value) {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? String(value) : date.toLocaleString()
}

export function formatDuration(seconds) {
  if (seconds == null || seconds < 0) return ''
  const s = Math.round(seconds)
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const rest = s % 60
  const pad = (n) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(rest)}` : `${m}:${pad(rest)}`
}

// "14:30 today", "09:15 tomorrow": when something ends.
export function formatUntil(value) {
  return value ? formatDateTime(value) : ''
}

// "45 min", "1 h 20 min": a short span of time left.
export function formatTimeLeft(ms) {
  const min = Math.max(1, Math.round(ms / 60000))
  if (min < 60) return `${min} min`
  const h = Math.floor(min / 60)
  const m = min % 60
  return m ? `${h} h ${m} min` : `${h} h`
}
