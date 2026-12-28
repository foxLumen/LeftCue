<script setup lang="ts">
import { computed, ref, onMounted, watch } from 'vue'
import {
  walletSetup,
  geminiLinked,
  walletWarning,
  type Websites,
  directCard,
  type ManualSources,
  manualReadyAt,
  cooldownLabel,
  type CardRefresh,
  type ClientSource,
  type RefreshAction,
} from './refresh'
import {
  accountRowKey,
  cardUpdate,
  readAccountSections,
  saveAccountSections,
  serviceName,
  serviceOptions,
  type AccountSections,
  type AccountChange,
  type EditTarget,
} from './accountSections'
import {
  dateTime,
  accountBrand,
  creditName,
  days,
  expiryWarning,
  grokResetTarget,
  identified,
  limitExpired,
  localSeconds,
  localDateTime,
  localTimeZone,
  merged,
  profileSummary,
  refreshTarget,
  remainingPercent,
  snapshotNotes,
  subscriptionDate,
  subscriptionTarget,
  tierName,
  type AccountView,
  type Preferences,
  type Quota,
  type SubscriptionTarget,
} from './model'
import type { WalletSetup } from './apiBalance'
import RefreshWarning from './RefreshWarning.vue'
import ExpiryLine from './ExpiryLine.vue'
import Multi from './Multi.vue'
import SubscriptionImport from './PlayImport.vue'
import GrokReset from './GrokReset.vue'
import QuotaReset from './QuotaReset.vue'
import BalanceSummary from './BalanceSummary.vue'
import PrivateEmail from './PrivateEmail.vue'

