<script setup lang="ts">
import { computed } from 'vue'
import { countdownSeconds, dateTime, localDateTime } from './model'

const props = defineProps<{
  now: number
  at?: number | null
  date?: string
  remaining: string
  soon?: boolean
}>()
const countdown = computed(() =>
  props.at && props.at > props.now ? countdownSeconds(props.at - props.now) : '',
)
</script>

<template>
  <div class="acc-reset expiry-line" :class="{ imminent: soon }">
    <span :class="{ 'acc-countdown': !soon && (at || date) }" :role="countdown ? 'timer' : undefined">
      <slot name="prefix" />{{ countdown || remaining }}
    </span>
    <span v-if="at || date" class="when">
      <time v-if="at" :datetime="localDateTime(at)">{{ dateTime(at) }}</time>
      <time v-else :datetime="date">{{ date }}</time
      ><slot />
    </span>
    <span v-else-if="$slots.missing"><slot name="missing" /></span>
  </div>
</template>

<style scoped>
.expiry-line {
  width: 100%;
}
.when {
  margin-left: auto;
  text-align: right;
}
:is(#leftcue, body) .expiry-line.imminent {
  color: var(--date-alert);
  font-weight: 600;
}
</style>
