import type { Wallet } from './apiBalance'

export interface Limit {
  name: string
  left: number
  reset: number
  resetAtMs?: number
  resetPrecision?: 'minute'
  resetDayUTC?: string
  resetManual?: boolean
}
// Keep the whole-second snapshot as the fallback for invalid or stale precision.
function preciseReset(limit: Limit) {
  const ms = limit.resetAtMs
  if (
    ms &&
    Number.isSafeInteger(ms) &&
    limit.resetPrecision !== 'minute' &&
    Math.floor(ms / 1000) === limit.reset
  )
    return ms
}
function remainingMs(limit: Limit, now: number) {
  return (preciseReset(limit) ?? limit.reset * 1000) - Math.round(now * 1000)
}
export function limitExpired(limit: Limit, now: number) {
  if (limit.reset) return remainingMs(limit, now) <= 0
  return !!limit.resetDayUTC && limit.resetDayUTC < new Date(now * 1000).toISOString().slice(0, 10)
}
export function remainingPercent(left: number) {
  if (left > 0 && left < 0.01) return '<0.01%'
  if (left > 99.99 && left < 100) return '>99.99%'
  return Number(left.toFixed(2)) + '%'
}
export interface Batch {
  count: number
  expires: number
}
export type BillingCycle = 'monthly' | 'yearly'
export interface SubscriptionCard {
  cycle?: BillingCycle
  manual?: boolean
  clock?: string
  clockVerified?: boolean
  synced?: boolean
  tier: string
  renewal: 'auto' | 'end'
  date: string
}
interface Identity {
  email?: string
  providerAccountId?: string
}
export interface Account extends Identity {
  cycle?: BillingCycle
  id: string
  linkedId?: string
  provider: string
  alias: string
  tag: string
  type: 'api' | 'subscription'
  tier: string
  renewal: '' | 'auto' | 'end'
  until: number
  untilDay?: string
  limits: Limit[]
  cards: Batch[]
  cardCount?: number | null
  credits?: number | null
  currency: string
  balance: number | null
  wallet?: Wallet
  spent: number | null
  updated: number
}
export const subscriptionServices = { play: 'Google Play', chatgpt: 'ChatGPT', grok: 'Grok' } as const
export interface Quota extends Identity {
  id: string
  suffix?: string
  provider: string
  tier?: string
  tierAt?: number
  billingBrand?: 'Grok'
  subscription?: SubscriptionCard & { source: keyof typeof subscriptionServices; at: number }
  limits: Limit[] | null
  limitsAt?: number
  limitsSource?: 'cursor-cli' | 'cursor-api' | 'agy-passive' | 'agy-session'
  at: number
  source?: 'codex' | 'agy' | 'cursor'
  displayName?: string
  profileSource?: string
  profileAt?: number
  subscriptionStatus?: string
  credits?: number
  cardCount?: number
  cards?: Batch[]
  until?: number
  renewal?: 'auto' | 'end'
  partial?: boolean
  unidentified?: boolean
  stale?: boolean
  inactive?: boolean
  failed?: boolean
  previous?: string[]
}
export interface Preferences {
  revision: number
  accounts: Account[]
}
export interface SourceStatus {
  agent: string
  sourceAgent?: string
  found: number
  updated: number
  failed: number
}
export interface Status {
  priceRevision?: number
  waitForScan?: boolean
  history?: { first: number; last: number }[]
  backfill?: boolean
  cacheOnly: boolean
  running: boolean
  last: number
  done: number
  files: number
  sources: SourceStatus[]
}
export interface Timing {
  ttftMs: number
  ttftSamples: number
  generationMs: number
  generatedTokens: number
  tpsSamples: number
  estimatedSamples: number
}
export interface CacheUsage {
  cached: number
  cacheInput: number
  cacheReadCalls: number
  cacheWrite: number
  cacheWriteCalls: number
  plainInput: number
  plainCalls: number
  splitCalls: number
  toolInput: number
}
export interface EstimatedCost {
  costCny?: number
  costUsd?: number
  pricedCny?: number
  pricedUsd?: number
  pricedTokensCny?: number
  pricedTokensUsd?: number
  blended?: number
  localReference?: number
  reviewReference?: number
  composerReference?: number
  inferred?: number
  fxCny?: number
  fxUsd?: number
}
export interface TurnUsage {
  // Opaque, comma-delimited keys for sessions with user questions.
  sessionKeys?: string
  questions?: number
  turnsKnown?: number
  turnsUnknown?: number
  missingSession?: number
}
export interface Usage extends Timing, CacheUsage, EstimatedCost, TurnUsage {
  day: number
  hour: number
  agent: string
  cursorModel?: boolean
  provider: string
  model: string
  effort: string
  fast: boolean | null
  dir: string
  input: number
  output: number
  unsplit: number
  total: number
  calls: number
}
export interface ModelSpec {
  provider: string
  agent?: string
  id: string
  efforts?: string[]
  fast: boolean
}
export interface CursorSwitch {
  at: string
  buildAt: string
}
export interface Snapshot {
  usageVersion?: string
  firstDay: number
  catalog: ModelSpec[]
  rows: Usage[]
  directoryPaths?: Record<string, string>
  quotas: Quota[]
  preferences: Preferences
  cursorSwitch: CursorSwitch
  status: Status
  now: number
}

