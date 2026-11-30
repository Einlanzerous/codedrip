<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api, ApiError, errorText, type FactItem } from '@/api'
import DripLogo from '@/components/DripLogo.vue'
import EstatePill from '@/components/EstatePill.vue'
import IndexCard from '@/components/IndexCard.vue'
import StateBlock from '@/components/StateBlock.vue'
import TopNav from '@/components/TopNav.vue'
import { useNarrow } from '@/composables/useNarrow'
import { longDate, pct, relativeTime, shortSha, weekday } from '@/lib/format'
import { useResource } from '@/state/resource'
import { isOwner, todayStore } from '@/state/shared'

const narrow = useNarrow()
const today = todayStore.data
const service = ref('All')

const factsRes = useResource((signal) => api.facts(service.value === 'All' ? undefined : service.value, signal))
const facts = computed(() => factsRes.data.value?.items ?? [])

const index = ref(0)
const flipped = ref(false)
const dir = ref<'n' | 'p' | null>(null)
const tick = ref(0)

const fact = computed<FactItem | null>(() => facts.value[index.value] ?? null)
const paper = computed(() => index.value % 4)

onMounted(() => {
  void todayStore.load()
  void factsRes.load()
})

watch(service, async () => {
  index.value = 0
  flipped.value = false
  dir.value = 'n'
  tick.value++
  await factsRes.load()
})

function step(by: 1 | -1) {
  const n = facts.value.length
  if (n < 2) return
  index.value = (index.value + by + n) % n
  flipped.value = false
  dir.value = by === 1 ? 'n' : 'p'
  tick.value++
}

// ---- learn: the fact becomes a proposed card that goes through Triage ----
const learnState = ref<Record<string, 'busy' | 'added'>>({})
const learnError = ref('')

const learnLabel = computed(() => {
  const f = fact.value
  if (!f) return 'Learn this · add to deck'
  const s = learnState.value[f.id] ?? (f.learned ? 'added' : undefined)
  if (s === 'added') return 'Added — first review tomorrow'
  if (s === 'busy') return 'Adding…'
  return 'Learn this · add to deck'
})
const learnDisabled = computed(() => !fact.value || (learnState.value[fact.value.id] ?? (fact.value.learned ? 'added' : undefined)) !== undefined)

async function learn() {
  const f = fact.value
  if (!f) return
  learnError.value = ''
  learnState.value = { ...learnState.value, [f.id]: 'busy' }
  const revert = () => {
    const rest = { ...learnState.value }
    delete rest[f.id]
    learnState.value = rest
  }
  try {
    const { job } = await api.learn(f.id)
    learnState.value = { ...learnState.value, [f.id]: 'added' }
    void todayStore.load()
    // No job: the fact already has its card (someone asked first), and it is
    // in this deck as soon as it is approved.
    if (!job) return
    // The card is being written in the background; say so only if it fails.
    api.pollJob(job.id, { intervalMs: 1500 }).then(
      () => void todayStore.load(),
      (e: unknown) => {
        revert()
        learnError.value = `The card could not be written: ${errorText(e)}`
      },
    )
  } catch (e) {
    if (e instanceof ApiError && e.code === 'conflict') {
      learnState.value = { ...learnState.value, [f.id]: 'added' }
      return
    }
    revert()
    learnError.value = errorText(e)
  }
}

// ---- header copy ----
const eyebrow = computed(() => {
  const t = today.value
  if (!t) return ''
  const n = t.services.length
  return `${weekday(t.date)} · ${t.fact_count} facts from ${n} ${n === 1 ? 'service' : 'services'}`
})

const readyLine = computed(() => {
  const d = today.value?.due
  if (!d) return ''
  const bits = [`About ${d.minutes} minutes`]
  if (d.focus.length) bits.push(`mostly ${d.focus.join(' and ')}`)
  if (d.stale > 0) bits.push(`${d.stale} need a re-check first`)
  return bits.join(' · ')
})

