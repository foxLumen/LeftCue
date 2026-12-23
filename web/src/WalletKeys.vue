<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, dateTime } from './model'
import AccountConfirmation from './AccountConfirmation.vue'
import KeyAlias from './KeyAlias.vue'
import type { WalletChoice, SavedWalletKey } from './refresh'

const props = defineProps<{
  id: string
  provider: string
  alias?: string
  pending: boolean
  wait: number
  connected: boolean
  mask?: string
  path?: string
  stored?: boolean
  visible?: boolean
  grantVersion?: string
  version?: number
}>()
const emit = defineEmits<{
  bind: [candidate: string, grantVersion?: string]
  manual: []
  changed: []
  disconnect: [grantVersion: string]
}>()
const options = ref<WalletChoice[]>([])
const source = computed(() => (props.provider === '智谱' ? 'bigmodel' : 'deepseek'))
const bound = ref<SavedWalletKey>()
// Load only local labels for the expanded card. Never match by mask.
watch(
  [() => props.visible, () => props.stored, () => props.grantVersion, () => props.version, source],
  async (_, __, cleanup) => {
    bound.value = undefined
    if (!props.visible || !props.stored || !props.grantVersion) return
    let stale = false
    cleanup(() => {
      stale = true
    })
    try {
      const { items } = await api<{ items: SavedWalletKey[] }>('wallet-keys', 'POST', {
        source: source.value,
      })
      if (!stale) bound.value = items.find((i) => i.grantVersion === props.grantVersion && !i.pendingDelete)
    } catch {
      // The card still supports revocation if the labels cannot be loaded.
    }
  },
  { immediate: true },
)
const selected = ref('')
const editing = ref(false)
const loading = ref(false)
const unavailable = ref(false)
const active = computed(() => options.value.find((o) => o.id === selected.value))
const review = ref<'bind' | 'replace' | 'disconnect'>()
const target = computed(() => props.provider + ' API' + (props.alias ? ' · ' + props.alias : ''))
const reviewText = computed(() =>
  review.value === 'disconnect' ? '解除授权' : review.value === 'replace' ? '更换密钥' : '绑定密钥',
)
watch(
  () => [
    selected.value,
    props.id,
    props.alias,
    props.provider,
    props.connected,
    props.path,
    props.mask,
    props.pending,
    props.stored,
    props.visible,
    props.version,
    props.grantVersion,
  ],
  () => {
    review.value = undefined
  },
)
function approve() {
  const kind = review.value
  review.value = undefined
  if (!kind || props.pending || document.hidden) return
  if (kind === 'disconnect') {
    if (props.connected && props.grantVersion) emit('disconnect', props.grantVersion)
  } else if (!props.wait && active.value && !active.value.current && (kind === 'replace') === props.connected)
    emit('bind', active.value.id, props.grantVersion)
}
let version = 0
async function discover() {
  const current = ++version
  loading.value = true
  unavailable.value = false
  try {
    const rows = await api<WalletChoice[]>('wallet-candidates', 'POST', { id: props.id })
    if (version !== current) return
    options.value = rows
    selected.value = rows.find((o) => o.current)?.id ?? rows[0]?.id ?? ''
  } catch {
    if (version === current) {
      options.value = []
      selected.value = ''
      unavailable.value = true
    }
  } finally {
    if (version === current) loading.value = false
  }
}
watch(
  [
    () => props.connected,
    () => props.mask,
    () => props.path,
    () => props.stored,
    () => props.grantVersion,
    () => props.visible,
  ],
  () => {
    version++
    editing.value = false
    loading.value = false
    options.value = []
    selected.value = ''
    if (!props.connected && props.visible) void discover()
  },
  { immediate: true },
)
watch(
  () => props.version,
  () => {
    if (props.visible && (!props.connected || editing.value)) void discover()
  },
)
function toggle() {
  editing.value = !editing.value
  if (editing.value) void discover()
  else {
    version++
    options.value = []
    selected.value = ''
    loading.value = false
  }
}
function manage(action: 'replace' | 'disconnect') {
  if (!props.visible || props.pending || !props.connected || !props.stored || !props.grantVersion) return
  if (action === 'disconnect') review.value = 'disconnect'
  else if (!editing.value) toggle()
}
defineExpose({ manage })
</script>

