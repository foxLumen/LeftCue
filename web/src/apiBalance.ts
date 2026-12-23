export interface Wallet {
  source: 'deepseek' | 'gemini' | 'bigmodel'
  owner: string
  emailState?: 'unbound'
  browserKey?: string
  synced?: boolean
  direct?: boolean
  at: number
  projects?: string[]
  confirmedZero?: boolean
  balances: Balance[]
}

export const billingPages = {
  gemini: 'https://aistudio.google.com/billing',
  deepseek: 'https://platform.deepseek.com/usage',
  bigmodel: 'https://bigmodel.cn/finance-center/finance/overview',
} as const

export type WalletSetup = { id: string; source: Wallet['source'] }

export interface Balance {
  currency: 'CNY' | 'USD'
  total?: number
  paid?: number
  grant?: number
  frozen?: number
  available?: number
  rechargeTotal?: number
  giftTotal?: number
  spendTotal?: number
  paidUntil?: string
  grantUntil?: string
  noGrants?: boolean
  detailGrant?: number
}

type Amount = 'available' | 'total' | 'paid' | 'grant' | 'frozen' | 'detailGrant'

// Reimporting a summary always creates a manual observation. A manually
// supplied grant expiry does not change where the API amounts came from.
export function walletOrigin(existing: Wallet | undefined, imported: boolean, balances: Balance[]) {
  if (!existing || imported || !balances.length || existing.balances.length !== balances.length) return {}
  const amounts: (keyof Balance)[] = [
    'currency',
    'total',
    'paid',
    'grant',
    'available',
    'rechargeTotal',
    'giftTotal',
    'spendTotal',
    'frozen',
    'detailGrant',
    'noGrants',
  ]
  if (!balances.every((b, i) => amounts.every((key) => b[key] === existing.balances[i][key]))) return {}
  if (
    (existing.source === 'deepseek' || existing.source === 'bigmodel') &&
    existing.direct &&
    !existing.synced
  )
    return { direct: true }
  if (
    existing.synced &&
    balances.every(
      (b, i) =>
        b.paidUntil === existing.balances[i].paidUntil && b.grantUntil === existing.balances[i].grantUntil,
    )
  )
    return { synced: true }
  return {}
}

// Accept only current balance labels, never amounts extracted from arbitrary
// billing text. Owner, project and confirmation belong to the separate form.
const labels: Record<Wallet['source'], [Amount, RegExp][]> = {
  deepseek: [
    ['paid', /^(?:充值余额|recharge balance|top[ -]up balance|paid balance)/i],
    ['grant', /^(?:赠金余额|赠送余额|grant(?:ed)? balance|bonus balance)/i],
  ],
  bigmodel: [
    ['total', /^(?:当前余额|current balance)/i],
    ['paid', /^(?:现金余额|cash balance)/i],
    ['grant', /^(?:赠金余额|grant balance|bonus balance)/i],
    ['frozen', /^(?:冻结金额|冻结余额|frozen amount|frozen balance)/i],
  ],
  gemini: [
    ['paid', /^(?:预付(?:费)?余额|prepay(?: balance)?|prepaid balance)/i],
    ['grant', /^(?:(?:符合条件的|可用) ?GCP ?赠金|eligible GCP credits)/i],
    ['detailGrant', /^(?:(?:GCP ?)?赠金明细|(?:GCP )?credit details)/i],
  ],
}

function amount(source: Wallet['source'], value: string) {
  const match =
    /^ *:? *(?:\((CNY|USD|RMB|人民币|美元)\) *:? *)?(?:(CNY|RMB|人民币|¥|USD|US\$|\$|美元) *:? *)?([\d,.]+) *(CNY|RMB|人民币|元|USD|美元)?$/i.exec(
      value,
    )
  if (!match || !/^(?:0|[1-9]\d{0,8}|[1-9]\d{0,2}(?:,\d{3}){1,2})(?:\.\d{1,6})?$/.test(match[3])) return null
  const units = new Set<Balance['currency']>(
    [match[1], match[2], match[4]]
      .filter(Boolean)
      .map((s) => (/^(?:USD|US\$|\$|美元)$/i.test(s) ? 'USD' : 'CNY')),
  )
  const fixed = source === 'bigmodel' ? 'CNY' : source === 'gemini' ? 'USD' : undefined
  const currency = units.values().next().value || fixed
  if (!currency || units.size > 1 || (fixed && currency !== fixed)) return null
  return { currency, number: Number(match[3].replaceAll(',', '')) }
}

