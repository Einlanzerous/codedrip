import { ref } from 'vue'

// Below about 700px the app follows the phone frames: a bottom tab bar and the
// summary layout of Today and Review. One media query, shared by every view.
const QUERY = '(max-width: 699.98px)'

const narrow = ref(false)
let bound = false

function bind() {
  if (bound || typeof window === 'undefined' || !window.matchMedia) return
  bound = true
  const mq = window.matchMedia(QUERY)
  narrow.value = mq.matches
  mq.addEventListener('change', (e) => {
    narrow.value = e.matches
  })
}

export function useNarrow() {
  bind()
  return narrow
}
