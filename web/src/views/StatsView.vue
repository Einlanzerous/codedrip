<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, errorText, jobStatusText, type GapEntry } from '@/api'
import AppShell from '@/components/AppShell.vue'
import StateBlock from '@/components/StateBlock.vue'
import { pct, relativeTime, shortSha } from '@/lib/format'
import { useResource } from '@/state/resource'
import { isOwner, todayStore } from '@/state/shared'

const stats = useResource((signal) => api.stats(signal))
const data = stats.data

onMounted(() => {
  void stats.load()
  void todayStore.load()
})

const minutes = computed(() => todayStore.data.value?.due.minutes)

// The mastery grid's thresholds and legend, as in the frame.
type Tier = 'solid' | 'shaky' | 'fading' | 'gap'
function tier(v: number | null): Tier {
  if (v === null) return 'gap'
  if (v >= 0.85) return 'solid'
  if (v >= 0.6) return 'shaky'
  return 'fading'
}
const tierWord: Record<Tier, string> = { solid: 'solid', shaky: 'shaky', fading: 'fading', gap: 'gap' }

const authorship = computed(() =>
  (data.value?.authorship ?? [])
    .filter((a) => a.total_commits > 0)
    .map((a) => ({ ...a, share: a.ai_commits / a.total_commits }))
    .sort((a, b) => b.share - a.share),
)

// ---- "Propose cards" on a flagged gap ----
const proposing = ref<Record<string, string>>({})
async function propose(g: GapEntry) {
  proposing.value = { ...proposing.value, [g.topic]: 'Asking…' }
  try {
    const { jobs } = await api.propose({ topic: g.topic })
    const first = jobs[0]
    if (!first) throw new Error('nothing was started')
    await api.pollJob(first.id, {
      intervalMs: 1500,
      onUpdate: (j) => {
        proposing.value = { ...proposing.value, [g.topic]: jobStatusText(j) || 'Asking…' }
      },
    })
    proposing.value = { ...proposing.value, [g.topic]: 'Proposed: see Triage' }
    void todayStore.load()
  } catch (e) {
    proposing.value = { ...proposing.value, [g.topic]: errorText(e) }
  }
}
</script>

