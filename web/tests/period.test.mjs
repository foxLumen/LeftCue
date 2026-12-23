import test from 'node:test'
import assert from 'node:assert/strict'
import { missingHistory, inPeriod, periodBins, shortcuts, shortcutPeriod } from '../src/period.ts'
import { accumulate, detailRows, grouped, totals } from '../src/statistics.ts'

const today = Date.UTC(2027, 0, 1) / 86400000
const history = today - 150
const rows = Array.from({ length: 48 }, (_, i) => ({
  day: today - 1 + Math.floor(i / 24),
  hour: i % 24,
  dir: 'demo',
  model: 'test',
  agent: 'A',
  provider: 'API',
  calls: 1,
  input: i + 1,
  cached: i,
  output: 1,
  total: i + 2,
  unsplit: 0,
}))

test('calendar presets are inclusive even before the first stored event', () => {
  assert.deepEqual(Object.values(shortcuts), ['最近 24 小时', '今天', '最近 7 天', '最近 30 天', '全部日期'])
  for (const [key, count] of [
    ['today', 1],
    ['recent', 7],
    ['last30', 30],
    ['all', 151],
  ]) {
    const period = shortcutPeriod(key, today, history, 8)
    assert.equal(period.first, today - count + 1)
    assert.equal(period.last, today)
    assert.equal(inPeriod({ day: period.first - 1, hour: 23 }, period), false)
    assert.equal(inPeriod({ day: period.first, hour: 0 }, period), true)
    assert.equal(inPeriod({ day: today, hour: 23 }, period), true)
    assert.equal(inPeriod({ day: today + 1, hour: 0 }, period), false)
  }
  assert.equal(shortcutPeriod('last30', today, today - 5, 2).first, today - 29)
  const known = [
    { first: today - 6, last: today },
    { first: today - 40, last: today - 35 },
  ]
  assert.equal(missingHistory(shortcutPeriod('recent', today, today - 5, 2), known), undefined)
  assert.equal(missingHistory({ first: today - 39, last: today - 36 }, known), undefined)
  assert.deepEqual(missingHistory(shortcutPeriod('all', today, today - 40, 2), known), {
    first: 0,
    last: today,
  })
  assert.deepEqual(missingHistory({ first: today - 35, last: today }, known), {
    first: today - 35,
    last: today,
  })
})

test('the current hour and preceding 23 hours always yield 24 ordered bins across midnight and New Year', () => {
  for (let hour = 0; hour < 24; hour++) {
    const period = shortcutPeriod('hours', today, history, hour)
    const selected = rows.filter((row) => inPeriod(row, period))
    assert.deepEqual(selected, rows.slice(hour + 1, hour + 25))
    const days = rows.filter((r) => r.day >= period.first).map(({ day, hour }) => ({ day, hour }))
    accumulate(days, selected, period.first, period.last, 'total')
    const bins = periodBins(days, period)
    assert.equal(bins.length, 24)
    assert.deepEqual(
      bins.map((r) => r.value),
      selected.map((r) => r.total),
    )
    assert.equal(bins.at(-1).hour, hour)
    assert.equal(bins.at(-1).day, today)
  }
})

test('summary, breakdowns, hourly details, subtotals and coarse trends share the same clipped input', () => {
  const period = shortcutPeriod('hours', today, history, 8)
  const selected = rows.filter((row) => inPeriod(row, period))
  const expected = totals(rows.slice(9, 33))
  assert.deepEqual(totals(selected), expected)
  assert.deepEqual(totals(grouped(selected, 'dir', 'model', 'total')), expected)
  for (const subtotal of [false, true]) {
    const details = detailRows(selected, subtotal)
    assert.equal(details.length, subtotal ? 1 : 24)
    assert.deepEqual(totals(details), expected)
  }
  const daily = [today - 1, today].map((day) => ({ day, end: day }))
  accumulate(daily, selected, period.first, period.last, 'calls')
  assert.deepEqual(
    periodBins(daily, period).map((r) => r.value),
    [15, 9],
  )
  assert.deepEqual(totals(daily), expected)
})

test('empty hourly slots are retained and manually picking the same dates restores full days', () => {
  const period = shortcutPeriod('hours', today, history, 8)
  const full = { first: period.first, last: period.last }
  const hours = rows.map(({ day, hour }) => ({ day, hour }))
  accumulate(hours, [], period.first, period.last, 'total')
  assert.deepEqual(
    periodBins(hours, period).map((b) => b.value),
    Array(24).fill(0),
  )
  assert.equal(periodBins(hours, full).length, 48)
  assert.deepEqual(
    rows.filter((row) => inPeriod(row, full)),
    rows,
  )
  assert.deepEqual(
    rows.filter((row) => inPeriod(row, { first: today, last: today })),
    rows.slice(24),
  )
})
