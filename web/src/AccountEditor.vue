<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import WalletEditor from './WalletEditor.vue'
import PrivateEmail from './PrivateEmail.vue'
import {
  measurementChanged,
  isDeepSeek,
  localProfiles,
  apis,
  subscriptions,
  switchProduct,
} from './accountSections'
import type { Wallet } from './apiBalance'
import {
  accountBrand,
  accountLabel,
  creditName,
  dateTime,
  importedSubscription,
  resetStamp,
  limitExpired,
  localDateTime,
  localSeconds,
  localTimeZone,
  manualTerm,
  profileSummary,
  quotaName,
  remainingPercent,
  tierName,
  validPlatformId,
  type AccountView,
  type Account,
  type Limit,
  type Quota,
} from './model'

const props = defineProps<{
  account: Account
  brand?: string
  focusTag?: boolean
  balanceConnected?: boolean
  choices: Quota[]
  profiles?: AccountView[]
  unidentified: boolean
  now: number
  limitNow: number
  fresh: boolean
  busy: boolean
  error: string
  unavailable?: string
}>()
const emit = defineEmits<{
  save: [account: Account]
  cancel: []
  remove: []
  retry: []
}>()

const panel = ref<HTMLElement>()
const tags = computed(() => [
  ...new Set(['开发账号', ...(props.profiles ?? []).map((a) => a.tag).filter(Boolean)]),
])
const walletEditor = ref<InstanceType<typeof WalletEditor>>()
const confirming = ref(false)
const issue = ref('')
const draft = reactive({
  ...props.account,
  linkedId: props.account.linkedId || '',
  email: props.account.email || '',
  providerAccountId: props.account.providerAccountId || '',
  tag: props.fresh && !props.account.tag ? '开发账号' : props.account.tag,
  balance: props.account.balance ?? ('' as const),
  spent: props.account.spent ?? ('' as const),
  cardCount: props.account.cardCount ?? ('' as const),
  credits: props.account.credits ?? ('' as const),
  limits: (props.account.limits ?? []).map((l) => ({ ...l, left: l.left as number | '' })),
  cards: (props.account.cards ?? []).map((b) => ({ ...b, count: b.count as number | '' })),
})
const editingWallet = computed(() => !props.fresh && props.account.type === 'api' && !!props.account.wallet)
const connectedWallet = computed(() => editingWallet.value && !!props.balanceConnected)
const deepSeekAPI = computed(() => draft.type === 'api' && isDeepSeek(draft.provider))
function normalizeProvider() {
  if (!isDeepSeek(draft.provider)) return
  if (
    draft.type === 'subscription' &&
    !props.fresh &&
    props.account.type === 'subscription' &&
    isDeepSeek(props.account.provider)
  )
    return
  draft.provider = 'DeepSeek'
  choose('api')
}
const choices = computed(() =>
  props.unidentified ? [] : props.choices.filter((q) => q.provider === draft.provider.trim()),
)
const logins = computed(() =>
  draft.type === 'api' && !props.account.wallet
    ? localProfiles(props.profiles ?? [], draft.provider.trim())
    : [],
)
const reused = ref('')
watch(
  () => [draft.type, draft.provider] as const,
  () => {
    const rows = logins.value
    if (reused.value && draft.email !== reused.value) reused.value = ''
    if (reused.value && !rows.some((a) => a.quota?.email === reused.value)) {
      draft.email = ''
      reused.value = ''
    }
    if (props.fresh && !draft.email && rows.length === 1 && !draft.providerAccountId) {
      draft.email = reused.value = rows[0].quota!.email!
    }
  },
  { immediate: true },
)
function useLogin(email: string) {
  draft.email = reused.value = email
}
const automatic = computed(() => choices.value.find((q) => q.id === draft.linkedId))
const profile = computed(() => automatic.value && profileSummary(automatic.value, props.now))
const imported = computed(() => importedSubscription(automatic.value))
const originalTime = localDateTime(props.account.until)
const day = ref(originalTime.slice(0, 10) || props.account.untilDay || '')
const clock = ref(originalTime.slice(11))
watch(day, () => (clock.value = ''))
const automaticTime = computed(() => localDateTime(automatic.value?.until || 0))
const pinned = props.fresh && !!props.account.linkedId
const hasWindows = computed(() => !!automatic.value?.limits?.length)
function resetLabel(limit: Limit) {
  if (limit.reset || limit.resetDayUTC) {
    return resetStamp(limit).label + ' 重置' + (limit.resetManual ? ' · 手填' : '')
  }
  return '重置时间未提供'
}
const dated = computed(() => automatic.value?.cards || [])
const available = computed(() => {
  const total = automatic.value?.cardCount
  return total == null ? null : Math.max(0, total - dated.value.reduce((sum, b) => sum + b.count, 0))
})
const showCards = computed(
  () =>
    draft.provider.trim() !== 'Cursor' &&
    (draft.provider !== 'Google' ||
      !!draft.cards.length ||
      draft.cardCount !== '' ||
      automatic.value?.cardCount != null),
)
watch(
  () => [draft.type, draft.provider.trim()],
  ([type, provider]) => {
    if (!props.fresh || type !== 'api' || draft.balance !== '' || draft.spent !== '') return
    if (apis.includes(provider)) draft.currency = ['DeepSeek', '智谱'].includes(provider) ? 'CNY' : 'USD'
  },
)