export const days = (sec: number) => {
  const d = new Date(sec * 1000)
  return Math.floor(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 86400000)
}
const pad = (n: number) => String(n).padStart(2, '0')
export const localTimeZone = Intl.DateTimeFormat().resolvedOptions().timeZone

// Exact timestamps share the browser's local clock with datetime-local inputs.
// A provider's calendar-only subscription date never passes through this path.
export function localDateTime(sec: number) {
  if (!sec) return ''
  const d = new Date(sec * 1000)
  if (!Number.isFinite(d.getTime())) return ''
  const date = [d.getFullYear(), pad(d.getMonth() + 1), pad(d.getDate())].join('-')
  return date + 'T' + [d.getHours(), d.getMinutes(), d.getSeconds()].map(pad).join(':')
}

export function localSeconds(value: string, previous = 0) {
  if (!value) return 0
  // Native inputs can omit :00. Keep the original instant during a repeated
  // DST hour, and reject times that would roll forward through a gap.
  const input = value.length === 16 ? value + ':00' : value
  if (previous && localDateTime(previous) === input) return previous
  const sec = Date.parse(input) / 1000
  return sec > 0 && localDateTime(sec) === input ? sec : null
}

export function dateTime(sec: number, year = true) {
  const value = localDateTime(sec)
  return value ? value.slice(year ? 0 : 5).replace('T', ' ') : '未提供'
}
export function timeLeft(sec: number) {
  if (sec > 0 && sec < 60) return Math.ceil(sec) + ' 秒'
  const m = Math.ceil(sec / 60)
  const days = Math.floor(m / 1440),
    h = Math.floor(m / 60) % 24
  return days
    ? days + ' 天' + (h ? ' ' + h + ' 小时' : '')
    : h
      ? h + ' 小时' + (m % 60 ? ' ' + (m % 60) + ' 分' : '')
      : m + ' 分钟'
}
export function blank(id: string): Account {
  return {
    id,
    provider: 'ChatGPT',
    type: 'subscription',
    alias: '',
    tag: '开发账号',
    tier: '',
    renewal: '',
    until: 0,
    limits: [],
    cards: [],
    balance: null,
    spent: null,
    currency: 'USD',
    updated: 0,
  }
}
const accountSources = new Map([
  ['ChatGPT', 'codex'],
  ['Google', 'agy'],
  ['Cursor', 'cursor'],
])
const sourceOrder = new Map([...accountSources.values()].map((name, index) => [name, index]))
const quotaSource = (q: Quota) => q.source || accountSources.get(q.provider) || ''
export function clientName(source?: string) {
  if (source === 'agy') return 'Antigravity'
  if (source === 'codex') return 'Codex'
  if (source === 'cursor') return 'Cursor'
  return '其他客户端'
}
export function identified(q: Pick<Quota, 'id' | 'provider' | 'source' | 'unidentified'>) {
  if (q.unidentified) return false
  const source = accountSources.get(q.provider)
  return (
    !!source &&
    (!q.source || q.source === source) &&
    q.id.startsWith(source + '-') &&
    /^[a-f0-9]{32}$/.test(q.id.slice(source.length + 1))
  )
}

export function quotaName(q: Quota) {
  const client = clientName(quotaSource(q))
  const name = !identified(q) ? client + ' · 未识别账号' : accountBrand(q) === 'Grok' ? 'Grok' : client
  return q.suffix && /^[A-Z0-9]{3}$/.test(q.suffix) ? name + ' · ' + q.suffix : name
}

