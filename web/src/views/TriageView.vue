<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError, errorText, jobStatusText, type Item, type TriageList, type TriageQueue } from '@/api'
import AppShell from '@/components/AppShell.vue'
import ChecksList from '@/components/ChecksList.vue'
import RichText from '@/components/RichText.vue'
import StateBlock from '@/components/StateBlock.vue'
import { kindLabel, modelName, shortSha } from '@/lib/format'
import { approveBlock, itemStatus } from '@/lib/triage'
import { useResource } from '@/state/resource'
import { isOwner, meStore, todayStore } from '@/state/shared'

const QUEUES: { id: TriageQueue; label: string }[] = [
  { id: 'proposed', label: 'Proposed' },
  { id: 'stale', label: 'Stale' },
  { id: 'flagged', label: 'Flagged' },
]
const EMPTY: Record<TriageQueue, string> = {
  proposed: 'Nothing is waiting for approval. New cards and facts show up here after a sync, or when you press "Learn this" on Today.',
  stale: 'No stale items. Every approved card still matches its source.',
  flagged: 'Nothing flagged. "Flag as wrong" in Review sends a card here.',
}

const route = useRoute()
const router = useRouter()

const queue = ref<TriageQueue>(QUEUES.some((q) => q.id === route.query.queue) ? (route.query.queue as TriageQueue) : 'proposed')
const list = useResource((signal) => api.triage(queue.value, undefined, signal))
const counts = ref<TriageList['counts'] | null>(null)
const items = ref<Item[]>([])
const selectedId = ref<string | null>(null)

const selected = computed(() => items.value.find((i) => i.id === selectedId.value) ?? items.value[0] ?? null)
const block = computed(() => (selected.value ? approveBlock(selected.value) : null))

const editing = ref(false)
const editPrompt = ref('')
const editAnswer = ref('')
const busy = ref<string | null>(null)
const message = ref<{ tone: 'error' | 'info'; text: string } | null>(null)

async function load() {
  await list.load()
  const d = list.data.value
  if (d) {
    items.value = d.items
    counts.value = d.counts
    if (!d.items.some((i) => i.id === selectedId.value)) selectedId.value = d.items[0]?.id ?? null
  }
}

// Triage is the owner's: a learner is never sent its 403, and the owner's
// first load waits for /me to say who this is.
watch(
  isOwner,
  (owner) => {
    if (owner) void load()
  },
  { immediate: true },
)
const learner = computed(() => meStore.data.value !== null && !isOwner.value)

watch(
  () => route.query.queue,
  (q) => {
    if (QUEUES.some((x) => x.id === q) && q !== queue.value) setQueue(q as TriageQueue, false)
  },
)

function setQueue(q: TriageQueue, push = true) {
  if (q === queue.value && items.value.length) return
  queue.value = q
  selectedId.value = null
  editing.value = false
  message.value = null
  items.value = []
  if (push) void router.replace({ query: { queue: q } })
  void load()
}

function select(i: Item) {
  selectedId.value = i.id
  editing.value = false
  message.value = null
}

/** Takes an item out of the open list and moves the selection to its neighbour. */
function removeItem(id: string) {
  const at = items.value.findIndex((i) => i.id === id)
  items.value = items.value.filter((i) => i.id !== id)
  if (counts.value) counts.value = { ...counts.value, [queue.value]: Math.max(0, counts.value[queue.value] - 1) }
  selectedId.value = items.value[Math.min(at, items.value.length - 1)]?.id ?? null
  editing.value = false
  void todayStore.load()
}

async function run(what: string, fn: (i: Item) => Promise<void>) {
  const i = selected.value
  if (!i || busy.value) return
  busy.value = what
  message.value = null
  try {
    await fn(i)
  } catch (e) {
    if (e instanceof ApiError && e.blocked) {
      message.value = { tone: 'error', text: e.message }
      // The API's refusal is the truth: show the item as blocked from now on.
      if (what === 'approve') i.state = 'blocked'
      if (what === 'approve' && !i.block_reason) i.block_reason = e.message
    } else {
      message.value = { tone: 'error', text: errorText(e) }
    }
  } finally {
    busy.value = null
  }
}

const approve = () => run('approve', async (i) => {
  await api.approve(i.id)
  removeItem(i.id)
})
const reject = () => run('reject', async (i) => {
  await api.reject(i.id)
  removeItem(i.id)
})
const reverify = () => run('reverify', async (i) => {
  await api.reverify(i.id)
  removeItem(i.id)
})
const regenerate = () => run('regenerate', async (i) => {
  const { job } = await api.regenerate(i.id)
  await api.pollJob(job.id, {
    intervalMs: 1500,
    onUpdate: (j) => {
      message.value = { tone: 'info', text: `Writing it again from the source: ${jobStatusText(j) || 'done'}` }
    },
  })
  message.value = null
  await load()
  void todayStore.load()
})

function startEdit() {
  const i = selected.value
  if (!i) return
  editPrompt.value = i.prompt
  editAnswer.value = i.answer
  editing.value = true
}
const saveEdit = () => run('edit', async (i) => {
  const updated = await api.edit(i.id, { prompt: editPrompt.value, answer: editAnswer.value })
  items.value = items.value.map((x) => (x.id === i.id ? updated : x))
  editing.value = false
})

