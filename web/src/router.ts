import { createRouter, createWebHistory } from 'vue-router'

// Each view is a placeholder until a later ticket builds it from the design.
export const routes = [
  { path: '/', name: 'today', component: () => import('./views/TodayView.vue') },
  { path: '/review', name: 'review', component: () => import('./views/ReviewView.vue') },
  { path: '/stats', name: 'stats', component: () => import('./views/StatsView.vue') },
  { path: '/triage', name: 'triage', component: () => import('./views/TriageView.vue') },
  { path: '/chat', name: 'chat', component: () => import('./views/ChatView.vue') },
  { path: '/estate', name: 'estate', component: () => import('./views/EstateView.vue') },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})
