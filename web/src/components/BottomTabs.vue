<script setup lang="ts">
// The phone frames' tab bar: Today, Review, Concepts (the Stats view) and Chat.
</script>

<template>
  <nav class="tabs" aria-label="Primary">
    <RouterLink to="/" class="tab" exact-active-class="on">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M3 11l9-7 9 7v9H3z" /></svg>
      Today
    </RouterLink>
    <RouterLink to="/review" class="tab" active-class="on">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><rect x="4" y="5" width="16" height="14" rx="2" /><path d="M8 3h8" /></svg>
      Review
    </RouterLink>
    <RouterLink to="/stats" class="tab" active-class="on">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="6" cy="6" r="2.5" /><circle cx="18" cy="8" r="2.5" /><circle cx="10" cy="18" r="2.5" /><path d="M8 7l8 1M7 8l2 8M16.5 10l-5 6" /></svg>
      Concepts
    </RouterLink>
    <RouterLink to="/chat" class="tab" active-class="on">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M4 5h16v11H9l-5 4z" /></svg>
      Chat
    </RouterLink>
  </nav>
</template>

<style scoped>
.tabs {
  position: sticky;
  bottom: 0;
  z-index: 10;
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  border-top: 1px solid var(--line);
  background: var(--panel);
  padding: 8px 8px 14px;
}
.tab {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 6px 0;
  color: var(--muted);
  font-size: 12px;
}
.tab:hover {
  color: var(--text);
}
.tab.on {
  color: var(--accent);
  font-weight: 600;
}
</style>