function validUntil(value: string) {
  const d = new Date(value)
  if (!Number.isFinite(d.getTime()) || d.toISOString().slice(0, 10) !== value) return false
  const today = new Date()
  return d.getTime() >= Date.UTC(today.getFullYear(), today.getMonth(), today.getDate())
}

// Normalize only complete, recognizable rows from the three billing pages.
// Never search a larger bill for numbers or discard an unrecognized line.
function browserRows(source: Wallet['source'], input: string) {
  const text = input.normalize('NFKC').replace(/\r\n?/g, '\n').trim()
  if (source === 'deepseek') {
    return text.replace(
      /^充值余额[ :\t\n]*(?:余额预警未开启[ \t\n]+去设置[ \t\n]+)?(\$[\d,.]+\s*USD)\s*\+\s*(¥[\d,.]+\s*CNY)[ \t]*$/im,
      '充值余额 $1\n充值余额 $2',
    )
  }
  if (source === 'bigmodel') {
    return text.replace(
      /^当前余额[ :\t\n]*(?:余额预警未开启\s+设置\s+)?([\d,.]+)\s*元\s*现金余额\s*([\d,.]+)\s*元\s*赠金余额\s*([\d,.]+)\s*元\s*冻结金额\s*([\d,.]+)\s*元$/,
      '当前余额 $1 元\n现金余额 $2 元\n赠金余额 $3 元\n冻结金额 $4 元',
    )
  }
  return text
    .replace(/^Credit balance\s+(\$[\d,.]+)\s+Prepay[ \t]*$/gim, 'Prepay balance $1')
    .replace(/^(\$[\d,.]+)\s+eligible GCP credits[ \t]*$/gim, 'Eligible GCP credits $1')
}

export function parseBalances(source: Wallet['source'], text: string): Balance[] | null {
  if (!Object.hasOwn(labels, source) || typeof text !== 'string' || text.length > 2048) return null
  const buckets = new Map<Balance['currency'], Balance>()
  let noGrants = false
  for (const raw of browserRows(source, text).split('\n')) {
    const line = raw.trim().replace(/[ \t]+/g, ' ')
    if (!line) continue
    if (source === 'deepseek' && /^(?:暂?无有效赠金|no (?:valid|active) grants?)$/i.test(line)) {
      noGrants = true
      continue
    }
    const entry = labels[source].find(([, pattern]) => pattern.test(line))
    if (!entry) return null
    const [field, pattern] = entry
    const body = line.replace(pattern, '')
    const expiry =
      /[,; ]+ *(?:有效期?至|到期(?:日期|日)?|expires(?: on)?|valid until) *:? *(20\d{2}-\d{2}-\d{2})$/i.exec(
        body,
      )
    const parsed = amount(source, expiry ? body.slice(0, expiry.index) : body)
    if (!parsed) return null
    const { currency, number } = parsed
    const row: Balance = buckets.get(currency) || { currency }
    if (row[field] != null && row[field] !== number) return null
    row[field] = number
    if (expiry) {
      if ((field !== 'grant' && !(source === 'gemini' && field === 'paid')) || !validUntil(expiry[1]))
        return null
      const key = field === 'paid' ? 'paidUntil' : 'grantUntil'
      if (row[key] && row[key] !== expiry[1]) return null
      row[key] = expiry[1]
    }
    buckets.set(currency, row)
  }
  if (!buckets.size) return null
  for (const row of buckets.values()) {
    if ((source === 'bigmodel' ? row.total : row.paid) == null) return null
    if (row.detailGrant != null && row.grant == null) return null
    if (noGrants) {
      if (row.grant != null) return null
      row.noGrants = true
    }
  }
  return [...buckets.values()].sort((a, b) => a.currency.localeCompare(b.currency))
}
