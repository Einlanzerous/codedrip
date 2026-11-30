<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { signedInText } from '@/lib/access'
import { estateStore, meStore } from '@/state/shared'

const HOME = 'M3 11l9-7 9 7v9h-6v-6H9v6H3z'
const WORK = 'M4 8h16v11H4zM9 8V5h6v3'

const open = ref(false)
const root = ref<HTMLElement | null>(null)
const trigger = ref<HTMLButtonElement | null>(null)

interface Entry {
  id: string
  title: string
  meta: string
  url: string | null
  current: boolean
}

const estate = computed(() => estateStore.data.value)
const entries = computed<Entry[]>(() => {
  const e = estate.value
  if (!e) return []
  return [
    { id: e.id, title: e.title, meta: e.meta, url: null, current: true },
    ...e.peers.map((p) => ({ id: p.id, title: p.title, meta: p.meta, url: p.url, current: false })),
  ]
})

const tone = (id: string) => (id === 'home' ? 'tone-home' : 'tone-work')
const icon = (id: string) => (id === 'home' ? HOME : WORK)
const signedIn = computed(() => signedInText(meStore.data.value))
const label = computed(() => estate.value?.title ?? (estateStore.error.value ? 'Estate unavailable' : 'Loading…'))

function pick(e: Entry) {
  open.value = false
  if (!e.current && e.url) window.location.assign(e.url)
}

function onDocPointer(ev: PointerEvent) {
  if (open.value && root.value && !root.value.contains(ev.target as Node)) open.value = false
}
function onKey(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && open.value) {
    open.value = false
    trigger.value?.focus()
  }
}
onMounted(() => {
  document.addEventListener('pointerdown', onDocPointer)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointer)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="root" class="wrap">
    <button
      ref="trigger"
      type="button"
      class="pill"
      aria-haspopup="listbox"
      :aria-expanded="open"
      aria-label="Switch estate"
      :disabled="!estate"
      @click="open = !open"
    >
      <span class="badge" :class="estate ? tone(estate.id) : 'tone-home'">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" aria-hidden="true">
          <path :d="icon(estate?.id ?? 'home')" />
        </svg>
      </span>
      <span class="text">
        <span class="cap">Estate</span>
        <span class="name">{{ label }}</span>
      </span>
      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="#9BA5B3" stroke-width="2" aria-hidden="true">
        <path d="M6 9l6 6 6-6" />
      </svg>
    </button>
    <ul v-if="open" class="pop" role="listbox" aria-label="Estates">
      <li v-for="e in entries" :key="e.id" role="option" :aria-selected="e.current">
        <button type="button" class="row" :class="{ on: e.current }" @click="pick(e)">
          <span class="badge" :class="tone(e.id)">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" aria-hidden="true">
              <path :d="icon(e.id)" />
            </svg>
          </span>
          <span class="rowtext">
            <span class="rowname">{{ e.title }}</span>
            <span class="rowmeta">{{ e.meta }}</span>
          </span>
          <svg v-if="e.current" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#38C8FF" stroke-width="2.4" aria-hidden="true">
            <path d="M5 12l5 5 9-10" />
          </svg>
        </button>
      </li>
      <li class="foot">Separate store and keys per estate · nothing syncs</li>
      <li v-if="signedIn" class="foot who">
        <span class="whoname">{{ signedIn.who }}</span> · {{ signedIn.note }}
      </li>
    </ul>
  </div>
</template>

<style scoped>
.wrap {
  position: relative;
}
.pill {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 12px 6px 6px;
  border-radius: 999px;
  border: 1px solid var(--line-strong);
  background: var(--panel-2);
  color: var(--text);
  max-width: 100%;
}
.pill:disabled {
  opacity: 0.8;
}
.badge {
  flex: none;
  width: 30px;
  height: 30px;
  border-radius: 15px;
  display: flex;
  align-items: center;
  justify-content: center;
}
.tone-home {
  color: #38c8ff;
  background: #0e2c3b;
}
.tone-work {
  color: #b49cff;
  background: #251c40;
}
.text {
  display: flex;
  flex-direction: column;
  text-align: left;
  line-height: 1.15;
  min-width: 0;
}
.cap {
  font-size: 10px;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--muted);
}
.name {
  font-size: 13px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.pop {
  position: absolute;
  top: 52px;
  left: 0;
  z-index: 20;
  width: 300px;
  max-width: calc(100vw - 32px);
  margin: 0;
  padding: 6px;
  list-style: none;
  background: var(--panel-2);
  border: 1px solid var(--line-strong);
  border-radius: 14px;
  box-shadow: 0 18px 40px rgba(0, 0, 0, 0.45);
}
.row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px;
  border: none;
  border-radius: 10px;
  text-align: left;
  color: var(--text);
  background: transparent;
}
.row:hover,
.row.on {
  background: var(--raised);
}
.rowtext {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  line-height: 1.3;
}
.rowname {
  font-weight: 600;
}
.rowmeta {
  font-size: 12px;
  color: var(--muted);
}
.foot {
  margin-top: 4px;
  padding: 10px 12px 6px;
  border-top: 1px solid var(--line);
  font-size: 12px;
  color: var(--muted);
}
/* Who is signed in: the same footer line, a second one, so a learner can tell
   their own progress from the owner's at a glance. */
.who {
  margin-top: 0;
  padding-top: 0;
  border-top: none;
  overflow-wrap: anywhere;
}
.whoname {
  color: var(--text-2);
  font-weight: 600;
}
</style>