export function validPlatformId(value: string) {
  return /^[A-Za-z0-9_.:|-]{0,128}$/.test(value) && !/^(sk[-_]|AIza)/i.test(value)
}

// The billing brand is display-only. Keep the client provider for linking and editing.
export function accountBrand(q: Quota) {
  return q.source === 'cursor' && q.billingBrand === 'Grok' && identified(q) ? 'Grok' : q.provider
}

// Picker labels also feed search and accessibility text. Profile names can
// contain an email address too, so keep them out of these labels entirely.
export const hiddenEmail = '••••••'
export function accountLabel(name: string, a: Identity) {
  return a.email?.trim() ? name + ' · ' + hiddenEmail : name
}

export function creditName(provider: string) {
  return provider === 'Google' ? 'Google AI 积分' : provider === 'ChatGPT' ? 'Codex 积分' : '积分'
}

const tierNames = new Map([
  ['plus', 'Plus'],
  ['pro', 'Pro'],
  ['ultra', 'Ultra'],
  ['free', 'Free'],
  ['team', 'Team'],
])
export function tierName(provider: string, tier: string) {
  if (provider === 'ChatGPT' && tier.toLowerCase() === 'prolite') return 'Pro'
  if (provider === 'ChatGPT' && tier.toLowerCase() === 'go') return 'Go'
  if (provider === 'Grok' && tier.toLowerCase() === 'premium') return 'Premium'
  const name = tierNames.get(tier.trim().toLowerCase())
  if (provider === 'Google' && name && name !== 'Team') return 'Google AI ' + name
  return name || tier || '等级未知'
}

const statusNames = new Map([
  ['active', '有效'],
  ['inactive', '未生效'],
  ['trialing', '试用中'],
  ['canceled', '已取消'],
  ['cancelled', '已取消'],
  ['expired', '已过期'],
  ['past_due', '付款逾期'],
  ['paused', '已暂停'],
])

export function profileSummary(q: Quota, now: number) {
  const source = q.profileSource?.trim()
  const status = q.subscriptionStatus?.trim()
  const stale = !!q.profileAt && now - q.profileAt > 86400
  const info = [source, q.profileAt ? '资料缓存 ' + dateTime(q.profileAt) : '', stale ? '已超过 24 小时' : '']
    .filter(Boolean)
    .join(' · ')
  return { info, stale, status: status ? statusNames.get(status.toLowerCase()) || status : '' }
}

export function snapshotNotes(q: Quota) {
  const notes: string[] = []
  if (q.inactive) notes.push('非当前账号')
  if (q.failed) notes.push('刷新失败')
  if (q.stale) notes.push('快照已过期')
  if (q.partial) notes.push('仅返回部分数据')
  const fields: Record<string, string> = {
    displayName: '显示名',
    subscriptionStatus: '订阅状态',
    email: '邮箱',
    tier: '会员等级',
    limits: '额度',
    credits: creditName(q.provider),
    cardCount: '重置卡',
    until: '订阅日期',
    renewal: '续费方式',
  }
  const previous = (q.previous || []).filter((k) => Object.hasOwn(fields, k)).map((k) => fields[k])
  if (previous.length) notes.push(previous.join('、') + '沿用上次记录')
  return notes
}

// A subscription card date is a calendar day, not an instant. Compare day numbers with
// the user's local calendar without converting the imported date to local time.
export function subscriptionDays(date: string, now: number) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return null
  const ms = Date.parse(date)
  if (!Number.isFinite(ms) || new Date(ms).toISOString().slice(0, 10) !== date) return null
  return ms / 86400000 - days(now)
}

function subscriptionAccount(q?: Quota) {
  if (!q || !identified(q) || !q.email?.trim() || !q.tier || q.until || q.renewal) return
  const { id, tier, email } = q
  const plan = tier.toLowerCase()
  if (q.source === 'agy' && ['ultra', 'pro', 'plus'].includes(plan) && (q.tierAt || 0) > 0)
    return { id, tier, email, source: 'play' as const }
  if (q.source === 'codex' && ['plus', 'go', 'pro', 'prolite'].includes(plan))
    return { id, tier, email, source: 'chatgpt' as const }
  if (
    q.source === 'cursor' &&
    plan === 'premium' &&
    ['', 'active', 'canceled', 'cancelled'].includes(q.subscriptionStatus?.toLowerCase() || '')
  )
    return { id, tier, email, source: 'grok' as const }
}

