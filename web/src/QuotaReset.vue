<script setup lang="ts">
import { computed } from 'vue'
import { limitExpired, resetCountdown, resetStamp, type Limit } from './model'

const props = defineProps<{ limit: Limit; now: number }>()
const stamp = computed(() => resetStamp(props.limit))
const countdown = computed(() => resetCountdown(props.limit, props.now))
</script>

<template>
  <div class="acc-reset">
    <span v-if="countdown" role="timer" class="acc-countdown">{{ countdown }}</span>
    <span v-else-if="!stamp.datetime">重置时间未提供</span>
    <span v-else-if="limitExpired(limit, now)">{{ limit.reset ? '已过重置时间' : '已过重置日' }}</span>
    <span v-else>重置日</span>
    <span class="when" v-if="stamp.datetime">
      <time :datetime="stamp.datetime">{{ stamp.label }}</time>
      <span v-if="countdown" class="reset-label">重置</span>

      <slot />
    </span>
  </div>
</template>

<style scoped>
.when {
  display: flex;
  justify-content: flex-end;
  align-items: center;
  flex-wrap: wrap;
  margin-left: auto;
  text-align: right;
  min-width: 0;
  gap: 3px 5px;
}
/* Preserve the full date, zone and accessible label when cards get narrow. */
@container credit (min-width: 264px) and (max-width: 300px) {
  .reset-label {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
  }
}
</style>
