type PlaySubscription = { tier: string; renewal: 'auto' | 'end'; date: string }

const months = [
  'january',
  'february',
  'march',
  'april',
  'may',
  'june',
  'july',
  'august',
  'september',
  'october',
  'november',
  'december',
]

// Parse calendar components directly. Date.parse would both guess the locale
// and silently roll some impossible dates forward into the following month.
function calendarDate(value: string): string | null {
  const chinese = /^(20\d{2}) *年 *(\d{1,2}) *月 *(\d{1,2}) *日$/.exec(value)
  const iso = /^(20\d{2})([-/.])(\d{1,2})\2(\d{1,2})$/.exec(value)
  const english = /^(?:([a-z]+)\.? (\d{1,2})|(\d{1,2}) ([a-z]+)\.?),? (20\d{2})$/i.exec(value)
  const numeric = /^(\d{1,2})\/(\d{1,2})\/(20\d{2})$/.exec(value)
  let year: number, month: number, day: number
  if (chinese) {
    year = Number(chinese[1])
    month = Number(chinese[2])
    day = Number(chinese[3])
  } else if (iso) {
    year = Number(iso[1])
    month = Number(iso[3])
    day = Number(iso[4])
  } else if (english) {
    const name = (english[1] || english[4]).toLowerCase().replace(/^sept$/, 'sep')
    month = months.findIndex((m) => name === m || name === m.slice(0, 3)) + 1
    year = Number(english[5])
    day = Number(english[2] || english[3])
  } else if (numeric) {
    const a = Number(numeric[1]),
      b = Number(numeric[2])
    if (a <= 12 && b <= 12 && a !== b) return null
    year = Number(numeric[3])
    month = Math.min(a, b)
    day = Math.max(a, b)
  } else return null

  if (month < 1 || month > 12 || day < 1 || day > new Date(Date.UTC(year, month, 0)).getUTCDate()) return null
  return [year, month, day].map((n) => String(n).padStart(2, '0')).join('-')
}

// Accept an optional price only next to the payment date. Do not skip
// arbitrary text before "on": it might contain another date or product.
function paymentDate(value: string): string | null {
  const amount =
    /^(?:(?:[A-Z]{1,3} *)?\p{Sc}|[A-Z]{3}) *(?:\d{1,7}|\d{1,3}(?:,\d{3}){1,2})(?:[.,]\d{1,2})?(?: *\/ *(?:month|year|月|年))?$/u
  const prefix =
    /^(.{1,48}) on (.+)$/i.exec(value) || /^(.{1,48}) *(?:, *(?:日期 *: *)?|于) *(20\d{2}.+)$/.exec(value)
  if (prefix && amount.test(prefix[1])) return calendarDate(prefix[2])
  const suffix = /^(.+?日)(?: *, *| *支付 *)(.{1,48})$/.exec(value)
  if (suffix && amount.test(suffix[2])) return calendarDate(suffix[1])
  return calendarDate(value.replace(/^(?:on |于 *)/i, ''))
}

