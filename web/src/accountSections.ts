import type { Account, AccountView } from './model'
import type { WalletSetup } from './apiBalance'

export type EditTarget = { edit: string; tag?: boolean }
export type SettingsTarget = WalletSetup | EditTarget
export type AccountChange = { fromCard: boolean; before?: AccountView; after?: Account }

// Keep the product names used for account links and wallet imports intact.
const services = [
  { name: 'OpenAI', subscription: 'ChatGPT', api: 'OpenAI' },
  { name: 'Google', subscription: 'Google', api: 'Gemini' },
  { name: 'DeepSeek', api: 'DeepSeek' },
  { name: 'Anthropic', subscription: 'Claude', api: 'Anthropic' },
  { name: '智谱', subscription: 'Z.ai', api: '智谱' },
  { name: 'Cursor', subscription: 'Cursor' },
  { name: 'Grok', subscription: 'Grok' },
]
export const subscriptions = services.flatMap((s) => (s.subscription ? [s.subscription] : []))
export const apis = services.flatMap((s) => (s.api ? [s.api] : []))

export function isDeepSeek(brand: string) {
  return brand.trim().toLowerCase() === 'deepseek'
}

export function switchProduct(brand: string, type: AccountView['type']) {
  if (isDeepSeek(brand)) return type === 'api' ? 'DeepSeek' : ''
  const from = type === 'api' ? 'subscription' : 'api'
  return services.find((s) => s[from] === brand)?.[type] ?? brand
}

export function serviceName(brand: string) {
  return services.find((s) => s.subscription === brand || s.api === brand)?.name ?? brand
}

export function serviceOptions(rows: Pick<AccountView, 'brand' | 'type'>[]) {
  const groups = new Map<string, string[]>()
  for (const { brand, type } of rows) {
    const name = serviceName(brand)
    const products = groups.get(name) ?? []
    products.push(brand + (type === 'api' ? ' API' : ' 订阅'))
    groups.set(name, products)
  }
  return Array.from(groups, ([name, products]) => ({
    key: name,
    name,
    note: products.length + ' 个账号',
    search: products.join(' '),
  }))
}

// Client ids can overlap legacy manual records. Never send a UI row key to a refresh endpoint.
export function accountRowKey(account: Pick<AccountView, 'id' | 'quota' | 'saved'>) {
  return (account.quota && !account.saved ? 'snapshot/' : 'record/') + account.id
}

const selectedKey = 'leftcue.settings.selectedServices'
function knownNames(input: unknown) {
  return Array.isArray(input)
    ? ([...new Set(input.filter((name) => services.some((s) => s.name === name)))] as string[])
    : []
}
export function loadSelectedServices() {
  try {
    const saved = window.localStorage.getItem(selectedKey)
    if (saved != null) return knownNames(JSON.parse(saved))
    // Older settings stored exclusions. Both extremes now mean no filter.
    const hidden = knownNames(
      JSON.parse(window.localStorage.getItem('leftcue.settings.hiddenServices') || '[]'),
    )
    return hidden.length ? services.map((s) => s.name).filter((name) => !hidden.includes(name)) : []
  } catch {
    return []
  }
}
export function saveSelectedServices(selected: string[]) {
  try {
    // Don't persist free-form provider names, account attributes or key labels.
    window.localStorage.setItem(selectedKey, JSON.stringify(knownNames(selected)))
  } catch {
    // The current tab still remembers this choice.
  }
}
export type AccountSections = { subscription: boolean; api: boolean }
const key = 'leftcue.accountSections'

// Store only the two display preferences, never account or provider data.
export function readAccountSections(): AccountSections {
  try {
    const saved = JSON.parse(window.localStorage.getItem(key) || 'null')
    return { subscription: saved?.subscription !== false, api: saved?.api !== false }
  } catch {
    return { subscription: true, api: true }
  }
}

export function saveAccountSections({ subscription, api }: AccountSections) {
  try {
    window.localStorage.setItem(key, JSON.stringify({ subscription, api }))
  } catch {
    // Private browsing can disable storage. Keep toggling in this tab.
  }
}

// Editing an alias, tag or fallback amount does not refresh an imported balance.
export function cardUpdate(a: Pick<AccountView, 'quota' | 'wallet' | 'brand' | 'updated'>) {
  if (a.quota?.source === 'agy') {
    const { limitsAt, limitsSource } = a.quota
    const label =
      limitsSource === 'agy-passive' ? '会话回调' : limitsSource === 'agy-session' ? '按需读取' : 'CLI 读取'
    return { label, at: limitsAt || a.updated }
  }
  if (a.brand === 'Grok' && a.quota) return { label: '周额度', at: a.quota.limitsAt ?? 0 }
  if (a.quota) return { label: '账号检查', at: a.updated }
  if (!a.wallet) return { label: '手动记录', at: a.updated }
  const { synced, browserKey, at } = a.wallet
  if (['deepseek', 'bigmodel'].includes(a.wallet.source) && a.wallet.direct && !synced)
    return { label: a.wallet.source === 'bigmodel' ? '账户报表' : '官方接口', at }
  // A linked wallet may have local corrections, e.g. a manually edited expiry.
  return { label: synced ? '官网同步' : browserKey ? '本地余额记录' : '手动导入', at }
}

// The page timestamp covers the whole account list, regardless of the UI filters.
export function latestAccountUpdate(rows: Parameters<typeof cardUpdate>[0][]) {
  return rows.reduce((last, row) => Math.max(last, cardUpdate(row).at || 0), 0)
}

// Only verified current logins may supply reusable contact information.
// Billing identifiers, balances and credentials stay on their original card.
export function localProfiles(rows: AccountView[], provider: string) {
  const service = serviceName(provider)
  const profiles = new Map<string, AccountView>()
  const duplicate = new Set<string>()
  for (const a of rows) {
    const q = a.quota
    const email = q?.email?.trim().toLowerCase()
    if (
      !q ||
      q.unidentified ||
      q.inactive ||
      q.stale ||
      q.failed ||
      !q.source ||
      !email ||
      email.includes('*') ||
      q.previous?.includes('email') ||
      serviceName(a.brand) !== service
    )
      continue
    if (profiles.has(email)) duplicate.add(email)
    profiles.set(email, a)
  }
  return [...profiles].filter(([email]) => !duplicate.has(email)).map(([, a]) => a)
}

export function sharedLogin(a: AccountView, accounts: AccountView[]) {
  if (a.type !== 'api' || !a.email || a.wallet?.emailState === 'unbound') return
  return localProfiles(accounts, a.provider).find(
    (p) => p.quota?.email?.trim().toLowerCase() === a.email?.trim().toLowerCase(),
  )
}

export function measurementChanged(previous: Account, current: Account) {
  const reading = (a: Account) =>
    a.type === 'api'
      ? [a.type, a.provider, a.currency, a.balance, a.spent, a.wallet?.at]
      : [
          a.type,
          a.provider,
          a.tier,
          a.renewal,
          a.until,
          a.untilDay,
          a.cycle,
          a.credits,
          a.cardCount,
          a.limits?.map((l) => [l.name, l.left, l.reset]),
          a.cards?.map((b) => [b.count, b.expires]),
        ]
  return JSON.stringify(reading(previous)) !== JSON.stringify(reading(current))
}
