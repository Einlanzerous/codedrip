<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, ApiError, errorText, jobStatusText, type Message, type Thread, type ThreadMode } from '@/api'
import ClaimList from '@/components/ClaimList.vue'
import RichText from '@/components/RichText.vue'
import StateBlock from '@/components/StateBlock.vue'
import { modelName, MODE_LABEL, shortSha } from '@/lib/format'
import { completeMention, mentionQuery, parseMentions, removeMention } from '@/lib/mentions'
import { useResource } from '@/state/resource'
import { estateStore, isOwner } from '@/state/shared'

const route = useRoute()

const MODES: { id: ThreadMode; hint: string }[] = [
  { id: 'explain', hint: 'Ask what something in your estate does, and why it is built that way.' },
  { id: 'deeper', hint: 'Pick a topic and go past the card: how it works, where it breaks.' },
  { id: 'revisit', hint: 'Test whether a past decision still holds, given what has changed since.' },
]

const threads = useResource((signal) => api.threads(signal))
const threadList = ref<Thread[]>([])
const activeId = ref<string | null>(null)
const messages = ref<Message[]>([])
const newMode = ref<ThreadMode>('explain')
const loadingThread = ref(false)
const threadError = ref('')

const text = ref('')
const web = ref(false)
const providerId = ref('')
const sending = ref(false)
const sendError = ref('')
const composer = ref<HTMLTextAreaElement | null>(null)
const end = ref<HTMLElement | null>(null)

const estate = estateStore.data
const providers = computed(() => estate.value?.providers ?? [])
const sourceIds = computed(() => estate.value?.sources.map((s) => s.id) ?? [])
const mentions = computed(() => parseMentions(text.value, sourceIds.value))
const hasUnknown = computed(() => mentions.value.some((m) => !m.known))
const query = computed(() => mentionQuery(text.value))
const suggestions = computed(() => {
  const q = query.value
  if (q === null) return []
  return sourceIds.value.filter((id) => id.toLowerCase().startsWith(q.toLowerCase())).slice(0, 6)
})

// Web research needs a provider configured with `web: true`.
const selectedProvider = computed(() => providers.value.find((p) => p.id === providerId.value) ?? null)
const webAvailable = computed(() => (selectedProvider.value ? selectedProvider.value.web : providers.value.some((p) => p.web)))
const webOn = computed(() => web.value && webAvailable.value)
const webReason = computed(() => {
  if (webAvailable.value) return ''
  return selectedProvider.value
    ? `${selectedProvider.value.label} cannot do web research. Pick a provider that can, or leave it on automatic.`
    : 'No configured provider can do web research.'
})

const activeThread = computed(() => threadList.value.find((t) => t.id === activeId.value) ?? null)
const shownMode = computed<ThreadMode>(() => activeThread.value?.mode ?? newMode.value)
const modeHint = computed(() => MODES.find((m) => m.id === shownMode.value)?.hint ?? '')
const pending = computed(() => messages.value.some((m) => m.state === 'pending'))
const lastAnswerId = computed(() => [...messages.value].reverse().find((m) => m.role === 'assistant' && m.state === 'done')?.id ?? null)
const canSend = computed(() => !sending.value && !pending.value && text.value.trim() !== '' && !hasUnknown.value)

async function loadThreads() {
  await threads.load()
  threadList.value = threads.data.value?.items ?? []
}

onMounted(async () => {
  void estateStore.load()
  const m = route.query.mention
  const mode = route.query.mode
  if (typeof mode === 'string' && MODES.some((x) => x.id === mode)) newMode.value = mode as ThreadMode
  if (typeof m === 'string' && m) {
    text.value = `@${m} `
    await nextTick()
    composer.value?.focus()
  }
  await loadThreads()
})

// ---- polling a thread while an answer is pending ----
let pollTimer: number | null = null
let pollFails = 0
function stopPoll() {
  if (pollTimer !== null) window.clearTimeout(pollTimer)
  pollTimer = null
}
function schedulePoll() {
  stopPoll()
  if (!activeId.value || !pending.value) return
  pollTimer = window.setTimeout(async () => {
    const id = activeId.value
    if (!id) return
    try {
      const v = await api.thread(id)
      if (activeId.value !== id) return
      messages.value = v.messages
      pollFails = 0
      if (!v.messages.some((m) => m.state === 'pending')) void touchThread(v.thread)
    } catch {
      if (++pollFails >= 5) {
        threadError.value = 'Lost contact with the server while waiting for the answer.'
        return
      }
    }
    schedulePoll()
  }, 1500)
}
watch([pending, activeId], schedulePoll)
onBeforeUnmount(stopPoll)

watch(
  () => messages.value.length,
  async () => {
    await nextTick()
    end.value?.scrollIntoView({ block: 'end' })
  },
)