onMounted(async () => {
  await nextTick()
  const input = panel.value?.querySelector<HTMLInputElement>(
    props.focusTag
      ? '.tag-field'
      : props.fresh && !pinned && !draft.provider
        ? '[list=editor-providers]'
        : '.alias-field',
  )
  panel.value?.scrollIntoView({ block: 'nearest' })
  input?.focus()
  if (props.focusTag) input?.select()
})

function choose(type: Account['type']) {
  if (draft.linkedId || props.account.wallet || props.busy || draft.type === type) return
  const api = type === 'api'
  draft.provider = switchProduct(draft.provider, type)
  if (api && !['USD', 'CNY', 'EUR'].includes(draft.currency)) draft.currency = 'USD'
  draft.type = type
  issue.value = ''
}

function seconds(event: Event, previous: number) {
  const input = event.target as HTMLInputElement
  const value = localSeconds(input.value, previous)
  input.setCustomValidity(value == null ? '请填写有效的本地时间。' : '')
  return value ?? previous
}

function addWindow() {
  const name = ['5 小时', '7 天'].find((name) => !draft.limits.some((l) => l.name === name))
  draft.limits.push({ name: name ?? '', left: '', reset: 0 })
  focusLast('.editor-limit input[type=number]')
}

function addBatch() {
  draft.cards.push({ count: '', expires: 0 })
  focusLast('.editor-batch input[type=number]')
}
async function focusLast(selector: string) {
  await nextTick()
  const fields = panel.value?.querySelectorAll<HTMLElement>(selector)
  fields?.[fields.length - 1]?.focus()
}

function cancel() {
  if (props.busy) return
  if (confirming.value) {
    confirming.value = false
    focusLast('.editor-remove')
  } else emit('cancel')
}
defineExpose({ cancel })
function askRemove() {
  if (props.fresh || props.busy || props.unavailable) return
  confirming.value = true
  issue.value = ''
  focusLast('.editor-back')
}

