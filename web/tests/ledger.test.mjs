import test from 'node:test'
import assert from 'node:assert/strict'
import { detailRows, grouped, orderRows, reading, totals } from '../src/statistics.ts'

const usage = (model, provider, input, cached, output, timing = {}) => ({
  ...totals([]),
  day: 3,
  hour: 4,
  unsplit: 0,
  model,
  provider,
  agent: 'cli',
  dir: 'work',
  input,
  cacheInput: input,
  cacheReadCalls: 1,
  cached,
  output,
  total: input + output,
  calls: 1,
  ...timing,
})
const rows = [
  usage('a-high', 'P', 10, 7, 2, {
    ttftMs: 400,
    ttftSamples: 1,
    generatedTokens: 2,
    generationMs: 100,
    tpsSamples: 1,
    estimatedSamples: 1,
  }),
  usage('a-high', 'P', 20, 1, 5, {
    hour: 5,
    ttftMs: 2600,
    ttftSamples: 2,
    generatedTokens: 5,
    generationMs: 900,
    tpsSamples: 2,
  }),
  usage('a-high', 'Q', 4, 0, 1),
  usage('a-low', 'P', 0, 0, 0, { total: 9, unsplit: 9 }),
  usage('b-fast', 'P', 40, 4, 2, {
    ttftMs: 600,
    ttftSamples: 1,
    generatedTokens: 2,
    generationMs: 500,
    tpsSamples: 1,
    estimatedSamples: 1,
  }),
]

test('all six dimension pairs and their reversals agree with filtered details and overall totals', () => {
  const input = [
    ...rows,
    { ...usage('a-high', 'P', 10, 1, 3), dir: 'other' },
    { ...usage('a-high', 'P', 10, 1, 7), agent: 'web' },
    { ...usage('b-fast', 'Q', 100, 80, 2), day: 4 },
  ]
  const filtered = input.filter((r) => r.day === 3)
  const dimensions = ['model', 'agent', 'dir', 'provider']
  for (const a of dimensions) {
    for (const b of dimensions) {
      if (a === b) continue
      const pairs = grouped(filtered, a, b, 'input')
      assert.deepEqual(totals(pairs), totals(filtered))
      assert.equal(
        pairs.reduce((sum, pair) => sum + pair.value, 0),
        totals(filtered).input,
      )
      for (const pair of pairs) {
        const selected = filtered.filter((r) => r[a] === pair.x && r[b] === pair.y)
        const sum = totals(selected)
        assert.equal(pair.value, sum.input)
        assert.equal(pair.total, sum.total)
        const mixed = new Set(selected.map((r) => JSON.stringify([r.model, r.provider]))).size > 1
        assert.equal(pair.mixed, mixed)
        for (const metric of ['ttft', 'tps'])
          assert.equal(reading(pair, metric), mixed ? null : reading(sum, metric))
        assert.deepEqual(totals(detailRows(selected, false)), sum)
        assert.deepEqual(totals(detailRows(selected, true)), sum)
      }
    }
  }
})

test('a different model or provider hides timing even when that record is untimed', () => {
  for (const other of [rows[2], rows[3]]) {
    const input = [rows[0], other, rows[1], { ...rows[4], dir: 'other' }]
    const pairs = grouped(input, 'dir', 'agent', 'total')
    const mixed = pairs.find((p) => p.x === 'work')
    assert.equal(mixed.mixed, true)
    assert.equal(mixed.ttftSamples, 3)
    assert.equal(mixed.estimatedSamples, 1)
    assert.deepEqual(totals(pairs), totals(input))
    for (const key of ['ttft', 'tps']) {
      assert.equal(reading(mixed, key), null)
      for (const direction of ['asc', 'desc']) assert.equal(orderRows(pairs, key, direction).at(-1), mixed)
    }
  }
})

