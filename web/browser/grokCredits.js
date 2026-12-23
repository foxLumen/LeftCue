// Serialized only into the Grok billing step. Called once after the meter
// stabilizes, between two matching profile reads. Never return raw credits.
export async function currentWeek(bill) {
  const page = 'https://grok.com/dashboard/billing'
  const endpoint = 'https://grok.com/rest/grok/credits'
  if (location.href !== page || bill?.tier !== 'premium' || !Number.isFinite(bill.used)) return null

  // The current period uses UTC RFC 3339 timestamps, not local dates.
  function utc(value) {
    if (typeof value !== 'string' || !/^20\d\d-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,3})?Z$/.test(value))
      return NaN
    const ms = Date.parse(value)
    if (!Number.isSafeInteger(ms) || new Date(ms).toISOString().slice(0, 19) !== value.slice(0, 19))
      return NaN
    return ms
  }

  try {
    const response = await fetch(endpoint, {
      method: 'GET',
      mode: 'same-origin',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal: AbortSignal.timeout(3500),
    })
    const max = 256 * 1024
    if (
      response.status !== 200 ||
      response.redirected ||
      response.url !== endpoint ||
      !/^application\/json(?:\s*;|$)/i.test(response.headers.get('content-type') || '') ||
      Number(response.headers.get('content-length')) > max ||
      !response.body
    )
      return null
    // Cap decoded bytes as well, including compressed or chunked replies.
    const reader = response.body.getReader()
    const decoder = new TextDecoder('utf-8', { fatal: true })
    let size = 0,
      raw = ''
    try {
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        size += value.byteLength
        if (size > max) return null
        raw += decoder.decode(value, { stream: true })
      }
    } finally {
      reader.cancel().catch(() => {})
    }
    if (location.href !== page) return null
    const config = JSON.parse(raw + decoder.decode())?.config
    const period = config?.currentPeriod
    const percent = config?.creditUsagePercent
    if (
      period?.type !== 'USAGE_PERIOD_TYPE_WEEKLY' ||
      !Number.isFinite(percent) ||
      percent < 0 ||
      percent > 100 ||
      Math.floor(percent) !== Math.floor(bill.used)
    )
      return null
    const start = utc(period.start)
    const end = utc(period.end)
    const now = Date.now()
    // Allow a daylight-saving shift in a calendar week.
    if (!(start <= now && now < end) || Math.abs(end - start - 7 * 86400000) > 3600000) return null
    if (bill.resetDayUTC && new Date(end).toISOString().slice(0, 10) !== bill.resetDayUTC) return null
    if (bill.resetAt) {
      const unit = bill.resetPrecision === 'minute' ? 60 : 1
      if (Math.floor(bill.resetAt / unit) !== Math.floor(end / (1000 * unit))) return null
    }
    const result = { ...bill, resetAt: Math.floor(end / 1000) }
    // Bare seconds must not erase a known fraction. An explicit .000
    // is different: the service did supply a fractional component.
    if (period.end.includes('.')) result.resetAtMs = end
    delete result.resetDayUTC
    delete result.resetPrecision
    return result
  } catch {
    return null
  }
}
