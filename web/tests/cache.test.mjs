import test from 'node:test'
import assert from 'node:assert/strict'
import {
  accumulate,
  combineSmall,
  compositionTotals,
  detailRows,
  grouped,
  inputBreakdown,
  orderRows,
  partialReads,
  reading,
  totals,
} from '../src/statistics.ts'

const row = (input, fields) => ({
  ...totals([]),
  dir: 'dir',
  agent: 'agent',
  model: 'model',
  provider: 'provider',
  day: 1,
  hour: 1,
  input,
  total: input,
  calls: 1,
  unsplit: 0,
  ...fields,
})
const known = row(110, {
  cached: 80,
  cacheReadCalls: 1,
  cacheInput: 100,
  toolInput: 10,
  cacheWrite: 8,
  cacheWriteCalls: 1,
  plainInput: 12,
  plainCalls: 1,
  splitCalls: 1,
})
const readOnly = row(300, { cached: 20, cacheReadCalls: 1, cacheInput: 300 })
const missing = row(600)
const zero = row(20, {
  cacheReadCalls: 1,
  cacheInput: 20,
  cacheWriteCalls: 1,
  plainInput: 20,
  splitCalls: 1,
  plainCalls: 1,
})
const rate = (r) => reading(r, 'cacheRate')

test('all rollups retain only read-covered non-tool input as a denominator', () => {
  const rows = [known, { ...readOnly, hour: 2 }, { ...missing, hour: 3 }]
  const sum = totals(rows)
  assert.equal(sum.total, 1010)
  assert.equal(sum.input, 1010)
  assert.equal(sum.toolInput, 10)
  assert.equal(sum.cacheInput, 400)
  assert.equal(sum.cacheReadCalls, 2)
  assert.equal(sum.cacheWriteCalls, 1)
  assert.equal(sum.cacheWrite, 8)
  assert.equal(sum.plainInput, 12)
  assert.equal(sum.plainCalls, 1)
  assert.equal(sum.splitCalls, 1)
  const bins = [{ day: 1, end: 1 }]
  accumulate(bins, rows, 1, 1, 'cacheRate')
  const pairs = grouped(rows, 'dir', 'model', 'total')
  assert.equal(bins[0].value, 0.25)
  for (const r of [
    sum,
    bins[0],
    pairs[0],
    compositionTotals(pairs),
    ...detailRows(rows, true),
    totals(detailRows(rows, false)),
  ]) {
    assert.equal(rate(r), 0.25)
    assert.equal(partialReads(r), true)
  }
})

test('observed zero, missing, tool-only and empty trend buckets stay distinct', () => {
  const toolOnly = row(30, { cacheReadCalls: 1, toolInput: 30 })
  const rows = [known, zero, missing, toolOnly].map((r, hour) => ({ ...r, hour }))
  const bins = Array.from({ length: 5 }, (_, hour) => ({ day: 1, hour }))
  accumulate(bins, rows, 1, 1, 'cacheRate')
  assert.deepEqual(
    bins.map((b) => b.value),
    [0.8, 0, null, null, null],
  )
  for (const direction of ['asc', 'desc']) {
    const sorted = orderRows(bins, 'cacheRate', direction)
    assert.deepEqual(
      sorted.slice(2).map((b) => b.hour),
      [2, 3, 4],
    )
    assert.equal(sorted[0].value, direction === 'asc' ? 0 : 0.8)
  }
  const [other] = combineSmall(
    rows.map((r) => ({ ...r, value: r.total, chosen: false })),
    100000,
    1,
  )
  assert.equal(rate(other), 80 / 120)
  assert.equal(partialReads(other), true)
  assert.equal(other.total, 760)
})

test('partial summaries only show observed plain/read/write values and never infer missing input', () => {
  const parts = (r) => inputBreakdown(r).parts.map(({ value, count }) => [value, count])
  assert.deepEqual(parts(known), [
    [12, 1],
    [80, 1],
    [8, 1],
    [10, 1],
  ])
  assert.deepEqual(parts(zero), [
    [20, 1],
    [0, 1],
    [0, 1],
  ])
  assert.deepEqual(parts(missing), [
    [null, 0],
    [null, 0],
    [null, 0],
  ])
  const writeOnly = row(8, { cacheWrite: 8, cacheWriteCalls: 1 })
  assert.deepEqual(parts(writeOnly), [
    [null, 0],
    [null, 0],
    [8, 1],
  ])
  assert.equal(rate(writeOnly), null)
  const partial = totals([known, missing, writeOnly])
  assert.deepEqual(parts(partial), [
    [12, 1],
    [80, 1],
    [16, 2],
    [10, 3],
  ])
  assert.equal(inputBreakdown(partial).residual, null)
  assert.equal(inputBreakdown(totals([known, readOnly])).residual, 300)
  assert.equal(inputBreakdown(readOnly).residual, 280)
  assert.equal(inputBreakdown({ ...readOnly, cached: 300 }).residual, 0)
})

test('explicit plain input works without writes and older split counters remain usable', () => {
  const reported = { ...readOnly, plainInput: 270, plainCalls: 1 }
  const older = { ...known }
  delete older.plainCalls
  const sum = totals([reported, older])
  const { parts, residual } = inputBreakdown(sum)
  assert.equal(residual, null)
  assert.deepEqual(parts[0], { label: '未缓存输入', value: 282, count: 2 })
  assert.deepEqual(parts[2], { label: '缓存写入', value: 8, count: 1 })
  assert.equal(inputBreakdown(reported).parts[2].value, null)
})