function save() {
  if (props.busy || props.unavailable || confirming.value) return
  if (connectedWallet.value) {
    // Editing presentation must preserve the complete wallet and its binding.
    emit('save', { ...props.account, alias: draft.alias.trim(), tag: draft.tag.trim() })
    return
  }
  normalizeProvider()
  const original = props.account
  const type = draft.type
  const api = type === 'api'
  const provider = draft.provider.trim()
  const alias = draft.alias.trim()
  issue.value = ''
  if (!provider) {
    issue.value = '请填写服务商。'
    return
  }
  if (!validPlatformId(draft.providerAccountId.trim())) {
    issue.value = '请核对平台账号 ID，不要填写邮箱或密钥。'
    return
  }
  const limits: Account['limits'] = []
  const cards: Account['cards'] = []
  if (!api) {
    if (
      draft.cardCount !== '' &&
      (!Number.isInteger(draft.cardCount) || draft.cardCount < 0 || draft.cardCount > 100000)
    ) {
      issue.value = '请填写 0 到 100000 之间的整数张数。'
      return
    }
    if (
      draft.credits !== '' &&
      (!Number.isFinite(draft.credits) || draft.credits < 0 || draft.credits > 1e12)
    ) {
      issue.value = '请填写有效的剩余积分。'
      return
    }
    for (const l of hasWindows.value ? original.limits : draft.limits) {
      const name = l.name.trim()
      if (
        !name ||
        new TextEncoder().encode(name).length > 90 ||
        l.left === '' ||
        !Number.isFinite(l.left) ||
        l.left < 0 ||
        l.left > 100 ||
        l.reset < 0
      ) {
        issue.value = '请检查窗口名称、剩余百分比和重置时间。'
        return
      }
      limits.push({ name, left: l.left, reset: l.reset })
    }
    const batches = !showCards.value
      ? provider === original.provider
        ? original.cards
        : []
      : available.value === 0
        ? original.cards
        : draft.cards
    for (const b of batches) {
      if (
        b.count === '' ||
        !Number.isInteger(b.count) ||
        b.count < 1 ||
        b.count > 100000 ||
        !b.expires ||
        b.expires < 0
      ) {
        issue.value = '每批重置卡都需要填写张数和有效期。'
        return
      }
      cards.push({ count: b.count, expires: b.expires })
    }
  }
  let wallet: Wallet | undefined
  if (api && walletEditor.value) {
    const result = walletEditor.value.read()
    if (typeof result === 'string') {
      issue.value = result
      return
    }
    wallet = result
    if (
      wallet &&
      props.account.providerAccountId &&
      draft.providerAccountId.trim() !== props.account.providerAccountId
    ) {
      issue.value = '更换平台账号 ID 前，请先清除原余额快照并保存。'
      return
    }
  }
  const term = api ? { until: 0 } : manualTerm(day.value, clock.value, original.until)
  if (!term) {
    issue.value = '请检查订阅日期和时间。'
    return
  }
  const next: Account = {
    id: original.id || crypto.randomUUID(),
    type,
    provider,
    alias,
    email: draft.email.trim() || undefined,
    providerAccountId: draft.providerAccountId.trim() || undefined,
    tag: draft.tag.trim(),
    linkedId: api ? undefined : draft.linkedId || undefined,
    tier: api ? '' : draft.tier.trim(),
    renewal: api ? '' : draft.renewal,
    cycle: !api && draft.renewal === 'auto' && day.value ? draft.cycle || undefined : undefined,
    ...term,
    limits,
    credits: !api && provider === 'Google' && draft.credits !== '' ? draft.credits : undefined,
    cardCount:
      !api && (showCards.value || provider === original.provider) && draft.cardCount !== ''
        ? draft.cardCount
        : undefined,
    cards,
    currency: draft.currency,
    balance: api && draft.balance !== '' ? draft.balance : null,
    wallet,
    spent: api && draft.spent !== '' ? draft.spent : null,
    updated: Math.floor(Date.now() / 1000),
  }
  // Editing a label does not mean that a new reading was taken.
  if (!props.fresh && !measurementChanged(original, next)) next.updated = original.updated
  emit('save', next)
}
</script>