const source = computed(() => {
  const e = fact.value?.excerpt
  return e ? `${e.path} @${shortSha(e.sha)}` : ''
})
const inferred = computed(() => fact.value?.claims.filter((c) => c.status === 'inferred').length ?? 0)

const recentRows = computed(() => today.value?.recent.slice(0, 3) ?? [])
</script>

<template>
  <!-- Phone: the summary layout of PhoneToday. -->
  <div v-if="narrow" class="phone">
    <div class="phone-top">
      <DripLogo :size="20" />
      <EstatePill />
    </div>
    <StateBlock :loading="!today && todayStore.loading.value" :error="today ? null : todayStore.error.value" @retry="todayStore.load()">
      <template v-if="today">
        <div>
          <div class="date">{{ longDate(today.date) }}</div>
          <h1 class="phone-h1">{{ today.due.total }} cards due</h1>
          <div class="sub">
            About {{ today.due.minutes }} minutes<template v-if="today.recall_30d !== null"> · {{ pct(today.recall_30d) }} recall this month</template>
          </div>
        </div>
        <RouterLink to="/review" class="start">Start review</RouterLink>
        <div class="tiles">
          <div class="tile"><div class="num">{{ today.due.review }}</div><div class="lbl">review</div></div>
          <div class="tile"><div class="num">{{ today.due.new }}</div><div class="lbl">new</div></div>
          <div class="tile tile--warn"><div class="num num--warn">{{ today.due.stale }}</div><div class="lbl">stale</div></div>
        </div>
        <section v-if="today.fading.length" aria-labelledby="weak">
          <h2 id="weak" class="weak-h">Fading fastest</h2>
          <ul class="weak">
            <li v-for="w in today.fading" :key="w.concept" class="weak-row">
              <div class="weak-top"><span class="weak-name">{{ w.concept }}</span><span class="weak-pct mono">{{ pct(w.recall) }}</span></div>
              <div class="weak-where">{{ w.services.join(' · ') }}</div>
            </li>
          </ul>
        </section>
        <p v-if="today.fact_count === 0 && isOwner" class="sub">No facts yet. Add sources in <RouterLink to="/estate">Estate</RouterLink>, then approve what is proposed in <RouterLink to="/triage">Triage</RouterLink>.</p>
        <p v-else-if="today.fact_count === 0" class="sub">No facts yet. They show up here once the estate owner approves them.</p>
        <p class="more"><template v-if="isOwner"><RouterLink to="/triage">Triage <span class="mono">{{ today.triage.proposed }}</span></RouterLink> · </template><RouterLink to="/estate">Estate</RouterLink></p>
      </template>
    </StateBlock>
  </div>

  <!-- Desktop: the Today frame. -->
  <div v-else class="today">
    <TopNav />
    <main class="main">
      <StateBlock :loading="!today && todayStore.loading.value" :error="today ? null : todayStore.error.value" @retry="todayStore.load()">
        <template v-if="today">
          <div class="hero">
            <div class="eyebrow mono">{{ eyebrow }}</div>
            <h1 class="title">Things your estate knows<br />that you might not.</h1>
          </div>

          <template v-if="today.fact_count === 0">
            <div class="state-box deck-empty">
              <p class="empty-h">No facts yet.</p>
              <p v-if="isOwner">Nothing has been approved, so there is nothing to show. Point CodeDrip at sources in <RouterLink to="/estate">Estate</RouterLink>, then approve what it proposes in <RouterLink to="/triage">Triage</RouterLink>.</p>
              <p v-else>Nothing has been approved yet. Facts show up here once the estate owner approves them.</p>
            </div>
          </template>
          <template v-else>
            <div class="chips" role="group" aria-label="Filter by service">
              <button type="button" class="chip" :class="{ on: service === 'All' }" :aria-pressed="service === 'All'" @click="service = 'All'">
                All <span class="n mono">{{ today.fact_count }}</span>
              </button>
              <button v-for="s in today.services" :key="s.name" type="button" class="chip" :class="{ on: service === s.name }" :aria-pressed="service === s.name" @click="service = s.name">
                {{ s.name }} <span class="n mono">{{ s.count }}</span>
              </button>
            </div>

            <div class="deck">
              <StateBlock :loading="factsRes.loading.value && !fact" :error="fact ? null : factsRes.error.value" :empty="!fact" @retry="factsRes.load()">
                <template #empty>No approved facts for {{ service }} yet.</template>
                <template v-if="fact">
                  <IndexCard
                    :front="fact.prompt"
                    :back="fact.answer"
                    :service="fact.service"
                    :domain="fact.domain"
                    :position="`${index + 1} / ${facts.length}`"
                    :source="source"
                    :inferred="inferred"
                    :paper="paper"
                    :flipped="flipped"
                    :deal="tick === 0 ? null : dir"
                    :deal-key="tick"
                    @flip="flipped = !flipped"
                  />
                </template>
              </StateBlock>
            </div>

            <div class="controls">
              <button type="button" class="round" aria-label="Previous fact" :disabled="facts.length < 2" @click="step(-1)">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M15 18l-6-6 6-6" /></svg>
              </button>
              <button type="button" class="learn" :disabled="learnDisabled" @click="learn">{{ learnLabel }}</button>
              <button type="button" class="round" aria-label="Next fact" :disabled="facts.length < 2" @click="step(1)">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M9 18l6-6-6-6" /></svg>
              </button>
            </div>
            <p v-if="learnError" class="learn-err" role="alert">{{ learnError }}</p>
          </template>

          <section class="ready" aria-label="Start learning">
            <div class="ready-text">
              <div v-if="today.due.total > 0" class="ready-h">{{ today.due.total }} {{ today.due.total === 1 ? 'card is' : 'cards are' }} ready when you are.</div>
              <div v-else class="ready-h">Nothing is due right now.</div>
              <div class="ready-sub">
                <template v-if="today.due.total > 0">{{ readyLine }}</template>
                <template v-else-if="isOwner">New cards show up here once you approve them in Triage.</template>
                <template v-else>New cards show up here once the estate owner approves them.</template>
              </div>
            </div>
            <div class="ready-actions">
              <RouterLink to="/stats" class="btn">See learning stats</RouterLink>
              <RouterLink v-if="today.due.total > 0" to="/review" class="btn btn--primary">Start learning</RouterLink>
              <RouterLink v-else-if="isOwner" to="/triage" class="btn btn--primary">Open Triage</RouterLink>
            </div>
          </section>

          <section v-if="recentRows.length" class="recent" aria-labelledby="recent-h">
            <h2 id="recent-h" class="eyebrow recent-h">New this week, from merges and config changes</h2>
            <ul class="recent-grid">
              <li v-for="(r, i) in recentRows" :key="i" class="recent-card">
                <div class="recent-meta mono">{{ r.service }} · {{ relativeTime(r.at) }}</div>
                <div class="recent-text">{{ r.text }}</div>
              </li>
            </ul>
          </section>
        </template>
      </StateBlock>
    </main>
  </div>
