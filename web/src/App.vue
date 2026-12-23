<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import {
  api,
  readUsageSnapshot,
  currentCursorUsage,
  cursorAuthorizationTarget,
  days,
  identified,
  merged,
  dateTime,
  type Snapshot,
  type Status,
  type Preferences,
  type Quota,
} from './model'
import type { SettingsTarget, AccountChange } from './accountSections'
import Accounts from './Accounts.vue'
import { latestAccountUpdate, readAccountSections, type AccountSections } from './accountSections'
import {
  accountScheduler,
  usageChecks,
  cooldownLabel,
  matchesGrant,
  directCard,
  refreshAllAt,
  directMessage,
  isDirectEndpoint,
  walletEndpoint,
  type ManualSources,
  manualReadyAt,
  cursorReadyAt,
  needsCursorAccess,
  weeklyRefreshMessage,
  sections,
  refreshMessage,
  refreshFeedback,
  type CardRefresh,
  type CardRefreshResult,
  type CheckResult,
  type RefreshAction,
} from './refresh'
import { hideEmails } from './emailPrivacy'
import AccountSettings from './AccountSettings.vue'
import BillImport from './BillImport.vue'
import UsageSettings from './UsageSettings.vue'
import type BrowserSync from './BrowserSync.vue'
import { missingHistory, type Period } from './period'
import { mountAnalysis } from './analysis.js'

const screen = ref(location.hash === '#accounts' ? 'accounts' : 'usage')
watch(screen, hideEmails)
const cardRefresh = ref(new Map<string, CardRefresh>())
interface AccountSync extends ManualSources {
  checks?: Record<string, number>
  refreshing?: string[]
  running: boolean
}
const accountPage = computed(() => screen.value === 'accounts')
const quotaSync = ref<AccountSync>()
const quotaRows = shallowRef<Quota[]>()
const preferences = shallowRef<Preferences>()
type BrowserState = NonNullable<InstanceType<typeof BrowserSync>['$props']['browser']>
const browserSync = shallowRef<BrowserState>()
const loadingQuota = ref(false)
const manualAccounts = ref(false)
const manualUsage = ref(false)
const updatingSite = ref(false)
const quotaBusy = computed(() => loadingQuota.value || updatingSite.value)
const quotaError = ref('')
const checkFailed = ref(false)
let clockTimer: number
let disposed = false
const accountCacheOnly = ref(false)
const settingsReady = ref(false)
const expanded = ref(readAccountSections())

type AccountSnapshot = {
  revision?: string
  cacheOnly: boolean
  resetIn?: number
  retryIn?: Partial<Record<keyof AccountSections, number>>
  quotas: Quota[]
  sync: AccountSync
  browser: BrowserState
  preferences: Preferences
}