function touchThread(t: Thread) {
  threadList.value = [t, ...threadList.value.filter((x) => x.id !== t.id)]
}

async function openThread(id: string) {
  if (id === activeId.value) return
  stopPoll()
  activeId.value = id
  messages.value = []
  threadError.value = ''
  loadingThread.value = true
  try {
    const v = await api.thread(id)
    if (activeId.value === id) messages.value = v.messages
  } catch (e) {
    threadError.value = errorText(e)
  } finally {
    loadingThread.value = false
  }
}

function newThread(mode?: ThreadMode) {
  stopPoll()
  activeId.value = null
  messages.value = []
  threadError.value = ''
  sendError.value = ''
  if (mode) newMode.value = mode
  void nextTick(() => composer.value?.focus())
}

async function send() {
  if (!canSend.value) return
  sending.value = true
  sendError.value = ''
  const body = {
    message: text.value.trim(),
    mentions: mentions.value.map((m) => m.value),
    web: webOn.value,
    ...(providerId.value ? { provider: providerId.value } : {}),
  }
  try {
    if (!activeId.value) {
      const v = await api.createThread({ mode: newMode.value, ...body })
      activeId.value = v.thread.id
      messages.value = v.messages
      touchThread(v.thread)
    } else {
      const id = activeId.value
      await api.sendMessage(id, body)
      const v = await api.thread(id)
      messages.value = v.messages
      touchThread(v.thread)
    }
    text.value = ''
  } catch (e) {
    sendError.value = e instanceof ApiError && e.code === 'bad_request' ? `That was refused: ${e.message}` : errorText(e)
  } finally {
    sending.value = false
  }
}

function onComposerKey(e: KeyboardEvent) {
  if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
    e.preventDefault()
    void send()
  }
}

function pickSuggestion(id: string) {
  text.value = completeMention(text.value, id)
  composer.value?.focus()
}

// ---- "Make cards from this" ----
const cardState = ref<Record<string, { text: string; done: boolean; error: boolean }>>({})
async function makeCards(m: Message) {
  const id = activeId.value
  if (!id) return
  cardState.value = { ...cardState.value, [m.id]: { text: 'Asking for cards…', done: false, error: false } }
  try {
    const { jobs } = await api.threadCards(id)
    const status = new Map<string, string>()
    const outcomes = await Promise.allSettled(
      jobs.map((j) =>
        api.pollJob(j.id, {
          intervalMs: 1500,
          onUpdate: (u) => {
            status.set(j.id, jobStatusText(u))
            const waiting = [...status.values()].includes('queued: no allowed model is up')
            cardState.value = { ...cardState.value, [m.id]: { text: waiting ? 'queued: no allowed model is up' : 'Writing the cards…', done: false, error: false } }
          },
        }),
      ),
    )
    const ok = outcomes.filter((o) => o.status === 'fulfilled').length
    cardState.value = {
      ...cardState.value,
      [m.id]: ok > 0 ? { text: `${ok} ${ok === 1 ? 'card' : 'cards'} proposed.`, done: true, error: false } : { text: 'No cards could be written from that answer.', done: false, error: true },
    }
  } catch (e) {
    cardState.value = { ...cardState.value, [m.id]: { text: errorText(e), done: false, error: true } }
  }
}
</script>

