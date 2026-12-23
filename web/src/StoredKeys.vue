<script setup lang="ts">
import { computed, ref, watch, nextTick, onBeforeUnmount } from 'vue'
import { api } from './model'
import type { Wallet } from './apiBalance'
import KeyAlias from './KeyAlias.vue'
import type { DirectSync, SavedWalletKey as Item } from './refresh'
import AccountConfirmation from './AccountConfirmation.vue'

const props = defineProps<{
  source: Wallet['source']
  name: string
  visible: boolean
  version?: number
  bindings?: DirectSync['direct']
}>()
const emit = defineEmits<{
  changed: []
  manage: [grantVersion: string, action: 'replace' | 'disconnect']
}>()
const rows = ref<Item[]>([])
const opened = ref(false)
const loading = ref(false)
const unavailable = ref(false)
const changing = ref(false)
const remove = ref<Item>()
const editor = ref<Item | 'new'>()
const target = computed(() => (editor.value === 'new' ? undefined : editor.value))
const error = ref('')
const notice = ref('')
const keyInput = ref<HTMLInputElement>()
const aliasInput = ref<HTMLInputElement>()
function clearDraft() {
  if (keyInput.value) keyInput.value.value = ''
  if (aliasInput.value) aliasInput.value.value = ''
}
function cancel() {
  clearDraft()
  editor.value = undefined
  error.value = ''
}
function close() {
  cancel()
  opened.value = false
  remove.value = undefined
  request++
  rows.value = []
  loading.value = false
}
onBeforeUnmount(clearDraft)
watch(
  () => props.visible,
  (v) => {
    if (!v) close()
  },
)
let request = 0
// The list never reads passwords. A change to a binding may release a saved item.
async function list() {
  const version = ++request
  loading.value = true
  error.value = ''
  try {
    const data = await api<{ items: Item[]; available: boolean }>('wallet-keys', 'POST', {
      source: props.source,
    })
    if (version !== request) return
    rows.value = data.items
    unavailable.value = !data.available
    const current = target.value
    if (
      unavailable.value ||
      (current &&
        !rows.value.some(
          (row) => row.id === current.id && !row.inUse && !row.pendingDelete && row.alias === current.alias,
        ))
    ) {
      cancel()
      if (current) error.value = '密钥列表已变化，请重新选择。'
    }
    if (remove.value && !rows.value.some((item) => item.id === remove.value?.id && !item.inUse))
      remove.value = undefined
  } catch {
    if (version === request) {
      cancel()
      rows.value = []
      remove.value = undefined
      error.value = '无法读取 API Key 列表，请重试。'
    }
  } finally {
    if (version === request) loading.value = false
  }
}