const schedule = accountScheduler({
  async read(after, signal) {
    // Only a snapshot started after a POST can confirm that action has finished.
    const sent = [...cardRefresh.value].filter(([, item]) => item.sent && item.pending)
    const path = after ? 'quotas?after=' + encodeURIComponent(after) : 'quotas'
    return { ...(await api<AccountSnapshot>(path, 'GET', undefined, signal)), sent }
  },
  async check(request) {
    const version = pageVersion
    const result = await api<CheckResult>('check-accounts', 'POST', request)
    // Bulk discovery skips the CLI. A deliberate refresh-all can target an
    // already identified Google card using its ordinary identity checks.
    if (request.mode === 'manual' && version === pageVersion && agySource.value && !agyWait.value) {
      for (const q of quotaRows.value ?? []) {
        if (q.source === 'agy' && !q.inactive && identified(q))
          refreshOne({ endpoint: 'refresh-account', id: q.id })
      }
    }
    return result
  },
  busy(active, manual) {
    loadingQuota.value = active
    manualAccounts.value = manual
  },
  checked() {
    checkFailed.value = false
  },
  failed(kind) {
    if (kind === 'check') checkFailed.value = true
    else {
      quotaError.value = '无法读取本机账号资料，点击刷新重试。'
      // A failed snapshot should not release an unrelated in-flight POST.
      for (const [id, item] of cardRefresh.value) {
        if (item.sent && item.pending) cardRefresh.value.delete(id)
      }
    }
  },
  apply(current) {
    settingsReady.value = true
    accountCacheOnly.value = current.cacheOnly
    browserSync.value = current.browser
    updatePreferences(current.preferences)
    clock.value = Date.now() / 1000
    quotaSync.value = current.sync
    quotaRows.value = current.quotas ?? []
    for (const [key, pending] of current.sent) {
      if (cardRefresh.value.get(key) !== pending) continue
      const id = pending.id
      const q = current.quotas?.find((row) => row.id === id)
      if (id ? current.sync.refreshing?.includes(id) : current.sync.running) continue
      let message = ''
      if (id && isDirectEndpoint(pending.endpoint)) {
        message =
          'candidate' in pending && current.sync.direct?.[id]?.failed && !current.sync.direct?.[id]?.problem
            ? '密钥未绑定，保留上次余额'
            : directMessage(pending.endpoint, current.sync.direct?.[id])
      } else if (pending.endpoint === 'authorize-cursor') {
        message = q && currentCursorUsage(q, clock.value) ? '已直查周额度' : '未能直查周额度，保留已有记录'
      }
      if (pending.endpoint === 'refresh-account' && pending.previousWeekly != null) {
        const cursor = current.sync.sources.find((s) => s.source === 'cursor')
        const canAuthorize =
          id &&
          needsCursorAccess(cursor, id, current.sync.sites) &&
          cursorAuthorizationTarget(q, current.quotas, clock.value) === id
        message = weeklyRefreshMessage(pending.previousWeekly, q, !!canAuthorize)
      }
      if (message)
        cardRefresh.value.set(key, {
          ...pending,
          message,
          pending: false,
          tone:
            pending.endpoint === 'refresh-account' || (id && current.sync.direct?.[id]?.failed)
              ? 'warning'
              : undefined,
          until: now.value + 8,
        })
      else cardRefresh.value.delete(key)
    }
    quotaError.value = ''
  },
})

function sectionsChanged(next: AccountSections) {
  if (!sections.some((key) => expanded.value[key] !== next[key])) return
  expanded.value = next
  if (accountPage.value && !document.hidden) {
    schedule.visit('accounts', next)
    if (!next.api && !next.subscription && (refreshing.value || loadingQuota.value)) schedule.reload()
  }
}

function syncClock() {
  window.clearInterval(clockTimer)
  if (!document.hidden && (accountPage.value || settingsOpen.value)) {
    clock.value = Date.now() / 1000
    clockTimer = window.setInterval(() => (clock.value = Date.now() / 1000), 1000)
  }
}
function syncSettings() {
  if (accountPage.value || document.hidden) return
  settingsReady.value = false
  schedule.settings(settingsOpen.value)
}
let pageVersion = 0
function loadVisiblePage() {
  pageVersion++
  window.clearTimeout(timer)
  syncClock()
  const page = document.hidden ? undefined : accountPage.value ? 'accounts' : 'usage'
  schedule.visit(page === 'usage' && status.value?.cacheOnly !== false ? undefined : page, expanded.value)
  syncSettings()
  if (page === 'usage') void check()
  if (!page) hideEmails()
}

function siteBusy(active: boolean) {
  updatingSite.value = active
  // The settings dialog may already have closed while the request was in flight.
  if (!active) schedule.reload()
  schedule.hold(active)
}

function refreshPage() {
  if (!accountPage.value && historyError.value && requested.value) void selectPeriod(requested.value)
  else if (!accountPage.value) void check(true)
  else schedule.manual()
}

