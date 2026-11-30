<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, ApiError, errorText, jobResult, jobStatusText, type Rating, type ReviewCard, type SuggestResult } from '@/api'
import GroundingSection from '@/components/GroundingSection.vue'
import RatingButtons from '@/components/RatingButtons.vue'
import RichText from '@/components/RichText.vue'
import StateBlock from '@/components/StateBlock.vue'
import { useNarrow } from '@/composables/useNarrow'
import { historyText, kindLabel, modelName, shortDate, shortSha } from '@/lib/format'
import { reviewKeyAction, RATINGS } from '@/lib/keys'
import { useResource } from '@/state/resource'
import { isOwner, todayStore } from '@/state/shared'

const narrow = useNarrow()
const queue = useResource((signal) => api.reviewQueue(signal))

// The session is a working copy of the queue: flagging a card takes it out.
const session = ref<ReviewCard[]>([])
const index = ref(0)
const tally = ref<Record<Rating, number>>({ again: 0, hard: 0, good: 0, easy: 0 })
const started = ref(false)

const answer = ref('')
const revealed = ref(false)
const busy = ref(false)
const error = ref('')

type Suggestion = { state: 'idle' | 'loading' | 'waiting' | 'done' | 'failed'; rating?: Rating; why?: string }
const suggestion = ref<Suggestion>({ state: 'idle' })
let suggestCtl: AbortController | null = null

const flagging = ref(false)
const flagReason = ref('')
const sheet = ref<HTMLDialogElement | null>(null)

const card = computed(() => session.value[index.value] ?? null)
const total = computed(() => session.value.length)
const finished = computed(() => started.value && index.value >= session.value.length)
const progressPct = computed(() => (total.value ? Math.min(100, (index.value / total.value) * 100) : 0))
const ratedCount = computed(() => Object.values(tally.value).reduce((a, b) => a + b, 0))

async function loadSession() {
  await queue.load()
  session.value = [...(queue.data.value?.items ?? [])]
  started.value = !queue.error.value
}

onMounted(() => {
  void loadSession()
  window.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  suggestCtl?.abort()
})

function resetCard() {
  suggestCtl?.abort()
  answer.value = ''
  revealed.value = false
  suggestion.value = { state: 'idle' }
  error.value = ''
  flagging.value = false
  flagReason.value = ''
  if (sheet.value?.open) sheet.value.close()
}

watch(finished, (f) => {
  if (f) void todayStore.load()
})

function onKey(e: KeyboardEvent) {
  if (!card.value || finished.value || sheet.value?.open) return
  const action = reviewKeyAction(
    { key: e.key, ctrlKey: e.ctrlKey, metaKey: e.metaKey, altKey: e.altKey, target: e.target as HTMLElement | null },
    { revealed: revealed.value, busy: busy.value },
  )
  if (!action) return
  e.preventDefault()
  if (action.type === 'reveal') void reveal()
  else void rate(action.rating)
}

async function reveal() {
  const c = card.value
  if (!c || revealed.value) return
  revealed.value = true
  const typed = answer.value.trim()
  if (!typed) return
  // A grade suggestion: the model compares the typed answer with the card's. It only
  // suggests; the rating that is stored is the user's pick.
  suggestCtl?.abort()
  const ctl = new AbortController()
  suggestCtl = ctl
  suggestion.value = { state: 'loading' }
  try {
    const { job } = await api.suggest(c.item.id, typed)
    const done = await api.pollJob(job.id, {
      signal: ctl.signal,
      onUpdate: (j) => {
        if (!ctl.signal.aborted) suggestion.value = { state: j.state === 'waiting' ? 'waiting' : 'loading' }
      },
    })
    const r = jobResult<SuggestResult>(done)
    suggestion.value = r && RATINGS.includes(r.rating) ? { state: 'done', rating: r.rating, why: r.why } : { state: 'failed' }
  } catch (e) {
    if (ctl.signal.aborted) return
    suggestion.value = e instanceof ApiError && e.noProvider ? { state: 'waiting' } : { state: 'failed' }
  }
}