test('period subtotals weight valid timing samples and retain untimed and unsplit usage', () => {
  const input = [
    ...rows.slice(0, 2),
    usage('a-high', 'P', 0, 0, 100, { day: 4 }),
    usage('a-high', 'P', 0, 0, 0, { day: 4, total: 9, unsplit: 9 }),
  ]
  const original = structuredClone(input)
  const hours = detailRows(input, false)
  assert.deepEqual(
    hours.map((r) => [r.day, r.hour, r.total]),
    [
      [3, 4, 12],
      [3, 5, 25],
      [4, 4, 109],
    ],
  )
  assert.equal(reading(hours[2], 'ttft'), null)
  assert.equal(reading(hours[2], 'tps'), null)
  const period = detailRows(input, true)
  assert.equal(period.length, 1)
  const [detail] = period
  assert.ok(!('day' in detail) && !('hour' in detail))
  assert.deepEqual([detail.total, detail.unsplit, detail.calls], [146, 9, 4])
  assert.deepEqual([detail.ttftSamples, detail.tpsSamples, detail.estimatedSamples], [3, 3, 1])
  const [same] = grouped(input, 'dir', 'agent', 'total')
  assert.equal(same.mixed, false)
  for (const result of [detail, same]) {
    assert.equal(reading(result, 'ttft'), 1000)
    assert.equal(reading(result, 'tps'), 7)
  }
  assert.deepEqual(totals(hours), totals(input))
  assert.deepEqual(totals(period), totals(input))
  assert.deepEqual(input, original)
})

test('cache rates use eligible input and put missing values last in either direction', () => {
  const details = detailRows(rows, true)
  assert.equal(reading(details[0], 'cacheRate'), 8 / 30)
  for (const direction of ['asc', 'desc']) {
    const sorted = orderRows(details, 'cacheRate', direction)
    assert.deepEqual(
      sorted.map((r) => r.total),
      direction === 'asc' ? [5, 42, 37, 9] : [37, 42, 5, 9],
    )
  }
})

test('timing sorts all details before pagination, preserving independent gaps in either direction', () => {
  const input = Array.from({ length: 14 }, (_, i) =>
    usage(i % 2 ? 'b-fast' : 'a-high', String(i), 20, 0, 14 - i, {
      ttftMs: i === 1 ? 0 : (i + 1) * 100,
      ttftSamples: i === 1 ? 0 : 1,
      generatedTokens: i === 12 ? 0 : 14 - i,
      generationMs: i === 12 ? 0 : 1000,
      tpsSamples: i === 12 ? 0 : 1,
      estimatedSamples: i === 13 ? 1 : 0,
    }),
  )
  input.push(usage('b-fast', 'untimed', 1, 0, 0))
  for (const [key, direction, first, second, gaps] of [
    ['ttft', 'asc', '0', '11', '1'],
    ['ttft', 'desc', '13', '3', '1'],
    ['tps', 'asc', '13', '2', '12'],
    ['tps', 'desc', '0', '10', '12'],
  ]) {
    const sorted = orderRows(detailRows(input, true), key, direction)
    assert.equal(sorted.length, input.length)
    assert.equal(sorted[0].provider, first)
    assert.equal(sorted[10].provider, second)
    assert.deepEqual(
      sorted.slice(-2).map((r) => r.provider),
      [gaps, 'untimed'],
    )
    assert.deepEqual(totals(sorted), totals(input))
  }
  const flat = orderRows(detailRows(rows, true), 'tps', 'desc')
  assert.deepEqual(
    flat.map((r) => reading(r, 'tps')),
    [7, 4, null, null],
  )
  assert.equal(flat[0].estimatedSamples, 1)
})

test('both drilldowns merge unmarked standard speed without crossing the four dimensions', () => {
  const sample = {
    ...usage('a-high', 'P', 20, 5, 10),
    day: 3,
    hour: 4,
    agent: 'A',
    dir: 'D',
    unsplit: 0,
    fast: null,
  }
  const variants = [
    {},
    { fast: false },
    { day: 5 },
    { hour: 5 },
    { provider: 'Q' },
    { model: 'a-low' },
    { dir: 'E' },
    { agent: 'B' },
  ].map((change) => ({ ...sample, ...change }))
  const result = detailRows(variants, false)
  const period = detailRows(variants, true)
  assert.equal(period.length, 5)
  assert.equal(period[0].calls, 4)
  assert.deepEqual(totals(period), totals(variants))
  assert.deepEqual(detailRows([], true), [])
  assert.deepEqual(detailRows([], false), [])
  assert.equal(result.length, 7)
  assert.equal(result[0].calls, 2)
  assert.equal(sample.calls, 1)
  assert.deepEqual(totals(result), totals(variants))
})
