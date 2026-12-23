<script setup lang="ts">
import { ref, nextTick } from 'vue'
import { api } from './model'
import type { SavedWalletKey } from './refresh'

const props = defineProps<{ source: string; item: SavedWalletKey; disabled?: boolean }>()
const emit = defineEmits<{ changed: [] }>()
const input = ref<HTMLInputElement>()
const editing = ref(false)
const saving = ref(false)
const error = ref('')
async function edit() {
  editing.value = true
  error.value = ''
  await nextTick()
  input.value?.select()
}
async function rename() {
  if (saving.value || props.disabled || !input.value || document.hidden) return
  const alias = input.value.value.trim()
  if (alias === (props.item.alias ?? '')) {
    editing.value = false
    return
  }
  saving.value = true
  error.value = ''
  try {
    await api('rename-wallet-key', 'POST', { source: props.source, id: props.item.id, alias })
    editing.value = false
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <template v-if="!editing">
    <span v-if="item.alias" class="key-label">{{ item.alias }}</span>
    <button type="button" :disabled="disabled" @click="edit">
      {{ item.alias ? '修改密钥别名' : '添加密钥别名' }}
    </button>
  </template>
  <form
    v-else
    class="key-rename"
    @submit.prevent="rename"
    @keydown.esc.stop.prevent="!saving && (editing = false)"
  >
    <input
      ref="input"
      aria-label="密钥别名"
      maxlength="64"
      placeholder="可选别名"
      autocomplete="off"
      :value="item.alias"
      :disabled="saving"
    />
    <button type="submit" :disabled="saving || disabled">保存别名</button>
    <button type="button" :disabled="saving" @click="editing = false">取消</button>
    <span v-if="error" role="alert">{{ error }}</span>
  </form>
</template>
<style scoped>
.key-label {
  overflow-wrap: anywhere;
}
.key-rename {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
#leftcue .key-rename input {
  width: 140px;
  border-radius: 6px;
  background: var(--paper);
  color: var(--text);
  border: 1px solid var(--frame);
  padding: 6px 8px;
  font: inherit;
}
</style>