const heading = (i: Item) => (i.type === 'fact' ? 'Fact' : 'Card')
const approveLabel = computed(() => (selected.value?.type === 'fact' ? 'Approve into Today' : 'Approve into deck'))
const canApprove = computed(() => queue.value !== 'stale')
const loading = computed(() => list.loading.value && !items.value.length)
</script>

<template>
  <AppShell>
    <div v-if="learner" class="state-box owner-only" role="status">
      <p class="owner-h">Triage is the estate owner's.</p>
      <p>Proposed, stale and flagged cards are approved here by the owner. Approved cards reach your deck on their own, and your progress on them is yours.</p>
    </div>
    <StateBlock v-else-if="!isOwner" :loading="meStore.loading.value || !meStore.error.value" :error="meStore.error.value" @retry="meStore.load()" />
    <template v-else>
      <header class="head">
        <div>
          <h1 class="h1">Triage</h1>
          <p class="lede">Nothing reaches your deck until it passes the grounding checks and you approve it. A card that can't cite its source is a failed card — it is never published.</p>
        </div>
        <div class="tabs" role="tablist" aria-label="Queue">
          <button
            v-for="q in QUEUES"
            :id="`tab-${q.id}`"
            :key="q.id"
            type="button"
            role="tab"
            class="tab"
            :class="{ on: queue === q.id }"
            :aria-selected="queue === q.id"
            aria-controls="triage-panel"
            :tabindex="queue === q.id ? 0 : -1"
            @click="setQueue(q.id)"
          >
            {{ q.label }}<template v-if="counts"> · {{ counts[q.id] }}</template>
          </button>
        </div>
      </header>

      <div id="triage-panel" role="tabpanel" :aria-labelledby="`tab-${queue}`">
        <StateBlock :loading="loading" :error="items.length ? null : list.error.value" :empty="!items.length" @retry="load">
          <template #empty>{{ EMPTY[queue] }}</template>
          <div class="split">
            <ul class="list" :aria-label="`${QUEUES.find((q) => q.id === queue)?.label} items`">
              <li v-for="i in items" :key="i.id">
                <button type="button" class="row" :class="{ sel: selected?.id === i.id }" :aria-current="selected?.id === i.id ? 'true' : undefined" @click="select(i)">
                  <span class="row-top">
                    <span>{{ heading(i) }}<template v-if="i.type === 'card' && i.kind"> · {{ kindLabel(i.kind) }}</template> · {{ i.service }}</span>
                    <span class="status" :class="`s-${itemStatus(i).tone}`">{{ itemStatus(i).label }}</span>
                  </span>
                  <span class="row-q">{{ i.prompt }}</span>
                  <span class="row-from">{{ i.excerpt?.path ? `${i.excerpt.source_id} @${shortSha(i.excerpt.sha)}` : i.origin }}</span>
                </button>
              </li>
            </ul>

            <section v-if="selected" class="detail" aria-labelledby="sel">
              <div class="pills">
                <span class="pill pill--info">{{ selected.type === 'fact' ? 'Fact' : kindLabel(selected.kind) || 'Card' }}</span>
                <span class="pill">{{ selected.service }} · {{ selected.domain }}</span>
                <span v-if="selected.origin" class="pill">from: {{ selected.origin }}</span>
              </div>

              <p v-if="selected.state === 'stale' && selected.stale_reason" class="reason reason--warn">Stale: {{ selected.stale_reason }}</p>
              <p v-if="selected.state === 'flagged' && selected.flag_reason" class="reason reason--bad">You flagged it: {{ selected.flag_reason }}</p>

              <template v-if="!editing">
                <h2 id="sel" class="sel-h">{{ selected.prompt }}</h2>
                <div class="answer"><RichText :text="selected.answer" /></div>
              </template>
              <form v-else class="edit" @submit.prevent="saveEdit">
                <label for="edit-prompt" class="lbl">{{ selected.type === 'fact' ? 'Fact' : 'Question' }}</label>
                <textarea id="edit-prompt" v-model="editPrompt" rows="3"></textarea>
                <label for="edit-answer" class="lbl">{{ selected.type === 'fact' ? 'Why it matters' : 'Answer' }}</label>
                <textarea id="edit-answer" v-model="editAnswer" rows="5"></textarea>
                <p class="hint">Saving re-runs the deterministic checks.</p>
                <div class="edit-actions">
                  <button type="submit" class="btn btn--primary" :disabled="busy !== null || !editPrompt.trim() || !editAnswer.trim()">Save</button>
                  <button type="button" class="btn" @click="editing = false">Cancel</button>
                </div>
              </form>

              <p v-if="selected.excerpt?.path" class="src">
                Pinned to <span class="mono">{{ selected.excerpt.source_id }}/{{ selected.excerpt.path }} @{{ shortSha(selected.excerpt.sha) }}</span>
              </p>

              <div v-if="selected.checks.length">
                <h3 class="h3">Grounding checks</h3>
                <ChecksList :checks="selected.checks" />
              </div>

              <div class="actions">
                <button v-if="queue !== 'stale' && canApprove" type="button" class="btn btn--primary" :disabled="block !== null || busy !== null || editing" aria-describedby="approve-why" @click="approve">{{ approveLabel }}</button>
                <button v-if="queue === 'stale'" type="button" class="btn btn--primary" :disabled="busy !== null || editing" @click="reverify">Re-verify</button>
                <button type="button" class="btn" :disabled="busy !== null || editing" @click="startEdit">Edit</button>
                <button type="button" class="btn" :disabled="busy !== null || editing" @click="regenerate">Regenerate from source</button>
                <button type="button" class="btn" :disabled="busy !== null || editing" @click="reject">Reject</button>
                <span class="by">Proposed by {{ modelName(selected.written_by) }} · {{ selected.checked_by ? `checked by ${modelName(selected.checked_by)}` : 'not checked: blocked first' }}</span>
              </div>
              <p v-if="block && queue !== 'stale'" id="approve-why" class="reason reason--bad">Cannot be approved: {{ block }}</p>
              <p v-if="message" class="msg" :class="`msg--${message.tone}`" :role="message.tone === 'error' ? 'alert' : 'status'">{{ message.text }}</p>
            </section>
          </div>
        </StateBlock>
      </div>
    </template>
  </AppShell>
