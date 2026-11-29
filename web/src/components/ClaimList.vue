<script setup lang="ts">
import { computed } from 'vue'
import type { Citation, Claim } from '@/api/types'
import { shortSha } from '@/lib/format'
import { parseRich } from '@/lib/richtext'

const props = defineProps<{ claims: Claim[]; citations: Citation[]; boxed?: boolean }>()

const rows = computed(() =>
  props.claims.map((c) => ({
    claim: c,
    parts: parseRich(c.text)[0] ?? [],
    cite: c.citation === null || c.citation === undefined ? null : (props.citations[c.citation] ?? null),
  })),
)
</script>

<template>
  <ul class="claims" :class="{ boxed }">
    <li v-for="(r, i) in rows" :key="i" class="claim">
      <span class="tag" :class="r.claim.status === 'verified' ? 'tag--ok' : 'tag--warn'">{{ r.claim.status === 'verified' ? 'VERIFIED' : 'INFERRED' }}</span>
      <span class="text">
        <template v-for="(p, j) in r.parts" :key="j"><code v-if="p.code" class="inline">{{ p.t }}</code><template v-else>{{ p.t }}</template></template>
        <template v-if="r.cite">{{ ' ' }}
          <a v-if="r.cite.url" :href="r.cite.url" target="_blank" rel="noopener noreferrer">{{ r.cite.label }}</a>
          <span v-else class="loc mono">{{ r.cite.label }}<template v-if="r.cite.sha && !r.cite.label.includes('@')"> @{{ shortSha(r.cite.sha) }}</template></span>
        </template>
        <template v-if="r.claim.status === 'inferred' && r.claim.note">{{ ' ' }}<span class="note">{{ r.claim.note }}</span></template>
      </span>
    </li>
  </ul>
</template>

<style scoped>
.claims {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.claims.boxed {
  padding: 14px 16px;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 12px;
  font-size: 13px;
  gap: 8px;
}
.claim {
  display: flex;
  gap: 10px;
  align-items: flex-start;
}
.tag {
  flex: none;
  padding: 2px 8px;
  border-radius: 6px;
  font-size: 11px;
  font-weight: 600;
}
.tag--ok {
  background: var(--ok-bg);
  color: var(--ok-fg);
}
.tag--warn {
  background: var(--amber-bg);
  color: var(--amber-fg);
}
.text {
  line-height: 1.45;
  min-width: 0;
  overflow-wrap: anywhere;
}
.inline {
  font-family: var(--font-code);
  font-size: 0.92em;
  background: #2c3833;
  padding: 1px 5px;
  border-radius: 4px;
}
.loc {
  font-size: 12px;
  color: var(--accent);
}
.note {
  color: var(--text-2);
}
</style>
