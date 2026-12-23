<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import PrivateEmail from './PrivateEmail.vue'
import {
  api,
  localDateTime,
  localSeconds,
  localTimeZone,
  subscriptionClock,
  subscriptionDays,
  subscriptionPayload,
  subscriptionServices,
  tierName,
  type SubscriptionCard,
  type SubscriptionTarget,
} from './model'
import { parseChatGPTSubscription, parseGrokSubscription, parsePlaySubscription } from './playSubscription'

const props = defineProps<{ target: SubscriptionTarget; current?: SubscriptionTarget; now: number }>()
const emit = defineEmits<{ cancel: []; imported: [] }>()
const dialog = ref<HTMLDialogElement>()
const email = ref('')
const text = ref('')
const workspace = ref(false)
const preview = ref<SubscriptionCard>()
const clearing = ref(false)
const busy = ref(false)
const issue = ref('')
const { source, saved, cancelled } = props.target
const outdated = cancelled && saved?.renewal === 'auto'
// A first Grok import must establish that this Cursor identity is billed
// by Grok. A manually entered date cannot establish that relationship.
const canEdit = source !== 'grok' || !!saved
const pasting = ref(!canEdit)
const renewal = ref<SubscriptionCard['renewal']>(cancelled ? 'end' : saved?.renewal || 'auto')
const date = ref(outdated ? '' : saved?.date || '')
const cycle = ref(saved?.cycle)
const recurring = computed(() => renewal.value === 'auto' && !!cycle.value)
const savedClock = computed(() => subscriptionClock(saved, date.value, renewal.value))
const clock = ref(savedClock.value)
const verifiedClock = computed(() => !!savedClock.value && saved?.clockVerified)
const allowPast = computed(
  () =>
    recurring.value ||
    (renewal.value === 'auto' &&
      saved?.renewal === 'auto' &&
      saved.date === date.value &&
      (saved.clock || '') === clock.value),
)
watch(
  [date, renewal],
  () => {
    clock.value = savedClock.value
  },
  { flush: 'sync' },
)
const today = computed(() => localDateTime(props.now).slice(0, 10))
const service = subscriptionServices[source]
const plan = tierName(source === 'play' ? 'Google' : service, props.target.tier)
const { url, link, parse, confirmation } = {
  play: {
    url: 'https://play.google.com/store/account/subscriptions',
    link: '打开 Google Play 订阅',
    parse: parsePlaySubscription,
    confirmation: '',
  },
  chatgpt: {
    url: 'https://chatgpt.com/settings/billing',
    link: '打开 ChatGPT 账单设置',
    parse: parseChatGPTSubscription,
    confirmation: '已核对当前工作区',
  },
  grok: {
    url: 'https://grok.com/dashboard/billing',
    link: '打开 Grok 账单',
    parse: parseGrokSubscription,
    confirmation: '已确认是个人套餐，并由 Grok 计费',
  },
}[source]
const label = (card: SubscriptionCard) => (card.renewal === 'auto' ? '下次续费' : '订阅到期')

// A background poll may have replaced the login, plan or imported record
// since this dialog opened. Never retarget an existing preview.
const current = computed(() => {
  const { target, current } = props
  if (
    current?.id === target.id &&
    current.source === target.source &&
    current.email.toLowerCase() === target.email.toLowerCase() &&
    current.tier === target.tier &&
    current.cancelled === target.cancelled &&
    current.saved?.at === target.saved?.at &&
    current.saved?.date === target.saved?.date &&
    current.saved?.cycle === target.saved?.cycle &&
    current.saved?.clock === target.saved?.clock &&
    current.saved?.clockVerified === target.saved?.clockVerified &&
    current.saved?.renewal === target.saved?.renewal &&
    current.saved?.manual === target.saved?.manual &&
    current.saved?.synced === target.saved?.synced
  )
    return current
})
const blocked = computed(() => current.value?.blocked || '')
onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => dialog.value?.close())