<template>
  <div ref="panel" class="account-editor" role="region" aria-labelledby="editor-heading">
    <form class="editor-form" autocomplete="off" @submit.prevent="save" @input="issue = ''">
      <div class="editor-heading">
        <h4 id="editor-heading">
          {{
            confirming
              ? '删除账号记录？'
              : unidentified
                ? '补充手动订阅'
                : fresh && !pinned
                  ? draft.type === 'api'
                    ? '添加 API 账号'
                    : '添加订阅账号'
                  : '编辑 ' + (brand || account.provider) + (draft.type === 'api' ? ' API 账号' : ' 订阅账号')
          }}
        </h4>
        <PrivateEmail v-if="!confirming && editingWallet && account.email" :email="account.email" />
      </div>

      <div v-if="confirming" class="editor-body">
        从本机移除「{{ account.alias || account.provider }}」及其手填信息。历史用量和服务商账号不会受影响。
      </div>
      <div v-else class="editor-body">
        <fieldset class="editor-fields" :disabled="busy">
          <div
            v-if="fresh && !pinned && !unidentified"
            class="editor-types"
            role="group"
            aria-label="账号类型"
          >
            <button
              type="button"
              v-if="!deepSeekAPI"
              :disabled="!!draft.linkedId || unidentified || !!account.wallet"
              :aria-pressed="draft.type === 'subscription'"
              @click="choose('subscription')"
            >
              订阅
            </button>
            <button
              type="button"
              :disabled="!!draft.linkedId || unidentified"
              :aria-pressed="draft.type === 'api'"
              @click="choose('api')"
            >
              API
            </button>
          </div>
          <div class="editor-grid">
            <label v-if="!editingWallet && !pinned"
              >服务商
              <input
                v-model="draft.provider"
                @change="normalizeProvider"
                required
                maxlength="64"
                :disabled="!!draft.linkedId || unidentified || !!account.wallet"
                list="editor-providers"
                placeholder="选择或输入服务商"
              />
              <datalist id="editor-providers">
                <option
                  v-for="name in draft.type === 'api' ? apis : subscriptions"
                  :key="name"
                  :value="name"
                />
              </datalist>
            </label>
            <label
              >账号别名
              <input class="alias-field" v-model="draft.alias" maxlength="64" placeholder="可选" />
            </label>
            <div v-if="!editingWallet" class="email-field">
              邮箱
              <PrivateEmail v-if="automatic?.email" :key="'auto:' + automatic.id" :email="automatic.email" />
              <PrivateEmail v-else :key="draft.linkedId" v-model:email="draft.email" editable />
              <template v-if="logins.length && !draft.providerAccountId">
                <small v-if="reused && draft.email === reused">已填入本机登录邮箱，可修改</small>
                <template v-else-if="!draft.email">
                  <button
                    v-for="a in logins"
                    type="button"
                    class="use-login"
                    :key="a.id"
                    @click="useLogin(a.quota!.email!)"
                  >
                    使用 {{ a.alias || a.brand }} 的邮箱
                  </button>
                </template>
              </template>
            </div>
            <label
              >标签
              <input
                class="tag-field"
                v-model="draft.tag"
                list="editor-tags"
                maxlength="64"
                placeholder="可选"
              />
              <datalist id="editor-tags"><option v-for="name of tags" :key="name" :value="name" /></datalist>
            </label>
            <label v-if="draft.type === 'subscription'"
              >套餐
              <input
                :value="automatic?.tier ? tierName(accountBrand(automatic), automatic.tier) : draft.tier"
                @input="draft.tier = ($event.target as HTMLInputElement).value"
                :disabled="!!automatic?.tier"
                maxlength="64"
                placeholder="可选"
              />
            </label>
            <label v-else-if="!editingWallet"
              >币种
              <select v-model="draft.currency">
                <option value="USD">USD · 美元</option>
                <option value="CNY">CNY · 人民币</option>
                <option value="EUR">EUR · 欧元</option>
              </select>
            </label>
            <label v-if="draft.type === 'api' && !editingWallet">
              可用余额<input v-model.number="draft.balance" type="number" step="any" placeholder="可选" />
            </label>
          </div>

          <template v-if="draft.type === 'subscription'">
            <div v-if="unidentified">
              无法核实本次快照的账号。手填信息会单独保存，不会关联到这次快照或后续登录的账号。
            </div>
            <details v-if="!unidentified" class="manual-extra">
              <summary>账号标识与关联</summary>
              <div class="editor-grid">
                <label>
                  平台账号 ID
                  <input v-if="automatic?.providerAccountId" readonly :value="automatic.providerAccountId" />
                  <input
                    v-else
                    v-model="draft.providerAccountId"
                    maxlength="128"
                    spellcheck="false"
                    placeholder="可选，请勿填入密钥"
                  />
                </label>
                <label v-if="draft.linkedId || !fresh">
                  本地记录 ID
                  <input readonly :value="draft.linkedId || account.id" />
                </label>
              </div>
              <div v-if="choices.length || draft.linkedId">
                <label
                  >关联本机账号
                  <select v-model="draft.linkedId" :disabled="pinned">
                    <option value="">不关联，手动维护</option>
                    <option v-if="draft.linkedId && !automatic" :value="draft.linkedId">
                      原关联账号 · 暂无快照
                    </option>
                    <option v-for="q in choices" :key="q.id" :value="q.id">
                      {{ accountLabel(quotaName(q), q) }}{{ q.inactive ? ' · 非当前账号' : '' }}
                    </option>
                  </select>
                </label>
                <div v-if="profile?.status" class="editor-readout">
                  <span>订阅状态 {{ profile.status }}</span>
                </div>
                <p v-if="pinned">已有手动订阅时，请在原记录中关联此账号，避免重复。</p>
                <p v-if="draft.linkedId">自动取得的字段只读，缺少的字段可手填。解除关联后保留手填内容。</p>
                <p v-if="imported">
                  {{ imported.renewal === 'auto' ? '下次续费' : '订阅到期' }}
                  {{
                    [imported.date, imported.clock].filter(Boolean).join(' ')
                  }}。可在卡片上直接修改。下方的备用日期会在清除后恢复。
                </p>
              </div>
            </details>
            <div class="editor-grid term-fields">
              <label
                >续费方式
                <select
                  :value="automatic?.renewal || draft.renewal"
                  :disabled="!!automatic?.renewal"
                  @change="draft.renewal = ($event.target as HTMLSelectElement).value as Account['renewal']"
                >
                  <option value="">未设置</option>
                  <option value="auto">自动续费</option>
                  <option value="end">到期停止</option>
                </select>
              </label>
              <label
                >{{
                  (automatic?.renewal || draft.renewal) === 'auto'
                    ? '下次续费日期'
                    : (automatic?.renewal || draft.renewal) === 'end'
                      ? '到期日期'
                      : '续费或到期日期'
                }}
                <input
                  type="date"
                  min="2000-01-01"
                  max="2099-12-31"
                  :value="automaticTime.slice(0, 10) || day"
                  :disabled="!!automaticTime"
                  @change="day = ($event.target as HTMLInputElement).value"
                />
              </label>
              <label v-if="draft.renewal === 'auto' && !automaticTime"
                >续费周期
                <select v-model="draft.cycle">
                  <option :value="undefined">不推算</option>
                  <option value="monthly">每月</option>
                  <option value="yearly">每年</option>
                </select>
              </label>
              <details v-if="day || automaticTime" :open="!!originalTime || !!automaticTime">
                <summary>具体时间</summary>
                <label
                  >本机时区 {{ localTimeZone }}
                  <input
                    type="time"
                    step="1"
                    :value="automaticTime.slice(11) || clock"
                    :disabled="!!automaticTime || !day"
                    @input="clock = ($event.target as HTMLInputElement).value"
                  />
                </label>
              </details>
            </div>
            <details class="manual-extra">
              <summary>额度与重置卡</summary>
              <section>
                <div class="editor-subhead">
                  <h3>剩余额度</h3>
                  <span v-if="hasWindows"> 只读</span>
                  <button
                    v-else
                    class="editor-add"
                    type="button"
                    :disabled="draft.limits.length >= 24"
                    @click="addWindow"
                  >
                    ＋ 添加窗口
                  </button>
                </div>
                <template v-if="hasWindows">
                  <div v-for="(limit, i) in automatic?.limits" :key="i" class="editor-readout">
                    <strong>{{ limit.name }}</strong
                    ><b>{{ limitExpired(limit, limitNow) ? '待更新' : remainingPercent(limit.left) }}</b>
                    <span>{{ resetLabel(limit) }}</span>
                  </div>
                </template>
                <template v-else>
                  <p v-if="!draft.limits.length">可分别记录 5 小时、每周等窗口。</p>
                  <div v-for="(limit, i) in draft.limits" :key="i" class="editor-row editor-limit">
                    <label
                      >窗口名称<input v-model="limit.name" required maxlength="30" placeholder="自定义名称"
                    /></label>
                    <label
                      >剩余 %<input
                        v-model.number="limit.left"
                        type="number"
                        required
                        min="0"
                        max="100"
                        step="any"
                        placeholder="0–100"
                    /></label>
                    <label class="editor-reset"
                      >重置时间<input
                        type="datetime-local"
                        step="1"
                        :value="localDateTime(limit.reset)"
                        @change="limit.reset = seconds($event, limit.reset)"
                    /></label>
                    <button
                      class="editor-clear"
                      type="button"
                      :aria-label="'移除额度窗口 ' + (i + 1)"
                      @click="draft.limits.splice(i, 1)"
                    >
                      移除
                    </button>
                  </div>
                </template>
              </section>
              <section
                v-if="
                  draft.provider === 'Google' || (draft.provider === 'ChatGPT' && automatic?.credits != null)
                "
              >
                <label
                  >{{ creditName(draft.provider) }}余额
                  <input v-if="automatic?.credits != null" disabled :value="automatic.credits" />
                  <input
                    v-else
                    type="number"
                    v-model.number="draft.credits"
                    min="0"
                    max="1000000000000"
                    step="any"
                    placeholder="未提供"
                  />
                </label>
              </section>
              <section v-if="showCards">
                <div class="editor-subhead">
                  <h3>重置卡</h3>
                  <button
                    v-if="available !== 0"
                    class="editor-add"
                    type="button"
                    :disabled="draft.cards.length >= 100"
                    @click="addBatch"
                  >
                    ＋ 添加批次
                  </button>
                </div>
                <label
                  >{{ automatic?.cardCount != null ? '快照剩余张数' : '剩余张数' }}
                  <input v-if="automatic?.cardCount != null" disabled :value="automatic.cardCount" />
                  <input
                    v-else
                    type="number"
                    min="0"
                    max="100000"
                    step="1"
                    v-model.number="draft.cardCount"
                    placeholder="留空时按有效批次合计"
                  />
                </label>
                <div v-for="(batch, i) in dated" :key="i" class="editor-readout">
                  <strong>{{ batch.count }} 张</strong>
                  <span>{{ dateTime(batch.expires) }} {{ batch.expires > now ? '到期' : '已过期' }}</span>
                </div>
                <p v-if="available">最多补充 {{ available }} 张卡的有效期，手填批次不会增加总张数。</p>
                <p v-else-if="available == null">有效期不同的卡可分批填写。</p>
                <template v-if="available !== 0">
                  <div v-for="(batch, i) in draft.cards" :key="i" class="editor-row editor-batch">
                    <label
                      >张数<input
                        v-model.number="batch.count"
                        type="number"
                        required
                        min="1"
                        max="100000"
                        step="1"
                    /></label>
                    <label
                      >有效期至<input
                        type="datetime-local"
                        step="1"
                        required
                        :value="localDateTime(batch.expires)"
                        @change="batch.expires = seconds($event, batch.expires)"
                    /></label>
                    <button
                      class="editor-clear"
                      type="button"
                      :aria-label="'移除重置卡批次 ' + (i + 1)"
                      @click="draft.cards.splice(i, 1)"
                    >
                      移除
                    </button>
                  </div>
                </template>
              </section>
            </details>
          </template>

          <section v-else-if="!connectedWallet">
            <details v-if="!editingWallet" class="manual-extra" :open="account.spent != null">
              <summary>补充月用量</summary>
              <label
                >本月已用（{{ draft.currency }}）<input
                  v-model.number="draft.spent"
                  type="number"
                  min="0"
                  step="any"
                  placeholder="可选"
              /></label>
            </details>
            <WalletEditor
              v-if="['DeepSeek', 'Gemini', '智谱'].includes(draft.provider.trim())"
              :key="draft.provider.trim()"
              ref="walletEditor"
              :provider="draft.provider.trim()"
              :existing="account.wallet"
              :email="draft.email"
              :original-email="account.email"
              :alias="draft.alias"
              :now="now"
            />
          </section>
        </fieldset>
      </div>
      <p v-if="unavailable" class="editor-error" role="alert">
        {{ unavailable }}，草稿已保留。
        <button type="button" @click="emit('retry')">重试</button>
      </p>
      <p v-else-if="issue || error" class="editor-error" role="alert">{{ issue || error }}</p>
      <footer class="editor-footer">
        <template v-if="confirming">
          <button type="button" class="editor-back" :disabled="busy" @click="cancel">返回</button>
          <button
            type="button"
            class="editor-danger"
            :disabled="busy || fresh || !!unavailable"
            @click="emit('remove')"
          >
            {{ busy ? '删除中…' : '确认删除' }}
          </button>
        </template>
        <template v-else>
          <button
            v-if="!fresh"
            class="editor-remove"
            type="button"
            :disabled="busy || !!unavailable"
            @click="askRemove"
          >
            删除账号
          </button>
          <button type="button" :disabled="busy" @click="cancel">取消</button>
          <button type="submit" class="editor-save" :disabled="busy || !!unavailable">
            {{ busy ? '保存中…' : '保存' }}
          </button>
        </template>
      </footer>
    </form>
  </div>
