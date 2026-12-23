import test from 'node:test'
import assert from 'node:assert/strict'
import { blank, subscriptionDate } from '../src/model.ts'

const noon = (day) => Date.parse(day + 'T12:00:00') / 1000
const base = { ...blank('a'), untilDay: '2024-01-31', renewal: 'auto', cycle: 'monthly' }
test('project from the original day, including month ends, leap years and missed visits', () => {
  for (const [today, expected] of [
    ['2024-02-01', '2024-02-29'],
    ['2024-03-01', '2024-03-31'],
    ['2025-02-28', '2025-02-28'],
    ['2025-12-31', '2025-12-31'],
  ]) {
    const view = subscriptionDate(base, noon(today))
    assert.equal(view.estimated, expected)
    assert.match(view.label, /预计/)
  }
  const annual = { ...base, cycle: 'yearly', untilDay: '2024-02-29' }
  assert.equal(subscriptionDate(annual, noon('2025-01-20')).estimated, '2025-02-28')
  assert.equal(subscriptionDate(annual, noon('2028-01-20')).estimated, '2028-02-29')
  assert.equal(subscriptionDate(base, noon('2025-02-27')).soon, true)
  assert.equal(subscriptionDate(base, noon('2025-02-27')).remaining, '剩余 1 天')
})
test('a confirmed date wins, missing cycles, cancellation and API wallets are never projected', () => {
  const now = noon('2025-01-06')
  for (const change of [
    { cycle: undefined },
    { renewal: 'end' },
    { type: 'api' },
    { untilDay: '' },
    { untilDay: '2025-01-06' },
    { quota: { source: 'cursor', subscriptionStatus: 'canceled' } },
  ]) {
    assert.equal(subscriptionDate({ ...base, ...change }, now).estimated, undefined)
  }
  const quota = {
    source: 'codex',
    provider: 'ChatGPT',
    id: 'codex-' + 'a'.repeat(32),
    tier: 'plus',
    email: 'demo@example.invalid',
    subscription: { source: 'chatgpt', tier: 'plus', date: '2025-02-14', renewal: 'auto', synced: true },
  }
  assert.equal(subscriptionDate({ ...base, quota }, now).estimated, undefined)
  for (const synced of [true, false]) {
    quota.subscription.synced = synced
    quota.subscription.manual = !synced
    assert.equal(subscriptionDate({ ...base, quota }, noon('2025-02-15')).estimated, undefined)
  }
  quota.subscription.cycle = 'monthly'
  assert.equal(subscriptionDate({ ...base, quota }, noon('2025-02-15')).estimated, '2025-03-14')
  quota.subscription.renewal = 'end'
  assert.equal(subscriptionDate({ ...base, quota }, noon('2025-02-15')).estimated, undefined)
  delete quota.subscription
  assert.equal(subscriptionDate({ ...base, quota }, noon('2025-02-15')).estimated, '2025-02-28')
})
