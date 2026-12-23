<script setup lang="ts">
import { ref, computed, nextTick, onMounted, onBeforeUnmount } from 'vue'

const props = defineProps<{
  label: string
  disabled?: boolean
  values: { key: string; name: string; note?: string; search?: string }[]
}>()
const selected = defineModel<string[]>({ required: true })
const open = ref(false),
  search = ref(''),
  current = ref(-1)
const root = ref<HTMLElement>(),
  input = ref<HTMLInputElement>(),
  trigger = ref<HTMLButtonElement>(),
  list = ref<HTMLElement>()
const shown = computed(() =>
  props.values.filter((v) =>
    search.value
      .toLowerCase()
      .trim()
      .split(/\s+/)
      .every((word) => (v.name + ' ' + (v.note || '') + ' ' + (v.search || '')).toLowerCase().includes(word)),
  ),
)
const label = computed(() =>
  selected.value.length === 1
    ? props.values.find((v) => v.key === selected.value[0])?.name || '已选 1 项'
    : selected.value.length
      ? props.label
      : '全部' + props.label,
)
const offset = ref(0)
function close(focus = false) {
  open.value = false
  if (focus) trigger.value?.focus({ preventScroll: true })
}
async function toggle() {
  if (open.value) {
    close()
    return
  }
  search.value = ''
  current.value = -1
  open.value = true
  await nextTick()
  const b = root.value!.getBoundingClientRect()
  offset.value = Math.min(0, window.innerWidth - 20 - b.x - Math.max(b.width, 245))
  input.value?.focus({ preventScroll: true })
}
function reset() {
  selected.value = []
  search.value = ''
  current.value = -1
  input.value?.focus({ preventScroll: true })
}
function pick(key: string) {
  selected.value = selected.value.includes(key)
    ? selected.value.filter((v) => v !== key)
    : [...selected.value, key]
  input.value?.focus({ preventScroll: true })
}
function move(n: number) {
  const len = shown.value.length
  if (!len) return
  current.value = current.value === -1 ? (n === 1 ? 0 : len - 1) : (current.value + n + len) % len
  list.value?.children[current.value]?.scrollIntoView({ block: 'nearest' })
}
function outside(e: Event) {
  if (!root.value?.contains(e.target as Node)) close()
}
onMounted(() => {
  document.addEventListener('pointerdown', outside)
  document.addEventListener('focusin', outside)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', outside)
  document.removeEventListener('focusin', outside)
})
</script>
<template>
  <div
    class="multi-wrap"
    ref="root"
    @keydown.esc="open && ($event.preventDefault(), $event.stopPropagation(), close(true))"
  >
    <button
      type="button"
      class="ua-picker"
      ref="trigger"
      :disabled="disabled"
      :data-on="!!selected.length"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :aria-label="'筛选' + props.label + '，多选，' + label"
      @click="toggle"
    >
      <span class="ua-label">{{ label }}</span
      ><small class="ua-n" v-if="selected.length > 1">{{ selected.length }}</small>
      <svg width="14" height="14" viewBox="0 0 16 16" stroke="currentColor" fill="none" stroke-width="1.5">
        <path d="m3 6 5 5 5-5" />
      </svg>
    </button>
    <div v-if="open" class="ua-popup" :style="{ left: offset + 'px' }">
      <label class="ua-find">
        <input
          ref="input"
          v-model="search"
          type="search"
          autocomplete="off"
          :placeholder="'搜索 ' + props.label"
          :aria-label="'搜索' + props.label"
          @input="current = 0"
          @keydown.down.prevent="move(1)"
          @keydown.up.prevent="move(-1)"
          @keydown.enter="!$event.isComposing && shown[current] && pick(shown[current].key)"
        />
        <small>{{ shown.length }} 项</small>
      </label>
      <div ref="list" class="ua-results" role="listbox" aria-multiselectable="true" :aria-label="props.label">
        <button
          v-for="(v, i) in shown"
          :key="v.key"
          role="option"
          :aria-selected="selected.includes(v.key)"
          :data-active="current === i"
          @mouseenter="current = i"
          @click="pick(v.key)"
        >
          <i aria-hidden="true">✓</i><span>{{ v.name }}</span
          ><small v-if="v.note" class="acc-meta">{{ v.note }}</small>
        </button>
        <div v-if="!shown.length" class="ua-missing">没有匹配项</div>
      </div>
      <div class="ua-multi">
        <button @click="reset">重置</button>
        <span>已选 {{ selected.length }} 项</span><button data-multi="done" @click="close(true)">完成</button>
      </div>
    </div>
  </div>
</template>
