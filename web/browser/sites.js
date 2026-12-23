export const pages = {
  grok: 'https://grok.com/dashboard/billing',
  grokProfile: 'https://grok.com/dashboard/my-settings',
  grokUsage: 'https://grok.com/?_s=usage',
  play: 'https://play.google.com/store/account/subscriptions',
  chatgpt: 'https://chatgpt.com/settings/billing',
  chatgptProfile: 'https://chatgpt.com/settings/account',
  gemini: 'https://aistudio.google.com/billing',
  bigmodelProfile: 'https://bigmodel.cn/usercenter/settings/account',
  bigmodel: 'https://bigmodel.cn/finance-center/finance/overview',
  deepseek: 'https://platform.deepseek.com/usage',
  deepseekProfile: 'https://platform.deepseek.com/usage',
}
export const sources = {
  grok: 'Grok',
  play: 'Google Play',
  chatgpt: 'ChatGPT',
  deepseek: 'DeepSeek',
  gemini: 'Gemini API',
  bigmodel: '智谱',
}

// This function runs in the isolated web view. Accept only the fields
// produced by the reader for the chosen site, even across page transitions.
export function combine(source, before, item, after, weekly) {
  const fields = (obj, names) =>
    !!obj &&
    typeof obj === 'object' &&
    !Array.isArray(obj) &&
    Object.keys(obj).every((key) => names.includes(key))
  const address = (s) =>
    typeof s === 'string' && s.length <= 254 && /^[a-z0-9_+%'.-]+@[a-z0-9.-]+\.[a-z]{2,63}$/i.test(s)
  const key = (s) => typeof s === 'string' && /^[a-f0-9]{64}$/.test(s)
  const personal = source === 'play' || source === 'gemini'
  if (personal) {
    if (before != null || after != null || !address(item?.email)) return null
  } else {
    const identity =
      source === 'grok'
        ? ['email']
        : source === 'chatgpt'
          ? ['email', 'tier']
          : ['email', 'ownerKey', 'unbound']
    if (
      !fields(before, identity) ||
      !fields(after, identity) ||
      !identity.every((k) => before[k] === after[k])
    )
      return null
  }
  const day = (s) =>
    typeof s === 'string' &&
    /^20\d\d-\d\d-\d\d$/.test(s) &&
    Number.isFinite(Date.parse(s)) &&
    new Date(s).toISOString().slice(0, 10) === s
  const profile = personal ? item : before
  const tiers = {
    grok: ['premium'],
    chatgpt: ['prolite', 'pro', 'plus', 'go'],
    play: ['plus', 'pro', 'ultra'],
  }
  if (Object.hasOwn(tiers, source)) {
    const names = ['tier', 'renewal', 'date', 'clock']
    if (source === 'play') names.push('email')
    if (source === 'grok') names.push('used', 'resetAt', 'resetDayUTC', 'resetPrecision', 'resetAtMs')
    if (
      !fields(item, names) ||
      !address(profile.email) ||
      !tiers[source].includes(item.tier) ||
      !['auto', 'end'].includes(item.renewal) ||
      !day(item.date) ||
      (item.clock !== undefined &&
        (typeof item.clock !== 'string' || !/^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d$/.test(item.clock)))
    )
      return null
    if (source === 'chatgpt' && before.tier !== (item.tier === 'prolite' ? 'pro' : item.tier)) return null
    if (item.used !== undefined && (!Number.isFinite(item.used) || item.used < 0 || item.used > 100))
      return null
    if (
      item.resetAt !== undefined &&
      (item.used === undefined ||
        item.resetDayUTC !== undefined ||
        !Number.isSafeInteger(item.resetAt) ||
        item.resetAt <= 0)
    )
      return null
    if (item.resetDayUTC !== undefined && (item.used === undefined || !day(item.resetDayUTC))) return null
    if (
      item.resetAtMs !== undefined &&
      (!Number.isSafeInteger(item.resetAtMs) ||
        item.resetPrecision !== undefined ||
        Math.floor(item.resetAtMs / 1000) !== item.resetAt)
    )
      return null
    if (item.resetPrecision !== undefined && (item.resetPrecision !== 'minute' || item.resetAt % 60 !== 0))
      return null
    const result = { source, ...item, email: profile.email }
    if (weekly === undefined) return result
    if (
      source !== 'grok' ||
      !fields(weekly, ['email', 'used', 'resetLocal']) ||
      !address(weekly.email) ||
      weekly.email.toLowerCase() !== profile.email.toLowerCase()
    )
      return null
    if (!item.resetDayUTC || Math.floor(item.used) !== weekly.used) return result

    // The label has a weekday and a local clock, but no year or offset.
    // Use the billing UTC day as the search interval. Round-trip local
    // components at both offsets to reject DST gaps and repeated hours.
    const parts = /^([0-6])-(\d\d)-(\d\d)T([01]\d|2[0-3]):([0-5]\d)(?::([0-5]\d))?$/.exec(weekly.resetLocal)
    if (!parts) return result
    const [, weekday, month, date, hour, minute, second] = parts
    const start = Date.parse(item.resetDayUTC)
    const offsets = new Set([
      new Date(start).getTimezoneOffset(),
      new Date(start + 86400000 - 1).getTimezoneOffset(),
    ])
    const matches = []
    for (const offset of offsets) {
      const minutes = (+hour * 60 + +minute + offset + 1440) % 1440
      const instant = new Date(start + minutes * 60000 + Number(second || 0) * 1000)
      if (
        instant.getDay() === +weekday &&
        instant.getMonth() + 1 === +month &&
        instant.getDate() === +date &&
        instant.getHours() === +hour &&
        instant.getMinutes() === +minute
      )
        matches.push(instant.getTime() / 1000)
    }
    if (matches.length === 1) {
      delete result.resetDayUTC
      result.resetAt = matches[0]
      if (second === undefined) result.resetPrecision = 'minute'
    }
    return result
  }

  if (
    !['deepseek', 'gemini', 'bigmodel'].includes(source) ||
    !fields(item, personal ? ['email', 'ownerKey', 'balances'] : ['balances'])
  )
    return null
  if (!key(profile.ownerKey) || (profile.unbound !== undefined && profile.unbound !== true)) return null
  if (source === 'deepseek') {
    const masked =
      typeof profile.email === 'string' &&
      /^([a-z0-9_.+%-]*)\*+([a-z0-9_.+%-]*)@([a-z0-9.-]+\.[a-z]{2,63})$/i.exec(profile.email)
    if (!masked || !(masked[1] || masked[2]) || profile.email.length > 254 || profile.unbound !== undefined)
      return null
  } else if (profile.unbound === true ? profile.email !== undefined : !address(profile.email)) {
    return null
  }
  const amounts =
    source === 'gemini'
      ? ['paid', 'grant']
      : source === 'bigmodel'
        ? ['total', 'paid', 'grant', 'frozen']
        : ['paid']
  const allowed = ['currency', ...amounts]
  if (source === 'gemini') allowed.push('paidUntil', 'grantUntil', 'detailGrant')
  const currencies = new Set()
  if (!Array.isArray(item.balances) || !item.balances.length || item.balances.length > 2) return null
  for (const b of item.balances) {
    if (
      !fields(b, allowed) ||
      (b.detailGrant !== undefined &&
        (!Number.isFinite(b.detailGrant) || b.detailGrant <= 0 || b.detailGrant >= 1e9 || !b.grantUntil)) ||
      (b.paidUntil !== undefined && (!day(b.paidUntil) || b.paid <= 0)) ||
      (b.grantUntil !== undefined && (!day(b.grantUntil) || b.grant <= 0)) ||
      currencies.has(b.currency) ||
      !['CNY', 'USD'].includes(b.currency) ||
      (source === 'gemini' && b.currency !== 'USD') ||
      (source === 'bigmodel' && b.currency !== 'CNY') ||
      !amounts.every((k) => Number.isFinite(b[k]) && b[k] >= 0 && b[k] < 1e9)
    )
      return null
    if (source === 'bigmodel' && amounts.every((k) => b[k] === 0)) return null
    currencies.add(b.currency)
  }
  const account = profile.unbound ? { unbound: true } : { email: profile.email }
  return { source, ...account, ownerKey: profile.ownerKey, balances: item.balances }
}
