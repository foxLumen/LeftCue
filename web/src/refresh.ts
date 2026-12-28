import type { Account, Quota } from './model'
import type { AccountSections } from './accountSections'

export type Section = keyof AccountSections
export type CardRefreshResult = { started: boolean; reason?: 'busy' | 'cooldown' | 'recent' | 'unavailable' }
export type DirectEndpoint = `${'connect' | 'disconnect'}-${'deepseek' | 'bigmodel'}`
export function isDirectEndpoint(endpoint: string): endpoint is DirectEndpoint {
  return /^(connect|disconnect)-(deepseek|bigmodel)$/.test(endpoint)
}
export function walletEndpoint(provider: string, connected: boolean): DirectEndpoint {
  return `${connected ? 'disconnect' : 'connect'}-${provider === '智谱' ? 'bigmodel' : 'deepseek'}`
}
export type SavedWalletKey = {
  id: string
  mask: string
  alias?: string
  inUse?: boolean
  grantVersion?: string
  pendingDelete?: boolean
}
export type WalletChoice = {
  id: string
  mask: string
  source: string
  path: string
  also?: string[]
  official?: boolean
  default?: boolean
  configured?: number
  current?: boolean
  saved?: boolean
  alias?: string
}
type DirectState = {
  problem?: 'timeout' | 'changed' | 'denied'
  connected: boolean
  keyMask?: string
  keyPath?: string
  keySavedItem?: boolean
  grantVersion?: string
  saved?: boolean
  locked?: boolean
  failed?: boolean
  next?: number
}
export type DirectSync = {
  directAvailable?: boolean
  bigModelAvailable?: boolean
  direct?: Record<string, DirectState>
}

// A saved amount or website link never implies a live API authorization.
export function directCard(a: Account, sync?: DirectSync) {
  if (
    a.type !== 'api' ||
    !['DeepSeek', '智谱'].includes(a.provider) ||
    (a.wallet && a.wallet.source !== (a.provider === '智谱' ? 'bigmodel' : 'deepseek')) ||
    !a.id ||
    /^(codex|agy|cursor)-[a-f0-9]{32}$/.test(a.id)
  )
    return
  const state = sync?.direct && Object.hasOwn(sync.direct, a.id) ? sync.direct[a.id] : undefined
  if (state?.connected || (a.provider === '智谱' ? sync?.bigModelAvailable : sync?.directAvailable))
    return state ?? { connected: false }
}

export function matchesGrant(state: DirectState, version?: string) {
  return state.connected && !!version && /^[0-9a-f]{64}$/.test(version) && state.grantVersion === version
}

function directRefreshAt(accounts: Account[], sync?: DirectSync) {
  let at = Infinity
  for (const account of accounts) {
    const state = directCard(account, sync)
    if (state?.connected) at = Math.min(at, state.next ?? 0)
  }
  return at
}

export function directDue(accounts: Account[], sync: DirectSync | undefined, now: number) {
  return directRefreshAt(accounts, sync) <= now
}

export function walletWarning(state?: DirectState) {
  if (!state?.failed) return ''
  if (state.problem === 'timeout')
    return state.connected ? '查询超时，已保留上次余额，将自动重试' : '查询超时，未完成绑定，请稍后重试'
  if (state.problem === 'changed') return '所选密钥已变化或不可读，请在账号设置中重新选择'
  if (state.problem === 'denied')
    return state.connected ? '新密钥被拒绝，仍使用原绑定' : '密钥被服务商拒绝，请在账号设置中更换'
  return '刷新失败，已保留上次余额'
}

export function directMessage(endpoint: DirectEndpoint, state?: DirectState) {
  if (endpoint.startsWith('disconnect-'))
    return state?.connected ? '未能断开 API' : '已断开 API，保留上次余额'
  if (state?.problem) return walletWarning(state)
  if (state?.failed) return state.connected ? '余额刷新失败，保留已有记录' : '连接失败，保留已有记录'
  if (!state?.connected) return '未连接 API，保留已有记录'
  if (state.keyPath) return '已绑定，可自动刷新'
  return state.saved ? '已连接并保存，可自动刷新' : '已连接，钥匙串未保存，重启后需重新连接'
}