function back() {
  if (busy.value) return
  if (!preview.value && !clearing.value) {
    if (!current.value || !pasting.value || !canEdit) return emit('cancel')
    pasting.value = false
    text.value = email.value = ''
    workspace.value = false
  }
  preview.value = undefined
  clearing.value = false
  issue.value = ''
}
function switchToPaste() {
  pasting.value = true
  issue.value = ''
}
function paste(event: ClipboardEvent) {
  const field = event.target as HTMLTextAreaElement
  const length = event.clipboardData?.getData('text/plain').length || 0
  if (length + text.value.length - (field.selectionEnd - field.selectionStart) > 1024) {
    event.preventDefault()
    text.value = ''
    issue.value = '内容超过 1024 个字符，请仅复制一张订阅卡的必要信息。'
  }
}
function clearPreview() {
  clearing.value = true
  issue.value = ''
}
function review() {
  const target = current.value
  if (!target || target.blocked || busy.value || clearing.value || preview.value || !pasting.value) return
  if (email.value.trim().toLowerCase() !== target.email.toLowerCase()) {
    issue.value = '邮箱不匹配，请核对当前登录账号。'
    return
  }
  if (confirmation && !workspace.value) {
    issue.value = '请先勾选确认。'
    return
  }
  const card = parse(text.value, target.tier)
  if (!card) {
    issue.value = '未识别到匹配的订阅，请核对套餐名称和续费或到期说明。'
    return
  }
  if (target.cancelled && card.renewal === 'auto') {
    issue.value = '该账号已取消续费，请仅导入明确的到期日期。'
    return
  }
  if (!subscriptionPayload(target, email.value, card, props.now, workspace.value)) {
    issue.value = '日期无效或已过，请核对最新的订阅信息。'
    return
  }
  issue.value = ''
  preview.value = card
}

function manualPayload(target: SubscriptionTarget) {
  if (!canEdit || target.blocked || (target.cancelled && renewal.value === 'auto')) return
  const remaining = subscriptionDays(date.value, props.now)
  if (remaining == null || (remaining < 0 && !allowPast.value) || !date.value.startsWith('20')) {
    issue.value = '请选择今天或之后的有效日期。'
    return
  }
  const time = clock.value.length === 5 ? clock.value + ':00' : clock.value
  if (time) {
    const at = localSeconds(date.value + 'T' + time)
    if (at == null || (at <= props.now && !allowPast.value)) {
      issue.value = '请填写有效的未来时间，或留空仅保存日期。'
      return
    }
  }
  return {
    id: target.id,
    source: target.source,
    email: target.email,
    tier: target.tier,
    renewal: renewal.value,
    cycle: recurring.value ? cycle.value : undefined,
    date: date.value,
    manual: true,
    ...(time ? { clock: time } : {}),
  }
}

function submit() {
  if (preview.value || clearing.value) return
  return pasting.value ? review() : save()
}

