<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, errorText } from '@/api'
import AppShell from '@/components/AppShell.vue'
import StateBlock from '@/components/StateBlock.vue'
import { relativeTime, shortSha } from '@/lib/format'
import { estateStore, isOwner } from '@/state/shared'

const estate = estateStore.data

onMounted(() => void estateStore.load())

const tabs = computed(() => {
  const e = estate.value
  if (!e) return []
  return [{ id: e.id, title: e.title, url: null as string | null }, ...e.peers.map((p) => ({ id: p.id, title: p.title, url: p.url as string | null }))]
})

function pick(t: { url: string | null }) {
  if (t.url) window.location.assign(t.url)
}

const ROLES = [
  ['writer', 'Writes cards'],
  ['checker', 'Checks them'],
  ['grader', 'Suggests grades'],
  ['chat', 'Answers chat'],
] as const

// ---- Sync now ----
const syncing = ref(false)
const syncMsg = ref('')
const syncErr = ref('')
const timers: number[] = []

async function sync() {
  syncing.value = true
  syncErr.value = ''
  syncMsg.value = ''
  try {
    await api.syncSources()
    syncMsg.value = 'Sync started. Last-fetch times update as sources finish.'
    // The result shows up in sources[].synced_at, so look again shortly.
    for (const ms of [2500, 7000]) timers.push(window.setTimeout(() => void estateStore.load(), ms))
  } catch (e) {
    syncErr.value = errorText(e)
  } finally {
    syncing.value = false
  }
}
onBeforeUnmount(() => timers.forEach((t) => window.clearTimeout(t)))

const upProviders = computed(() => estate.value?.providers.filter((p) => p.up) ?? [])
</script>

<template>
  <AppShell>
    <StateBlock :loading="!estate && estateStore.loading.value" :error="estate ? null : estateStore.error.value" @retry="estateStore.load()">
      <template v-if="estate">
        <header class="head">
          <div>
            <h1 class="h1">Estate profile</h1>
            <p class="lede">Each estate is a separate store and a separate set of credentials. Nothing syncs between them — you install the same binary and point it at a different <code>estate.yaml</code>.</p>
          </div>
          <div class="tabs" role="tablist" aria-label="Estate">
            <button v-for="t in tabs" :key="t.id" type="button" role="tab" class="tab" :class="{ on: !t.url }" :aria-selected="!t.url" @click="pick(t)">{{ t.title }}</button>
          </div>
        </header>

        <section class="panel" aria-label="Data boundary">
          <h2 class="h-section flow-h">Where your data goes</h2>
          <ol class="flow">
            <li class="step">
              <div class="step-t">Sources</div>
              <div class="step-s">read-only credentials · read at a pinned SHA · {{ estate.sources.length }} configured</div>
            </li>
            <li class="arrow" aria-hidden="true">→</li>
            <li class="step">
              <div class="step-t">Redaction</div>
              <div class="step-s">{{ estate.redaction.classes.join(', ') }}<template v-if="estate.redaction.deny_hosts"> · {{ estate.redaction.deny_hosts }} hostnames on the deny-list</template></div>
            </li>
            <li class="arrow" aria-hidden="true">→</li>
            <li class="step">
              <div class="step-t">Local store</div>
              <div class="step-s">SQLite · <span class="mono">{{ estate.store }}</span></div>
            </li>
            <li class="arrow" aria-hidden="true">→</li>
            <li class="step step--model">
              <div class="step-t">Model</div>
              <div class="step-s step-s--model">
                <template v-if="upProviders.length">{{ upProviders.map((p) => `${p.label} (up to ${p.max_sensitivity})`).join(' · ') }}</template>
                <template v-else>No allowed model is up: jobs queue until one is.</template>
              </div>
            </li>
          </ol>
        </section>

        <div class="cols">
          <section class="panel src-panel" aria-labelledby="src">
            <div class="src-head">
              <h2 id="src" class="h-section">Sources</h2>
              <button v-if="isOwner" type="button" class="btn btn--ghost" :disabled="syncing" @click="sync">{{ syncing ? 'Starting…' : 'Sync now' }}</button>
            </div>
            <p v-if="syncMsg" class="msg" role="status">{{ syncMsg }}</p>
            <p v-if="syncErr" class="msg msg--err" role="alert">{{ syncErr }}</p>
            <p v-if="!estate.sources.length" class="none">No sources are configured. Add them to <code>estate.yaml</code> and restart.</p>
            <div v-else class="scroll">
              <table class="tbl">
                <thead>
                  <tr><th scope="col">Source</th><th scope="col">Adapter</th><th scope="col">Location</th><th scope="col">Sensitivity</th><th scope="col">Last fetch</th></tr>
                </thead>
                <tbody>
                  <tr v-for="s in estate.sources" :key="s.id">
                    <th scope="row" class="name">{{ s.service || s.id }}</th>
                    <td class="mono ad">{{ s.kind }}<template v-if="s.pin"> @ {{ s.pin }}</template><template v-if="s.sha"> · {{ shortSha(s.sha) }}</template></td>
                    <td class="mono loc">{{ s.location }}</td>
                    <td><span class="sens" :class="`sens-${s.sensitivity}`">{{ s.sensitivity }}</span></td>
                    <td class="last">
                      {{ relativeTime(s.synced_at) }}
                      <span v-if="s.sync_error" class="sync-err">{{ s.sync_error }}</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </section>

          <div class="side">
            <section class="panel models" aria-labelledby="prov">
              <h2 id="prov" class="h-section">Models</h2>
              <p v-if="!estate.providers.length" class="none">No providers are configured.</p>
              <div v-for="p in estate.providers" :key="p.id" class="model">
                <div class="model-top">
                  <span class="model-n">{{ p.label }}</span>
                  <span :class="p.up ? 'up' : 'down'">{{ p.up ? 'connected' : 'not reachable' }}</span>
                </div>
                <div class="model-d mono">{{ p.kind }}<template v-if="p.detail"> · {{ p.detail }}</template></div>
                <div class="model-tags">
                  <span class="tag">up to {{ p.max_sensitivity }}</span>
                  <span v-if="p.web" class="tag tag--web">web research</span>
                </div>
              </div>
            </section>

            <section class="panel" aria-labelledby="rules">
              <h2 id="rules" class="h-section rules-h">Routing rules</h2>
              <dl class="roles">
                <template v-for="[k, label] in ROLES" :key="k">
                  <dt>{{ label }}</dt>
                  <dd class="mono">{{ estate.routing[k].join(' → ') || 'none' }}</dd>
                </template>
              </dl>
              <ol v-if="estate.routing.rules.length" class="rules">
                <li v-for="(r, i) in estate.routing.rules" :key="i">{{ r }}</li>
              </ol>
            </section>
          </div>
        </div>

        <section v-if="isOwner && estate.config_yaml" class="yaml" aria-label="estate.yaml">
          <div class="yaml-head mono"><span>{{ estate.config_path }}</span><span class="muted">secrets referenced, never stored</span></div>
          <pre class="yaml-body">{{ estate.config_yaml }}</pre>
        </section>
      </template>
    </StateBlock>
  </AppShell>