const agySource = computed(() => quotaSync.value?.sources.find((s) => s.source === 'agy' && s.manualOnly))
const agyWait = computed(() =>
  agySource.value ? Math.max(0, manualReadyAt(agySource.value) - now.value) : 0,
)
const agyNotice = computed(() => {
  const request = cardRefresh.value.get('')
  return request?.endpoint === 'refresh-antigravity' && (request.pending || request.until > now.value)
    ? request.message
    : ''
})
const refreshingAccounts = computed(
  () =>
    manualAccounts.value ||
    (!quotaError.value && (quotaSync.value?.running || browserSync.value?.running)) ||
    [...cardRefresh.value.values()].some((item) => item.pending),
)
const refreshing = computed(() =>
  accountPage.value
    ? refreshingAccounts.value
    : manualUsage.value || requesting.value || status.value?.running,
)
const nextRefresh = computed(() =>
  refreshAllAt(
    preferences.value?.accounts ?? [],
    quotaSync.value,
    browserSync.value,
    !!quotaRows.value?.some((q) => q.source === 'agy' && !q.inactive && identified(q)),
    quotaRows.value ?? [],
  ),
)
const refreshCooldown = computed(() =>
  accountPage.value && !quotaError.value && !accountCacheOnly.value && !refreshing.value
    ? cooldownLabel(nextRefresh.value - now.value)
    : '',
)
const accounts = computed(() =>
  preferences.value ? merged(preferences.value, quotaRows.value ?? [], now.value) : [],
)
function refreshOne(action: RefreshAction) {
  const key = action.id ?? ''
  if (
    document.hidden ||
    accountCacheOnly.value ||
    cardRefresh.value.get(key)?.pending ||
    quotaSync.value?.refreshing?.includes(key)
  )
    return
  if (action.endpoint === 'refresh-antigravity' && (!agySource.value || agyWait.value)) return
  const direct = isDirectEndpoint(action.endpoint)
  const fromCandidate = 'candidate' in action
  if (fromCandidate && (!direct || !action.candidate || !/^[a-f0-9]{64}$/.test(action.candidate))) return
  if (direct) {
    const account = preferences.value?.accounts.find((a) => a.id === action.id)
    const state = account && directCard(account, quotaSync.value)
    if (
      !account ||
      !state ||
      action.endpoint !== walletEndpoint(account.provider, !fromCandidate && state.connected) ||
      (!fromCandidate && (!('grantVersion' in action) || !matchesGrant(state, action.grantVersion))) ||
      (fromCandidate && state.connected && !matchesGrant(state, action.grantVersion)) ||
      (fromCandidate && state.connected && !state.keyPath && !state.keySavedItem) ||
      (!state.connected && (state.next ?? 0) > now.value)
    )
      return
  }
  if (action.endpoint === 'authorize-cursor') {
    const source = quotaSync.value?.sources.find((s) => s.source === 'cursor')
    const rows = quotaRows.value ?? []
    const q = rows.find((row) => row.id === action.id)
    if (
      !source ||
      !needsCursorAccess(source, action.id, quotaSync.value?.sites) ||
      cursorReadyAt(source, action.id) > now.value ||
      cursorAuthorizationTarget(q, rows, clock.value) !== action.id
    )
      return
  }
  const row = action.endpoint === 'refresh-account' ? quotaRows.value?.find((q) => q.id === key) : undefined
  const previousWeekly = row?.billingBrand === 'Grok' ? (row.limitsAt ?? 0) : undefined
  void schedule.action(async () => {
    const message =
      direct && action.endpoint.startsWith('connect-')
        ? fromCandidate
          ? '正在查询余额…'
          : '等待输入 API Key…'
        : direct
          ? '正在断开…'
          : '刷新中…'
    cardRefresh.value.set(key, { ...action, message, pending: true, until: 0 })
    try {
      const body = fromCandidate
        ? { id: action.id, candidate: action.candidate, grantVersion: action.grantVersion }
        : 'grantVersion' in action
          ? { id: action.id, grantVersion: action.grantVersion }
          : action.endpoint === 'refresh-antigravity'
            ? {}
            : { id: action.id }
      const result = await api<CardRefreshResult>(
        fromCandidate ? 'bind-wallet-key' : action.endpoint,
        'POST',
        body,
      )
      const cursor = quotaSync.value?.sources.find((s) => s.source === 'cursor')
      const needsAccess =
        result.reason === 'cooldown' &&
        previousWeekly != null &&
        needsCursorAccess(cursor, key, quotaSync.value?.sites) &&
        cursorAuthorizationTarget(row, quotaRows.value ?? [], clock.value) === key
      const checked =
        result.reason === 'cooldown' &&
        !quotaSync.value?.manualReadyAt &&
        !needsAccess &&
        row &&
        !row.failed &&
        !row.stale
          ? quotaSync.value?.checks?.[key]
          : undefined
      cardRefresh.value.set(key, {
        ...action,
        message: result.started
          ? message
          : direct && result.reason === 'unavailable'
            ? fromCandidate
              ? '候选已变化，请重新查找'
              : '请重新核对当前绑定，未解除授权'
            : needsAccess
              ? weeklyRefreshMessage(previousWeekly!, row, true)
              : refreshMessage(result),
        ...refreshFeedback(result, checked, now.value),
        previousWeekly,
        sent: true,
        pending: result.started,
      })
    } catch {
      cardRefresh.value.set(key, {
        ...action,
        tone: 'warning',
        message: direct ? '操作未完成，请核对连接状态' : '刷新失败，保留已有记录',
        pending: false,
        until: now.value + 8,
      })
    }
  })
}

