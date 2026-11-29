// The two documents every page's chrome reads: the estate (switcher, provider
// status) and today (the Review and Triage counts). One copy, refreshed by the
// views that change what they say.
import { api } from '@/api'
import { createResource } from './resource'

export const estateStore = createResource((signal) => api.estate(signal))
export const todayStore = createResource((signal) => api.today(signal))

let started = false

/** Loads both once, when the app shell mounts. */
export function startShared() {
  if (started) return
  started = true
  void estateStore.load()
  void todayStore.load()
}
