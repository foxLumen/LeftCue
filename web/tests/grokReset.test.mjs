import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as model from '../src/model.ts'

const second = (iso) => Date.parse(iso) / 1000
const reset = second('2030-12-31T16:45:00Z')
const minute = { name: '每周共享', left: 43, reset, resetPrecision: 'minute' }
const exact = { name: '每周共享', left: 43, reset: reset + 27 }
const day = { name: '每周共享', left: 43, reset: 0, resetDayUTC: '2030-12-31' }

const grok = {
  id: 'cursor-' + 'c'.repeat(32),
  source: 'cursor',
  provider: 'Cursor',
  billingBrand: 'Grok',
  tier: 'premium',
  email: 'demo@example.invalid',
  at: reset - 300,
}
const direct = {
  ...grok,
  limitsAt: grok.at,
  limitsSource: 'cursor-api',
  limits: [{ ...exact, left: 28.467, resetAtMs: exact.reset * 1000 + 412 }],
}

test('Cursor direct snapshots keep the weekly fraction and original instant distinct from older sources', () => {
  const [card] = model.merged({ accounts: [] }, [direct], reset)
  assert.equal(card.brand, 'Grok')
  assert.equal(model.grokUsageSource(card.quota), 'Cursor 直连')
  assert.equal(model.grokUsageSource({ ...grok, limitsSource: 'cursor-cli' }), 'Cursor CLI 旧快照')
  assert.equal(model.grokUsageSource(grok), '官网')
  const [limit] = card.limits
  assert.equal(limit.left, 28.467)
  assert.equal(model.remainingPercent(limit.left), '28.47%')
  assert.equal(model.remainingPercent(0), '0%')
  assert.equal(model.remainingPercent(0.001), '<0.01%')
  assert.equal(model.remainingPercent(99.999), '>99.99%')
  assert.equal(model.remainingPercent(100), '100%')
  assert.equal(model.resetStamp(limit).datetime, '2030-12-31T16:45:27.412Z')
  assert.equal(model.grokResetTarget(direct, [direct], reset), undefined)
  assert.equal(model.resetCountdown(limit, exact.reset + 0.411), '剩余 00:00:01')
  assert.equal(model.resetCountdown(limit, exact.reset + 0.412), '')
})

test('Cursor authorization is scoped to a unique confirmed active Grok Premium identity', () => {
  const target = (q, now = reset) => model.cursorAuthorizationTarget(q, [q], now)
  assert.equal(target(grok), grok.id)
  assert.equal(target({ ...grok, limitsSource: 'cursor-cli', limits: [day] }), grok.id)
  assert.equal(target({ ...grok, limits: [minute], limitsAt: grok.at }), grok.id)
  for (const patch of [
    { inactive: true },
    { source: 'agy' },
    { unidentified: true },
    { id: 'cursor-current' },
    { billingBrand: undefined },
    { tier: 'team' },
    { previous: ['tier'] },
    { email: '' },
    { subscriptionStatus: 'expired' },
    { subscription: { renewal: 'end', date: '2028-01-01' } },
  ])
    assert.equal(target({ ...grok, ...patch }), undefined)
  const duplicate = { ...grok, id: 'cursor-' + 'b'.repeat(32), email: grok.email.toUpperCase() }
  assert.equal(model.cursorAuthorizationTarget(grok, [grok, duplicate], reset), undefined)
  assert.equal(target(direct, exact.reset + 0.411), undefined)
  assert.equal(target(direct, exact.reset + 0.412), grok.id)
  for (const patch of [
    { stale: true },
    { failed: true },
    { limitsAt: grok.at - 1 },
    { limitsAt: reset + 1 },
    { limits: [] },
    { limits: [minute] },
    { limits: [day] },
  ])
    assert.equal(target({ ...direct, ...patch }), grok.id)
})

function zone(t, name) {
  const saved = process.env.TZ
  process.env.TZ = name
  t.after(() => {
    if (saved == null) delete process.env.TZ
    else process.env.TZ = saved
  })
}

test('Grok local minute can cross New Year without creating seconds or an editable UTC time', (t) => {
  zone(t, 'Asia/Singapore')
  assert.deepEqual(model.resetUTC(minute), { day: '2030-12-31', clock: '16:45' })
  assert.deepEqual(model.resetStamp(minute), {
    label: '2031-01-01 00:45 UTC+8',
    datetime: '2030-12-31T16:45Z',
  })
  assert.deepEqual(model.resetStamp(exact), {
    label: '2031-01-01 00:45:27 UTC+8',
    datetime: '2030-12-31T16:45:27Z',
  })
  const q = {
    id: 'cursor-' + '1'.repeat(32),
    provider: 'Cursor',
    source: 'cursor',
    billingBrand: 'Grok',
    tier: 'premium',
    email: 'demo@example.invalid',
    limitsAt: reset - 80,
    limits: [minute],
  }
  assert.equal(model.grokResetTarget(q, [q], reset - 60), undefined)
})

test('local reset uses the offset on the reset date, including half hours and DST', (t) => {
  zone(t, 'America/Los_Angeles')
  assert.equal(model.resetStamp(minute).label, '2030-12-31 08:45 UTC-8')
  const summer = { ...minute, reset: second('2030-06-30T16:45:00Z') }
  assert.equal(model.resetStamp(summer).label, '2030-06-30 09:45 UTC-7')
  process.env.TZ = 'Asia/Kathmandu'
  assert.equal(model.resetStamp(minute).label, '2030-12-31 22:30 UTC+5:45')
  process.env.TZ = 'UTC'
  assert.equal(model.resetStamp(minute).label, '2030-12-31 16:45 UTC')
})