async function rate(rating: Rating) {
  const c = card.value
  if (!c || busy.value || !revealed.value) return
  busy.value = true
  error.value = ''
  try {
    const typed = answer.value.trim()
    await api.rate(c.item.id, {
      rating,
      ...(typed ? { answer: typed } : {}),
      ...(suggestion.value.state === 'done' && suggestion.value.rating ? { suggested: suggestion.value.rating } : {}),
    })
    tally.value = { ...tally.value, [rating]: tally.value[rating] + 1 }
    advance()
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) {
      // The card is no longer approved (flagged or stale elsewhere): skip it.
      advance()
    } else {
      error.value = `Your rating was not saved: ${errorText(e)}`
    }
  } finally {
    busy.value = false
  }
}

function advance() {
  index.value++
  resetCard()
}

async function flag() {
  const c = card.value
  if (!c || !flagReason.value.trim()) return
  busy.value = true
  error.value = ''
  try {
    await api.flag(c.item.id, flagReason.value.trim())
    session.value = session.value.filter((x) => x.item.id !== c.item.id)
    resetCard()
  } catch (e) {
    error.value = `The card was not flagged: ${errorText(e)}`
  } finally {
    busy.value = false
  }
}

async function startFlag() {
  flagging.value = true
  await nextTick()
  document.getElementById('flag-reason')?.focus()
}

function openSheet() {
  sheet.value?.showModal()
}
function sheetClick(e: MouseEvent) {
  if (e.target === sheet.value) sheet.value?.close()
}

const verified = computed(() => card.value?.item.claims.filter((c) => c.status === 'verified').length ?? 0)
const inferred = computed(() => card.value?.item.claims.filter((c) => c.status === 'inferred').length ?? 0)
const writtenBy = computed(() => {
  const i = card.value?.item
  if (!i) return ''
  const when = i.approved_at ? ` · approved ${shortDate(i.approved_at)}` : ''
  return `${modelName(i.written_by)}${when}`
})
const discuss = computed(() => {
  const e = card.value?.item.excerpt
  return { path: '/chat', query: { mention: e ? `${e.source_id}/${e.path}` : '', mode: 'explain' } }
})
const suggestedRating = computed(() => (suggestion.value.state === 'done' ? (suggestion.value.rating ?? null) : null))
const LABEL: Record<Rating, string> = { again: 'Again', hard: 'Hard', good: 'Good', easy: 'Easy' }
</script>