export type RefreshAction =
  | { endpoint: DirectEndpoint; id: string; candidate?: string; grantVersion?: string }
  | { endpoint: 'refresh-account' | 'authorize-cursor'; id: string }
  | { endpoint: 'refresh-antigravity'; id?: never }
export type CardRefresh = RefreshAction & {
  message: string
  pending: boolean
  sent?: boolean
  until: number
  previousWeekly?: number
  tone?: 'warning' | 'countdown'
}

export function refreshFeedback(
  result: CardRefreshResult,
  checked: number | undefined,
  now: number,
): Pick<CardRefresh, 'until' | 'tone'> {
  if (result.reason === 'cooldown' && checked && checked <= now && checked + 30 > now)
    return { tone: 'countdown', until: checked + 30 }
  return { tone: !result.started && result.reason !== 'recent' ? 'warning' : undefined, until: now + 8 }
}

export function refreshMessage(result: CardRefreshResult) {
  if (result.started) return '刷新中…'
  if (result.reason === 'recent') return '已是最新记录'
  if (result.reason === 'cooldown') return '此账号暂时无法重复检查，请稍后再试'
  if (result.reason === 'busy') return '此账号正在同步，请稍后再试'
  return '暂无可用来源，请检查账号设置'
}
export const sections = ['subscription', 'api'] as const
export type ClientCheck = { checked: number; next: number; failures: number; manualOnly?: boolean }
export type ClientSource = ClientCheck & { source: string; canAuthorize?: boolean; authorizeID?: string }
export type ManualSources = DirectSync & {
  sources: ClientSource[]
  sites?: Record<string, string>
  manualReadyAt?: Record<string, number>
}
export type Websites = {
  available?: boolean
  enabled: string[]
  sources: Record<string, { at: number; state: string; sharedGoogle?: boolean }>
  nextRefresh?: Record<string, number>
}

// The server omits an empty ownership map. Once sync is present, an
// enabled site without a matching card can only be managed as an orphan.
export function geminiLinked(id: string, browser?: Websites, sync?: Partial<ManualSources>) {
  return browser?.enabled.includes('gemini') && (!sync || sync.sites?.gemini === id)
}

export function walletSetup(a: Account, browser?: Websites, sync?: Partial<ManualSources>) {
  if (a.type !== 'api' || !browser) return
  const source =
    a.provider === 'Gemini'
      ? 'gemini'
      : a.provider === '智谱'
        ? 'bigmodel'
        : a.provider === 'DeepSeek'
          ? 'deepseek'
          : undefined
  if (!source || (a.wallet && a.wallet.source !== source)) return
  if (
    a.wallet?.browserKey &&
    browser.available &&
    (source === 'gemini' ? geminiLinked(a.id, browser, sync) : browser.enabled.includes(source)) &&
    ['ok', 'skipped', 'running'].includes(browser.sources[source]?.state)
  )
    return
  return { id: a.id, source } as const
}

// Only a verified silent-access failure can request a system prompt.
// A connected Grok website has its own session and retry schedule.
export function needsCursorAccess(
  source: ClientSource | undefined,
  id: string,
  sites?: Record<string, string>,
) {
  return !!source?.canAuthorize && !source.failures && source.authorizeID === id && sites?.grok !== id
}

export function cursorReadyAt(source: ClientSource, id: string) {
  return source.canAuthorize && source.authorizeID === id && !source.failures ? 0 : manualReadyAt(source)
}

// A successful profile lookup does not imply that the weekly meter changed.
// Only the account that initiated this action may report its result.
export function weeklyRefreshMessage(previous: number, row: Quota | undefined, canAuthorize: boolean) {
  if (!row || row.failed || row.inactive || row.billingBrand !== 'Grok') return '未能核对账号，周额度未更新'
  if ((row.limitsAt ?? 0) > previous) return ''
  if (canAuthorize) return '周额度未更新。请在「账号设置」中设置周额度权限，或登录 Grok 一次'
  return '周额度未更新，保留上次记录'
}

