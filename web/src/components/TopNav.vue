<script setup lang="ts">
import { computed } from 'vue'
import DripLogo from './DripLogo.vue'
import EstatePill from './EstatePill.vue'
import { isOwner, todayStore } from '@/state/shared'

const dueCount = computed(() => todayStore.data.value?.due.total)
const proposed = computed(() => todayStore.data.value?.triage.proposed)
</script>

<template>
  <header class="top">
    <div class="left">
      <RouterLink to="/" class="brand" aria-label="CodeDrip, Today"><DripLogo /></RouterLink>
      <EstatePill />
    </div>
    <nav class="nav" aria-label="Primary">
      <RouterLink to="/review" class="link">
        Review <span v-if="dueCount !== undefined" class="count count--due">{{ dueCount }}</span>
      </RouterLink>
      <RouterLink to="/stats" class="link">Stats</RouterLink>
      <RouterLink v-if="isOwner" to="/triage" class="link">
        Triage <span v-if="proposed !== undefined" class="count">{{ proposed }}</span>
      </RouterLink>
      <RouterLink to="/chat" class="link">Chat</RouterLink>
      <RouterLink to="/estate" class="link">Estate</RouterLink>
    </nav>
  </header>
</template>

<style scoped>
.top {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 32px;
}
.left {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
}
.nav {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  font-size: 13px;
}
.link {
  padding: 8px 12px;
  border-radius: 999px;
  color: var(--text-2);
}
.link:hover {
  background: rgba(238, 242, 236, 0.06);
  color: var(--text);
}
.count {
  font-family: var(--font-code);
  color: var(--muted);
}
.count--due {
  color: var(--accent);
}
</style>
