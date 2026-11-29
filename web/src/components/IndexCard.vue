<script setup lang="ts">
import { computed } from 'vue'
import { splitNumbers } from '@/lib/highlight'

// A school index card: yellow, blue, green, red in turn, with faint blue ruled lines
// and a red header line. Two cards peek out behind it in the next two colours. A
// click flips it (3D, 0.6s); a new card is dealt in from the right or left.
const props = defineProps<{
  front: string
  back: string
  service: string
  domain: string
  position: string
  source: string
  inferred: number
  paper: number
  flipped: boolean
  deal: 'n' | 'p' | null
  dealKey: number
}>()
defineEmits<{ flip: [] }>()

const frontParts = computed(() => splitNumbers(props.front))
const backParts = computed(() => splitNumbers(props.back))
const flipLabel = computed(() => (props.flipped ? 'Flip back to the fact' : 'Flip to see why it matters'))
</script>

<template>
  <div class="stack">
    <div class="peek peek2" :class="`paper-${(paper + 2) % 4}`" aria-hidden="true"></div>
    <div class="peek peek1" :class="`paper-${(paper + 1) % 4}`" aria-hidden="true"></div>
    <div :key="dealKey" class="dealer" :class="deal ? `deal-${deal}` : ''">
      <button type="button" class="flipper" :aria-label="flipLabel" @click="$emit('flip')">
        <span class="spin" :class="{ flipped }">
          <span class="face front ruled" :class="`paper-${paper}`">
            <span class="headline" aria-hidden="true"></span>
            <span class="meta">
              <span class="chip">{{ service }} · {{ domain }}</span>
              <span class="pos mono">{{ position }}</span>
            </span>
            <span class="fact"><template v-for="(p, i) in frontParts" :key="i"><mark v-if="p.hl" class="hl">{{ p.t }}</mark><template v-else>{{ p.t }}</template></template></span>
            <span class="hint">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M4 12a8 8 0 0 1 14-5.3M20 12a8 8 0 0 1-14 5.3M18 3v4h-4M6 21v-4h4" /></svg>
              Flip to see why
            </span>
          </span>
          <span class="face back" :class="`paper-${paper}`">
            <span class="why">Why it matters</span>
            <span class="body"><template v-for="(p, i) in backParts" :key="i"><mark v-if="p.hl" class="hl">{{ p.t }}</mark><template v-else>{{ p.t }}</template></template></span>
            <span class="foot">
              <span class="badge" :class="inferred > 0 ? 'badge--warn' : 'badge--ok'">{{ inferred > 0 ? `${inferred} INFERRED` : 'VERIFIED' }}</span>
              <span class="src mono">{{ source }}</span>
            </span>
          </span>
        </span>
      </button>
    </div>
    <p class="sr-only" aria-live="polite">{{ flipped ? `Why it matters: ${back}` : front }}</p>
  </div>
</template>