export function manualReadyAt(s: ClientCheck) {
  return s.failures ? s.next : s.checked ? s.checked + 30 : 0
}

// A manual-only reader needs a separate, explicit card target. Its
// availability cannot make a general discovery check due.
function clientRefreshAt(sources: ClientCheck[], manual: boolean) {
  let at = Infinity
  for (const source of sources) {
    if (!source.manualOnly) at = Math.min(at, manual ? manualReadyAt(source) : source.next)
  }
  return at
}

export function clientDue(sources: ClientCheck[], now: number, manual: boolean) {
  return clientRefreshAt(sources, manual) <= now
}

// Manual cooldowns include source-specific backoff. They do not determine the automatic schedule.
export function siteReadyAt(browser: Websites | undefined, site: string) {
  const last = browser?.sources[site]
  if (!last || !['ok', 'skipped'].includes(last.state)) return 0
  // On current servers an absent entry means that the site cannot be refreshed.
  return browser?.nextRefresh ? (browser.nextRefresh[site] ?? 0) : last.at + 30
}

// Only the server decides whether a successful snapshot has expired.
// Never treat an imported or manually edited card as a connected site.
function websiteRefreshAt(browser: Websites | undefined, section?: Section, sync?: ManualSources) {
  let at = Infinity
  for (const site of browser?.enabled ?? []) {
    const group = ['chatgpt', 'grok', 'play'].includes(site) ? 'subscription' : 'api'
    const ready = siteReadyAt(browser, site)
    if (!ready || (section && group !== section)) continue
    // An otherwise ready website can be covered by a direct balance or client.
    const id = sync?.sites?.[site]
    const bound = id ? sync?.manualReadyAt?.[id] : undefined
    if (sync?.sites && sync.manualReadyAt && bound == null) continue
    at = Math.min(at, Math.max(ready, bound ?? 0))
  }
  return at
}

export function canReadSite(browser: Websites | undefined, section: Section, now: number) {
  return websiteRefreshAt(browser, section) <= now
}

// Infinity means no eligible source. A never-checked client is ready immediately.
export function refreshAllAt(
  accounts: Account[],
  sync: ManualSources | undefined,
  browser: Websites | undefined,
  hasGoogleAccount: boolean,
  logins: Quota[] = [],
) {
  const sources = sync?.sources ?? []
  // One client can report several logins with independent retry times.
  let loginAt = Infinity
  for (const login of logins) {
    if (!login.inactive && sources.some((s) => s.source === login.source && !s.manualOnly))
      loginAt = Math.min(loginAt, sync?.manualReadyAt?.[login.id] ?? Infinity)
  }
  const google = hasGoogleAccount && sources.find((s) => s.source === 'agy' && s.manualOnly)
  return Math.min(
    loginAt,
    directRefreshAt(accounts, sync),
    clientRefreshAt(sources, true),
    google ? manualReadyAt(google) : Infinity,
    browser?.available ? websiteRefreshAt(browser, undefined, sync) : Infinity,
  )
}

export function cooldownLabel(seconds: number) {
  if (!Number.isFinite(seconds) || seconds <= 0) return ''
  const left = Math.ceil(seconds)
  const pad = (value: number) => String(value).padStart(2, '0')
  return '刷新冷却 ' + pad(Math.floor(left / 60)) + ':' + pad(left % 60)
}

// A manual click can arrive in the middle of an ordinary status GET. Reserve
// the button immediately, then run exactly one refresh after that GET settles.
export function usageChecks(run: (manual: boolean) => Promise<void>, busy: (active: boolean) => void) {
  let current: Promise<void> | undefined
  let manual = false
  return async function check(refresh = false) {
    if (manual || (current && !refresh)) return
    if (refresh) {
      manual = true
      busy(true)
      if (current) await current.catch(() => {})
    }
    try {
      current = run(refresh)
      await current
    } finally {
      current = undefined
      if (refresh) {
        manual = false
        busy(false)
      }
    }
  }
}

