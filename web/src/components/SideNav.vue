<script setup lang="ts">
import { computed } from 'vue'
import DripLogo from './DripLogo.vue'
import EstatePill from './EstatePill.vue'
import { estateStore, isOwner, todayStore } from '@/state/shared'

const dueCount = computed(() => todayStore.data.value?.due.total)
const proposed = computed(() => todayStore.data.value?.triage.proposed)
const providers = computed(() => estateStore.data.value?.providers ?? [])
</script>

<template>
  <nav class="side" aria-label="Primary">
    <RouterLink to="/" class="brand" aria-label="CodeDrip, Today"><DripLogo /></RouterLink>
    <div class="pillrow"><EstatePill /></div>
    <RouterLink to="/" class="item" exact-active-class="on">Today</RouterLink>
    <RouterLink to="/stats" class="item" exact-active-class="on">Learning stats</RouterLink>
    <RouterLink to="/review" class="item" active-class="on">
      Review <span v-if="dueCount !== undefined" class="count count--due">{{ dueCount }}</span>
    </RouterLink>
    <RouterLink v-if="isOwner" to="/triage" class="item" active-class="on">
      Triage <span v-if="proposed !== undefined" class="count">{{ proposed }}</span>
    </RouterLink>
    <RouterLink :to="{ path: '/stats', hash: '#concepts' }" class="item" active-class="" exact-active-class="">Concepts</RouterLink>
    <RouterLink to="/chat" class="item" active-class="on">Chat</RouterLink>
    <RouterLink to="/estate" class="item" active-class="on">Estate &amp; sources</RouterLink>
    <ul v-if="providers.length" class="status" aria-label="Models">
      <li v-for="p in providers" :key="p.id">
        <span class="dot" :class="{ down: !p.up }" aria-hidden="true"></span>
        {{ p.label.replace('/', ' · ') }}<span class="sr-only">{{ p.up ? ', up' : ', down' }}</span>
      </li>
    </ul>
  </nav>
</template>

<style scoped>
.side {
  flex: 1 1 220px;
  max-width: 248px;
  padding: 20px 16px;
  border-right: 1px solid var(--line);
  display: flex;
  flex-direction: column;
  gap: 4px;
  background: var(--panel);
}
.brand {
  padding: 4px 8px 18px;
}
.pillrow {
  margin: 0 0 14px;
}
.item {
  display: flex;
  justify-content: space-between;
  padding: 10px 12px;
  border-radius: 8px;
  color: var(--text-2);
}
.item:hover {
  background: rgba(238, 242, 236, 0.05);
  color: var(--text);
}
.item.on {
  background: var(--raised);
  color: var(--text);
  font-weight: 600;
}
.count {
  font-family: var(--font-code);
  color: var(--muted);
  font-weight: 400;
}
.count--due {
  color: var(--accent);
}
.status {
  margin: auto 0 0;
  padding: 12px;
  list-style: none;
  border: 1px solid var(--line);
  border-radius: 10px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
  color: var(--muted);
}
.status li {
  display: flex;
  align-items: center;
  gap: 8px;
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 4px;
  background: #4cc2a8;
}
.dot.down {
  background: var(--faint);
}
</style>