const cancelled = (q?: Quota) =>
  q?.source === 'cursor' && ['canceled', 'cancelled'].includes(q.subscriptionStatus?.toLowerCase() || '')

function savedSubscription(q?: Quota) {
  const card = q?.subscription
  const account = subscriptionAccount(q)
  if (
    !card ||
    !account ||
    card.source !== account.source ||
    (card.source === 'grok' && q?.billingBrand !== 'Grok') ||
    card.tier.toLowerCase() !== account.tier.toLowerCase() ||
    !['auto', 'end'].includes(card.renewal)
  )
    return
  return card
}

export function importedSubscription(q?: Quota) {
  const card = savedSubscription(q)
  if (card?.renewal === 'auto' && cancelled(q)) return
  return card
}

function ambiguousLogin(q: Quota, quotas: Quota[]) {
  return quotas.some(
    (other) =>
      other.id !== q.id &&
      other.source === q.source &&
      other.email?.trim().toLowerCase() === q.email?.trim().toLowerCase(),
  )
}

export function subscriptionTarget(q: Quota | undefined, quotas: Quota[], now: number, cacheOnly = false) {
  const account = subscriptionAccount(q)
  if (!account || !q || cacheOnly || q.inactive || q.failed || q.stale) return
  let blocked = ''
  const verified = q.tierAt || 0
  if (q.previous?.includes('tier') || verified > now) blocked = '请先刷新账号并核对套餐。'
  if (q.previous?.includes('email')) blocked = '当前邮箱来自上次记录，请先刷新账号。'
  if (account.source !== 'play' && ambiguousLogin(q, quotas))
    blocked =
      account.source === 'grok'
        ? '该邮箱关联多个账号，无法确认归属，请手填日期。'
        : '该邮箱关联多个工作区，无法确认归属，请手填日期。'
  return { ...account, saved: savedSubscription(q), cancelled: cancelled(q), blocked }
}
export type SubscriptionTarget = NonNullable<ReturnType<typeof subscriptionTarget>>

// Only a matching event can reuse its clock. Never carry an earlier cycle's
// time into a new date or turn a renewal into a timed cancellation.
export function subscriptionClock(
  card: SubscriptionCard | undefined,
  date: string,
  renewal: SubscriptionCard['renewal'],
) {
  return card?.date === date && card.renewal === renewal ? card.clock || '' : ''
}

export function resetUTC(limit: Limit) {
  const ms = preciseReset(limit)
  const instant = new Date(ms ?? limit.reset * 1000)
  if (!limit.reset || !Number.isFinite(instant.getTime())) return { day: limit.resetDayUTC || '', clock: '' }
  const utc = instant.toISOString()
  return {
    day: utc.slice(0, 10),
    clock: utc.slice(11, ms ? 23 : limit.resetPrecision === 'minute' ? 16 : 19),
  }
}

// Display known instants locally. Only the dashboard day and edit form stay in UTC.
export function resetStamp(limit: Limit) {
  const { day, clock } = resetUTC(limit)
  if (!clock) return { label: day ? day + ' UTC' : '', datetime: day }
  const datetime = day + 'T' + clock + 'Z'
  const offset = -new Date(limit.reset * 1000).getTimezoneOffset()
  const hours = Math.floor(Math.abs(offset) / 60)
  const minutes = Math.abs(offset) % 60
  const zone = offset ? 'UTC' + (offset > 0 ? '+' : '-') + hours + (minutes ? ':' + pad(minutes) : '') : 'UTC'
  return {
    label: dateTime(limit.reset).slice(0, limit.resetPrecision === 'minute' ? 16 : 19) + ' ' + zone,
    datetime,
  }
}

// A minute timestamp is a boundary for display, not evidence of a
// particular second. Never show a seconds ticker for such a reading.
export function resetCountdown(limit: Limit, now: number) {
  const ms = remainingMs(limit, now)
  if (!limit.reset || ms <= 0) return ''
  if (limit.resetPrecision === 'minute') {
    if (ms < 60000) return '不足 1 分钟'
    const total = Math.ceil(ms / 60000)
    const d = Math.floor(total / 1440)
    const h = Math.floor(total / 60) % 24
    const m = total % 60
    return '约剩 ' + [d && d + ' 天', h && h + ' 小时', m && m + ' 分钟'].filter(Boolean).join(' ')
  }
  return countdownSeconds(ms / 1000)
}

