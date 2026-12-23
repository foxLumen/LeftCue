<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, type CursorSwitch } from './model'
const props = defineProps<{ visible: boolean; afterSave: () => void }>()
const original = ref<CursorSwitch>()
const loading = ref(false)
const failed = ref(false)
const switchFields = [
  {
    key: 'at',
    title: '切换到 Grok 订阅',
    note: '含 Pi 经 Cursor 调用的用量。此前归 Cursor 订阅，留空则不指定订阅。',
  },
  { key: 'buildAt', title: '切换到 Grok Build', note: '仅更改 Cursor 的显示名称，Pi 和 Grok Bot 保留原名。' },
] as const
const draft = ref({ at: { date: '', time: '' }, buildAt: { date: '', time: '' } })
const editing = ref(false)
const saving = ref(false)
const switchNotice = ref('')
const switchError = ref(false)

const panel = ref<HTMLDetailsElement>()
watch(
  () => props.visible,
  (visible) => {
    if (!visible && panel.value && !editing.value && !saving.value) panel.value.open = false
  },
)
function toggle(event: Event) {
  if ((event.target as HTMLDetailsElement).open && !editing.value && !saving.value) void readSwitch()
}
async function readSwitch() {
  if (loading.value) return
  loading.value = true
  failed.value = false
  switchNotice.value = ''
  try {
    loadSwitch(await api<CursorSwitch>('cursor-switch'))
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
function loadSwitch(value: CursorSwitch) {
  original.value = value
  for (const { key } of switchFields) {
    const [date, time = ''] = value[key].split('T')
    draft.value[key] = { date, time }
  }
  editing.value = false
}
function markEdited() {
  editing.value = true
  switchNotice.value = ''
}
function undoSwitch() {
  if (original.value) loadSwitch(original.value)
  switchNotice.value = ''
}
function clearSwitch(key: keyof CursorSwitch) {
  draft.value[key] = { date: '', time: '' }
  markEdited()
}
async function saveSwitch() {
  if (!editing.value || saving.value || !original.value) return
  const value: CursorSwitch = { at: '', buildAt: '' }
  for (const { key } of switchFields) {
    const { date, time } = draft.value[key]
    if (date) value[key] = time ? date + 'T' + time : date
  }
  saving.value = true
  switchNotice.value = ''
  switchError.value = false
  try {
    const saved = await api<CursorSwitch>('cursor-switch', 'PUT', value)
    // A completed save still invalidates usage after the dialog closes.
    props.afterSave()
    loadSwitch(saved)
    switchNotice.value = '已保存，历史记录按新规则统计。'
  } catch (e) {
    switchError.value = true
    switchNotice.value = '未能保存归属设置 · ' + (e as Error).message
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <details ref="panel" class="usage-option" @toggle="toggle">
    <summary>Cursor 与 Grok 归属<span v-if="editing"> · 未保存</span></summary>
    <p v-if="loading" role="status">正在读取切换时间…</p>
    <p v-else-if="failed" role="alert">
      未能读取切换时间。<button type="button" class="edit-link" @click="readSwitch">重试</button>
    </p>
    <form v-else-if="original" autocomplete="off" @input="markEdited" @submit.prevent="saveSwitch">
      <p id="switch-help">按北京时间填写，时间留空时从当天 00:00 生效。</p>
      <div class="switch-fields">
        <fieldset v-for="field in switchFields" :key="field.key" :disabled="saving">
          <legend>{{ field.title }}</legend>
          <div class="switch-inputs">
            <input
              type="date"
              v-model="draft[field.key].date"
              min="0001-01-01"
              max="9999-12-31"
              :aria-label="field.title + '的日期'"
              aria-describedby="switch-help"
            />
            <input
              type="time"
              v-model="draft[field.key].time"
              step="60"
              :disabled="!draft[field.key].date"
              :aria-label="field.title + '的时间（可选）'"
              aria-describedby="switch-help"
            />
            <button
              type="button"
              class="edit-link"
              :aria-label="'清空' + field.title + '的时间'"
              @click="clearSwitch(field.key)"
            >
              清空
            </button>
          </div>
          <span>{{ field.note }}</span>
        </fieldset>
      </div>
      <div class="switch-actions">
        <button type="submit" class="add" :disabled="saving || !editing">
          {{ saving ? '保存中…' : '保存归属' }}
        </button>
        <button v-if="editing" type="button" class="edit-link" :disabled="saving" @click="undoSwitch">
          撤销修改
        </button>
        <span v-if="switchNotice" :role="switchError ? 'alert' : 'status'">{{ switchNotice }}</span>
      </div>
    </form>
  </details>
</template>