</template>

<style scoped>
.today {
  flex: 1;
  display: flex;
  flex-direction: column;
}
.main {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 26px;
  padding: 24px 24px 40px;
}
.hero {
  text-align: center;
  max-width: 680px;
}
.eyebrow.mono {
  font-family: var(--font-code);
  font-size: 12px;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--muted);
}
.title {
  margin-top: 10px;
  font-family: var(--font-heading);
  font-size: 40px;
  line-height: 1.15;
  font-weight: 600;
}
.chips {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
  max-width: 900px;
}
.chip {
  padding: 8px 14px;
  border-radius: 999px;
  font-size: 13px;
  background: var(--panel-2);
  color: var(--text-2);
  border: 1px solid var(--line);
}
.chip:hover:not(.on) {
  border-color: var(--line-strong);
  color: var(--text);
}
.chip.on {
  background: var(--accent);
  color: var(--on-accent);
  border-color: var(--accent);
  font-weight: 600;
}
.chip .n {
  font-size: 11px;
  opacity: 0.75;
}
.deck {
  width: 100%;
  max-width: 640px;
  display: flex;
  justify-content: center;
}
.deck-empty {
  width: 100%;
  max-width: 640px;
}
.empty-h {
  font-family: var(--font-heading);
  font-size: 20px;
  font-weight: 600;
  color: var(--text);
  margin-bottom: 6px;
}
.controls {
  display: flex;
  align-items: center;
  gap: 14px;
}
.round {
  width: 48px;
  height: 48px;
  border-radius: 24px;
  border: 1px solid var(--line);
  background: var(--panel-2);
  color: var(--text);
  display: flex;
  align-items: center;
  justify-content: center;
}
.round:hover:not(:disabled) {
  border-color: var(--line-strong);
}
.round:disabled {
  opacity: 0.4;
}
.learn {
  padding: 13px 18px;
  border-radius: 999px;
  border: 1px solid var(--accent-bd);
  background: var(--accent-bg);
  color: var(--accent-fg);
}
.learn:hover:not(:disabled) {
  border-color: var(--accent);
}
.learn:disabled {
  opacity: 0.85;
}
.learn-err {
  margin-top: -14px;
  color: var(--bad-fg);
  font-size: 13px;
}
.ready {
  width: 100%;
  max-width: 900px;
  margin-top: 8px;
  padding: 20px 24px;
  border-radius: 18px;
  background: var(--panel-2);
  border: 1px solid var(--line);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.ready-text {
  min-width: 0;
}
.ready-h {
  font-family: var(--font-heading);
  font-size: 20px;
  font-weight: 600;
}
.ready-sub {
  color: var(--muted);
  margin-top: 4px;
}
.ready-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}
.ready-actions .btn {
  border-radius: 12px;
}
.recent {
  width: 100%;
  max-width: 900px;
}
.recent-h {
  margin-bottom: 10px;
}
.recent-grid {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
.recent-card {
  padding: 14px 16px;
  border-radius: 14px;
  background: var(--panel);
  border: 1px solid var(--line-soft);
  line-height: 1.45;
}
.recent-meta {
  font-size: 11px;
  color: var(--muted);
}
.recent-text {
  margin-top: 6px;
}

/* Phone */
.phone {
  flex: 1;
  padding: 24px 20px 16px;
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.phone-top {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
}
.date {
  color: var(--muted);
  font-size: 13px;
}
.phone-h1 {
  margin-top: 4px;
  font-family: var(--font-heading);
  font-size: 26px;
  font-weight: 600;
}
.sub {
  color: var(--muted);
  margin-top: 4px;
  line-height: 1.5;
}
.start {
  display: block;
  text-align: center;
  padding: 16px;
  border-radius: 14px;
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
  font-size: 16px;
}
.start:hover {
  color: var(--on-accent);
  background: var(--accent-hover);
}
.tiles {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}
.tile {
  padding: 12px;
  border-radius: 12px;
  background: var(--panel-2);
  border: 1px solid var(--line);
}
.tile--warn {
  border-color: var(--amber-line);
}
.num {
  font-family: var(--font-heading);
  font-size: 22px;
  font-weight: 600;
}
.num--warn {
  color: var(--amber-fg);
}
.lbl {
  color: var(--muted);
  font-size: 12px;
}
.weak-h {
  margin-bottom: 10px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-2);
}
.weak {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.weak-row {
  padding: 12px 14px;
  border-radius: 12px;
  background: var(--panel-2);
  border: 1px solid var(--line);
}
.weak-top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
}
.weak-name {
  font-weight: 500;
}
.weak-pct {
  font-size: 12px;
  color: var(--amber-fg);
}
.weak-where {
  color: var(--muted);
  font-size: 12px;
  margin-top: 3px;
}
.more {
  color: var(--muted);
  font-size: 13px;
}

@media (max-width: 899.98px) {
  .recent-grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .title {
    font-size: 32px;
  }
}
</style>
