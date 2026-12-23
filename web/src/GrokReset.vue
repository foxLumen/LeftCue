<script setup lang="ts">
import { nextTick, ref } from 'vue'
import QuotaReset from './QuotaReset.vue'
import { api, grokResetPayload, type GrokResetTarget, type Limit } from './model'

const props = defineProps<{ limit: Limit; target?: GrokResetTarget; now: number }>()
const emit = defineEmits<{ saved: [] }>()
const opened = ref<GrokResetTarget>()
const field = ref<HTMLInputElement>()
const clock = ref('')
const busy = ref(false)
const issue = ref('')

async function edit() {
  if (!props.target) return
  opened.value = props.target
  clock.value = props.target.clock
  issue.value = ''
  await nextTick()
  field.value?.focus()
}
async function save(value: string) {
  if (busy.value || !opened.value) return
  const payload = grokResetPayload(opened.value, props.target, value, props.now)
  if (!payload) {
    issue.value = '请核对账号和重置日，填写未来的 UTC 时间，支持 HH:mm、HH:mm:ss 或 HH:mm:ss.SSS。'
    return
  }
  busy.value = true
  try {
    const result = await api<{ ok: boolean }>('grok-reset', 'POST', payload)
    if (!result.ok) throw new Error()
    opened.value = undefined
    emit('saved')
  } catch {
    issue.value = '保存失败，请刷新账号并核对重置日。'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <QuotaReset :limit="limit" :now="now">
    <button
      v-if="target && !opened"
      type="button"
      class="edit-reset"
      aria-label="修改重置时间（UTC）"
      @click="edit"
    >
      修改
    </button>
  </QuotaReset>
  <form v-if="opened" @submit.prevent="save(clock)" @keydown.esc.prevent="!busy && (opened = undefined)">
    <label>
      {{ opened.resetDayUTC }} UTC
      <!-- Native time inputs can drop an explicitly entered :00. -->
      <input
        ref="field"
        v-model="clock"
        type="text"
        placeholder="HH:mm 或 HH:mm:ss"
        title="可选填毫秒，如 12:34:56.123"
        autocomplete="off"
        spellcheck="false"
        size="17"
        :disabled="busy"
        aria-label="每周额度重置时间（UTC）"
        required
        @input="issue = ''"
      />
    </label>
    <button v-if="opened.clock" type="button" :disabled="busy || !target" @click="save('')">清除时间</button>
    <button type="button" :disabled="busy" @click="opened = undefined">取消</button>
    <button type="submit" :disabled="busy || !target || !clock">{{ busy ? '保存中…' : '保存' }}</button>
    <span v-if="!target || issue" role="alert">{{
      !target ? '账号或额度已变化，请取消后重试。' : issue
    }}</span>
  </form>
</template>

<style scoped>
form,
label {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 3px 5px;
  min-width: 0;
}
form {
  font-size: 12px;
  margin-top: 4px;
  color: var(--sub);
}
input {
  font: inherit;
  color: var(--text);
  background: var(--paper);
  border: 1px solid var(--frame);
  border-radius: 6px;
  padding: 3px;
  max-width: 100%;
  min-width: 0;
}
:is(#leftcue, body) button {
  padding: 3px 5px;
  font-size: 11.5px;
  color: var(--brand);
}
:is(#leftcue, body) button[type='submit'],
:is(#leftcue, body) .edit-reset {
  background: var(--tint);
}
:is(#leftcue, body) button:enabled:hover {
  text-decoration: underline;
}
[role='alert'] {
  color: var(--warn);
  flex-basis: 100%;
}
</style>