export function countdownSeconds(seconds: number) {
  const left = Math.ceil(seconds)
  const d = Math.floor(left / 86400)
  const clock = [Math.floor(left / 3600) % 24, Math.floor(left / 60) % 60, left % 60].map(pad).join(':')
  return '剩余 ' + (d ? d + ' 天 ' : '') + clock
}

export function grokUsageSource(q: Quota) {
  if (q.limitsSource === 'cursor-api') return 'Cursor 直连'
  if (q.limitsSource === 'cursor-cli') return 'Cursor CLI 旧快照'
  return '官网'
}

export function currentCursorUsage(q: Quota, now: number) {
  const l = q.limits?.[0]
  return !!(
    q.limitsSource === 'cursor-api' &&
    !q.failed &&
    !q.stale &&
    !q.inactive &&
    q.limitsAt &&
    q.limitsAt === q.at &&
    q.limitsAt <= now &&
    q.limits?.length === 1 &&
    l?.name === '每周共享' &&
    !l.resetManual &&
    preciseReset(l) &&
    !limitExpired(l, now)
  )
}

function ended(card: SubscriptionCard | undefined, now: number) {
  if (card?.renewal !== 'end') return false
  if (!card.clock) return card.date < localDateTime(now).slice(0, 10)
  const until = localSeconds(card.date + 'T' + card.clock)
  return !until || until <= now
}

// Never offer a system permission prompt for a manual entry, another
// billing product or a still-current direct reading.
export function cursorAuthorizationTarget(q: Quota | undefined, quotas: Quota[], now: number) {
  if (
    !q ||
    q.billingBrand !== 'Grok' ||
    q.inactive ||
    q.previous?.includes('tier') ||
    subscriptionAccount(q)?.source !== 'grok' ||
    ambiguousLogin(q, quotas) ||
    ended(q.subscription, now) ||
    currentCursorUsage(q, now)
  )
    return
  return q.id
}

// Bind the form to the verified weekly window, never a fallback preference.
export function grokResetTarget(q: Quota | undefined, quotas: Quota[], now: number, cacheOnly = false) {
  if (q?.billingBrand !== 'Grok' || q.limits?.length !== 1 || !q.limitsAt || q.limitsAt > now) return
  const target = subscriptionTarget(q, quotas, now, cacheOnly)
  if (target?.source !== 'grok' || target.blocked) return
  if (ended(target.saved, now)) return
  const limit = q.limits[0]
  const day = limit.resetDayUTC
  if (!day || limit.name !== '每周共享' || subscriptionDays(day, now) == null) return
  if (limitExpired(limit, now)) return
  const utc = resetUTC(limit)
  if (utc.day !== day || !!limit.resetManual !== !!utc.clock) return
  return { id: target.id, email: target.email, resetDayUTC: day, clock: utc.clock }
}
export type GrokResetTarget = NonNullable<ReturnType<typeof grokResetTarget>>

export function grokResetPayload(
  opened: GrokResetTarget,
  current: GrokResetTarget | undefined,
  clock: string,
  now: number,
) {
  const { id, email, resetDayUTC } = opened
  if (
    !current ||
    current.id !== id ||
    current.email.toLowerCase() !== email.toLowerCase() ||
    current.resetDayUTC !== resetDayUTC ||
    current.clock !== opened.clock
  )
    return
  if (clock) {
    // Canonicalize only for validation. Keep the original precision in the payload.
    const iso =
      resetDayUTC + 'T' + (clock.length === 5 ? clock + ':00' : clock) + (clock.length === 12 ? 'Z' : '.000Z')
    const ms = Date.parse(iso)
    if (!Number.isFinite(ms) || new Date(ms).toISOString() !== iso || ms <= Math.round(now * 1000)) return
  } else if (!opened.clock) return
  return { id, email, resetDayUTC, clock }
}

export function subscriptionPayload(
  target: SubscriptionTarget,
  email: string,
  card: SubscriptionCard,
  now: number,
  workspaceConfirmed = false,
) {
  const remaining = subscriptionDays(card.date, now)
  if (
    target.blocked ||
    (target.cancelled && card.renewal === 'auto') ||
    email.trim().toLowerCase() !== target.email.toLowerCase() ||
    card.tier.toLowerCase() !== target.tier.toLowerCase() ||
    remaining == null ||
    remaining < 0 ||
    !['auto', 'end'].includes(card.renewal) ||
    (target.source !== 'play' && !workspaceConfirmed)
  )
    return null
  // Explicit allowlist. Never submit the pasted text or other payment fields.
  return {
    source: target.source,
    id: target.id,
    email: email.trim(),
    tier: target.tier,
    renewal: card.renewal,
    date: card.date,
    ...(target.source !== 'play' ? { workspaceConfirmed: true } : {}),
  }
}