test('minute-only countdown stays approximate through its final minute and stops at the boundary', () => {
  assert.equal(model.resetCountdown(minute, reset - 90120), '约剩 1 天 1 小时 2 分钟')
  assert.equal(model.resetCountdown(minute, reset - 3661), '约剩 1 小时 2 分钟')
  assert.equal(model.resetCountdown(minute, reset - 3600), '约剩 1 小时')
  assert.equal(model.resetCountdown(minute, reset - 60), '约剩 1 分钟')
  for (const left of [59, 1]) {
    assert.equal(model.resetCountdown(minute, reset - left), '不足 1 分钟')
    assert.equal(model.limitExpired(minute, reset - left), false)
  }
  for (const now of [reset, reset + 1]) {
    assert.equal(model.resetCountdown(minute, now), '')
    assert.equal(model.limitExpired(minute, now), true)
  }
  assert.equal(minute.left, 43)
})

test('second precision ticks each second and only the date without a clock stays in UTC', (t) => {
  zone(t, 'Asia/Singapore')
  assert.equal(model.resetCountdown(exact, reset), '剩余 00:00:27')
  assert.equal(model.resetCountdown(exact, reset + 1), '剩余 00:00:26')
  assert.equal(model.resetCountdown(exact, reset - 90120), '剩余 1 天 01:02:27')
  assert.equal(model.resetCountdown(exact, exact.reset), '')
  assert.deepEqual(model.resetStamp(day), { label: '2030-12-31 UTC', datetime: '2030-12-31' })
  assert.equal(model.resetCountdown(day, reset - 50), '')
  assert.equal(model.limitExpired(day, reset), false)
  const manual = { ...day, reset: exact.reset, resetManual: true }
  assert.equal(model.resetStamp(manual).label, '2031-01-01 00:45:27 UTC+8')
  assert.equal(model.resetCountdown(manual, reset), '剩余 00:00:27')
})

test('manually entered minute and explicit zero seconds round-trip separately on the same instant', (t) => {
  zone(t, 'Asia/Shanghai')
  const minuteOnly = { ...day, reset, resetManual: true, resetPrecision: 'minute' }
  const seconds = { ...day, reset, resetManual: true }
  assert.equal(model.resetStamp(minuteOnly).label, '2031-01-01 00:45 UTC+8')
  assert.equal(model.resetStamp(seconds).label, '2031-01-01 00:45:00 UTC+8')
  assert.equal(model.resetUTC(minuteOnly).clock, '16:45')
  assert.equal(model.resetUTC(seconds).clock, '16:45:00')
  assert.equal(model.resetCountdown(minuteOnly, reset - 40), '不足 1 分钟')
  assert.equal(model.resetCountdown(seconds, reset - 40), '剩余 00:00:40')
})

test('weekly reset displays local whole seconds but keeps the exact millisecond for the UTC form', (t) => {
  zone(t, 'Asia/Shanghai')
  const precise = { ...exact, resetAtMs: exact.reset * 1000 + 27 }
  assert.deepEqual(model.resetStamp(precise), {
    label: '2031-01-01 00:45:27 UTC+8',
    datetime: '2030-12-31T16:45:27.027Z',
  })
  const manual = { ...precise, resetManual: true }
  assert.deepEqual(model.resetUTC(manual), { day: '2030-12-31', clock: '16:45:27.027' })
  assert.equal(model.resetStamp(manual).label, '2031-01-01 00:45:27 UTC+8')
  assert.equal(model.resetUTC({ ...exact, resetAtMs: exact.reset * 1000 }).clock, '16:45:27.000')
})

test('remaining seconds round up until the exact end of the weekly window, including its last millisecond', () => {
  const end = exact.reset * 1000 + 643
  const precise = { ...exact, resetAtMs: end }
  for (const [delta, expected] of [
    [1001, '剩余 00:00:02'],
    [1000, '剩余 00:00:01'],
    [643, '剩余 00:00:01'],
    [1, '剩余 00:00:01'],
    [0, ''],
    [-1, ''],
  ]) {
    const now = (end - delta) / 1000
    assert.equal(model.limitExpired(precise, now), delta <= 0)
    assert.equal(model.resetCountdown(precise, now), expected)
  }
  assert.equal(model.resetCountdown(exact, exact.reset - 0.1), '剩余 00:00:01')
  assert.equal(model.resetCountdown(minute, reset - 59.999), '不足 1 分钟')
  assert.equal(model.resetCountdown(minute, reset - 20.1), '不足 1 分钟')
  assert.equal(model.resetCountdown(day, reset - 20.1), '')
})

test('invalid or mismatched millisecond fields cannot override a valid older reading', () => {
  for (const resetAtMs of [0, -1, Infinity, exact.reset * 1000 + 0.5, (exact.reset + 1) * 1000]) {
    const invalid = { ...exact, resetAtMs }
    assert.equal(model.limitExpired(invalid, exact.reset), true)
    assert.equal(model.resetUTC(invalid).clock, '16:45:27')
  }
  assert.equal(model.resetUTC({ ...minute, resetAtMs: reset * 1000 + 5 }).clock, '16:45')
  assert.equal(model.resetCountdown({ ...day, resetAtMs: reset * 1000 }, reset - 10), '')
})
