import { createRouter, createWebHistory } from 'vue-router'

export const routes = [
  { path: '/', name: 'today', component: () => import('./views/TodayView.vue'), meta: { title: 'Today' } },
  // The phone's Review pins its own rating bar, so it has no tab bar.
  { path: '/review', name: 'review', component: () => import('./views/ReviewView.vue'), meta: { title: 'Review', tabs: false } },
  { path: '/stats', name: 'stats', component: () => import('./views/StatsView.vue'), meta: { title: 'Learning stats' } },
  { path: '/triage', name: 'triage', component: () => import('./views/TriageView.vue'), meta: { title: 'Triage' } },
  { path: '/chat', name: 'chat', component: () => import('./views/ChatView.vue'), meta: { title: 'Chat' } },
  { path: '/estate', name: 'estate', component: () => import('./views/EstateView.vue'), meta: { title: 'Estate' } },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
  scrollBehavior(to) {
    if (to.hash) return { el: to.hash, behavior: 'smooth' }
    return { top: 0 }
  },
})

router.afterEach((to) => {
  document.title = `CodeDrip — ${String(to.meta.title ?? '')}`
})
