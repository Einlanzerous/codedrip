<script setup lang="ts">
import SideNav from './SideNav.vue'
import { useNarrow } from '@/composables/useNarrow'

// The sidebar layout of the Stats, Triage and Estate frames. Below the phone
// breakpoint the sidebar gives way to the bottom tab bar the app renders.
const narrow = useNarrow()
</script>

<template>
  <div class="shell">
    <SideNav v-if="!narrow" />
    <main class="main"><slot /></main>
  </div>
</template>

<style scoped>
.shell {
  flex: 1;
  display: flex;
  flex-wrap: wrap;
  min-height: 100%;
}
.main {
  flex: 999 1 560px;
  min-width: 0;
  padding: 28px 36px 40px;
  display: flex;
  flex-direction: column;
  gap: 24px;
}
@media (max-width: 699.98px) {
  .main {
    padding: 20px 16px 28px;
  }
}
</style>