watch(accountPage, loadVisiblePage)
const stats = shallowRef<Snapshot>()
const status = ref<Status>()
// A new usage page waits for the first local state before allowing any source checks.
watch(
  () => status.value?.cacheOnly,
  (disabled) => {
    if (!accountPage.value && !document.hidden) {
      schedule.visit(disabled === false ? 'usage' : undefined, expanded.value)
      syncSettings()
    }
  },
)
const error = ref('')
const clock = ref(Date.now() / 1000)
const now = computed(() => Math.floor(clock.value))
const setup = ref<SettingsTarget>()
const cards = ref<InstanceType<typeof Accounts>>()
const settingsOpen = ref(false)
const settingsMounted = ref(false)
watch(screen, () => {
  settingsOpen.value = false
})
const cacheOnly = computed(() =>
  accountPage.value
    ? accountCacheOnly.value
    : status.value?.cacheOnly || (settingsReady.value && accountCacheOnly.value),
)
watch(settingsOpen, () => {
  syncSettings()
  syncClock()
})
function openSettings(target?: SettingsTarget) {
  setup.value = target
  settingsMounted.value = true
  settingsOpen.value = true
}
const requested = ref<Period>()
const historyError = ref('')
const requesting = ref(false)
let selection = 0
const missing = computed(
  () =>
    requested.value &&
    !stats.value?.status.cacheOnly &&
    missingHistory(requested.value, stats.value?.status.history),
)
const waitingHistory = computed(
  () => !!missing.value && (requesting.value || status.value?.running || !!status.value?.backfill),
)
async function selectPeriod(period: Period) {
  const sequence = ++selection
  requested.value = period
  requesting.value = false
  historyError.value = ''
  const range = missing.value
  if (!range || (status.value?.running && ['recent', 'today', 'hours'].includes(period.preset || ''))) return
  requesting.value = true
  try {
    const result = await api<Status>('history', 'POST', range)
    if (sequence === selection) status.value = { ...result, backfill: true }
    // Always invalidate, including fast scans finishing in the same second.
    reloadUsage()
  } catch {
    if (sequence === selection) historyError.value = '历史用量未能同步，请点击刷新重试。'
  } finally {
    if (sequence === selection) requesting.value = false
  }
}
const panel = ref<HTMLElement>()
let analysis: ReturnType<typeof mountAnalysis> | undefined
let timer: number
let reloadPending = false
let captured = -1
const failures = computed(() => status.value?.sources?.reduce((n, s) => n + s.failed, 0) || 0)
const lastUpdate = computed(() =>
  accountPage.value ? latestAccountUpdate(accounts.value) : status.value?.last,
)
const warning = computed(() =>
  accountPage.value ? checkFailed.value || quotaError.value : failures.value || error.value,
)
const progress = computed(() => {
  if (cacheOnly.value) return '仅查看缓存'
  if (accountPage.value) return refreshing.value ? '刷新中…' : ''
  const s = status.value
  if (manualUsage.value && !s?.running) return '刷新中…'
  if (historyError.value) return historyError.value
  if (requesting.value || s?.backfill) return '正在补充历史用量…'
  if (missing.value && !s?.running && failures.value)
    return '历史用量不完整 · ' + failures.value + ' 个文件异常'
  if (s?.running) return s.files ? '扫描中 ' + s.done + ' / ' + s.files : '正在检查本地文件'
  return failures.value ? failures.value + ' 个文件异常' : ''
})
function updatePreferences(value: Preferences) {
  if (value && (!preferences.value || value.revision > preferences.value.revision)) preferences.value = value
}
function savedAccounts(value: Preferences, change: AccountChange) {
  if (change.fromCard && accountPage.value) cards.value?.afterEdit(change)
  updatePreferences(value)
  // The service drops authorizations when an account is removed or reassigned.
  if (Object.keys(quotaSync.value?.direct ?? {}).length) schedule.reload()
}
function switchTo(name: string) {
  screen.value = name
  history.replaceState(null, '', '#' + name)
}
function followLocation() {
  screen.value = location.hash === '#accounts' ? 'accounts' : 'usage'
}
function reloadUsage() {
  // Reads in flight and saves from the accounts route must invalidate the next usage snapshot.
  reloadPending = true
  void check()
}
let manualPage = 0
const check = usageChecks(readPage, (active) => {
  manualUsage.value = active
  if (active) manualPage = pageVersion
})
async function readPage(refresh: boolean) {
  if (disposed || accountPage.value || document.hidden) return
  if (refresh && (manualPage !== pageVersion || status.value?.cacheOnly)) return
  const version = pageVersion
  const current = () => !disposed && !document.hidden && !accountPage.value && version === pageVersion
  window.clearTimeout(timer)
  try {
    if (refresh) await api('refresh', 'POST')
    if (!current()) return
    // The first snapshot already contains status. GET never starts a scan.
    const readUsage = () => {
      // Clear before the GET. A save finishing during this read must trigger another one.
      reloadPending = false
      return readUsageSnapshot(stats.value)
    }
    const first = !stats.value ? await readUsage() : undefined
    const wait = status.value?.waitForScan && !refresh && !reloadPending
    const s = first?.status ?? (await api<Status>(wait ? 'status?wait=1' : 'status'))
    if (!current()) return
    const finished = status.value?.running && !s.running
    status.value = s
    clock.value = Date.now() / 1000
    if (
      !stats.value ||
      reloadPending ||
      finished ||
      s.last !== captured ||
      (!!missing.value && !s.running && !!s.history && !missingHistory(requested.value!, s.history)) ||
      (!s.running && refresh) ||
      days(stats.value.now) !== days(now.value)
    ) {
      const snapshot = first ?? (await readUsage())
      if (!current()) {
        reloadPending = true
        return
      }
      updatePreferences(snapshot.preferences)
      stats.value = snapshot
      captured = snapshot.status.last
      status.value = snapshot.status
      const today = days(snapshot.now)
      const { rows, firstDay, catalog, directoryPaths } = snapshot
      if (analysis) analysis.refresh(rows, today, firstDay, catalog, directoryPaths)
      else
        analysis = mountAnalysis(panel.value!, rows, today, firstDay, catalog, directoryPaths, selectPeriod)
    }
    error.value = ''
  } catch (e) {
    // Keep the invalidation even if the read failed after navigating away.
    // Editing a switch doesn't change the scan timestamp.
    reloadPending = true
    if (!current()) return
    error.value = '无法读取本机数据 · ' + (e as Error).message
  } finally {
    if (!disposed && !accountPage.value && !document.hidden) {
      // Older servers only support ordinary polling. Avoid a tight loop on failures too.
      const immediate =
        version !== pageVersion || (!error.value && (reloadPending || status.value?.waitForScan))
      timer = window.setTimeout(() => check(), immediate ? 0 : status.value?.running ? 1250 : 15000)
    }
  }
}
onMounted(() => {
  window.addEventListener('hashchange', followLocation)
  document.addEventListener('visibilitychange', loadVisiblePage)
  loadVisiblePage()
})
onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('hashchange', followLocation)
  document.removeEventListener('visibilitychange', loadVisiblePage)
  window.clearInterval(clockTimer)
  schedule.visit(undefined, expanded.value)
  window.clearTimeout(timer)
  analysis?.dispose()
})
</script>