const used = computed(() =>
  Object.entries(props.bindings ?? {})
    .filter(([, v]) => v.keySavedItem)
    .map(([id, v]) => [id, v.keyMask, v.grantVersion].join('/'))
    .join(','),
)
watch([used, () => props.version], () => {
  if (opened.value && !changing.value) void list()
})
async function open() {
  opened.value = true
  notice.value = ''
  await list()
}
async function edit(item: Item | 'new') {
  if (changing.value || !props.visible) return
  if (!opened.value) await open()
  if (!opened.value || unavailable.value || !props.visible) return
  cancel()
  notice.value = ''
  editor.value = item
  await nextTick()
  if (aliasInput.value) aliasInput.value.value = target.value?.alias ?? ''
  keyInput.value?.focus()
}
function add() {
  return edit('new')
}
async function saveKey(source: string, alias: string, id?: string) {
  // Keep the secret out of reactive state, account drafts and persistent storage.
  const body = JSON.stringify({ source, id, alias, key: keyInput.value!.value.trim() })
  keyInput.value!.value = ''
  const response = await fetch(id ? '/api/replace-wallet-key' : '/api/save-wallet-key', {
    method: 'POST',
    mode: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json', 'X-LeftCue': '1' },
    body,
  })
  if (!response.ok) throw new Error((await response.text()).trim() || '未能保存 API Key')
  const result = await response.json()
  if (!(id ? result.replaced : result.added)) throw new Error('未能保存 API Key')
  if (result.pendingDelete) return '新密钥已保存，请重试删除旧密钥。'
  return id ? '密钥已更新' : '已保存到本机钥匙串'
}
async function change(item?: Item) {
  if (changing.value || loading.value || document.hidden || !props.visible || item?.inUse) return
  const id = target.value?.id
  const alias = aliasInput.value?.value.trim() ?? ''
  const hasKey = !!keyInput.value?.value.trim()
  if (!item && !hasKey && !id) return
  changing.value = true
  remove.value = undefined
  error.value = ''
  notice.value = ''
  try {
    const source = props.source
    if (item) {
      const { deleted } = await api<{ deleted: boolean }>('delete-wallet-key', 'POST', {
        source,
        id: item.id,
      })
      if (!deleted) throw new Error('未能删除，请重试。')
      notice.value = '已删除'
    } else if (id && !hasKey) {
      await api('rename-wallet-key', 'POST', { source, id, alias })
      notice.value = '别名已更新'
    } else {
      notice.value = await saveKey(source, alias, id)
    }
    cancel()
    emit('changed')
    if (props.visible && opened.value) await list()
  } catch (e) {
    if (!props.visible || !opened.value) return
    await list()
    error.value = (e as Error).message || '操作未完成，请重试。'
  } finally {
    changing.value = false
  }
}
defineExpose({ add })
</script>
<template>
  <button
    type="button"
    class="key-toggle"
    :aria-label="name + ' API Key'"
    :aria-expanded="opened"
    :disabled="changing"
    @click="opened ? close() : open()"
  >
    API Key
    <svg
      aria-hidden="true"
      width="14"
      height="14"
      viewBox="0 0 16 16"
      stroke="currentColor"
      fill="none"
      stroke-width="1.6"
    >
      <path d="m3 6 5 5 5-5" />
    </svg>
  </button>
  <div v-if="opened" class="stored" @keydown.esc.stop.prevent="editor ? cancel() : close()">
    <p v-if="loading && !rows.length && !editor" role="status">正在读取…</p>
    <p v-else-if="unavailable" role="alert">当前无法保存 API Key。</p>
    <template v-else>
      <div v-if="!editor" class="saved-entry">
        <span v-if="!rows.length && !error">暂无 API Key</span>
        <button type="button" class="add-key" :disabled="changing || loading" @click="add">
          新增 API Key
        </button>
      </div>
      <form v-else class="inline-key" autocomplete="off" @submit.prevent="change()">
        <label>
          {{ target ? '更换 ' + target.mask : '新增 API Key' }}
          <input
            ref="keyInput"
            type="password"
            autocomplete="new-password"
            autocapitalize="off"
            :spellcheck="false"
            :required="!target"
            maxlength="512"
            :disabled="changing"
            :placeholder="
              target ? '留空只改别名' : '粘贴 ' + (source === 'gemini' ? 'Gemini' : name) + ' API Key'
            "
          />
        </label>
        <label
          >别名<input
            ref="aliasInput"
            type="text"
            autocomplete="off"
            maxlength="64"
            :disabled="changing"
            placeholder="可选"
        /></label>
        <button class="save-key" type="submit" :disabled="changing || loading">
          {{ changing ? '处理中…' : target ? '保存修改' : '保存到钥匙串' }}
        </button>
        <button type="button" @click="cancel" :disabled="changing">取消</button>
      </form>
      <p v-if="source === 'gemini'">Gemini API Key 仅保存在本机，无法用于查询预付余额。</p>
      <p v-if="notice" role="status">{{ notice }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <div v-for="item in rows" :key="item.id" class="saved-entry">
        <code>{{ item.mask }}</code>
        <KeyAlias
          v-if="item.inUse && item.grantVersion && !item.pendingDelete"
          :item="item"
          :source="source"
          :disabled="changing || loading || !!editor"
          @changed="emit('changed')"
        />
        <span v-else>{{ item.alias }}</span>
        <template v-if="item.inUse">
          <span class="in-use">{{ item.grantVersion ? '已绑定' : '绑定中' }}</span>
          <template v-if="item.grantVersion && !editor">
            <button
              type="button"
              :disabled="changing || loading"
              @click="emit('manage', item.grantVersion, 'replace')"
            >
              更换密钥
            </button>
            <button
              type="button"
              :disabled="changing || loading"
              @click="emit('manage', item.grantVersion, 'disconnect')"
            >
              解除授权
            </button>
          </template>
        </template>
        <template v-else-if="!editor">
          <span v-if="item.pendingDelete" class="in-use">待删除</span>
          <button
            v-else
            type="button"
            class="edit"
            :disabled="changing || loading"
            :aria-label="'修改' + (item.alias || '密钥') + ' ' + item.mask"
            @click="edit(item)"
          >
            修改
          </button>
          <button
            type="button"
            class="delete"
            :disabled="changing || loading"
            :aria-label="
              (item.pendingDelete ? '重试删除' : '删除') + (item.alias || '密钥') + ' ' + item.mask
            "
            @click="remove = item"
          >
            {{ item.pendingDelete ? '重试删除' : '删除' }}
          </button>
        </template>
      </div>
    </template>
  </div>
  <AccountConfirmation
    v-if="remove"
    title="删除 API Key？"
    confirm="确认删除"
    danger
    :disabled="changing || loading"
    @accept="change(remove)"
    @cancel="remove = undefined"
  >
    <strong>{{ name }} · {{ remove.alias ? remove.alias + ' · ' : '' }}{{ remove.mask }}</strong>
    <div>将从本机钥匙串移除此项。不会删除服务商或其他客户端中的密钥。</div>
  </AccountConfirmation>
</template>
<style scoped>
.saved-entry,
.inline-key {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}
#leftcue .service-heading .key-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  padding: 4px 7px;
  font-size: 12px;
  font-weight: 550;
  color: var(--brand);
  border-radius: 6px;
}
#leftcue .service-heading .key-toggle:hover,
#leftcue .service-heading .key-toggle[aria-expanded='true'] {
  background: var(--tint);
}
.key-toggle[aria-expanded='true'] svg {
  transform: rotate(180deg);
}
.inline-key {
  align-items: flex-end;
  margin: 4px 0 8px;
}
.inline-key label {
  display: grid;
  gap: 4px;
  flex: 1 1 110px;
  min-width: 0;
}
.inline-key label:first-child {
  flex: 2 1 210px;
}
#leftcue .inline-key input {
  background: var(--paper);
  color: var(--text);
  width: 100%;
  min-width: 0;
  height: 34px;
  padding: 6px 10px;
  border-radius: 7px;
  border: 1px solid var(--frame);
  font: inherit;
}
#leftcue .stored :deep(button) {
  font: inherit;
  min-height: 34px;
  color: var(--sub);
  padding: 4px 8px;
}
#leftcue .stored .save-key {
  background: var(--brand);
  color: var(--paper);
  border-radius: 8px;
  padding-inline: 12px;
}
.stored {
  flex-basis: 100%;
  border: 1px solid var(--line);
  border-radius: 10px;
  padding: 7px 12px;
  margin: 5px 0;
  background: var(--faint);
}
.stored p {
  margin: 4px 0;
}
.saved-entry {
  color: var(--text);
  min-height: 32px;
  overflow-wrap: anywhere;
}
.saved-entry + .saved-entry {
  border-top: 1px solid var(--line);
}
.in-use,
#leftcue .stored .saved-entry .add-key,
#leftcue .stored .saved-entry .edit {
  margin-left: auto;
  color: var(--brand);
}
#leftcue .stored .saved-entry .delete {
  color: light-dark(#ad352e, #ffa295);
}
</style>
