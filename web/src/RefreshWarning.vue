<script setup lang="ts">
import { timeLeft } from './model'
defineProps<{ seconds?: number }>()
</script>
<template>
  <div class="refresh-warning" :role="seconds ? 'timer' : 'status'">
    <svg
      aria-hidden="true"
      viewBox="0 0 20 20"
      width="16"
      height="16"
      fill="none"
      stroke="currentColor"
      stroke-width="1.7"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path d="M8.6 3a1.6 1.6 0 0 1 2.8 0l7 12a1.6 1.6 0 0 1-1.4 2.4H3A1.6 1.6 0 0 1 1.6 15Z" />
      <path d="M10 7v4m0 3v.1" />
    </svg>
    <span
      ><slot /><template v-if="seconds"
        ><strong>{{ timeLeft(seconds) }}</strong
        >后可重试</template
      ></span
    >
  </div>
</template>
<style scoped>
.refresh-warning {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 10px;
  background: light-dark(#fff5df, #392a1c);
  border: 1px solid light-dark(#f0d19b, #76502b);
  border-radius: 8px;
  color: light-dark(#864408, #ffc88b);
  font-size: 12px;
  font-weight: 500;
  line-height: 1.5;
}
svg {
  flex: none;
}
strong {
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  margin-right: 3px;
}
</style>