<template>
  <section id="leftcue" aria-label="LeftCue AI 用量">
    <header class="ua-top">
      <h2><img src="./icon.svg" width="27" height="27" alt="" />LeftCue</h2>
      <nav class="ua-modes" aria-label="页面">
        <button :aria-pressed="screen === 'usage'" @click="switchTo('usage')">用量分析</button>
        <button :aria-pressed="screen === 'accounts'" @click="switchTo('accounts')">账号额度</button>
      </nav>
      <div class="tools">
        <span
          class="sync-state"
          role="status"
          :title="accountPage ? '所有账号中最近一次数据更新' : '上次用量扫描完成时间'"
        >
          <i :class="{ busy: refreshing, warn: warning }"></i>
          <span>最近更新 {{ lastUpdate ? dateTime(lastUpdate) : '—' }}</span>
          <span v-if="progress">{{ progress }}</span>
        </span>
        <button :disabled="!accountPage && !status" aria-haspopup="dialog" @click="openSettings()">
          账号设置
        </button>
        <button
          class="refresh"
          :aria-busy="!!refreshing"
          :class="{ 'refresh-cooldown': refreshCooldown }"
          :disabled="
            accountPage
              ? quotaBusy || refreshing || (!quotaError && (accountCacheOnly || nextRefresh > now))
              : refreshing || status?.cacheOnly
          "
          @click="refreshPage"
          :aria-label="
            accountPage
              ? '刷新全部账号额度' + (refreshCooldown ? '，' + refreshCooldown : '')
              : '刷新本机数据'
          "
          :title="
            refreshCooldown ||
            (accountPage
              ? '刷新全部可同步账号，包括已折叠和筛选外的账号。Google 可能按需启动独立的 Antigravity CLI。'
              : '刷新本机数据')
          "
        >
          <svg
            width="15"
            height="15"
            viewBox="0 0 18 18"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M15.5 8A6.5 6.5 0 1 0 14 13M15.5 3v5h-5" /></svg
          >{{ refreshCooldown || '刷新' }}
        </button>
      </div>
    </header>
    <p v-if="!accountPage && error" role="alert" class="notice">{{ error }}</p>
    <p v-if="accountPage && quotaError" role="alert" class="notice">{{ quotaError }}</p>
    <p v-else-if="accountPage && checkFailed" role="alert" class="notice">检查未完成，已保留上次结果。</p>
    <AccountSettings
      v-if="settingsMounted"
      :open="settingsOpen"
      :cache-only="cacheOnly"
      :loading="!quotaRows || (!accountPage && !settingsReady)"
      :load-error="quotaError"
      @retry="schedule.reload()"
      :accounts="accounts"
      :quotas="quotaRows ?? []"
      :preferences="preferences ?? { revision: 0, accounts: [] }"
      :sync="quotaSync"
      :browser="browserSync"
      :now="now"
      :target="setup"
      :checking="quotaBusy"
      :set-busy="siteBusy"
      :card-refresh="cardRefresh"
      :agy-notice="agyNotice"
      :agy-wait="agyWait"
      :busy="quotaBusy || refreshingAccounts"
      @close="settingsOpen = false"
      @refresh="refreshOne"
      @saved="savedAccounts"
      :limit-now="clock"
    >
      <template #grok>
        <UsageSettings :after-save="reloadUsage" :visible="settingsOpen" />
        <BillImport
          :visible="!!(accountPage ? quotaRows : status) && !cacheOnly"
          :on-imported="reloadUsage"
        />
      </template>
    </AccountSettings>
    <div
      v-if="!accountPage && !error && (!stats || (!stats.rows.length && status?.running))"
      class="notice usage-opening"
      role="status"
    >
      {{ stats && status?.running ? '正在同步本机用量…' : '正在打开用量分析…' }}
    </div>
    <div
      v-show="screen === 'usage'"
      ref="panel"
      class="analysis-root"
      :class="{ 'waiting-history': waitingHistory || !!historyError }"
      :aria-busy="waitingHistory"
    ></div>
    <p
      v-if="!accountPage && (waitingHistory || historyError) && stats?.rows.length"
      role="status"
      class="notice usage-opening"
    >
      {{ historyError || '正在补充历史用量…' }}
    </p>
    <Accounts
      ref="cards"
      v-if="preferences && quotaRows"
      v-show="screen === 'accounts'"
      :preferences="preferences"
      :quotas="quotaRows"
      :now="now"
      :limit-now="clock"
      :refreshing="quotaSync?.refreshing"
      :checks="quotaSync?.checks"
      :manual-ready-at="quotaSync?.manualReadyAt"
      :card-refresh="cardRefresh"
      :sources="quotaSync?.sources"
      :direct-sync="quotaSync"
      :browser="browserSync"
      @setup-wallet="openSettings"
      @refresh-one="refreshOne"
      :cache-only="accountCacheOnly"
      @sections="sectionsChanged"
      @imported="schedule.reload"
      @edit="openSettings"
    />
  </section>
</template>

<style scoped>
.waiting-history :deep(.ua-main > :not(.range-row, .ua-filters)) {
  display: none;
}
.usage-opening {
  animation: show-loading 0s 320ms backwards;
}
@keyframes show-loading {
  from {
    visibility: hidden;
  }
  to {
    visibility: visible;
  }
}
</style>