</template>

<style scoped>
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
  flex-wrap: wrap;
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
.flow-h {
  margin-bottom: 14px;
}
.flow {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: stretch;
  gap: 10px;
}
.step {
  flex: 1 1 150px;
  padding: 12px 14px;
  border-radius: 10px;
  background: var(--raised);
}
.step--model {
  background: var(--info-bg);
  border: 1px solid var(--info-line);
}
.step-t {
  font-weight: 600;
}
.step-s {
  color: var(--muted);
  font-size: 12px;
  margin-top: 4px;
  overflow-wrap: anywhere;
}
.step-s--model {
  color: var(--text-2);
}
.arrow {
  align-self: center;
  color: var(--faint);
}
.cols {
  display: flex;
  flex-wrap: wrap;
  gap: 20px;
  align-items: flex-start;
}
.src-panel {
  flex: 3 1 560px;
  min-width: 0;
}
.src-head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 10px;
  margin-bottom: 6px;
}
.msg {
  font-size: 12px;
  color: var(--text-2);
  margin-bottom: 6px;
}
.msg--err {
  color: var(--bad-fg);
}
.none {
  color: var(--text-2);
  line-height: 1.5;
}
.scroll {
  overflow-x: auto;
}
.tbl {
  width: 100%;
  border-collapse: collapse;
  min-width: 620px;
}
.tbl th,
.tbl td {
  text-align: left;
  padding: 11px 12px;
  border-bottom: 1px solid var(--line-soft);
  vertical-align: top;
}
.tbl thead th {
  font-size: 12px;
  font-weight: 500;
  color: var(--muted);
}
.tbl .name {
  font-weight: 500;
}
.ad,
.loc {
  font-size: 12px;
  color: var(--text-2);
}
.loc {
  overflow-wrap: anywhere;
}
.last {
  color: var(--muted);
}
.sync-err {
  display: block;
  color: var(--bad-fg);
  font-size: 12px;
  margin-top: 2px;
}
.sens {
  padding: 3px 9px;
  border-radius: 999px;
  font-size: 12px;
  background: var(--raised);
  color: var(--text-2);
}
.sens-internal {
  background: var(--info-bg);
  color: var(--info-fg);
}
.sens-private {
  background: var(--bad-bg);
  color: #ffc9c2;
}
.side {
  flex: 2 1 360px;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.models {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.models .h-section {
  margin-bottom: 4px;
}
.model {
  padding: 12px 14px;
  border-radius: 10px;
  background: var(--raised);
}
.model-top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
}
.model-n {
  font-weight: 600;
  overflow-wrap: anywhere;
}
.up {
  color: var(--ok-fg);
  font-size: 12px;
}
.down {
  color: var(--muted);
  font-size: 12px;
}
.model-d {
  font-size: 12px;
  color: var(--muted);
  margin-top: 6px;
  overflow-wrap: anywhere;
}
.model-tags {
  display: flex;
  gap: 6px;
  margin-top: 8px;
}
.tag {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--panel);
  color: var(--text-2);
}
.tag--web {
  background: var(--info-bg);
  color: var(--info-fg);
}
.rules-h {
  margin-bottom: 10px;
}
.roles {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 14px;
  margin: 0 0 12px;
  font-size: 12px;
}
.roles dt {
  color: var(--muted);
}
.roles dd {
  margin: 0;
  color: var(--text-2);
}
.rules {
  margin: 0;
  padding-left: 20px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  line-height: 1.5;
  color: var(--text-2);
}
.yaml {
  background: var(--inset);
  border: 1px solid var(--line);
  border-radius: 14px;
  overflow: hidden;
}
.yaml-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 16px;
  background: var(--panel-2);
  font-size: 12px;
}
.muted {
  color: var(--muted);
}
.yaml-body {
  margin: 0;
  padding: 16px;
  font-family: var(--font-code);
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--text-2);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
