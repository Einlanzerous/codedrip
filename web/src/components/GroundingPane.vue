<script setup lang="ts">
import { computed } from 'vue'
import type { Excerpt } from '@/api/types'
import { splitQuote } from '@/lib/highlight'
import { shortSha } from '@/lib/format'

// The grounding pane: where the item is pinned (path, short SHA) and the fetched
// excerpt in mono, with the quote the item rests on marked.
const props = defineProps<{ excerpt: Excerpt }>()
const parts = computed(() => splitQuote(props.excerpt.text, props.excerpt.quote))
</script>

<template>
  <figure class="pane">
    <figcaption class="head mono">
      <span class="path">{{ excerpt.source_id }}/{{ excerpt.path }}</span>
      <span class="sha">@{{ shortSha(excerpt.sha) }}</span>
    </figcaption>
    <pre class="code"><template v-if="parts.quote">{{ parts.before }}<mark class="quote">{{ parts.quote }}</mark>{{ parts.after }}</template><template v-else>{{ excerpt.text }}</template></pre>
  </figure>
</template>

<style scoped>
.pane {
  margin: 0;
  border: 1px solid var(--line);
  border-radius: 12px;
  overflow: hidden;
}
.head {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 14px;
  background: var(--raised);
  font-size: 12px;
}
.path {
  min-width: 0;
  overflow-wrap: anywhere;
}
.sha {
  color: var(--accent);
  flex: none;
}
.code {
  margin: 0;
  padding: 14px;
  font-family: var(--font-code);
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--text-2);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: var(--inset);
}
.quote {
  background: var(--amber-bg);
  color: #ffe3b0;
}
</style>