<style scoped>
.stack {
  position: relative;
  width: 100%;
  max-width: 640px;
  height: 380px;
  perspective: 1600px;
}
.paper-0 {
  --paper: #f4e6a6;
  --edge: #d9c47a;
}
.paper-1 {
  --paper: #c3ddf0;
  --edge: #93b9d6;
}
.paper-2 {
  --paper: #cfe6c4;
  --edge: #9ec390;
}
.paper-3 {
  --paper: #f1c4bd;
  --edge: #d79a90;
}
.peek {
  position: absolute;
  border-radius: 6px;
  background: var(--paper);
  border: 1px solid var(--edge);
  box-shadow: 0 10px 24px rgba(0, 0, 0, 0.3);
}
.peek1 {
  inset: 12px -14px -10px 14px;
  transform: rotate(2.2deg);
}
.peek2 {
  inset: 26px -28px -20px 26px;
  transform: rotate(-1.6deg);
}
.dealer {
  position: absolute;
  inset: 0;
}
.deal-n {
  animation: dealN 0.45s cubic-bezier(0.2, 0.7, 0.2, 1);
}
.deal-p {
  animation: dealP 0.45s cubic-bezier(0.2, 0.7, 0.2, 1);
}
@keyframes dealN {
  from {
    transform: translate(90px, -24px) rotate(6deg);
    opacity: 0;
  }
  to {
    transform: none;
    opacity: 1;
  }
}
@keyframes dealP {
  from {
    transform: translate(-90px, -24px) rotate(-6deg);
    opacity: 0;
  }
  to {
    transform: none;
    opacity: 1;
  }
}
.flipper {
  position: absolute;
  inset: 0;
  width: 100%;
  padding: 0;
  border: none;
  background: transparent;
  color: inherit;
  text-align: left;
  border-radius: 6px;
}
.spin {
  position: absolute;
  inset: 0;
  display: block;
  transition: transform 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
  transform-style: preserve-3d;
}
.spin.flipped {
  transform: rotateY(180deg);
}
.face {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 26px 36px 28px;
  border-radius: 6px;
  overflow: hidden;
  background-color: var(--paper);
  border: 1px solid var(--edge);
  box-shadow: 0 14px 34px rgba(0, 0, 0, 0.35);
  backface-visibility: hidden;
  -webkit-backface-visibility: hidden;
}
.back {
  transform: rotateY(180deg);
}
.ruled {
  background-image: repeating-linear-gradient(transparent 0 31px, rgba(52, 96, 150, 0.2) 31px 32px);
  background-position: 0 12px;
}
.headline {
  position: absolute;
  left: 0;
  right: 0;
  top: 76px;
  height: 2px;
  background: rgba(196, 64, 64, 0.45);
}
.meta {
  display: flex;
  justify-content: space-between;
  gap: 10px;
  font-size: 12px;
  height: 32px;
  align-items: center;
}
.chip {
  padding: 5px 10px;
  border-radius: 999px;
  background: rgba(30, 36, 34, 0.1);
  color: #2a302d;
  font-weight: 500;
}
.pos {
  color: #3f4743;
}
.fact {
  display: block;
  margin-top: 8px;
  font-family: var(--font-heading);
  font-size: 28px;
  line-height: 32px;
  font-weight: 500;
  color: #1b201e;
}
.hint {
  margin-top: auto;
  display: flex;
  align-items: center;
  gap: 8px;
  color: #3f4743;
  font-size: 13px;
}
.why {
  font-size: 12px;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: #3f4743;
  font-weight: 600;
}
.body {
  display: block;
  font-size: 17px;
  line-height: 1.6;
  color: #1b201e;
}
.foot {
  margin-top: auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 12px;
}
.badge {
  padding: 3px 8px;
  border-radius: 6px;
  font-weight: 600;
}
.badge--ok {
  background: #1d5a4b;
  color: #e6fff6;
}
.badge--warn {
  background: #6e4b17;
  color: #ffe3b0;
}
.src {
  color: #2a302d;
  overflow-wrap: anywhere;
}
/* The yellow highlighter stroke on every number in a fact's text. */
.hl {
  font-weight: 700;
  color: inherit;
  padding: 0 0.18em;
  margin: 0 -0.04em;
  border-radius: 0.35em 0.2em 0.4em 0.25em;
  -webkit-box-decoration-break: clone;
  box-decoration-break: clone;
  background: linear-gradient(100deg, rgba(255, 221, 0, 0) 0%, rgba(255, 221, 0, 0.85) 4%, rgba(255, 214, 0, 0.7) 50%, rgba(255, 221, 0, 0.85) 94%, rgba(255, 221, 0, 0) 100%);
}
@media (max-width: 699.98px) {
  .stack {
    height: 420px;
  }
  .face {
    padding: 22px 22px 24px;
  }
  .fact {
    font-size: 23px;
    line-height: 30px;
  }
  .peek1 {
    inset: 12px -6px -10px 6px;
  }
  .peek2 {
    inset: 26px -12px -20px 12px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .deal-n,
  .deal-p {
    animation: none;
  }
  .spin {
    transition: none;
  }
}
</style>