async function save() {
  const target = current.value
  if (!target || busy.value) return
  issue.value = ''
  const payload = clearing.value
    ? target.saved && { source: target.source, id: target.id, email: target.email, clear: true }
    : pasting.value
      ? preview.value && subscriptionPayload(target, email.value, preview.value, props.now, workspace.value)
      : manualPayload(target)
  if (!payload) {
    issue.value ||= '账号、套餐或日期已变化，请重新核对。'
    return
  }
  busy.value = true
  try {
    const result = await api<{ ok: boolean }>('import/subscription', 'POST', payload)
    if (result.ok) emit('imported')
    else issue.value = '保存失败，请稍后重试。'
  } catch {
    issue.value = '无法保存，请刷新账号并核对套餐和日期。'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog ref="dialog" class="subscription-import" aria-labelledby="import-title" @cancel.prevent="back">
    <form autocomplete="off" @submit.prevent="submit" @input="issue = ''">
      <h2 id="import-title">
        {{ clearing ? '清除订阅日期？' : preview ? '确认订阅日期' : pasting ? '导入订阅日期' : '管理日期' }}
      </h2>
      <p v-if="!current" role="alert">账号或订阅信息已变化，请关闭后重新选择。</p>
      <template v-else-if="clearing && target.saved">
        <p>
          {{ service }} · {{ plan
          }}<template v-if="!outdated">
            · {{ label(target.saved) }} {{ target.saved.date }} {{ target.saved.clock }}
          </template>
        </p>
        <p>仅清除本机保存的订阅日期，服务商的订阅不受影响。</p>
      </template>
      <template v-else-if="preview">
        <div class="preview" role="status">
          <span>{{ service }} · {{ plan }}</span>
          <PrivateEmail :email="email.trim()" />
          <strong>{{ label(preview) }} {{ preview.date }}</strong>
        </div>
        <p>{{ target.saved ? '保存后将替换当前日期。' : '' }}粘贴原文不会保存。</p>
        <p v-if="blocked" role="alert">{{ blocked }}</p>
      </template>
      <template v-else-if="!pasting">
        <div class="owner">
          <strong>{{ service }} · {{ plan }}</strong>
          <PrivateEmail :email="current.email" />
        </div>
        <fieldset :disabled="busy || !!blocked" class="date-fields">
          <div class="date-kind" role="group" aria-label="续费方式">
            <button
              type="button"
              :aria-pressed="renewal === 'auto'"
              :disabled="target.cancelled"
              @click="renewal = 'auto'"
            >
              自动续费
            </button>
            <button type="button" :aria-pressed="renewal === 'end'" @click="renewal = 'end'">到期停止</button>
          </div>
          <label>
            {{ recurring ? '已知续费日期' : renewal === 'auto' ? '下次续费日期' : '到期日期' }}
            <input
              type="date"
              v-model="date"
              required
              :min="allowPast ? '2000-01-01' : today"
              max="2099-12-31"
              autofocus
            />
          </label>
          <label v-if="renewal === 'auto'">
            续费周期
            <select v-model="cycle">
              <option :value="undefined">不推算</option>
              <option value="monthly">每月</option>
              <option value="yearly">每年</option>
            </select>
          </label>
          <details class="date-options" :open="!!savedClock">
            <summary>{{ verifiedClock ? '官网时间' : '具体时间' }}</summary>
            <label
              >本机时区 {{ localTimeZone }}
              <input type="time" v-model="clock" step="1" :readonly="verifiedClock" />
            </label>
          </details>
          <div class="date-options">
            <button v-if="!blocked" type="button" @click="switchToPaste">粘贴官网订阅信息</button>
          </div>
        </fieldset>
        <p v-if="blocked" role="alert">{{ blocked }}</p>
        <p v-else-if="outdated">已取消续费，请填写到期日期。</p>
      </template>
      <template v-else>
        <p v-if="outdated">已取消续费，原续费日期已隐藏。可导入到期日期或清除原记录。</p>
        <p v-else-if="target.saved">
          已记录 {{ label(target.saved) }} {{ target.saved.date }} {{ target.saved.clock }}
        </p>
        <p v-if="blocked" role="alert">{{ blocked }}</p>
        <template v-else>
          <p>
            <a :href="url" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer">
              {{ link }} ↗
            </a>
          </p>
          <p v-if="source === 'chatgpt'">请在设置中核对当前邮箱与工作区，仅粘贴套餐与续费或到期说明。</p>
          <p v-else-if="source === 'grok'">
            请核对当前个人 Profile 的 Email，勿使用发票邮箱。仅粘贴 Current plan、Premium 和 Renews
            或明确的到期日期。
          </p>
          <p v-else>请核对页面当前邮箱，仅粘贴一张 Google AI 订阅卡的产品名、状态和日期。</p>
          <label
            >{{ source === 'grok' ? '个人 Profile 的 Email' : '页面当前邮箱' }}
            <input
              type="email"
              v-model="email"
              required
              maxlength="254"
              autocomplete="off"
              spellcheck="false"
              placeholder="手动输入页面显示的邮箱"
              autofocus
            />
          </label>
          <label v-if="confirmation" class="confirm-workspace">
            <input type="checkbox" v-model="workspace" required />{{ confirmation }}
          </label>
          <label
            >订阅摘要 · {{ plan }}
            <textarea
              v-model="text"
              rows="4"
              maxlength="1024"
              required
              autocomplete="off"
              spellcheck="false"
              aria-describedby="import-help"
              placeholder="粘贴一张订阅卡的必要信息"
              @paste="paste"
            ></textarea>
          </label>
          <p id="import-help">请勿粘贴整页、金额或付款资料。原文仅在当前页面解析。</p>
        </template>
      </template>
      <p v-if="issue" role="alert">{{ issue }}</p>
      <div class="actions">
        <button
          v-if="current && target.saved && !preview && !clearing"
          type="button"
          class="clear"
          :disabled="busy"
          @click="clearPreview"
        >
          清除日期
        </button>
        <button type="button" :disabled="busy" @click="back">
          {{ current && (preview || clearing || (pasting && canEdit)) ? '返回' : '取消' }}
        </button>
        <button
          v-if="current && (clearing || preview)"
          type="button"
          class="primary"
          :disabled="busy || (!clearing && !!blocked)"
          @click="save"
        >
          {{ busy ? '保存中…' : clearing ? '确认清除' : '确认保存' }}
        </button>
        <button
          v-else-if="current && !blocked"
          type="submit"
          class="primary"
          :disabled="
            busy || (pasting ? !!confirmation && !workspace : verifiedClock && cycle === saved?.cycle)
          "
        >
          {{ busy ? '保存中…' : pasting ? '预览' : '保存' }}
        </button>
      </div>
    </form>
  </dialog>
</template>

<style scoped>
.subscription-import {
  width: min(435px, calc(100vw - 24px));
  margin: auto;
  padding: 20px;
  border: 1px solid var(--frame);
  border-radius: 15px;
  color: var(--text);
  background: var(--paper);
  box-shadow: 0 18px 75px #081d1833;
  font: inherit;
  overflow-wrap: anywhere;
}
.subscription-import::backdrop {
  background: #0c1f1d61;
}
form,
label,
.preview {
  display: grid;
  gap: 8px;
}
label {
  margin-top: 4px;
  min-width: 0;
}
p {
  margin: 0;
  font-size: 12px;
  color: var(--sub);
}
a {
  color: var(--brand);
}
input:not([type='checkbox']),
select,
textarea {
  min-width: 0;
  width: 100%;
  border: 1px solid var(--frame);
  border-radius: 8px;
  background: var(--paper);
  font: inherit;
  color: var(--text);
  padding: 8px 10px;
  resize: vertical;
}
.owner,
div.date-options {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: 2px 8px;
  color: var(--sub);
  font-size: 12px;
}
.owner strong {
  color: var(--text);
  font-weight: 550;
}
.date-fields {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  margin: 6px 0 0;
  min-width: 0;
  padding: 0;
  border: 0;
}
.date-kind,
.date-options {
  grid-column: 1 / -1;
}
summary {
  color: var(--sub);
  cursor: pointer;
  font-size: 12px;
}
.date-kind {
  display: flex;
  border-radius: 9px;
  padding: 3px;
  background: var(--faint);
}
:is(#leftcue, body) .date-kind button {
  flex: 1;
  color: var(--sub);
  padding: 6px 8px;
  text-align: center;
}
:is(#leftcue, body) .date-kind button[aria-pressed='true'] {
  color: var(--brand);
  font-weight: 600;
  background: var(--paper);
  box-shadow: 0 1px 4px #071e181c;
}
.date-options small {
  font-size: 11.5px;
}
:is(#leftcue, body) .date-options button {
  color: var(--brand);
  padding-block: 4px;
}
:is(#leftcue, body) .date-options button:hover {
  text-decoration: underline;
}
@media (max-width: 400px) {
  .date-fields {
    grid-template-columns: minmax(0, 1fr);
  }
}
.preview {
  background: var(--faint);
  padding: 12px;
  border-radius: 8px;
}
.actions,
.confirm-workspace {
  display: flex;
  align-items: center;
  gap: 6px;
}
.actions {
  margin-top: 8px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
:is(#leftcue, body) .actions button {
  padding: 7px 12px;
}
:is(#leftcue, body) .actions .primary {
  color: var(--onbrand);
  background: var(--brand);
}
:is(#leftcue, body) .actions .clear,
[role='alert'] {
  color: var(--warn);
  margin-right: auto;
}
</style>
