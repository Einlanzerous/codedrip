<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import BottomTabs from '@/components/BottomTabs.vue'
import { useNarrow } from '@/composables/useNarrow'
import { startShared } from '@/state/shared'

startShared()
const narrow = useNarrow()
const route = useRoute()
// Review on a phone pins its own rating bar to the bottom instead of the tab bar.
const tabs = computed(() => narrow.value && route.meta.tabs !== false)
</script>

<template>
  <div class="app chalk">
    <div class="page"><RouterView /></div>
    <BottomTabs v-if="tabs" />
  </div>
</template>

<style scoped>
.app {
  min-height: 100vh;
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
}
.page {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
</style>