// Calendar days, not a sliding 48-hour window. Keep overdue dates highlighted.
export const expiryWarning = (daysLeft: number) => daysLeft <= 2

export function manualTerm(
  day: string,
  clock: string,
  previous = 0,
): Pick<Account, 'until' | 'untilDay'> | null {
  if (!day) return clock ? null : { until: 0 }
  if (!day.startsWith('20') || subscriptionDays(day, 0) == null) return null
  if (!clock) return { until: 0, untilDay: day }
  const until = localSeconds(day + 'T' + clock, previous)
  return until ? { until } : null
}

// Start from the original day, never from a previous estimate. Month ends
// and leap years then clamp only the current occurrence, without drift.
function forecast(anchor: string, cycle: BillingCycle, now: number) {
  const left = subscriptionDays(anchor, now)
  if (left == null || left >= 0) return
  const [, month, day] = anchor.split('-').map(Number)
  const today = new Date(now * 1000)
  const year = today.getFullYear()
  const annual = cycle === 'yearly'
  const first = annual ? month - 1 : today.getMonth()
  for (const index of [first, first + (annual ? 12 : 1)]) {
    const last = new Date(Date.UTC(year, index + 1, 0)).getUTCDate()
    const estimated = new Date(Date.UTC(year, index, Math.min(day, last))).toISOString().slice(0, 10)
    const d = subscriptionDays(estimated, now)
    if (d != null && d >= 0)
      return {
        estimated,
        label: '预计续费',
        remaining: d ? '剩余 ' + d + ' 天' : '今天',
        soon: expiryWarning(d),
      }
  }
}

interface SubscriptionSummary {
  label: string
  remaining: string
  soon: boolean
  estimated?: string
  imported?: Quota['subscription']
  manualClock?: boolean
  missingClock?: boolean
}

export function subscriptionDate(a: Account & { quota?: Quota }, now: number): SubscriptionSummary {
  const imported = importedSubscription(a.quota)
  // A backup date's cadence must never override “不推算” on the current date.
  const period = imported ? imported.cycle : a.quota?.until ? undefined : a.cycle
  const kind = imported?.renewal || a.renewal
  if (a.type === 'subscription' && kind === 'auto' && period && !cancelled(a.quota)) {
    const anchor = imported?.date || (a.until ? localDateTime(a.until).slice(0, 10) : a.untilDay)
    const estimate = anchor && forecast(anchor, period, now)
    if (estimate) return estimate
  }
  const left = imported && subscriptionDays(imported.date, now)
  if (imported && left != null) {
    const auto = imported.renewal === 'auto'
    const precise = imported.clock ? localSeconds(imported.date + 'T' + imported.clock) : null
    const remaining =
      left < 0 || (precise && precise <= now)
        ? auto
          ? '待更新'
          : '已到期'
        : left
          ? '剩余 ' + left + ' 天'
          : '今天'
    return {
      label: auto ? '下次续费' : '订阅到期',
      remaining,
      soon: expiryWarning(left),
      imported,
      missingClock: !imported.clock,
      manualClock: !!imported.clock && !imported.clockVerified,
    }
  }
  const auto = a.renewal === 'auto'
  const label = auto ? '下次续费' : a.renewal === 'end' ? '订阅到期' : '订阅日期'
  const d = a.until ? days(a.until) - days(now) : a.untilDay ? subscriptionDays(a.untilDay, now) : null
  let remaining = '未提供'
  if (d != null) {
    if (d < 0 || (a.until && a.until <= now))
      remaining = auto ? '待更新' : a.renewal === 'end' ? '已到期' : '日期已过'
    else if (d) remaining = '剩余 ' + d + ' 天'
    else remaining = auto ? '今天续费' : a.renewal === 'end' ? '今天到期' : '今天'
  }
  return { label, remaining, soon: d != null && expiryWarning(d) }
}

// The server rechecks ownership. An alias, mailbox or unlinked imported
// balance alone is never enough to start a reader.
export function refreshTarget(a: AccountView) {
  if (a.type === 'api') return a.wallet?.browserKey ? a.id : undefined
  const q = a.quota
  return q && identified(q) && !q.inactive ? q.id : undefined
}

