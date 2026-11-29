<script setup lang="ts">
import { computed } from 'vue'
import { parseRich } from '@/lib/richtext'

// Model-written text: paragraphs and `inline code`, rendered as text nodes.
const props = defineProps<{ text: string }>()
const blocks = computed(() => parseRich(props.text))
</script>

<template>
  <p v-for="(b, i) in blocks" :key="i" class="para"><template v-for="(p, j) in b" :key="j"><code v-if="p.code" class="inline">{{ p.t }}</code><template v-else>{{ p.t }}</template></template></p>
</template>

<style scoped>
.para {
  margin: 0;
  white-space: pre-line;
  overflow-wrap: anywhere;
}
.inline {
  font-family: var(--font-code);
  font-size: 0.92em;
  background: #2c3833;
  padding: 1px 5px;
  border-radius: 4px;
}
</style>