<template>
  <div class="chat chalk">
    <aside class="threads" aria-label="Threads">
      <RouterLink to="/" class="back">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M15 18l-6-6 6-6" /></svg>Today
      </RouterLink>
      <button type="button" class="btn btn--primary new" @click="newThread()">New thread</button>
      <div class="group">
        <div class="g-h">Modes</div>
        <button v-for="m in MODES" :key="m.id" type="button" class="g-item" :class="{ on: shownMode === m.id }" :aria-pressed="shownMode === m.id" @click="newThread(m.id)">{{ MODE_LABEL[m.id] }}</button>
      </div>
      <div class="group">
        <div class="g-h">Recent</div>
        <StateBlock :loading="threads.loading.value && !threadList.length" :error="threadList.length ? null : threads.error.value" :empty="!threadList.length" @retry="loadThreads">
          <template #empty>No threads yet.</template>
          <button v-for="t in threadList" :key="t.id" type="button" class="g-item thread" :class="{ on: t.id === activeId }" :aria-current="t.id === activeId ? 'true' : undefined" @click="openThread(t.id)">{{ t.title }}</button>
        </StateBlock>
      </div>
    </aside>

    <main class="main">
      <div class="top">
        <div class="top-l">
          <span class="mode-pill">{{ MODE_LABEL[shownMode] }}</span>
          <h1 class="title">{{ activeThread ? activeThread.title : 'New thread' }}</h1>
        </div>
      </div>

      <div class="msgs" aria-live="polite" :aria-busy="pending">
        <p v-if="threadError" class="err" role="alert">{{ threadError }}</p>
        <div v-if="loadingThread" class="state-box" role="status">Loading the thread…</div>
        <div v-else-if="!messages.length" class="start state-box">
          <p class="start-h">{{ MODE_LABEL[shownMode] }}</p>
          <p>{{ modeHint }}</p>
          <p class="start-s">Name where to look with <span class="mono">@source</span> or <span class="mono">@source/path</span>. With no mention, the answer is searched across every source the chosen model may see.</p>
        </div>
        <template v-else>
          <template v-for="m in messages" :key="m.id">
            <div v-if="m.role === 'user'" class="user">{{ m.body }}</div>
            <article v-else class="asst" :aria-label="'Answer'">
              <div class="prov">
                <span class="dot" :class="{ off: m.state === 'failed' }" aria-hidden="true"></span>
                <template v-if="m.state === 'pending'">Working on it…</template>
                <template v-else-if="m.state === 'failed'">Failed</template>
                <template v-else>
                  {{ modelName(m.provider) }}<template v-if="m.sources.length"> · read {{ m.sources.length }} estate {{ m.sources.length === 1 ? 'source' : 'sources' }}</template>
                </template>
              </div>
              <p v-if="m.state === 'pending'" class="pend" role="status">Waiting for the model. If no allowed model is up, this stays queued until one is.</p>
              <p v-else-if="m.state === 'failed'" class="err" role="alert">{{ m.error || 'The answer could not be written.' }}</p>
              <template v-else>
                <div class="body"><RichText :text="m.body" /></div>
                <ClaimList v-if="m.claims.length" boxed :claims="m.claims" :citations="m.citations" />
                <details v-if="m.sources.length" class="srcs">
                  <summary>Excerpts it was given</summary>
                  <ul>
                    <li v-for="(s, i) in m.sources" :key="i" class="mono">{{ s.source_id }}/{{ s.path }} @{{ shortSha(s.sha) }}</li>
                  </ul>
                </details>
                <div v-if="m.id === lastAnswerId && isOwner" class="acts">
                  <button type="button" class="btn" :disabled="cardState[m.id] && !cardState[m.id]?.done && !cardState[m.id]?.error" @click="makeCards(m)">Make cards from this</button>
                  <span v-if="cardState[m.id]" class="card-s" :class="{ bad: cardState[m.id]?.error }" role="status">
                    {{ cardState[m.id]?.text }}
                    <RouterLink v-if="cardState[m.id]?.done" to="/triage">Open Triage</RouterLink>
                  </span>
                </div>
              </template>
            </article>
          </template>
          <div ref="end"></div>
        </template>
      </div>

      <form class="composer" @submit.prevent="send">
        <label for="msg" class="sr-only">Message</label>
        <textarea id="msg" ref="composer" v-model="text" rows="2" placeholder="Ask about your estate, or push back on the verdict…" aria-describedby="msg-hint" @keydown="onComposerKey"></textarea>
        <p id="msg-hint" class="sr-only">Type @source or @source/path to name where to look. Press Control and Enter to send.</p>
        <div v-if="suggestions.length" class="sugg" role="group" aria-label="Source suggestions">
          <button v-for="s in suggestions" :key="s" type="button" class="chip mono" @click="pickSuggestion(s)">@{{ s }}</button>
        </div>
        <p v-if="sendError" class="err" role="alert">{{ sendError }}</p>
        <div class="bar">
          <ul v-if="mentions.length" class="chips" aria-label="Mentioned sources">
            <li v-for="m in mentions" :key="m.value" class="chip mono" :class="{ unknown: !m.known }">
              {{ m.raw }}<span v-if="!m.known" class="sr-only"> (no such source)</span>
              <button type="button" class="x" :aria-label="`Remove ${m.raw}`" @click="text = removeMention(text, m.raw)">×</button>
            </li>
          </ul>
          <label class="web" :class="{ off: !webAvailable }">
            <input v-model="web" type="checkbox" :disabled="!webAvailable" :aria-describedby="webReason ? 'web-why' : undefined" />Web research
          </label>
          <label for="prov" class="prov-l">Model</label>
          <select id="prov" v-model="providerId">
            <option value="">Automatic (routing decides)</option>
            <option v-for="p in providers" :key="p.id" :value="p.id">{{ p.label }}{{ p.up ? '' : ' (down)' }}</option>
          </select>
          <button type="submit" class="btn btn--primary send" :disabled="!canSend">{{ sending ? 'Sending…' : 'Send' }}</button>
        </div>
        <p v-if="webReason" id="web-why" class="why">{{ webReason }}</p>
        <p v-if="hasUnknown" class="why warn" role="status">Some @mentions are not sources of this estate. Remove them to send.</p>
      </form>
    </main>
  </div>