function cardText(text: string): string {
  if (typeof text !== 'string' || text.length > 1024) return ''
  return text
    .normalize('NFKC')
    .replace(/[|•·]|\s+\/\s+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

export function parsePlaySubscription(text: string, expectedTier: string): PlaySubscription | null {
  if (typeof expectedTier !== 'string') return null
  const card = cardText(text).replace(/ (?:manage(?: subscription)?|管理(?:订阅|訂閱)?)$/i, '')
  const label =
    /\b(next payment(?: date)?)\b|(下(?:一)?次(?:付款|支付|扣款|付费|付費)(?:日期|时间|時間)?)|\b(?:expires|ends)\b|到期(?:日期|日|时间|時間)?|有效期?至|将于|將於/i.exec(
      card,
    )
  if (!label) return null
  const renewal = label[1] || label[2] ? 'auto' : 'end'
  const header = card.slice(0, label.index).trim()
  const product = /\bGoogle AI (ultra|pro|plus)\b(?: *\( *\d{1,4}(?:\.\d+)? *(?:GB|TB) *\))?/i.exec(header)
  const tier = product?.[1].toLowerCase()
  if (!product || !tier || tier !== expectedTier.trim().toLowerCase()) return null
  const status = header
    .replace(product[0], ' ')
    .replace(/\bGoogle One\b/i, ' ')
    .trim()
  const active = /^(?:active|有效|生效中)$/i.test(status)
  if (!active && (renewal === 'auto' || !/^(?:cancell?ed|已取消(?:订阅|訂閱)?)?$/i.test(status))) return null

  let value = card.slice(label.index + label[0].length).replace(/^ *:? */, '')
  if (/^(?:将于|將於)$/.test(label[0])) {
    if (!value.endsWith('到期')) return null
    value = value.slice(0, -2).trim()
  }
  const date = renewal === 'auto' ? paymentDate(value) : calendarDate(value.replace(/^(?:on |于 *)/i, ''))
  return date ? { tier, renewal, date } : null
}

export function parseChatGPTSubscription(text: string, expectedTier: string): PlaySubscription | null {
  if (typeof expectedTier !== 'string') return null
  const card = /^ChatGPT (pro 100|pro|plus|go) (.+)$/i.exec(cardText(text))
  if (!card) return null
  const tier = expectedTier.trim()
  const product = card[1].toLowerCase()
  // Keep the original CLI enum. Pro 100 may be reported as either prolite
  // or pro, but a generic Pro heading does not establish Pro 100.
  if (product === 'pro 100' ? !/^(?:prolite|pro)$/i.test(tier) : tier.toLowerCase() !== product) return null

  const line = card[2].replace(/[。.！!]$/, '')
  const english =
    /^(?:(?:your )?(?:plan|subscription) )?(auto[- ]renews|automatically renews|renews automatically|will automatically renew|(?:will )?(?:end|expire)s?) on (.+)$/i.exec(
      line,
    )
  if (english) {
    const date = calendarDate(english[2])
    const renewal = /auto/i.test(english[1]) ? 'auto' : 'end'
    return date ? { tier, renewal, date } : null
  }
  const chinese = line.replace(/^(?:[您你]的)?(?:套餐|计划|計劃|方案|订阅|訂閱) */, '')
  const after =
    /^(?:将于|將於|于|於|将在|將在|会在|會在) *(.+?) *(自动续[费订]|自動續[費訂]|到期|结束|結束)$/.exec(
      chinese,
    )
  const before =
    /^(?:下次)?(自动续[费订]|自動續[費訂]|到期|结束|結束)(?:日期|时间|時間)? *(?::|于|於) *(.+)$/.exec(
      chinese,
    )
  const action = after?.[2] || before?.[1]
  if (!action) return null
  const date = calendarDate(after?.[1] || before?.[2] || '')
  return date ? { tier, renewal: action.startsWith('自') ? 'auto' : 'end', date } : null
}

export function parseGrokSubscription(text: string, expectedTier: string): PlaySubscription | null {
  if (typeof expectedTier !== 'string' || !/^premium$/i.test(expectedTier.trim())) return null
  const card = /^(?:current plan\b|当前套餐|当前计划|当前方案|當前方案|目前方案) *:? *premium\b *(.+)$/i.exec(
    cardText(text),
  )
  if (!card) return null

  // Process only the current plan line. A payment method's "Expires MM/YY"
  // or date elsewhere on the page must never become the subscription date.
  const line = card[1].replace(/[。.]$/, '')
  const cancellation = /^(?:cancell?ed\b|已取消(?:订阅|訂閱)?) *(?:[,:-] *)?/i
  const detail = line.replace(cancellation, '')
  const canceled = detail !== line
  const status = detail.replace(
    /^(?:(?:your )?(?:plan|subscription) |(?:套餐|计划|計劃|方案|订阅|訂閱) *)/i,
    '',
  )
  const namedPlan = status !== detail
  const english = /^(renews|ends|expires)(?: on)?(?: *: *| )(.+)$/i.exec(status)
  const before =
    /^(?:下次)?((?:自动|自動)?(?:续费|续订|續費|續訂)|到期|结束|結束)(?:日期|时间|時間)? *(?:于|於|:)? *(.+)$/.exec(
      status,
    )
  const after =
    /^(?:将于|將於|于|於|将在|將在) *(.+?) *((?:自动|自動)?(?:续费|续订|續費|續訂)|到期|结束|結束)$/.exec(
      status,
    )
  const action = english?.[1] || before?.[1] || after?.[2]
  if (!action) return null
  const renews = /renews|续|續/i.test(action)
  if (renews ? canceled : !canceled && !namedPlan) return null
  const date = calendarDate(english?.[2] || before?.[2] || after?.[1] || '')
  return date ? { tier: expectedTier.trim(), renewal: renews ? 'auto' : 'end', date } : null
}
