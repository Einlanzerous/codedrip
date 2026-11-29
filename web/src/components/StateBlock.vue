<script setup lang="ts">
// The three states every view has besides its content: loading, error, empty.
withDefaults(
  defineProps<{
    loading?: boolean
    error?: string | null
    empty?: boolean
    loadingText?: string
  }>(),
  { loading: false, error: null, empty: false, loadingText: 'Loading…' },
)
defineEmits<{ retry: [] }>()
</script>

<template>
  <div v-if="loading" class="state-box" role="status">{{ loadingText }}</div>
  <div v-else-if="error" class="state-box err" role="alert">
    <p>{{ error }}</p>
    <button type="button" class="btn btn--ghost retry" @click="$emit('retry')">Try again</button>
  </div>
  <div v-else-if="empty" class="state-box"><slot name="empty" /></div>
  <slot v-else />
</template>

<style scoped>
.err {
  border-color: var(--bad-fg);
  color: var(--bad-fg);
}
.retry {
  margin-top: 12px;
}
</style>