</template>

<style scoped>
.owner-only {
  max-width: 560px;
}
.owner-h {
  font-weight: 600;
  color: var(--text);
}
.head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: flex-end;
  gap: 16px;
}
.h1 {
  font-family: var(--font-heading);
  font-size: 30px;
  font-weight: 600;
}
.lede {
  margin-top: 6px;
  color: var(--muted);
  max-width: 680px;
  line-height: 1.5;
}
.tabs {
  display: flex;
  gap: 6px;
  padding: 4px;
  background: var(--panel-2);
  border: 1px solid var(--line);
  border-radius: 10px;
}
.tab {
  padding: 8px 14px;
  border-radius: 7px;
  border: none;
  background: transparent;
  color: var(--muted);
}
.tab.on {
  background: var(--raised);
  color: var(--text);
}
.split {
  display: flex;
  flex-wrap: wrap;
  gap: 20px;
  align-items: flex-start;
}
.list {
  flex: 1 1 360px;
  max-width: 440px;
  min-width: 0;
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.row {
  width: 100%;
  display: block;
  text-align: left;
  padding: 14px 16px;
  border-radius: 12px;
  background: var(--panel-2);
  border: 1px solid var(--line);
  color: var(--text);
}
.row:hover {
  border-color: var(--line-strong);
}
.row.sel {
  border: 2px solid var(--accent);
  padding: 13px 15px;
}
.row-top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
  color: var(--muted);
}
.status.s-ok {
  color: var(--ok-fg);
}
.status.s-warn {
  color: var(--amber-fg);
}
.status.s-bad {
  color: var(--bad-fg);
}
.row-q {
  display: block;
  margin-top: 6px;
  line-height: 1.45;
  font-weight: 500;
}
.row-from {
  display: block;
  margin-top: 6px;
  font-size: 12px;
  color: var(--muted);
  overflow-wrap: anywhere;
}
.detail {
  flex: 2 1 520px;
  min-width: 0;
  background: var(--panel-2);
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 22px 24px;
  display: flex;
  flex-direction: column;
  gap: 18px;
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
.pill--info {
  background: var(--info-bg);
  color: var(--info-fg);
  font-weight: 500;
}
.sel-h {
  font-family: var(--font-heading);
  font-size: 21px;
  line-height: 1.4;
  font-weight: 600;
}
.answer {
  background: var(--inset);
  border: 1px solid var(--line);
  border-radius: 10px;
  padding: 14px 16px;
  line-height: 1.6;
  color: var(--text-2);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.src {
  font-size: 12px;
  color: var(--muted);
  overflow-wrap: anywhere;
}
.h3 {
  margin: 0 0 10px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-2);
}
.actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  padding-top: 18px;
  border-top: 1px solid var(--line);
}
.by {
  margin-left: auto;
  align-self: center;
  color: var(--muted);
  font-size: 12px;
}
.reason {
  font-size: 13px;
  line-height: 1.5;
  padding: 10px 12px;
  border-radius: 10px;
}
.reason--warn {
  background: var(--amber-bg);
  color: var(--amber-fg);
}
.reason--bad {
  background: var(--bad-bg);
  color: var(--bad-fg);
}
.msg {
  font-size: 13px;
}
.msg--error {
  color: var(--bad-fg);
}
.msg--info {
  color: var(--text-2);
}
.edit {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.lbl {
  color: var(--muted);
  font-size: 13px;
}
.hint {
  color: var(--muted);
  font-size: 12px;
}
.edit textarea {
  background: var(--inset);
  color: var(--text);
  border: 1px solid var(--line);
  border-radius: 10px;
  padding: 12px 14px;
  resize: vertical;
}
.edit-actions {
  display: flex;
  gap: 10px;
}
</style>