<template>
  <div class="review" :class="{ phone: narrow }">
    <header class="head">
      <template v-if="!narrow">
        <div class="head-left">
          <RouterLink to="/" class="back" aria-label="Back to Today">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M15 18l-6-6 6-6" /></svg>Today
          </RouterLink>
          <span class="head-title">Review</span>
          <span v-if="card" class="muted">Card {{ index + 1 }} of {{ total }}</span>
        </div>
      </template>
      <template v-else>
        <RouterLink to="/" class="close" aria-label="Close review">
          <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg>
        </RouterLink>
      </template>
      <div v-if="started && total" class="bar" role="progressbar" aria-label="Session progress" :aria-valuenow="Math.min(index, total)" aria-valuemin="0" :aria-valuemax="total">
        <div class="fill" :style="{ width: `${progressPct}%` }"></div>
      </div>
      <span v-if="narrow && card" class="count mono">{{ index + 1 }}/{{ total }}</span>
    </header>

    <div v-if="!started || finished || !card" class="center">
      <StateBlock :loading="queue.loading.value && !started" :error="queue.error.value" :empty="false" @retry="loadSession">
        <div v-if="finished && ratedCount > 0" class="done panel">
          <h1 class="done-h">That is the session.</h1>
          <p class="done-p">You rated {{ ratedCount }} {{ ratedCount === 1 ? 'card' : 'cards' }}. FSRS has scheduled each one from your pick.</p>
          <ul class="tally">
            <li v-for="r in RATINGS" :key="r" :class="`t-${r}`"><span class="tn mono">{{ tally[r] }}</span> {{ LABEL[r] }}</li>
          </ul>
          <div class="done-actions">
            <RouterLink to="/stats" class="btn">See learning stats</RouterLink>
            <RouterLink to="/" class="btn btn--primary">Back to Today</RouterLink>
          </div>
        </div>
        <div v-else class="state-box">
          <p class="done-h">Nothing to review right now.</p>
          <p v-if="isOwner">Cards come due on FSRS's schedule, and new ones arrive once you approve them in <RouterLink to="/triage">Triage</RouterLink>. Stale and flagged cards never appear here.</p>
          <p v-else>Cards come due on FSRS's schedule, and new ones arrive once the estate owner approves them. Your schedule is your own.</p>
          <p class="back-link"><RouterLink to="/" class="btn">Back to Today</RouterLink></p>
        </div>
      </StateBlock>
    </div>

    <div v-else class="body">
      <section class="card" aria-label="Card">
        <div class="pills">
          <span v-if="card.item.kind" class="pill pill--amber">{{ kindLabel(card.item.kind) }}</span>
          <span v-if="card.item.concept && !narrow" class="pill">Concept · {{ card.item.concept }}</span>
          <span class="pill">{{ card.item.service }}<template v-if="!narrow"> · {{ card.item.domain }}</template></span>
          <span v-if="card.new" class="pill pill--info">New</span>
        </div>

        <h1 class="q">{{ card.item.prompt }}</h1>

        <div v-if="!(narrow && revealed)" class="answer-in">
          <label for="ans" class="lbl">Your answer (optional — typing it makes recall stronger)</label>
          <textarea id="ans" v-model="answer" rows="3" :readonly="revealed" :aria-readonly="revealed"></textarea>
        </div>

        <button v-if="!revealed && !narrow" type="button" class="btn btn--primary show" @click="reveal">Show answer</button>

        <template v-if="revealed">
          <div class="answer panel-answer">
            <div class="eyebrow">Answer</div>
            <RichText :text="card.item.answer" />
            <div v-if="suggestion.state !== 'idle'" class="note" :role="suggestion.state === 'loading' || suggestion.state === 'waiting' ? 'status' : undefined">
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="#78A9FF" stroke-width="2" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 8v5M12 16h.01" /></svg>
              <div v-if="suggestion.state === 'done' && suggestion.rating">
                <strong>Grade suggestion · {{ LABEL[suggestion.rating] }}.</strong>
                {{ ' ' }}<span class="why">{{ suggestion.why }} You choose the rating — the model only suggests.</span>
              </div>
              <div v-else-if="suggestion.state === 'waiting'"><strong>Grade suggestion</strong> <span class="why">{{ jobStatusText({ state: 'waiting' }) }}. You can rate without it.</span></div>
              <div v-else-if="suggestion.state === 'loading'"><strong>Grade suggestion</strong> <span class="why">Comparing your answer with the card's…</span></div>
              <div v-else><strong>No grade suggestion this time.</strong> <span class="why">You choose the rating.</span></div>
            </div>
          </div>

          <button v-if="narrow" type="button" class="sheet-btn" @click="openSheet">
            <span>
              <span class="sb-path mono">{{ card.item.excerpt.path.split('/').pop() }} @{{ shortSha(card.item.excerpt.sha) }}</span>
              <span class="sb-sub"><span class="ok">{{ verified }} verified</span><template v-if="inferred"> · <span class="warn">{{ inferred }} inferred</span></template> · tap for source</span>
            </span>
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="#9BA5B3" stroke-width="2" aria-hidden="true"><path d="M6 15l6-6 6 6" /></svg>
          </button>

          <RatingButtons v-if="!narrow" :intervals="card.intervals" :suggested="suggestedRating" :disabled="busy" @rate="rate" />
          <p v-if="error" class="err" role="alert">{{ error }}</p>
          <div class="keys">
            <span v-if="!narrow">Keys 1–4 rate · Space reveals · </span>
            <RouterLink :to="discuss">Discuss this card</RouterLink>
            <template v-if="isOwner">
              ·
              <button type="button" class="linkbtn" :aria-expanded="flagging" @click="startFlag">Flag as wrong</button>
            </template>
          </div>
          <form v-if="flagging && isOwner" class="flag" @submit.prevent="flag">
            <label for="flag-reason" class="lbl">What is wrong with it? It leaves your deck and appears under Triage, Flagged.</label>
            <div class="flag-row">
              <input id="flag-reason" v-model="flagReason" type="text" autocomplete="off" />
              <button type="submit" class="btn btn--ghost" :disabled="busy || !flagReason.trim()">Flag it</button>
              <button type="button" class="btn btn--ghost" @click="flagging = false">Cancel</button>
            </div>
          </form>
        </template>
        <p v-else-if="error" class="err" role="alert">{{ error }}</p>
      </section>

      <aside v-if="!narrow" class="aside" aria-label="Grounding">
        <GroundingSection :item="card.item" intro>
          <template #footer>
            <div class="facts">
              <div class="fact-box"><div class="muted">Card history</div><div class="fv">{{ card.new ? 'New card' : historyText(card.history) }}</div></div>
              <div class="fact-box"><div class="muted">Written by</div><div class="fv">{{ writtenBy }}</div></div>
            </div>
          </template>
        </GroundingSection>
      </aside>

      <div v-if="narrow" class="pinned">
        <button v-if="!revealed" type="button" class="btn btn--primary pinned-show" @click="reveal">Show answer</button>
        <RatingButtons v-else compact :intervals="card.intervals" :suggested="suggestedRating" :disabled="busy" @rate="rate" />
      </div>

      <dialog v-if="narrow" ref="sheet" class="sheet" aria-label="Grounding" @click="sheetClick">
        <div class="sheet-in">
          <div class="sheet-bar">
            <span class="sheet-h">Source</span>
            <button type="button" class="btn btn--ghost" @click="sheet?.close()">Close</button>
          </div>
          <GroundingSection :item="card.item" intro>
            <template #footer>
              <div class="facts">
                <div class="fact-box"><div class="muted">Card history</div><div class="fv">{{ card.new ? 'New card' : historyText(card.history) }}</div></div>
                <div class="fact-box"><div class="muted">Written by</div><div class="fv">{{ writtenBy }}</div></div>
              </div>
            </template>
          </GroundingSection>
        </div>
      </dialog>
    </div>
  </div>