const cardSum = (cards: Batch[]) => cards.reduce((sum, b) => sum + b.count, 0)
const byExpiry = (a: Batch, b: Batch) => a.expires - b.expires

// A manually supplied date can describe an undated card but never creates
// another card on top of an automatic balance. Keep the saved batches intact.
export function cardSummary(saved: Account, q: Quota | undefined, now: number) {
  const known = q?.cards || []
  const manual = saved.cards || []
  const count =
    q?.cardCount ??
    (known.length ? cardSum(known) : (saved.cardCount ?? (manual.length ? cardSum(manual) : null)))
  const batches: (Batch & { manual: boolean })[] = []
  let undated = count ?? 0
  let expired = 0
  for (const batch of [...known].sort(byExpiry)) {
    const n = Math.min(undated, batch.count)
    if (batch.expires <= now) expired += n
    else if (n > 0) batches.push({ count: n, expires: batch.expires, manual: false })
    undated -= n
  }
  for (const batch of [...manual].sort(byExpiry)) {
    if (batch.expires <= now) {
      // A past manual note is not evidence that an automatic balance fell.
      if (
        q?.cardCount == null &&
        !known.length &&
        (saved.cardCount == null || batch.expires > saved.updated)
      ) {
        const n = Math.min(undated, batch.count)
        expired += n
        undated -= n
      }
      continue
    }
    if (known.some((b) => b.expires === batch.expires)) continue
    const n = Math.min(undated, batch.count)
    if (n > 0) batches.push({ count: n, expires: batch.expires, manual: true })
    undated -= n
  }
  return { count: count == null ? null : count - expired, undated, expired, batches: batches.sort(byExpiry) }
}

export interface AccountView extends Account {
  brand: string
  quota?: Quota
  displayName?: string
  saved?: Account
  resetCards: ReturnType<typeof cardSummary>
}

// Old payloads may still include a username. Never copy it into a visible
// profile or an edit request, and leave the original preferences untouched.
function visibleProfile<T extends Account | Quota>(record: T): T {
  if (!Object.hasOwn(record, 'username')) return record
  const profile = { ...record }
  Reflect.deleteProperty(profile, 'username')
  return profile
}

function accountAlias({ id, alias, linkedId, provider }: Account) {
  if (id === 'codex' && alias === 'Codex 本机快照') return ''
  // Only suppress legacy generated labels when their suffix matches the exact linked ID.
  if (
    linkedId &&
    identified({ id: linkedId, provider }) &&
    alias === clientName(accountSources.get(provider)) + ' · ' + linkedId.slice(-6).toUpperCase()
  )
    return ''
  return alias || ''
}

function profileName(q?: Quota) {
  const name = q?.displayName?.trim()
  if (!q || !name || q.unidentified || name.includes('@') || name === q.providerAccountId || name === q.id)
    return
  return name
}

