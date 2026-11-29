<script setup lang="ts">
import type { Check } from '@/api/types'

// The six grounding checks, each with a pass / warn / fail badge. The badge is a
// glyph plus a visually hidden word, so colour is never the only signal.
defineProps<{ checks: Check[] }>()

const MARK = { pass: '✓', warn: '!', fail: '✕' } as const
const WORD = { pass: 'Passed', warn: 'Warning', fail: 'Failed' } as const
</script>

<template>
  <ul class="checks">
    <li v-for="k in checks" :key="k.id" class="check">
      <span class="badge" :class="`badge--${k.outcome}`" aria-hidden="true">{{ MARK[k.outcome] }}</span>
      <span class="body">
        <span class="title"><span class="sr-only">{{ WORD[k.outcome] }}: </span>{{ k.title }}</span>
        <span v-if="k.detail" class="detail">{{ k.detail }}</span>
      </span>
    </li>
  </ul>
</template>

<style scoped>
.checks {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
@media (max-width: 899.98px) {
  .checks {
    grid-template-columns: minmax(0, 1fr);
  }
}
.check {
  display: flex;
  gap: 10px;
  align-items: flex-start;
  padding: 10px 12px;
  background: var(--raised);
  border-radius: 10px;
}
.badge {
  flex: none;
  width: 22px;
  height: 22px;
  border-radius: 11px;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  font-weight: 700;
}
.badge--pass {
  background: var(--ok-bg);
  color: var(--ok-fg);
}
.badge--warn {
  background: var(--amber-bg);
  color: var(--amber-fg);
}
.badge--fail {
  background: var(--bad-bg);
  color: var(--bad-fg);
}
.body {
  line-height: 1.45;
  min-width: 0;
}
.title {
  display: block;
  font-weight: 500;
}
.detail {
  display: block;
  color: var(--muted);
  font-size: 12px;
  margin-top: 2px;
}
</style>