<template>
  <AppShell>
    <StateBlock :loading="!data && stats.loading.value" :error="data ? null : stats.error.value" @retry="stats.load()">
      <template v-if="data">
        <header class="head">
          <div>
            <RouterLink to="/" class="back">← Back to the estate</RouterLink>
            <h1 class="h1">Learning stats</h1>
          </div>
          <div class="head-actions">
            <RouterLink to="/chat" class="btn">Ask about the estate</RouterLink>
            <RouterLink to="/review" class="btn btn--primary">
              Start review · {{ data.due.total }} due<template v-if="minutes !== undefined"> · ~{{ minutes }} min</template>
            </RouterLink>
          </div>
        </header>

        <section class="tiles" aria-label="Summary">
          <div class="tile">
            <div class="t-l">Due today</div>
            <div class="t-n">{{ data.due.total }}</div>
            <div class="t-s">{{ data.due.review }} review · {{ data.due.new }} new</div>
          </div>
          <div class="tile">
            <div class="t-l">Recall rate, 30 days</div>
            <div class="t-n">{{ pct(data.recall_30d) }}</div>
            <div class="t-s">{{ data.recall_30d === null ? 'no reviews yet' : `target ${pct(data.target_recall)} (FSRS)` }}</div>
          </div>
          <div class="tile">
            <div class="t-l">Concepts tracked</div>
            <div class="t-n">{{ data.concepts }}</div>
            <div class="t-s">across {{ data.services }} {{ data.services === 1 ? 'service' : 'services' }}</div>
          </div>
          <div class="tile tile--warn">
            <div class="t-l t-l--warn">Stale cards</div>
            <div class="t-n">{{ data.stale }}</div>
            <div class="t-s">their source changed</div>
          </div>
        </section>

        <div class="cols">
          <section id="concepts" class="panel grid-panel" aria-labelledby="mtx">
            <div class="panel-head">
              <h2 id="mtx" class="h-section">How well you know your estate</h2>
              <span class="cap">average recall chance per service × domain · dashed = no cards yet</span>
            </div>
            <p v-if="!data.grid.length" class="none">No approved cards yet, so there is nothing to grade.<template v-if="isOwner"> Approve some in <RouterLink to="/triage">Triage</RouterLink>.</template></p>
            <div v-else class="scroll">
              <table class="grid">
                <thead>
                  <tr>
                    <td></td>
                    <th v-for="d in data.domains" :key="d" scope="col">{{ d }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="r in data.grid" :key="r.service">
                    <th scope="row" class="svc">{{ r.service }}</th>
                    <td v-for="(v, i) in r.cells" :key="i">
                      <span class="cell mono" :class="`c-${tier(v)}`">{{ v === null ? 'gap' : pct(v) }}<span class="sr-only"> ({{ tierWord[tier(v)] }}) in {{ data.domains[i] }}</span></span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <ul class="legend" aria-label="Legend">
              <li><span class="sw sw-solid"></span>solid · 85%+</li>
              <li><span class="sw sw-shaky"></span>shaky · 60–85%</li>
              <li><span class="sw sw-fading"></span>fading · under 60%</li>
              <li><span class="sw sw-gap"></span>gap</li>
            </ul>
          </section>

          <div class="side">
            <section class="panel" aria-labelledby="drift">
              <h2 id="drift" class="h-section h-tight">Drift — re-verify before review</h2>
              <p class="sub">Cards are pinned to a source revision. These sources moved.</p>
              <p v-if="!data.drift.length" class="none">Nothing has drifted. Every card still matches its source.</p>
              <ul v-else class="drift">
                <li v-for="(d, i) in data.drift" :key="i" class="drift-row">
                  <div>
                    <div class="drift-path mono">{{ d.source_id }}/{{ d.path }}</div>
                    <div class="drift-meta">
                      {{ shortSha(d.old_sha) }} → {{ shortSha(d.new_sha) }} · {{ d.cards }} {{ d.cards === 1 ? 'card' : 'cards' }}<template v-if="d.concepts.length"> ({{ d.concepts.join(', ') }})</template>
                    </div>
                  </div>
                  <RouterLink v-if="isOwner" :to="{ path: '/triage', query: { queue: 'stale' } }" class="reverify">Re-verify</RouterLink>
                </li>
              </ul>
            </section>

            <section class="panel" aria-labelledby="gaps">
              <h2 id="gaps" class="h-section h-tight">Gaps you flagged yourself</h2>
              <p class="sub">Mined from transcripts: "I assume", "not sure how", "dumb question".</p>
              <p v-if="!data.gaps.length" class="none">Transcript mining is not connected yet, so there are no gaps to list. They will show up here once a transcript source is configured.</p>
              <ul v-else class="gaps">
                <li v-for="g in data.gaps" :key="g.topic" class="gap-row">
                  <div>
                    <div class="gap-t">{{ g.topic }}</div>
                    <div class="gap-m">{{ g.mentions }} {{ g.mentions === 1 ? 'mention' : 'mentions' }} · last {{ relativeTime(g.last_at) }}</div>
                    <div v-if="proposing[g.topic]" class="gap-m" role="status">{{ proposing[g.topic] }}</div>
                  </div>
                  <button v-if="isOwner" type="button" class="btn btn--ghost" :disabled="!!proposing[g.topic]" @click="propose(g)">Propose cards</button>
                </li>
              </ul>
            </section>

            <section class="panel" aria-labelledby="debt">
              <h2 id="debt" class="h-section h-tight">Code you own but didn't write</h2>
              <p class="sub">Share of commits with an AI co-author trailer. These repos get more code-reading cards.</p>
              <p v-if="!authorship.length" class="none">No commit history has been read yet.</p>
              <ul v-else class="debt">
                <li v-for="a in authorship" :key="a.source_id" class="debt-row">
                  <span class="debt-n">{{ a.service }}</span>
                  <span class="track" role="img" :aria-label="`${a.service}: ${pct(a.share)} of commits`"><span class="bar" :style="{ width: `${Math.round(a.share * 100)}%` }"></span></span>
                  <span class="debt-p mono">{{ pct(a.share) }}</span>
                </li>
              </ul>
            </section>
          </div>
        </div>
      </template>
    </StateBlock>
  </AppShell>
</template>

<style scoped>
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: 16px;
}
.back {
  color: var(--muted);
  font-size: 13px;
}
.h1 {
  margin-top: 4px;
  font-family: var(--font-heading);
  font-size: 32px;
  font-weight: 600;
}
.head-actions {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
.tiles {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
}
.tile {
  background: var(--panel-2);
  border: 1px solid var(--line);
  border-radius: 12px;
  padding: 16px 18px;
}
.tile--warn {
  border-color: var(--amber-line);
}
.t-l {
  color: var(--muted);
  font-size: 12px;
}
.t-l--warn {
  color: var(--amber-fg);
}
.t-n {
  font-family: var(--font-heading);
  font-size: 30px;
  font-weight: 600;
  margin-top: 6px;
}
.t-s {
  color: var(--muted);
  font-size: 12px;
}
.cols {
  display: flex;
  flex-wrap: wrap;
  gap: 20px;
  align-items: flex-start;
}
.grid-panel {
  flex: 3 1 560px;
  min-width: 0;
  padding: 20px;
}
.panel-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  margin-bottom: 14px;
}
.panel-head .h-section {
  font-size: 18px;
}
.cap {
  color: var(--muted);
  font-size: 12px;
}
.scroll {
  overflow-x: auto;
}
.grid {
  width: 100%;
  min-width: 640px;
  border-collapse: separate;
  border-spacing: 6px;
  margin: -6px;
}
.grid th {
  text-align: left;
  font-weight: 400;
}
.grid thead th {
  font-size: 12px;
  color: var(--muted);
  padding: 4px 2px;
}
.svc {
  font-weight: 500;
  padding: 10px 2px;
  white-space: nowrap;
  width: 170px;
}
.cell {
  display: block;
  border-radius: 8px;
  padding: 10px 8px;
  font-size: 12px;
  text-align: center;
}
.c-solid {
  background: #4cc2a8;
  color: #06231d;
  font-weight: 500;
}
.c-shaky {
  background: #2a5c55;
  color: var(--text);
}
.c-fading {
  background: #6e4b17;
  color: #ffe3b0;
}
.c-gap {
  border: 1px dashed var(--faint);
  color: var(--muted);
}
.legend {
  list-style: none;
  margin: 14px 0 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 16px;
  font-size: 12px;
  color: var(--muted);
}
.legend li {
  display: flex;
  align-items: center;
  gap: 6px;
}
.sw {
  width: 12px;
  height: 12px;
  border-radius: 3px;
}
.sw-solid {
  background: #4cc2a8;
}
.sw-shaky {
  background: #2a5c55;
}
.sw-fading {
  background: #6e4b17;
}
.sw-gap {
  border: 1px dashed var(--faint);
}
.side {
  flex: 2 1 340px;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.h-tight {
  margin-bottom: 4px;
}
.sub {
  margin: 0 0 12px;
  color: var(--muted);
  font-size: 13px;
}
.none {
  color: var(--text-2);
  font-size: 13px;
  line-height: 1.5;
}
.drift,
.gaps,
.debt {
  list-style: none;
  margin: 0;
  padding: 0;
}
.drift {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.drift-row {
  display: flex;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  background: var(--raised);
  border-radius: 10px;
}
.drift-path {
  font-size: 12px;
  overflow-wrap: anywhere;
}
.drift-meta {
  color: var(--muted);
  font-size: 12px;
  margin-top: 3px;
}
.reverify {
  align-self: center;
  font-size: 13px;
  flex: none;
}
.gaps {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.gap-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 0;
  border-bottom: 1px solid var(--line-soft);
}
.gap-t {
  font-weight: 500;
}
.gap-m {
  color: var(--muted);
  font-size: 12px;
  margin-top: 2px;
}
.debt-row {
  display: grid;
  grid-template-columns: 80px 1fr 44px;
  align-items: center;
  gap: 10px;
  margin: 6px 0;
}
.track {
  display: block;
  height: 8px;
  background: var(--line-soft);
  border-radius: 4px;
  overflow: hidden;
}
.bar {
  display: block;
  height: 8px;
  border-radius: 4px;
  background: #78a9ff;
}
.debt-p {
  font-size: 12px;
  text-align: right;
}
@media (max-width: 899.98px) {
  .tiles {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