// Keep one complete snapshot per stable account. Never join a desktop
// profile to an unrelated CLI snapshot by provider, label or email.
function uniqueQuotas(quotas: Quota[]) {
  const byID = new Map<string | Quota, Quota>()
  for (const q of quotas) {
    const key = identified(q) ? q.id : q
    const old = byID.get(key)
    if (!old || (!!q.inactive !== !!old.inactive ? !q.inactive : q.at > old.at)) byID.set(key, q)
  }
  // A login status change can replace a snapshot, but cannot move its slot.
  const rank = (q: Quota) => sourceOrder.get(quotaSource(q)) ?? sourceOrder.size
  return [...byID.values()]
    .sort((a, b) => rank(a) - rank(b) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
    .map(visibleProfile)
}

export function merged(preferences: Preferences, quotas: Quota[], now = 0): AccountView[] {
  const available = new Map(preferences.accounts.map((a) => [a.id, a]))
  const linked = new Map(
    preferences.accounts.filter((a) => a.type === 'subscription' && a.linkedId).map((a) => [a.linkedId, a]),
  )
  const view = (base: Account, q?: Quota, persisted = true): AccountView => {
    const resetCards = cardSummary(base, q, now)
    const alias = accountAlias(base)
    const profile = visibleProfile(base)
    return {
      ...profile,
      alias,
      displayName: profileName(q),
      email: q?.email?.trim() || base.email?.trim() || undefined,
      provider: q?.provider || base.provider,
      brand: q ? accountBrand(q) : base.provider,
      tier: q?.tier || base.tier,
      limits: q?.limits?.length ? q.limits : base.limits || [],
      renewal: q?.renewal || base.renewal,
      until: q?.until || base.until,
      credits: q?.credits ?? base.credits,
      cards: resetCards.batches,
      cardCount: resetCards.count,
      updated: q?.at ?? base.updated,
      quota: q,
      saved: persisted ? { ...profile, alias } : undefined,
      resetCards,
    }
  }
  const result = uniqueQuotas(quotas).map((q) => {
    // Older versions allowed notes scoped to the generic Codex log.
    // Never carry them over to a detected or a temporary account.
    const legacy = q.id === 'codex' && !q.source && !q.unidentified && !available.get(q.id)?.linkedId
    const saved = identified(q) ? linked.get(q.id) : legacy ? available.get(q.id) : undefined
    if (saved?.type === 'subscription' && saved.provider === q.provider) {
      available.delete(saved.id)
      return view(saved, q)
    }
    return view(blank('snapshot:' + q.id), q, false)
  })
  for (const account of available.values()) result.push(view(account))
  return result
}

// Editing and quick tag changes must start from the persisted manual fields,
// never from the combined display values. A transient ID is not a valid link.
export function accountDraft(view: AccountView, newId: string): Account {
  const saved = view.saved
  if (saved)
    return {
      ...saved,
      cards: (saved.cards || []).map((b) => ({ ...b })),
      limits: (saved.limits || []).map((l) => ({ ...l })),
    }
  const q = view.quota!
  return {
    ...blank(newId),
    provider: q.provider,
    ...(identified(q) ? { linkedId: q.id } : {}),
  }
}

export function linkChoices(preferences: Preferences, quotas: Quota[], owner: string) {
  const occupied = new Set(
    preferences.accounts.flatMap((a) => (a.id === owner ? [a.id] : [a.id, a.linkedId])),
  )
  return uniqueQuotas(quotas).filter((q) => identified(q) && !occupied.has(q.id))
}
export async function api<T>(path: string, method = 'GET', body?: unknown, signal?: AbortSignal): Promise<T> {
  const response = await fetch('/api/' + path, {
    method,
    signal,
    mode: 'same-origin',
    headers: { 'X-LeftCue': '1', 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!response.ok) throw new Error((await response.text()).trim() || '请求失败')
  return response.json()
}

export interface DeviceName {
  name: string
  custom: boolean
}

// Only a deliberate reset (null) can remove a custom name.
export async function saveDeviceName(value: string | null) {
  const name = value?.trim() ?? ''
  if (value !== null && (!name || [...name].length > 64 || /[\p{Cc}\p{Zl}\p{Zp}\uFFFD]/u.test(value)))
    throw new Error('请输入 1 至 64 个字符的单行设备名称')
  return api<DeviceName>('device', 'PUT', { name })
}

type SnapshotUpdate = Omit<Snapshot, 'rows'> & {
  rows?: Usage[]
  rowsDelta?: { base: string; baseCount: number; start: number; remove: number; rows: Usage[] }
}

// Never mutate a snapshot held by the chart, or apply an update to a
// different page's rows. All dynamic fields come from the current response.
export async function readUsageSnapshot(previous?: Snapshot): Promise<Snapshot> {
  const version = previous?.usageVersion
  const path = version ? 'state?since=' + encodeURIComponent(version) : 'state'
  const { rowsDelta: delta, ...next } = await api<SnapshotUpdate>(path)
  if (Array.isArray(next.rows)) return { ...next, rows: next.rows }
  if (
    previous &&
    version &&
    next.usageVersion &&
    delta &&
    delta.base === version &&
    delta.baseCount === previous.rows.length &&
    Number.isSafeInteger(delta.start) &&
    delta.start >= 0 &&
    Number.isSafeInteger(delta.remove) &&
    delta.remove >= 0 &&
    delta.start + delta.remove <= previous.rows.length &&
    Array.isArray(delta.rows)
  ) {
    const rows =
      delta.remove === 0 && delta.rows.length === 0
        ? previous.rows
        : previous.rows
            .slice(0, delta.start)
            .concat(delta.rows, previous.rows.slice(delta.start + delta.remove))
    return { ...next, rows }
  }
  if (version) return readUsageSnapshot()
  throw new Error('用量快照缺少完整数据')
}
