import { onBeforeUnmount, ref, shallowRef } from 'vue'
import { errorText } from '@/api'

/** A loaded value with its loading and error state, for a view's first paint and refreshes. */
export function createResource<T>(fetcher: (signal: AbortSignal) => Promise<T>) {
  const data = shallowRef<T | null>(null)
  const error = ref<string | null>(null)
  const loading = ref(false)
  let ctl: AbortController | null = null

  async function load(): Promise<void> {
    ctl?.abort()
    const mine = new AbortController()
    ctl = mine
    loading.value = true
    try {
      const v = await fetcher(mine.signal)
      if (ctl !== mine) return
      data.value = v
      error.value = null
    } catch (e) {
      if (ctl !== mine || (e instanceof DOMException && e.name === 'AbortError')) return
      error.value = errorText(e)
    } finally {
      if (ctl === mine) loading.value = false
    }
  }

  function abort() {
    ctl?.abort()
    ctl = null
  }

  return { data, error, loading, load, abort }
}

/** A view-scoped resource, aborted when the view goes away. */
export function useResource<T>(fetcher: (signal: AbortSignal) => Promise<T>) {
  const r = createResource(fetcher)
  onBeforeUnmount(r.abort)
  return r
}