<template>
  <template v-if="connected">
    <span v-if="mask" class="mask">当前密钥 {{ mask }}</span>
    <KeyAlias
      v-if="bound"
      :key="bound.id"
      :item="bound"
      :source="source"
      :disabled="pending"
      @changed="emit('changed')"
    />
    <button v-if="path || stored" :disabled="pending" @click="toggle">
      {{ editing ? '取消更换' : '更换密钥' }}
    </button>
    <button :disabled="pending || !grantVersion" @click="review = 'disconnect'">解除授权</button>
    <span v-if="path && !editing" class="path bound">{{ path }}</span>
  </template>
  <template v-if="!connected || editing">
    <button :disabled="pending" title="在当前服务商下填写 API Key，保存后可选择绑定" @click="emit('manual')">
      {{ editing ? '输入新密钥' : '手动输入' }}
    </button>
    <span v-if="loading" role="status">正在读取本机配置…</span>
    <span v-else-if="unavailable" role="status">暂时无法读取配置</span>
    <span v-else-if="editing && !options.length">未找到可用的本机密钥</span>
    <div
      v-else-if="options.length"
      class="choices"
      role="radiogroup"
      :aria-label="provider + ' 余额查询密钥'"
    >
      <label v-for="o in options" :key="o.id" :class="{ selected: selected === o.id }">
        <input type="radio" :name="'wallet-' + id" v-model="selected" :value="o.id" :disabled="pending" />
        <span class="key">
          <span class="line">
            <b class="mask">{{ o.mask }}</b>
            <span>{{ o.alias || o.source }}</span
            ><span v-if="o.saved" class="rank">已保存</span>
            <span v-if="o.official" class="rank">{{ o.default ? '官方默认' : '官方目录 · 自定义' }}</span>
            <span v-if="o.current" class="rank">当前使用</span>
            <time v-if="o.configured">{{ dateTime(o.configured) }}</time>
          </span>
          <span v-if="o.path" class="path">{{ o.path }}</span>
          <span v-for="p in o.also" :key="p" class="path">{{ p }}</span>
        </span>
      </label>
      <div class="actions">
        <button :disabled="pending" @click="discover">重新查找</button>
        <button
          class="apply"
          :disabled="pending || !!wait || !active || active.current"
          @click="review = connected ? 'replace' : 'bind'"
        >
          {{ pending ? '查询中…' : connected ? '更换并查询' : '绑定到此卡' }}
        </button>
      </div>
    </div>
  </template>
  <AccountConfirmation
    v-if="review"
    :title="reviewText + '？'"
    :confirm="review === 'disconnect' ? '确认解除' : review === 'replace' ? '确认更换' : '确认绑定'"
    :danger="review === 'disconnect'"
    :disabled="pending || (review !== 'disconnect' && (!!wait || !active || active.current))"
    @cancel="review = undefined"
    @accept="approve"
  >
    <strong class="target">{{ target }}</strong>
    <template v-if="review === 'disconnect'">
      <div v-if="mask" class="credential">
        {{ mask }}<span class="path">{{ path }}</span>
      </div>
      将停止这张卡的自动和手动查询，保留上次余额。{{
        path
          ? '原配置文件不会改动。'
          : stored
            ? 'API Key 仍保留在本机钥匙串中。'
            : 'LeftCue 保存的手填密钥将被移除。'
      }}
    </template>
    <template v-else-if="active">
      <div v-if="review === 'replace'" class="credential">
        当前使用　{{ mask }}<span class="path">{{ path }}</span>
      </div>
      <div class="credential">
        {{ review === 'replace' ? '改用' : '将使用' }}　{{ active.mask }} · {{ active.alias || active.source
        }}<span v-if="active.path" class="path">{{ active.path }}</span>
      </div>
      {{
        review === 'replace' ? '查询成功后才替换原绑定。' : '请核对这把密钥属于此卡的计费账号。'
      }}确认后将查询余额并自动刷新。
    </template>
  </AccountConfirmation>
</template>
<style scoped>
.target {
  display: block;
  color: var(--text);
  margin-bottom: 8px;
}
.credential {
  padding: 8px 10px;
  border-radius: 8px;
  background: var(--faint);
  margin-bottom: 8px;
  color: var(--text);
}

.choices {
  flex-basis: 100%;
  display: grid;
  gap: 5px;
  margin: 4px 0;
}
label {
  display: flex;
  gap: 9px;
  padding: 8px 10px;
  align-items: center;
  border: 1px solid var(--line);
  border-radius: 9px;
  cursor: pointer;
}
label.selected {
  background: var(--faint);
  border-color: var(--brand);
}
input[type='radio'] {
  margin: 0;
  accent-color: var(--brand);
  width: 14px;
  height: 14px;
  flex: none;
}
.key {
  min-width: 0;
  flex: 1;
}
.line,
.actions {
  display: flex;
  align-items: center;
  gap: 4px 9px;
  flex-wrap: wrap;
}
.actions {
  justify-content: flex-end;
}
.rank {
  color: var(--brand);
  font-size: 11px;
}
.mask,
.path {
  font-family: ui-monospace, monospace;
}
.mask {
  color: var(--text);
  letter-spacing: 0.03em;
}
.path {
  display: block;
  overflow-wrap: anywhere;
  font-size: 11px;
  color: var(--sub);
}
.bound {
  flex-basis: 100%;
  text-align: right;
}
time {
  font-size: 11px;
  margin-left: auto;
}
#leftcue .actions button.apply {
  background: var(--brand);
  color: var(--paper);
  padding: 5px 11px;
  border-radius: 7px;
}
</style>