const props = defineProps<{
  preferences: Preferences
  quotas: Quota[]
  now: number
  limitNow: number
  checks?: Record<string, number>
  manualReadyAt?: Record<string, number>
  refreshing?: string[]
  cardRefresh: Map<string, CardRefresh>
  sources?: ClientSource[]
  directSync?: Partial<ManualSources>
  browser?: Websites
  cacheOnly?: boolean
}>()
const emit = defineEmits<{
  setupWallet: [target: WalletSetup]
  edit: [target: EditTarget]
  refreshOne: [action: RefreshAction]
  imported: []
  sections: [expanded: AccountSections]
}>()
const expanded = ref(readAccountSections())
onMounted(() => emit('sections', { ...expanded.value }))
function toggle(key: keyof AccountSections) {
  expanded.value[key] = !expanded.value[key]
  saveAccountSections(expanded.value)
  emit('sections', { ...expanded.value })
}
const people = computed(() => merged(props.preferences, props.quotas, props.now))
const selected = ref<string[]>([])
const options = computed(() => serviceOptions(people.value))
const active = computed(() => selected.value.length > 0)
const filtered = computed(() =>
  active.value ? people.value.filter((a) => selected.value.includes(serviceName(a.brand))) : people.value,
)
function card(a: AccountView) {
  const date = subscriptionDate(a, props.now)
  const expiresAt = date.estimated
    ? undefined
    : date.imported
      ? date.imported.clock
        ? localSeconds(date.imported.date + 'T' + date.imported.clock)
        : undefined
      : a.until
  const direct = props.cacheOnly ? undefined : directCard(a, props.directSync)
  const setup =
    props.cacheOnly || direct?.connected ? undefined : walletSetup(a, props.browser, props.directSync)
  const setupGemini = setup?.source === 'gemini' && !!a.wallet?.browserKey && props.browser?.available
  const targetID = !props.cacheOnly && (direct?.connected ? a.id : refreshTarget(a))
  const client = props.sources?.find((s) => s.source === a.quota?.source)
  const cli = client?.source === 'agy' && client.manualOnly
  // The latest displayed check can include a passive callback or a different
  // source. Only a manual deadline for this login can block a refresh.
  const ready =
    targetID && !setup
      ? (props.manualReadyAt?.[targetID] ??
        (direct?.connected ? direct.next : cli ? manualReadyAt(client) : 0))
      : 0
  const notice = targetID && props.cardRefresh.get(targetID)
  const pending = !!(targetID && (props.refreshing?.includes(targetID) || (notice && notice.pending)))
  const feedback =
    notice && notice.endpoint === 'refresh-account' && !pending && notice.until > props.now
      ? notice
      : undefined
  const retryIn = feedback?.tone === 'countdown' ? feedback.until - props.now : 0
  const cooldown =
    pending || !targetID || setup ? '' : cooldownLabel(Math.max(retryIn, (ready ?? 0) - props.now))
  const hint = setup
    ? '设置此账号的余额同步'
    : !targetID
      ? props.cacheOnly
        ? '当前仅查看缓存'
        : a.quota?.inactive
          ? '非当前登录账号'
          : '暂不可刷新，请检查账号设置'
      : pending
        ? '刷新中…'
        : cooldown || (cli ? cliHint : '只刷新此账号')
  const updated = cardUpdate(a).at || 0
  const checked = props.checks?.[a.quota?.id || a.id] || 0
  const last = Math.max(checked, updated)
  const stamp = dateTime(last)
  function checkResult() {
    if (pending) return '刷新中'
    if (setupGemini) return geminiLinked(a.id, props.browser, props.directSync) ? '已暂停' : '未关联'
    if (a.quota?.inactive) return '非当前账号'
    if (a.quota?.failed || direct?.failed) return '刷新失败'
    if (
      a.wallet?.source === 'gemini' &&
      !props.cacheOnly &&
      geminiLinked(a.id, props.browser, props.directSync)
    ) {
      const site = props.browser?.sources.gemini
      if (site?.state === 'skipped' && site.at >= updated) return '刷新失败'
      const owner = props.directSync?.sites?.play
      if (site?.sharedGoogle && owner && props.quotas.some((q) => q.id === owner && q.failed)) return '待更新'
    }
    if (a.quota?.source === 'agy' && a.quota.stale) return '待更新'
    return checked > updated ? '未更新' : '已更新'
  }
  const alias = a.alias === a.brand || a.alias === a.brand + ' API' ? '' : a.alias
  const name = [alias, a.displayName !== alias && a.displayName].filter(Boolean).join(' · ')
  return {
    ...a,
    name,
    last,
    stamp,
    thisYear: last && stamp.slice(0, 4) === localDateTime(props.now).slice(0, 4),
    balanceWarning: a.type === 'api' && walletWarning(direct),
    result: checkResult(),
    updated,
    targetID,
    pending,
    hint,
    cooldown,
    feedback,
    retryIn,
    date,
    expiresAt,
    setup,
    setupGemini,
    target: subscriptionTarget(a.quota, props.quotas, props.now, props.cacheOnly),
    profile: a.quota && profileSummary(a.quota, props.now),
    notes: a.quota
      ? snapshotNotes(a.quota).filter((n) => !['非当前账号', '刷新失败', '仅返回部分数据'].includes(n))
      : a.linkedId
        ? ['暂无账号数据']
        : [],
  }
}
const subs = computed(() => filtered.value.filter((a) => a.type === 'subscription'))
const apis = computed(() => filtered.value.filter((a) => a.type === 'api'))
const sections = computed(() =>
  (
    [
      { key: 'subscription', name: '订阅额度', rows: subs.value },
      { key: 'api', name: 'API 余额', rows: apis.value },
    ] as const
  )
    .filter(({ rows }) => rows.length || !active.value)
    .map(({ key, name, rows }) => ({
      key,
      name,
      count: rows.length,
      cards: expanded.value[key] ? rows.map(card) : [],
    })),
)
const importing = ref<SubscriptionTarget>()
const currentTarget = computed(
  () =>
    sections.value
      .find((s) => s.key === 'subscription')
      ?.cards.find((a) => a.target?.id === importing.value?.id)?.target,
)
function imported() {
  importing.value = undefined
  emit('imported')
}
const clear = () => {
  selected.value = []
}
const cliHint = '刷新此账号可能启动独立的 Antigravity CLI，不发送消息。'
const standalone = (a: AccountView) => !!a.quota && !identified(a.quota) && !a.saved
watch(people, (rows, previous) => {
  if (!active.value) return
  if (options.value.length < 2) return clear()
  const keep = new Set(selected.value)
  // A verified Cursor account may move to Grok during a refresh.
  if (
    keep.has('Cursor') &&
    rows.some(
      (a) =>
        a.brand === 'Grok' &&
        a.provider === 'Cursor' &&
        previous.some((old) => old.id === a.id && old.brand === 'Cursor'),
    )
  ) {
    keep.add('Grok')
  }
  const next = [...keep].filter((name) => options.value.some((o) => o.key === name))
  if (next.length !== selected.value.length || next.some((name, i) => name !== selected.value[i])) {
    selected.value = next
  }
})
const money = (n: number | null, currency: string) =>
  n == null ? '未填写' : new Intl.NumberFormat('zh-CN', { style: 'currency', currency }).format(n)
