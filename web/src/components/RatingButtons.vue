<script setup lang="ts">
import type { Rating } from '@/api/types'
import { compactInterval } from '@/lib/format'
import { RATINGS } from '@/lib/keys'

// Again coral, Hard amber, Good violet, Easy teal. The interval under each label
// is what FSRS would schedule for that rating; the model never sets it.
defineProps<{
  intervals: Record<Rating, string>
  suggested?: Rating | null
  disabled?: boolean
  compact?: boolean
}>()
defineEmits<{ rate: [rating: Rating] }>()

const LABEL: Record<Rating, string> = { again: 'Again', hard: 'Hard', good: 'Good', easy: 'Easy' }
</script>

<template>
  <div class="rating" :class="{ compact }" role="group" aria-label="Rate your recall">
    <button
      v-for="(r, i) in RATINGS"
      :key="r"
      type="button"
      class="r"
      :class="[`r--${r}`, { suggested: suggested === r }]"
      :disabled="disabled"
      :aria-keyshortcuts="String(i + 1)"
      @click="$emit('rate', r)"
    >
      <span class="label">{{ LABEL[r] }}</span>
      <span class="next">{{ compact ? compactInterval(intervals[r]) : intervals[r] }}</span>
      <span v-if="suggested === r" class="sr-only"> (suggested)</span>
    </button>
  </div>
</template>

<style scoped>
.rating {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}
.r {
  padding: 14px 10px;
  border-radius: 10px;
  text-align: center;
  color: var(--fg);
  background: var(--bg);
  border: 1px solid var(--bd-soft);
}
.r:hover:not(:disabled) {
  border-color: var(--bd);
}
.r.suggested {
  border: 2px solid var(--bd);
  padding: 13px 9px;
}
.r--again {
  --bg: #3b1d1a;
  --bd: #f27b6e;
  --bd-soft: rgba(242, 123, 110, 0.4);
  --fg: #ffc9c2;
}
.r--hard {
  --bg: #3a2a10;
  --bd: #f2b544;
  --bd-soft: rgba(242, 181, 68, 0.4);
  --fg: #ffe3b0;
}
.r--good {
  --bg: #251c40;
  --bd: #b49cff;
  --bd-soft: rgba(180, 156, 255, 0.4);
  --fg: #e4dbff;
}
.r--easy {
  --bg: #12332c;
  --bd: #4cc2a8;
  --bd-soft: rgba(76, 194, 168, 0.4);
  --fg: #bff2e4;
}
.label {
  display: block;
  font-weight: 600;
}
.next {
  display: block;
  font-family: var(--font-code);
  font-size: 12px;
  margin-top: 4px;
  opacity: 0.85;
}
.compact {
  gap: 8px;
}
.compact .r {
  min-height: 60px;
  border-radius: 12px;
  padding: 10px 6px;
}
.compact .next {
  font-size: 11px;
  margin-top: 3px;
}
</style>
