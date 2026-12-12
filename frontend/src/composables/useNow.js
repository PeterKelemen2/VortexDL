import { ref } from 'vue'

// One clock for the whole page, ticking every 30 seconds, for labels such as
// "Expires in 40 min". Starts with the first caller.
const now = ref(Date.now())
let timer = null

export function useNow() {
  if (!timer && typeof window !== 'undefined') {
    timer = window.setInterval(() => (now.value = Date.now()), 30000)
  }
  return now
}