function edit(person?: AccountView, tag = false) {
  emit('edit', { edit: person ? accountRowKey(person) : '', tag })
}
function afterEdit({ before, after }: AccountChange) {
  if (after && !before && !expanded.value[after.type]) toggle(after.type)
  if (!after || !before || standalone(before)) clear()
  else if (active.value) {
    const linked = after.linkedId && props.quotas.find((q) => q.id === after.linkedId)
    const from = serviceName(before.brand)
    const to = serviceName(linked ? accountBrand(linked) : after.provider)
    if (from !== to) selected.value = [...new Set(selected.value.map((name) => (name === from ? to : name)))]
  }
}
defineExpose({ afterEdit })
</script>
<template>
  <section class="acc-main" aria-label="账号额度">
    <div class="acc-toolbar">
      <div v-if="options.length > 1" class="acc-filters">
        <Multi label="服务商" v-model="selected" :values="options" />
        <button v-if="active" class="ua-clear" @click="clear">清除筛选</button>
      </div>
      <div class="account-metrics">
        <span>{{ filtered.length }} 个账号 · {{ subs.length }} 个订阅 · {{ apis.length }} 个 API</span>
        <span>本机时区 {{ localTimeZone }}</span>
      </div>
    </div>
    <div v-if="!filtered.length && active" class="ua-missing">没有匹配的账号</div>
    <template v-for="group of sections" :key="group.key">
      <div class="acc-title">
        <h3>
          <button
            type="button"
            :id="'toggle-' + group.key"
            :aria-label="group.name"
            :aria-expanded="expanded[group.key]"
            :aria-controls="'accounts-' + group.key"
            :aria-describedby="'count-' + group.key"
            @click="toggle(group.key)"
          >
            <svg
              viewBox="0 0 16 16"
              width="16"
              height="16"
              fill="none"
              stroke="currentColor"
              stroke-width="1.6"
              aria-hidden="true"
            >
              <path d="M5.5 3.5 10 8l-4.5 4.5" />
            </svg>
            {{ group.name }}
            <small :id="'count-' + group.key">{{ group.count }} 个账号</small>
          </button>
        </h3>
      </div>
      <div
        class="acc-cards"
        role="region"
        :id="'accounts-' + group.key"
        :aria-labelledby="'toggle-' + group.key"
        :hidden="!expanded[group.key]"
      >
        <p v-if="!group.count" class="section-empty">
          {{ group.key === 'api' ? '暂无 API 账号' : '暂无订阅账号' }}
        </p>
        <section v-for="a of group.cards" :key="accountRowKey(a)" class="acc-card">
          <div class="acc-planhead">
            <div
              class="acc-identity"
              :style="{ '--tone': a.provider === 'Google' ? 'var(--sky)' : 'var(--brand)' }"
            >
              <i>{{ a.brand[0] }}</i
              ><b>{{ a.brand }}</b>
            </div>
            <span
              class="acc-tier"
              style="--tier: var(--brand)"
              :title="a.quota?.tierAt ? '上次验证 ' + dateTime(a.quota.tierAt) : undefined"
            >
              {{ a.type === 'api' ? (a.wallet ? 'API' : 'API · ' + a.currency) : tierName(a.brand, a.tier)
              }}<template v-if="a.profile?.status"> · {{ a.profile.status }}</template>
            </span>
          </div>
          <div class="acc-tagrow">
            <button
              v-if="a.name"
              :disabled="cacheOnly"
              class="edit-name"
              :aria-label="'编辑账号 ' + (a.name || a.brand)"
              @click="edit(a)"
            >
              {{ a.name }}
            </button>
            <button
              v-if="!standalone(a)"
              :disabled="cacheOnly"
              class="acc-tag"
              :aria-label="'编辑标签 ' + (a.name || a.brand) + ' ' + a.tag"
              @click="edit(a, true)"
            >
              {{ a.tag }} <span aria-hidden="true">✎</span>
            </button>
          </div>
          <dl class="account-details">
            <dt>邮箱</dt>
            <dd>
              <PrivateEmail v-if="a.email" :email="a.email" />
              <template v-else>{{ a.wallet?.emailState === 'unbound' ? '未设置' : '未提供' }}</template>
            </dd>
          </dl>
          <BalanceSummary
            v-if="a.type === 'api' && a.wallet"
            :wallet="a.wallet"
            :now="now"
            :spent="a.spent"
            :currency="a.currency"
          />
          <div class="api-amounts" v-else-if="a.type === 'api'">
            <div class="acc-line">
              <span>可用余额</span><b>{{ money(a.balance, a.currency) }}</b>
            </div>
            <div class="acc-line">
              <span>本月已用</span><b>{{ money(a.spent, a.currency) }}</b>
            </div>
          </div>
          <template v-else>
            <div class="acc-expiry">
              <div class="date-line">
                <span>
                  {{ a.date.label }}
                </span>
                <button
                  v-if="a.target && (!a.target.blocked || a.target.saved)"
                  type="button"
                  class="date-action"
                  :aria-label="a.target.saved ? '修改订阅日期' : '设置订阅日期'"
                  :title="a.target.blocked || undefined"
                  aria-haspopup="dialog"
                  @click="importing = a.target"
                >
                  {{ a.target.saved ? '修改' : a.target.source === 'grok' ? '导入日期' : '设置日期' }}
                </button>
                <button
                  v-else-if="a.target?.blocked"
                  type="button"
                  class="date-action"
                  :title="a.target.blocked"
                  aria-haspopup="dialog"
                  @click="edit(a)"
                >
                  手填日期
                </button>
              </div>
              <ExpiryLine
                :now="now"
                :at="a.expiresAt"
                :date="a.date.estimated || a.date.imported?.date || a.untilDay"
                :remaining="a.date.remaining"
                :soon="a.date.soon"
              />
            </div>
            <div class="acc-limits">
              <div
                v-for="(l, i) of a.limits"
                :key="i"
                class="acc-quota"
                :class="{ 'acc-low': l.left < 20 && !limitExpired(l, limitNow) }"
              >
                <div class="acc-line">
                  <span>{{ l.name }}{{ a.provider === 'Google' ? '' : '额度' }}</span
                  ><b v-if="limitExpired(l, limitNow)">待更新</b
                  ><b v-else
                    ><small>{{ a.quota?.limitsSource === 'cursor-cli' ? '约剩' : '剩余' }}</small
                    >{{ remainingPercent(l.left) }}</b
                  >
                </div>
                <div class="acc-track" v-if="!limitExpired(l, limitNow)">
                  <span :style="{ width: l.left + '%' }"></span>
                </div>
                <GrokReset
                  v-if="a.brand === 'Grok' && a.quota?.limits?.length && (l.resetDayUTC || l.reset)"
                  :key="(l.resetDayUTC || '') + '/' + l.reset"
                  :limit="l"
                  :target="grokResetTarget(a.quota, quotas, limitNow, cacheOnly)"
                  :now="limitNow"
                  @saved="emit('imported')"
                />
                <QuotaReset v-else :limit="l" :now="limitNow" />
              </div>
              <div class="acc-quota ua-muted" v-if="!a.limits.length">暂无额度数据</div>
            </div>
            <div
              class="acc-resets"
              v-if="a.provider === 'Google' || (a.provider === 'ChatGPT' && a.credits != null)"
            >
              <div class="acc-line">
                <span>{{ creditName(a.provider) }}</span>
                <b v-if="a.credits != null"><small>剩余</small>{{ a.credits.toLocaleString('zh-CN') }}</b>
                <span v-else class="ua-muted">未提供</span>
              </div>
            </div>
            <div
              v-if="a.provider !== 'Cursor' && (a.provider !== 'Google' || a.cardCount != null)"
              class="acc-resets"
            >
              <div class="acc-line">
                <span>重置卡</span>
                <b v-if="a.cardCount != null"><small>剩余</small>{{ a.cardCount }} 张</b>
                <span v-else class="ua-muted">未提供</span>
              </div>
              <div class="acc-batches">
                <ExpiryLine
                  v-for="(b, i) of a.resetCards.batches"
                  :key="i"
                  :now="now"
                  :at="b.expires"
                  :soon="expiryWarning(days(b.expires) - days(now))"
                  remaining="已过期"
                >
                  <template #prefix>{{ b.count }} 张 · </template>
                  到期
                </ExpiryLine>
                <div v-if="a.resetCards.undated" class="acc-reset">
                  <span>有效期未提供</span><span>{{ a.resetCards.undated }} 张</span>
                </div>
                <div v-if="a.resetCards.expired" class="acc-reset imminent">
                  <span>已过期</span><span>{{ a.resetCards.expired }} 张</span>
                </div>
              </div>
            </div>
            <div class="card-notes" v-if="a.notes.length">{{ a.notes.join(' · ') }}</div>
          </template>
          <RefreshWarning v-if="a.feedback?.tone" :seconds="a.retryIn">{{
            a.retryIn ? '此账号刚检查过，' : a.feedback.message
          }}</RefreshWarning>
          <div v-else-if="a.feedback?.message" class="card-notes" role="status">{{ a.feedback.message }}</div>
          <RefreshWarning v-else-if="a.balanceWarning">{{ a.balanceWarning }}</RefreshWarning>
          <div class="acc-edit">
            <span
              v-if="a.last"
              :title="a.updated && a.updated < a.last ? '上次更新 ' + dateTime(a.updated) : undefined"
            >
              <time :datetime="localDateTime(a.last)" :aria-label="a.stamp"
                ><span :class="{ 'current-year': a.thisYear }">{{ a.stamp.slice(0, 5) }}</span
                >{{ a.stamp.slice(5) }}</time
              >
              · {{ a.result }}
            </span>
            <span v-else>暂无记录</span>
            <div class="card-actions">
              <button
                type="button"
                :class="{ 'refresh-cooldown': a.cooldown }"
                :disabled="(!a.targetID && !a.setup) || a.pending || !!a.cooldown"
                :aria-label="
                  (a.setupGemini ? '设置余额同步 ' : '刷新账号 ') +
                  (a.name || a.brand) +
                  (a.cooldown ? '，' + a.cooldown : '')
                "
                :aria-busy="a.pending"
                :title="a.hint"
                @click="
                  a.setup
                    ? emit('setupWallet', a.setup)
                    : a.targetID && emit('refreshOne', { endpoint: 'refresh-account', id: a.targetID })
                "
              >
                {{ a.pending ? '刷新中…' : a.setupGemini ? '设置同步' : a.cooldown || '刷新' }}
              </button>
              <button type="button" :disabled="cacheOnly" aria-haspopup="dialog" @click="edit(a)">
                修改资料
              </button>
            </div>
          </div>
        </section>
      </div>
    </template>
    <SubscriptionImport
      v-if="importing"
      :target="importing"
      :current="currentTarget"
      :now="now"
      @cancel="importing = undefined"
      @imported="imported"
    />
  </section>