</template>

<style scoped>
.review {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 32px;
  border-bottom: 1px solid var(--line);
  background: var(--panel);
}
.head-left {
  display: flex;
  align-items: center;
  gap: 16px;
  flex-wrap: wrap;
}
.back {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--text-2);
}
.head-title {
  font-family: var(--font-heading);
  font-weight: 600;
  font-size: 16px;
}
.muted {
  color: var(--muted);
}
.bar {
  flex: 0 1 320px;
  height: 6px;
  background: var(--line-soft);
  border-radius: 3px;
  overflow: hidden;
}
.fill {
  height: 6px;
  background: var(--accent);
  width: 0;
}
.center {
  padding: 40px 24px;
  max-width: 720px;
  width: 100%;
  margin: 0 auto;
}
.done {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 28px;
}
.done-h {
  font-family: var(--font-heading);
  font-size: 26px;
  font-weight: 600;
  color: var(--text);
}
.done-p {
  color: var(--text-2);
}
.tally {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}
.tally li {
  padding: 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--panel);
}
.tn {
  display: block;
  font-size: 22px;
}
.t-again {
  color: #ffc9c2;
}
.t-hard {
  color: #ffe3b0;
}
.t-good {
  color: #e4dbff;
}
.t-easy {
  color: #bff2e4;
}
.done-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}
.back-link {
  margin-top: 14px;
}
.body {
  flex: 1;
  display: flex;
  flex-wrap: wrap;
}
.card {
  flex: 1 1 560px;
  min-width: 0;
  padding: 32px 40px;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.pills {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.pill {
  padding: 5px 10px;
  border-radius: 999px;
  background: var(--raised);
  color: var(--text-2);
  font-size: 12px;
}
.pill--amber {
  background: var(--amber-bg);
  color: var(--amber-fg);
  font-weight: 500;
}
.pill--info {
  background: var(--info-bg);
  color: var(--info-fg);
}
.q {
  max-width: 760px;
  font-family: var(--font-heading);
  font-size: 26px;
  line-height: 1.35;
  font-weight: 600;
}
.answer-in {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-width: 760px;
}
.lbl {
  color: var(--muted);
  font-size: 13px;
}
textarea,
input[type='text'] {
  background: var(--panel-2);
  color: var(--text);
  border: 1px solid var(--line);
  border-radius: 10px;
  padding: 12px 14px;
  font: inherit;
  resize: vertical;
}
.show {
  align-self: flex-start;
  padding: 14px 22px;
}
.panel-answer {
  max-width: 760px;
  background: var(--panel-2);
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 20px 22px;
  display: flex;
  flex-direction: column;
  gap: 12px;
  line-height: 1.6;
  font-size: 15px;
}
.note {
  display: flex;
  gap: 10px;
  align-items: flex-start;
  padding: 12px 14px;
  background: var(--note-bg);
  border: 1px solid var(--note-line);
  border-radius: 10px;
  line-height: 1.5;
}
.note svg {
  flex: none;
  margin-top: 1px;
}
.why {
  color: var(--text-2);
}
.card :deep(.rating) {
  max-width: 760px;
}
.keys {
  color: var(--muted);
  font-size: 12px;
}
.linkbtn {
  background: none;
  border: none;
  padding: 0;
  color: var(--accent);
  font-size: inherit;
}
.linkbtn:hover {
  color: var(--accent-hover);
}
.err {
  color: var(--bad-fg);
  font-size: 13px;
}
.flag {
  max-width: 760px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.flag-row {
  display: flex;
  gap: 8px;
}
.flag-row input {
  flex: 1;
  min-width: 0;
  padding: 8px 12px;
}
.aside {
  flex: 1 1 420px;
  max-width: 560px;
  min-width: 0;
  padding: 28px 32px;
  border-left: 1px solid var(--line);
  background: var(--panel);
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.facts {
  margin-top: auto;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  font-size: 12px;
}
.fact-box {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 10px;
}
.fv {
  margin-top: 4px;
}

/* Phone */
.phone .head {
  padding: 16px 16px 12px;
  border-bottom: none;
  background: transparent;
  flex-wrap: nowrap;
}
.phone .bar {
  flex: 1;
}
.close {
  width: 44px;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-2);
}
.count {
  font-size: 12px;
  color: var(--muted);
}
.phone .body {
  flex-direction: column;
  flex-wrap: nowrap;
  min-height: 0;
}
.phone .card {
  flex: 1 1 auto;
  padding: 4px 20px 12px;
  gap: 14px;
}
.phone .q {
  font-size: 20px;
  line-height: 1.4;
}
.phone .panel-answer {
  padding: 16px;
  gap: 10px;
  font-size: 14px;
  line-height: 1.55;
}
.phone .note {
  font-size: 13px;
}
.sheet-btn {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 12px 14px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--panel);
  color: var(--text);
  text-align: left;
}
.sb-path {
  display: block;
  font-size: 12px;
}
.sb-sub {
  display: block;
  color: var(--muted);
  font-size: 12px;
  margin-top: 3px;
}
.ok {
  color: var(--ok-fg);
}
.warn {
  color: var(--amber-fg);
}
.pinned {
  position: sticky;
  bottom: 0;
  padding: 12px 16px 24px;
  border-top: 1px solid var(--line);
  background: var(--panel);
}
.pinned-show {
  width: 100%;
  min-height: 60px;
  border-radius: 12px;
  font-size: 16px;
}
.sheet {
  width: 100%;
  max-width: none;
  margin: auto 0 0;
  padding: 0;
  border: none;
  border-top: 1px solid var(--line-strong);
  border-radius: 18px 18px 0 0;
  background: var(--panel);
  color: var(--text);
  max-height: 85vh;
  overflow-y: auto;
}
.sheet::backdrop {
  background: rgba(0, 0, 0, 0.55);
}
.sheet-in {
  padding: 16px 20px 28px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sheet-bar {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
.sheet-h {
  font-family: var(--font-heading);
  font-weight: 600;
}


@media (max-width: 899.98px) {
  .card {
    padding: 24px 20px;
  }
  .aside {
    max-width: none;
    border-left: none;
    border-top: 1px solid var(--line);
  }
}
</style>
