<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { privacyRevision } from './emailPrivacy'
import { hiddenEmail } from './model'

const props = defineProps<{ email: string; editable?: boolean }>()
const emit = defineEmits<{ 'update:email': [value: string] }>()
const shown = ref(false)
const input = ref<HTMLInputElement>()
function hide() {
  shown.value = false
}
function edit(event: Event) {
  shown.value = true
  emit('update:email', (event.target as HTMLInputElement).value)
}
async function toggle() {
  shown.value = !shown.value
  if (props.editable && shown.value) {
    await nextTick()
    input.value?.focus()
  }
}
watch(privacyRevision, hide)
watch(
  () => props.email,
  () => {
    if (!props.editable) hide()
  },
)
watch(shown, (visible, _, cleanup) => {
  if (!visible) return
  document.addEventListener('visibilitychange', hide)
  window.addEventListener('pagehide', hide)
  cleanup(() => {
    document.removeEventListener('visibilitychange', hide)
    window.removeEventListener('pagehide', hide)
  })
})
</script>

<template>
  <span class="private-email">
    <input
      v-if="editable && (!email || shown)"
      ref="input"
      type="email"
      :value="email"
      maxlength="254"
      spellcheck="false"
      autocomplete="off"
      placeholder="可选"
      aria-label="邮箱"
      @input="edit"
    />
    <span v-else>{{ shown ? email : hiddenEmail }}</span>
    <button v-if="email" type="button" :aria-label="shown ? '隐藏邮箱' : '显示邮箱'" @click="toggle">
      {{ shown ? '隐藏' : '显示' }}
    </button>
  </span>
</template>

<style scoped>
.private-email {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  gap: 6px;
  overflow-wrap: anywhere;
}
.private-email input {
  flex: 1;
  min-width: 0;
  padding: 0;
  border: 0;
  font: inherit;
  color: var(--text);
  background: transparent;
}
#leftcue .private-email button {
  flex: none;
  padding: 2px 4px;
  color: var(--brand);
  font-size: 12px;
}
#leftcue .private-email button:enabled:hover {
  text-decoration: underline;
}
</style>