</template>
<style scoped>
.acc-main {
  --date-alert: light-dark(#b42330, #ff9997);
}
.account-metrics,
.date-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px 12px;
}
.account-metrics,
.acc-edit > span {
  flex: 1 1 0;
  min-width: 0;
  overflow-wrap: anywhere;
}
.date-line {
  width: 100%;
  justify-content: space-between;
  gap: 2px 6px;
}
.date-line:first-child {
  min-height: 24px;
}
:is(#leftcue, body) .acc-main .acc-title {
  margin: 10px 0 4px;
}
.acc-title h3,
.acc-title button {
  width: 100%;
}
:is(#leftcue, body) .acc-title button {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
}
.acc-title svg {
  color: var(--brand);
}
.acc-title button[aria-expanded='true'] svg {
  transform: rotate(90deg);
}
.acc-title small {
  font-weight: 400;
  margin-left: 4px;
}
.section-empty {
  grid-column: 1 / -1;
  margin: 0;
  padding: 10px 0 12px 24px;
  font-size: 12px;
  color: var(--sub);
}
:is(#leftcue, body) .acc-expiry button.date-action {
  padding: 3px 8px;
  background: var(--tint);
  color: var(--brand);
  font-size: 11.5px;
}
:is(#leftcue, body) .acc-expiry button.date-action:hover {
  background: var(--brand);
  color: var(--onbrand);
}
:is(#leftcue, body) .acc-card .acc-reset.imminent {
  color: var(--date-alert);
  font-weight: 600;
}
.acc-quota,
.acc-reset time {
  min-width: 0;
}
.acc-edit > span {
  flex-basis: auto;
  white-space: nowrap;
}
@container credit (max-width: 330px) {
  .acc-edit .current-year {
    display: none;
  }
}
.account-details {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 2px 10px;
  font-size: 12px;
  line-height: 1.5;
  margin: 6px 0 0;
  text-align: left;
  color: var(--sub);
}
.account-details dd {
  margin: 0;
  color: var(--text);
  overflow-wrap: anywhere;
  white-space: normal;
}
.refresh-warning {
  margin: 5px 0 12px;
}
.card-notes {
  color: var(--sub);
  margin: 5px 0 12px;
  font-size: 11.5px;
  display: grid;
  gap: 3px;
}
.api-amounts {
  display: grid;
  gap: 8px;
  color: var(--sub);
  font-size: 12px;
  border-top: 1px solid var(--line);
  margin-top: 12px;
  padding: 14px 0;
}
:is(#leftcue, body) .acc-card .acc-tagrow {
  flex-wrap: nowrap;
  min-height: 26px;
}
:is(#leftcue, body) .acc-card .acc-tag {
  flex: none;
  max-width: 45%;
}
:is(#leftcue, body) .acc-card .acc-edit {
  min-height: 36px;
}
:is(#leftcue, body) .acc-card .acc-expiry {
  min-height: 68px;
  align-content: center;
}
.acc-limits {
  max-height: 280px;
  padding-bottom: 10px;
  overflow: auto;
  scrollbar-width: thin;
  overscroll-behavior: contain;
}
.acc-edit button {
  flex: none;
}
.card-actions {
  display: flex;
  flex: none;
  gap: 6px;
  margin-left: auto;
}
.card-actions button:disabled {
  opacity: 0.48;
}
</style>