</template>

<style scoped>
.chat {
  flex: 1;
  display: flex;
  flex-wrap: wrap;
  min-height: 0;
}
.threads {
  flex: 1 1 240px;
  max-width: 280px;
  padding: 20px 16px;
  border-right: 1px solid var(--line);
  background: var(--panel);
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.back {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--text-2);
}
.new {
  justify-content: flex-start;
  padding: 11px 14px;
}
.group {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.g-h {
  font-size: 11px;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--muted);
  padding: 6px 8px;
}
.g-item {
  display: block;
  width: 100%;
  text-align: left;
  padding: 8px 10px;
  border-radius: 8px;
  border: none;
  background: transparent;
  color: var(--text-2);
  line-height: 1.4;
}
.g-item:hover {
  background: rgba(238, 242, 236, 0.05);
  color: var(--text);
}
.g-item.on {
  background: var(--raised);
  color: var(--text);
  font-weight: 600;
}
.thread.on {
  background: var(--panel-2);
  font-weight: 400;
}
.main {
  flex: 999 1 560px;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.top {
  padding: 18px 36px;
  border-bottom: 1px solid var(--line);
}
.top-l {
  display: flex;
  gap: 12px;
  align-items: center;
  min-width: 0;
  flex-wrap: wrap;
}
.mode-pill {
  flex: none;
  padding: 5px 10px;
  border-radius: 999px;
  background: var(--amber-bg);
  color: var(--amber-fg);
  font-size: 12px;
  font-weight: 500;
}
.title {
  font-size: 14px;
  font-weight: 600;
  font-family: var(--font-body);
}
.msgs {
  flex: 1;
  padding: 24px 36px;
  display: flex;
  flex-direction: column;
  gap: 20px;
  max-width: 980px;
  width: 100%;
}
.start {
  max-width: 620px;
  text-align: left;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.start-h {
  font-family: var(--font-heading);
  font-size: 18px;
  font-weight: 600;
  color: var(--text);
}
.start-s {
  color: var(--muted);
  font-size: 13px;
}
.user {
  align-self: flex-end;
  max-width: 620px;
  background: var(--raised);
  border-radius: 14px 14px 4px 14px;
  padding: 14px 16px;
  line-height: 1.55;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.asst {
  display: flex;
  flex-direction: column;
  gap: 14px;
  line-height: 1.6;
}
.prov {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--muted);
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 4px;
  background: #4cc2a8;
}
.dot.off {
  background: var(--bad-fg);
}
.body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.pend {
  color: var(--text-2);
}
.srcs {
  font-size: 12px;
  color: var(--muted);
}
.srcs ul {
  margin: 6px 0 0;
  padding-left: 18px;
}
.acts {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: center;
}
.acts .btn {
  background: var(--panel-2);
  padding: 10px 14px;
}
.card-s {
  font-size: 13px;
  color: var(--text-2);
}
.card-s.bad,
.err {
  color: var(--bad-fg);
}
.err {
  font-size: 13px;
}
.composer {
  margin: 0 36px 28px;
  max-width: 980px;
  background: var(--panel-2);
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 12px 14px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.composer textarea {
  background: transparent;
  border: none;
  color: var(--text);
  font: inherit;
  resize: none;
  outline: none;
}
.composer:focus-within {
  border-color: var(--accent-bd);
}
.sugg {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}
.chips {
  display: contents;
  list-style: none;
}
.chip {
  padding: 5px 10px;
  border-radius: 999px;
  background: var(--raised);
  border: none;
  color: var(--text);
  font-size: 12px;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
button.chip:hover {
  background: #33423b;
}
.chip.unknown {
  background: var(--amber-bg);
  color: var(--amber-fg);
}
.x {
  background: none;
  border: none;
  padding: 0 2px;
  color: inherit;
  font-size: 14px;
  line-height: 1;
}
.web {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--text-2);
}
.web.off {
  color: var(--muted);
}
.prov-l {
  margin-left: auto;
  font-size: 12px;
  color: var(--muted);
}
select {
  background: var(--raised);
  color: var(--text);
  border: 1px solid var(--line);
  border-radius: 8px;
  padding: 7px 10px;
  max-width: 100%;
}
.send {
  padding: 9px 16px;
  border-radius: 9px;
}
.why {
  font-size: 12px;
  color: var(--muted);
}
.why.warn {
  color: var(--amber-fg);
}
@media (max-width: 699.98px) {
  .threads {
    max-width: none;
    flex-basis: 100%;
    border-right: none;
    border-bottom: 1px solid var(--line);
  }
  .top,
  .msgs {
    padding-inline: 16px;
  }
  .composer {
    margin: 0 16px 20px;
  }
}
</style>