type Page = 'usage' | 'accounts'
type Check = { page: Page; section: Section | 'both'; mode: 'auto' | 'manual' }
export type CheckResult = { running: boolean; next: number }
type Snapshot = {
  revision?: string
  cacheOnly?: boolean
  resetIn?: number
  retryIn?: Partial<Record<keyof AccountSections, number>>
  sync: { running: boolean }
  browser?: { running: boolean }
}
type Action = (current: () => boolean) => Promise<void>
type Pending = { read?: boolean; mode?: Check['mode'] }

// The two timers have separate jobs. A snapshot poll can never enqueue a source check.
export function accountScheduler<T extends Snapshot>(io: {
  read: (after?: string, signal?: AbortSignal) => Promise<T>
  apply: (value: T) => void
  googleTarget?: () => string | undefined
  check: (body: Check & { googleId?: string }) => Promise<CheckResult>
  busy: (active: boolean, manual: boolean) => void
  failed: (kind: 'read' | 'check') => void
  checked?: () => void
}) {
  let page: Page | undefined
  let section: Check['section'] | undefined
  let accountsWritable = false
  let visit = 0
  // Each opening on the usage page owns its reads, never the page's check deadline.
  let dialog: { writable: boolean; failures: number } | undefined
  let active = false
  let held = false
  const actions = new Set<Action>()
  let pending: Pending | undefined
  let deadline: ReturnType<typeof setTimeout> | undefined
  let deadlineAt = Infinity
  let failures = 0
  let poll: ReturnType<typeof setTimeout> | undefined
  let listener: AbortController | undefined

  function stopListening() {
    clearTimeout(poll)
    listener?.abort()
    listener = undefined
  }

  function cancelDeadline() {
    clearTimeout(deadline)
    deadlineAt = Infinity
  }

  function wakeIn(seconds: number, work: Pending = { mode: 'auto' }) {
    const delay = seconds * 1000
    if (Date.now() + delay >= deadlineAt) return
    cancelDeadline()
    deadlineAt = Date.now() + delay
    deadline = setTimeout(() => {
      deadlineAt = Infinity
      enqueue(work)
    }, delay)
  }

  function enqueue(work: Pending) {
    if (!page) return
    stopListening()
    pending = { ...pending, ...work }
    void run()
  }

  async function run(after?: string) {
    if (active || held || !page || (!pending && !after)) return
    const work: Pending = pending ?? { read: true }
    pending = undefined
    // A held website operation can queue both. Keep the local read independent
    // so closing settings or a failed GET cannot suppress the regular check.
    if (page === 'usage' && work.mode && work.read) {
      pending = { read: true }
      work.read = false
    }
    // Retire the old deadline immediately so it cannot queue a duplicate check.
    if (work.mode) cancelDeadline()
    const version = visit
    const reader = work.read ? dialog : undefined
    // A server wait is passive. A fresh read can start before an aborted fetch settles.
    const wait = after ? new AbortController() : undefined
    const current = () => !wait?.signal.aborted && version === visit && (!reader || reader === dialog)
    if (wait) listener = wait
    else {
      active = true
      io.busy(true, work.mode === 'manual')
    }
    let follow: string | undefined
    async function snapshot() {
      follow = undefined
      clearTimeout(poll)
      const value = await io.read(after, wait?.signal)
      if (!current()) return false
      if (page === 'accounts') accountsWritable = !value.cacheOnly
      if (reader) reader.writable = !value.cacheOnly
      io.apply(value)
      if (value.cacheOnly) {
        cancelDeadline()
        // An automatic check may already be queued behind the settings GET.
        if (reader) pending = undefined
        return false
      }
      if (!reader && section && section !== 'api' && value.resetIn && value.resetIn > 0) wakeIn(value.resetIn)
      if (page === 'accounts' && !reader && section && value.retryIn) {
        for (const key of sections) {
          const delay = value.retryIn[key] ?? 0
          if ((section === 'both' || section === key) && Number.isSafeInteger(delay) && delay > 0)
            wakeIn(delay)
        }
      }
      if ((section || work.mode !== 'auto') && (value.sync.running || value.browser?.running)) {
        if (value.revision) follow = value.revision
        else poll = setTimeout(() => enqueue({ read: true }), 1200)
      }
      return true
    }
    let phase: 'read' | 'check' = 'read'
    try {
      if (!current() || (work.read && !(await snapshot()))) return
      if (reader) {
        reader.failures = 0
        return
      }
      if (!work.mode) failures = 0
      const scope = work.mode === 'manual' ? 'both' : section
      if (!current() || !work.mode || !scope) return
      phase = 'check'
      // Send the identified card in the same explicit request. Hiding the
      // page after dispatch must not cancel the Google portion of the click.
      const googleId = work.mode === 'manual' ? io.googleTarget?.() : undefined
      const result = await io.check({ page, section: scope, mode: work.mode, ...(googleId && { googleId }) })
      if (!current()) return
      io.checked?.()
      const seconds = Number.isFinite(result.next) ? Math.max(1, Math.min(900, result.next)) : 900
      if (section) wakeIn(seconds)
      // Even a completed check can change cooldowns or finish during the POST.
      phase = 'read'
      if (page === 'accounts') await snapshot()
      else if (dialog) enqueue({ read: true })
      failures = 0
    } catch {
      if (!current()) return
      if (page === 'accounts' && phase === 'read') accountsWritable = false
      io.failed(phase)
      // Retry a failed GET before deciding to request any source. Never
      // replay a manual action or upgrade a status poll to a manual read.
      if (section || reader || wait) {
        const attempt = reader ? ++reader.failures : ++failures
        const delay = Math.min(900, 60 * 2 ** Math.min(4, attempt - 1))
        if (work.mode) {
          cancelDeadline()
          wakeIn(delay, { read: page === 'accounts', mode: 'auto' })
        } else {
          clearTimeout(poll)
          poll = setTimeout(() => enqueue({ read: true }), delay * 1000)
        }
      }
    } finally {
      if (wait) {
        if (listener === wait) listener = undefined
      } else {
        active = false
        io.busy(false, false)
      }
      if (pending) void run()
      else if (follow && current()) void run(follow)
    }
  }

  return {
    visit(next: Page | undefined, expanded: AccountSections) {
      visit++
      dialog = undefined
      cancelDeadline()
      failures = 0
      stopListening()
      pending = undefined
      const entering = next !== page
      if (entering) accountsWritable = false
      page = next
      const open = sections.filter((key) => expanded[key])
      section = open.length === 2 ? 'both' : open[0]
      if ((page === 'accounts' && entering) || section) enqueue({ read: page === 'accounts', mode: 'auto' })
    },
    settings(open: boolean) {
      if (page !== 'usage' || open === !!dialog) return
      if (open) {
        dialog = { writable: false, failures: 0 }
        enqueue({ read: true })
      } else {
        dialog = undefined
        stopListening()
        pending = pending?.mode ? { mode: pending.mode } : undefined
      }
    },
    manual() {
      // A click on a loaded page must dispatch before a visibility change
      // can retire this visit. After a read failure, first recover the snapshot.
      if (page === 'accounts' && !active && !held) enqueue({ read: !accountsWritable, mode: 'manual' })
    },
    async action(action: Action) {
      // A card POST has its own lifetime. Only snapshot reads share the scheduler.
      if ((page !== 'accounts' && !dialog?.writable) || actions.has(action)) return
      actions.add(action)
      const version = visit
      const owner = dialog
      try {
        await action(() => version === visit && owner === dialog)
      } finally {
        actions.delete(action)
        if (page === 'accounts' || dialog) enqueue({ read: true })
      }
    },
    reload() {
      if (page === 'accounts' || dialog) enqueue({ read: true })
    },
    hold(value: boolean) {
      held = value
      if (held) stopListening()
      else void run()
    },
  }
}
