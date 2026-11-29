<script setup lang="ts">
import type { Item } from '@/api/types'
import ClaimList from './ClaimList.vue'
import GroundingPane from './GroundingPane.vue'

// "Grounded in": the pinned excerpt and the claims the answer makes. Used as the
// desktop's right-hand pane and inside the phone's bottom sheet.
defineProps<{ item: Item; intro?: boolean }>()
</script>

<template>
  <div class="gs">
    <div v-if="intro">
      <h2 class="h">Grounded in</h2>
      <p class="p">The card is pinned to this revision. If the source moves, the card goes stale.</p>
    </div>
    <GroundingPane v-if="item.excerpt && item.excerpt.text" :excerpt="item.excerpt" />
    <p v-else class="p">This item has no stored excerpt.</p>
    <div v-if="item.claims.length">
      <h3 class="h3">Claims in this answer</h3>
      <ClaimList :claims="item.claims" :citations="item.citations" />
    </div>
    <slot name="footer" />
  </div>
</template>

<style scoped>
.gs {
  display: flex;
  flex-direction: column;
  gap: 18px;
  flex: 1;
}
.h {
  font-family: var(--font-heading);
  font-size: 16px;
  font-weight: 600;
}
.p {
  margin-top: 4px;
  color: var(--muted);
  font-size: 13px;
}
.h3 {
  margin: 0 0 10px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-2);
}
</style>
