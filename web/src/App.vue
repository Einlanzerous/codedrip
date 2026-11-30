<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import BottomTabs from '@/components/BottomTabs.vue'
import { useNarrow } from '@/composables/useNarrow'
import { SESSION_EXPIRED } from '@/api'
import { sessionExpired } from '@/state/session'
import { startShared } from '@/state/shared'

startShared()
const narrow = useNarrow()
const route = useRoute()
// Review on a phone pins its own rating bar to the bottom instead of the tab bar.
const tabs = computed(() => narrow.value && route.meta.tabs !== false)

function reload() {
  window.location.reload()
}
</script>

<template>
  <div class="app chalk">
    <!-- A 401 anywhere means every later request fails too: say so once,
         instead of a page of broken panels. -->
    <div v-if="sessionExpired" class="page expired">
      <div class="state-box" role="alert">
        <p>{{ SESSION_EXPIRED }}</p>
        <button type="button" class="btn btn--primary again" @click="reload">Reload</button>
      </div>
    </div>
    <template v-else>
      <div class="page"><RouterView /></div>
      <BottomTabs v-if="tabs" />
    </template>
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
.expired {
  align-items: center;
  justify-content: center;
  padding: 24px;
}
.again {
  margin-top: 12px;
}
</style>