</template>

<style scoped>
.account-editor {
  --editor-alert: light-dark(#ad352e, #ffa295);
  color: var(--text);
}
#leftcue .editor-heading h4 {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  white-space: normal;
  overflow-wrap: anywhere;
}
.manual-extra[open] > summary {
  margin-bottom: 10px;
}
.manual-extra {
  min-width: 0;
}
.editor-form {
  display: flex;
  flex-direction: column;
  padding: 4px 10px 12px;
  margin: 0;
}
.editor-heading,
.editor-footer,
.editor-subhead,
.editor-readout {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.editor-heading {
  flex-wrap: wrap;
  padding: 4px 0 10px;
}
.account-editor p {
  margin: 4px 0 0;
  color: var(--sub);
  font-size: 12px;
}
.editor-body {
  overflow-wrap: anywhere;
}
.editor-fields {
  display: grid;
  gap: 14px;
  margin: 0;
  padding: 0;
  min-width: 0;
  border: 0;
}
.editor-grid,
.editor-row {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.term-fields {
  grid-template-columns: 1fr 1.25fr 1fr;
}
.manual-extra summary {
  cursor: pointer;
  color: var(--brand);
  font-size: 12px;
  font-weight: 600;
}
.manual-extra label {
  display: block;
  margin-top: 8px;
}
.editor-zone {
  grid-column: 1 / -1;
  font-size: 11.5px;
  color: var(--sub);
  margin-top: -5px;
}
.editor-fields label,
.use-login {
  color: var(--brand);
  font-size: 12px;
}
.email-field {
  display: grid;
  gap: 5px;
  color: var(--sub);
  font-size: 12px;
  min-width: 0;
}
.editor-fields :is(input, select),
.email-field .private-email {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  min-height: 36px;
  padding: 7px 9px;
  font: inherit;
  font-size: 13px;
  color: var(--text);
  border: 1px solid var(--frame);
  background: var(--paper);
  border-radius: 8px;
}
.email-field .private-email {
  justify-content: space-between;
  padding-block: 4px;
}
.editor-fields input::placeholder {
  color: color-mix(in srgb, var(--sub) 80%, transparent);
}
.editor-fields :is(input, select):disabled,
.editor-fields input[readonly] {
  background: var(--faint);
  color: var(--sub);
  opacity: 1;
}
.account-editor :is(input, select, button):focus-visible {
  outline: 2px solid var(--brand);
  outline-offset: 1px;
}
.editor-types {
  display: flex;
  align-items: center;
  gap: 3px;
  width: fit-content;
  padding: 3px;
  background: var(--faint);
  border-radius: 9px;
}
.editor-fields section {
  padding-top: 12px;
  border-top: 1px solid var(--line);
}
.editor-subhead {
  min-height: 30px;
}
.editor-subhead h3 {
  font-size: 14px;
}
.editor-subhead + .editor-grid {
  margin-top: 8px;
}
.editor-subhead span,
.editor-readout span {
  font-size: 12px;
  color: var(--sub);
}
.editor-readout {
  flex-wrap: wrap;
  padding: 9px 12px;
  margin-top: 5px;
  background: var(--faint);
  border-radius: 8px;
}
.editor-readout b {
  margin-right: auto;
  color: var(--brand);
}
.editor-row {
  align-items: end;
  margin-top: 8px;
  gap: 9px;
}
.editor-limit {
  grid-template-columns: minmax(0, 1fr) minmax(76px, 0.7fr) minmax(218px, 1.75fr) auto;
}
.editor-batch {
  grid-template-columns: minmax(0, 1fr) minmax(218px, 2fr) auto;
}
.account-editor .editor-error {
  padding: 8px 0;
  margin: 0;
  color: var(--editor-alert);
}
.editor-footer {
  justify-content: end;
  padding-top: 12px;
}

/* Match the dashboard's high-specificity button reset, including hover. */
:is(#leftcue, body) .editor-form button {
  border-radius: 8px;
  min-height: 34px;
  padding: 7px 14px;
  font: inherit;
  font-weight: 500;
  text-align: center;
  white-space: nowrap;
  cursor: pointer;
  color: var(--sub);
  border: 0;
  background: transparent;
}
:is(#leftcue, body) .editor-form button:disabled {
  cursor: default;
  opacity: 0.65;
}
:is(#leftcue, body) .editor-types button {
  min-height: 28px;
  padding: 4px 20px;
}
:is(#leftcue, body) .editor-types button[aria-pressed='true'] {
  color: var(--brand);
  background: var(--paper);
  font-weight: 600;
  box-shadow: 0 1px 4px #071e181c;
  opacity: 1;
}
:is(#leftcue, body) .editor-form .editor-add {
  padding: 5px 7px;
  min-height: 30px;
  color: var(--brand);
  background: var(--tint);
  font-size: 12px;
}
:is(#leftcue, body) .editor-form .editor-clear {
  padding-inline: 4px;
  font-size: 12px;
}
:is(#leftcue, body) .editor-form .editor-remove {
  margin-right: auto;
  padding-inline: 4px;
  color: var(--editor-alert);
}
:is(#leftcue, body) .editor-form .editor-save {
  background: var(--brand);
  color: var(--onbrand);
  min-width: 80px;
}
:is(#leftcue, body) .editor-form .editor-danger {
  background: var(--editor-alert);
  color: var(--paper);
}
:is(#leftcue, body) .editor-form :is(.editor-save, .editor-danger, .editor-add):enabled:hover {
  filter: brightness(0.93);
}
:is(#leftcue, body) .editor-form :is(.editor-clear, .editor-remove):enabled:hover {
  background: color-mix(in srgb, var(--editor-alert) 8%, var(--paper));
  color: var(--editor-alert);
}
@media (max-width: 555px) {
  .editor-form {
    padding-inline: 2px;
  }
  .editor-grid,
  .editor-limit {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 9px;
  }
  .editor-limit {
    grid-template-columns: minmax(0, 1fr) minmax(82px, 0.7fr) auto;
  }
  .editor-limit .editor-reset {
    grid-column: 1 / 3;
  }
  .editor-batch {
    grid-template-columns: minmax(60px, 0.5fr) minmax(218px, 1.5fr) auto;
  }
  .editor-grid:has(input[type='datetime-local']) {
    grid-template-columns: minmax(0, 1fr);
  }
  .editor-row + .editor-row {
    border-top: 1px dashed var(--line);
    margin-top: 12px;
    padding-top: 12px;
  }
}
@media (max-width: 420px) {
  .editor-batch {
    grid-template-columns: minmax(0, 1fr);
  }
  .editor-batch .editor-clear {
    justify-self: end;
  }
}
@media (max-width: 390px) {
  .editor-grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .editor-limit .editor-reset {
    grid-column: 1 / -1;
  }
  .editor-limit .editor-clear {
    grid-area: 1 / 3;
  }
}
@media (pointer: coarse) {
  .editor-fields :is(input, select) {
    font-size: 16px;
    min-height: 42px;
  }
  :is(#leftcue, body) .account-editor .editor-form button {
    min-height: 40px;
  }
}
</style>
