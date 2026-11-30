// The documents every page's chrome reads: who is asking, the estate
// (switcher, provider status) and today (the Review and Triage counts). One
// copy, refreshed by the views that change what they say.
import { computed } from 'vue'
import { api } from '@/api'
import { showsOwnerUI } from '@/lib/access'
import { createResource } from './resource'

export const meStore = createResource((signal) => api.me(signal))
export const estateStore = createResource((signal) => api.estate(signal))
export const todayStore = createResource((signal) => api.today(signal))

/** Whether to offer the owner's actions; see lib/access. */
export const isOwner = computed(() => showsOwnerUI(meStore.data.value))

let started = false

/** Loads all three once, when the app shell mounts. */
export function startShared() {
  if (started) return
  started = true
  void meStore.load()
  void estateStore.load()
  void todayStore.load()
}
