import test from 'node:test'
import assert from 'node:assert/strict'
import * as stats from '../src/statistics.ts'

const { totals, reading, grouped, detailRows, accumulate, orderRows } = stats
const usage = (change = {}) => ({
  day: 10,
  hour: 1,
  agent: 'Pi',
  dir: 'repo',
  provider: 'A',
  model: 'X',
  calls: 1,
  total: 40,
  input: 30,
  output: 10,
  unsplit: 0,
  pricedCny: 1,
  costCny: 2,
  pricedUsd: 1,
  costUsd: 0.25,
  turnsKnown: 1,
  ...change,
})

const separate = usage({
  hour: 2,
  total: 0,
  input: 0,
  output: 0,
  calls: 0,
  pricedCny: 0,
  costCny: 0,
  pricedUsd: 0,
  costUsd: 0,
  questions: 1,
  sessionKeys: 'first',
})
const rows = [
  usage({ questions: 2, sessionKeys: 'first,second', turnsKnown: 2 }),
  separate,
  usage({ hour: 3, questions: 1, sessionKeys: 'first', model: 'Y' }),
  usage({ day: 11, questions: 1, sessionKeys: 'third', provider: 'B', dir: 'other' }),
]
const counts = (row) => [reading(row, 'sessions'), reading(row, 'questions'), row.calls, row.total]

test('distinct sessions survive re-grouping, filtering, hour drilldown and period subtotals', () => {
  const copy = structuredClone(rows)
  const pairs = grouped(rows, 'dir', 'model', 'total')
  for (const selected of [rows, pairs, detailRows(rows, false), detailRows(rows, true)]) {
    const all = totals(selected)
    assert.deepEqual(counts(all), [3, 5, 3, 120])
    assert.equal(all.costCny, 6)
    assert.equal(all.pricedCny, 3)
    assert.equal(all.turnsKnown, 5)
  }
  const filtered = rows.filter((row) => row.provider === 'A')
  assert.deepEqual(counts(totals(filtered)), [2, 4, 2, 80])
  assert.deepEqual(counts(pairs.find((r) => r.x === 'repo' && r.y === 'X')), [2, 3, 1, 40])
  assert.deepEqual(counts(detailRows(filtered, true)[0]), [2, 3, 1, 40])
  assert.deepEqual(counts(detailRows(filtered, false)[1]), [1, 1, 0, 0])
  assert.deepEqual(rows, copy)
})

test('time bins re-deduplicate sessions and forget previous selections on redraw', () => {
  const days = [10, 11, 12].map((day) => ({ day, end: day }))
  accumulate(days, rows, 10, 12, 'sessions')
  assert.deepEqual(
    days.map((b) => b.value),
    [2, 1, null],
  )
  accumulate(days, rows.slice(1), 10, 12, 'questions')
  assert.deepEqual(
    days.map((b) => b.value),
    [2, 1, null],
  )
  assert.deepEqual(counts(days[0]), [1, 2, 1, 40])
  accumulate(days, [usage()], 10, 12, 'sessions')
  assert.deepEqual(
    days.map((b) => b.value),
    [0, null, null],
  )
  const hours = Array.from({ length: 24 }, (_, hour) => ({ day: 10, hour }))
  accumulate(hours, rows, 10, 10, 'sessions')
  assert.deepEqual(
    hours.slice(1, 4).map((b) => b.value),
    [2, 1, 1],
  )
  assert.deepEqual(counts(totals(hours)), [2, 4, 2, 80])
})

test('unavailable turn data remains distinct from measured zero and sorts last in both directions', () => {
  const none = totals([usage()])
  const unknown = totals([usage({ turnsKnown: 0, turnsUnknown: 1 })])
  const legacy = totals([usage({ turnsKnown: undefined })])
  const full = totals(rows)
  for (const metric of ['sessions', 'questions']) {
    assert.equal(reading(none, metric), 0)
    assert.equal(reading(unknown, metric), null)
    assert.equal(reading(legacy, metric), null)
    assert.equal(reading(totals([]), metric), null)
    assert.deepEqual(orderRows([unknown, none, full], metric, 'asc'), [none, full, unknown])
    assert.deepEqual(orderRows([none, unknown, full], metric, 'desc'), [full, none, unknown])
    assert.equal(stats.partialTurns(full, metric), false)
    assert.equal(stats.partialTurns(totals([full, unknown]), metric), true)
    assert.equal(stats.partialTurns(totals([full, legacy]), metric), true)
  }
})

test('questions without session identity do not manufacture a session or hide observed questions', () => {
  const missing = usage({ questions: 2, missingSession: 2 })
  assert.deepEqual(counts(totals([missing])), [null, 2, 1, 40])
  const known = totals([missing, rows[0]])
  assert.deepEqual(counts(known), [2, 4, 2, 80])
  assert.equal(stats.partialTurns(known, 'sessions'), true)
  assert.equal(stats.partialTurns(known, 'questions'), false)
})

test('averages use the filtered totals and omit unsupported divisors or partial costs', () => {
  const full = totals(rows)
  assert.deepEqual(stats.turnAverages(full, 'CNY'), {
    questionsPerSession: 5 / 3,
    tokensPerQuestion: 24,
    costPerSession: 2,
    costPerQuestion: 1.2,
  })
  assert.equal(stats.turnAverages(full, 'USD').costPerQuestion, 0.15)
  assert.equal(stats.turnAverages({ ...full, pricedUsd: 2 }, 'USD').costPerQuestion, null)
  assert.equal(stats.turnAverages({ ...full, pricedUsd: 2 }, 'USD').costPerSession, null)
  assert.equal(stats.turnAverages({ ...full, missingSession: 1 }, 'CNY').questionsPerSession, null)
  assert.equal(stats.turnAverages(totals([separate]), 'CNY').tokensPerQuestion, null)
  for (const sample of [totals([]), totals([usage()]), { ...full, turnsUnknown: 1 }]) {
    assert.ok(Object.values(stats.turnAverages(sample, 'CNY')).every((v) => v === null))
  }
})

test('a separate question does not turn a single measured model into a mixed timing sample', () => {
  const measured = usage({ ttftMs: 300, ttftSamples: 1 })
  const question = { ...separate, model: 'unknown' }
  for (const input of [
    [question, measured],
    [measured, question],
  ]) {
    const [pair] = grouped(input, 'agent', 'dir', 'total')
    assert.equal(reading(pair, 'ttft'), 300)
  }
})
