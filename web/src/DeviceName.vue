<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { api, saveDeviceName, type DeviceName } from './model'

const device = ref<DeviceName>()
const draft = ref('')
const editor = ref<HTMLDialogElement>()
const input = ref<HTMLInputElement>()
const busy = ref(true)
const editing = ref(false)
const error = ref('')
const label = computed(() => device.value?.name ?? (busy.value ? '本机' : '重新读取设备'))
const changed = computed(() => !!draft.value.trim() && draft.value.trim() !== device.value?.name)

async function load() {
  busy.value = true
  try {
    device.value = await api<DeviceName>('device')
  } catch {
    device.value = undefined
  } finally {
    busy.value = false
  }
}
let updates: BroadcastChannel | undefined
onMounted(() => {
  if (typeof BroadcastChannel !== 'undefined') {
    updates = new BroadcastChannel('leftcue-device')
    updates.onmessage = () => {
      if (!editing.value) void load()
    }
  }
  void load()
})
onUnmounted(() => updates?.close())

async function edit() {
  if (!device.value) return load()
  draft.value = device.value.name
  error.value = ''
  editing.value = true
  await nextTick()
  editor.value?.showModal()
  input.value?.select()
}
async function save(value: string | null) {
  if (busy.value || (value !== null && !changed.value)) return
  busy.value = true
  error.value = ''
  try {
    device.value = await saveDeviceName(value)
    updates?.postMessage(null)
    editor.value?.close()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <button
    type="button"
    class="device-name"
    :disabled="busy && !device"
    :aria-label="device ? '修改设备名称，当前为' + label : label"
    :title="device ? label + ' · 点击修改设备名称' : label"
    aria-haspopup="dialog"
    @click="edit"
  >
    <svg
      aria-hidden="true"
      width="17"
      height="17"
      viewBox="0 0 20 20"
      stroke="currentColor"
      stroke-width="1.5"
      stroke-linejoin="round"
      stroke-linecap="round"
      fill="none"
    >
      <rect x="1.5" y="3" width="17" height="11" rx="2" />
      <path d="M10 14v3m-4 0h8" />
    </svg>
    <bdi>{{ label }}</bdi>
  </button>
  <dialog
    v-if="editing"
    ref="editor"
    @close="editing = false"
    class="device-editor"
    aria-labelledby="device-title"
    @cancel.prevent="!busy && editor?.close()"
  >
    <form autocomplete="off" @submit.prevent="save(draft)">
      <h3 id="device-title">设备名称</h3>
      <p id="device-hint">只修改 LeftCue 中的显示名称，系统设备名保持不变。</p>
      <input
        ref="input"
        aria-labelledby="device-title"
        aria-describedby="device-hint"
        autofocus
        v-model="draft"
        :disabled="busy"
        required
        @input="error = ''"
      />
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="actions">
        <button v-if="device?.custom" type="button" class="reset" :disabled="busy" @click="save(null)">
          恢复默认
        </button>
        <button type="button" :disabled="busy" @click="editor?.close()">取消</button>
        <button type="submit" :disabled="busy || !changed">保存</button>
      </div>
    </form>
  </dialog>
</template>
<style scoped>
#leftcue .tools .device-name {
  max-width: min(100%, clamp(112px, 16cqw, 210px));
  flex-wrap: nowrap;
  color: var(--text);
  font-weight: 500;
}
@container usage (max-width: 560px) {
  #leftcue .tools .device-name {
    max-width: 100%;
    min-width: 0;
  }
}
.device-name svg {
  flex: none;
  color: var(--brand);
}
.device-name bdi {
  white-space: nowrap;
  text-overflow: ellipsis;
  overflow: hidden;
}
.device-editor {
  width: min(370px, 100vw - 30px);
  padding: 20px;
  background: var(--paper);
  color: var(--text);
  border: 1px solid var(--frame);
  border-radius: 15px;
  box-shadow: 0 16px 55px #081d1833;
  font-size: 13px;
}
.device-editor p {
  margin: 7px 0 12px;
  color: var(--sub);
}
.device-editor input {
  width: 100%;
  border-radius: 8px;
  border: 1px solid var(--frame);
  padding: 8px 10px;
  background: var(--paper);
  color: var(--text);
  font: inherit;
  outline-color: var(--brand);
}
.actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  justify-content: flex-end;
  margin-top: 18px;
}
#leftcue .actions button {
  padding: 7px 13px;
  border: 1px solid var(--frame);
  border-radius: 8px;
}
#leftcue .actions .reset {
  margin-right: auto;
  padding-inline: 0;
  border-color: transparent;
  color: var(--brand);
}
#leftcue .actions [type='submit'] {
  background: var(--brand);
  color: var(--onbrand);
  border-color: transparent;
}
</style>
