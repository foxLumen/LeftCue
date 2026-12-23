import test from 'node:test'
import assert from 'node:assert/strict'
import {
  grouped,
  combineSmall,
  accumulate,
  totals,
  reading,
  orderRows,
  compositionAxis,
  axisSlices,
  compositionTotals,
  compositionSummary,
  partialReads,
} from '../src/statistics.ts'
import { days, merged, blank } from '../src/model.ts'

const sample = [
  {
    dir: 'A',
    model: 'x',
    day: 50,
    hour: 12,
    calls: 1,
    cached: 7,
    input: 10,
    cacheInput: 10,
    cacheReadCalls: 1,
    output: 2,
    total: 12,
  },
  {
    dir: 'A',
    model: 'x',
    day: 51,
    hour: 12,
    calls: 2,
    cached: 1,
    input: 20,
    cacheInput: 20,
    cacheReadCalls: 2,
    output: 5,
    total: 25,
  },
  {
    dir: 'B',
    model: 'x',
    day: 51,
    hour: 22,
    calls: 1,
    cached: 0,
    input: 0,
    output: 0,
    total: 21,
    unsplit: 21,
  },
]
test('reversed dimensions preserve total, counts and input-weighted cache rate', () => {
  for (const [a, b] of [
    ['dir', 'model'],
    ['model', 'dir'],
  ]) {
    const pairs = grouped(sample, a, b, 'input')
    assert.equal(pairs.length, 2)
    assert.equal(pairs[0].total, 37)
    assert.equal(pairs[0].calls, 3)
    assert.equal(reading(pairs[0], 'cacheRate'), 8 / 30)
    assert.equal(pairs[1].total, 21)
    assert.equal(pairs[1].value, 0)
  }
})
test('picker, slices and selected keys follow both orders of every pair of dimensions', () => {
  const dims = ['provider', 'model', 'dir', 'agent']
  for (const row of dims)
    for (const col of dims) {
      if (row === col) continue
      const rows = [
        [0, 0, 50],
        [0, 0, 10],
        [0, 1, 20],
        [1, 0, 19.5],
        [1, 1, 0.5],
      ].map(([x, y, n]) => ({
        ...totals([]),
        [row]: row + x,
        [col]: col + y,
        total: n * 10,
        output: n,
        calls: 1,
        cached: n * x,
        cacheInput: n,
        cacheReadCalls: 1,
      }))
      const pairs = grouped(rows, row, col, 'output')
      const project = (side, select = {}) => {
        const axis = compositionAxis(side, { row, col, select })
        const items = axisSlices(pairs, axis)
        const sum = compositionTotals(items)
        return { axis, items, sum, chosen: items.find((i) => i.chosen) }
      }
      const l = project('left'),
        r = project('right')
      assert.equal(l.axis.dim, row)
      assert.equal(r.axis.dim, col)
      assert.deepEqual(
        l.items.map((i) => [i.key, i.value]),
        [
          [row + '0', 80],
          [row + '1', 20],
        ],
      )
      assert.deepEqual(
        r.items.map((i) => [i.key, i.value]),
        [
          [col + '0', 79.5],
          [col + '1', 20.5],
        ],
      )
      assert.equal(l.chosen, undefined)
      assert.deepEqual(l.sum, r.sum)
      assert.equal(l.sum.total, 1000)
      assert.equal(l.sum.calls, 5)
      assert.equal(reading(l.sum, 'cacheRate'), 0.2)
      const one = { [row]: row + '0' }
      const both = { ...one, [col]: col + '0' }
      assert.equal(project('left', one).chosen.value, 80)
      assert.equal(project('left', one).sum.value, 100)
      assert.equal(project('right', one).sum.value, 80)
      assert.equal(project('right', one).chosen, undefined)
      assert.equal(project('left', both).sum.value, 79.5)
      assert.equal(project('left', both).chosen.value, 60)
      assert.equal(project('right', both).sum.value, 80)
      assert.equal(project('right', both).chosen.value, 60)
      assert.equal(compositionTotals(pairs).value, 100)
      const little = project('right', { [row]: row + '1', [col]: col + '1' })
      const other = combineSmall(little.items, little.sum.value, 3).at(-1)
      assert.equal(other.chosen, true)
      assert.equal(other.children[0].key, col + '1')
      assert.equal(other.value, 0.5)
    }
})
test('card summaries follow their own selection while chart shares follow the opposite selection', () => {
  const dims = ['provider', 'model', 'dir', 'agent']
  for (const row of dims)
    for (const col of dims) {
      if (row === col) continue
      const rows = [
        ['A', 'x', 600, 80, 30],
        ['A', 'y', 200, 10, 8],
        ['B', 'x', 195, 20, 20],
        ['B', 'y', 5, 10, 0],
      ].map(([a, b, output, input, cached]) => ({
        [row]: a,
        [col]: b,
        total: input + output,
        output,
        input,
        cached,
        calls: 1,
        cacheInput: input,
        cacheReadCalls: 1,
      }))
      const pairs = grouped(rows, row, col, 'output')
      const axis = (side, select) => compositionAxis(side, { row, col, select })
      const left = { [row]: 'A' }
      const right = { [col]: 'x' }
      const both = { ...left, ...right }
      for (const [side, own, opposite, amount, total, rate, denominator] of [
        ['left', left, right, 800, 890, 38 / 90, 795],
        ['right', right, left, 795, 895, 50 / 100, 800],
      ]) {
        const selected = axis(side, both)
        const summary = compositionSummary(pairs, selected)
        assert.equal(summary.value, amount)
        assert.equal(summary.total, total)
        assert.equal(reading(summary, 'cacheRate'), rate)
        assert.deepEqual(summary, compositionSummary(pairs, axis(side, own)))
        assert.equal(compositionSummary(pairs, axis(side, {})), undefined)
        assert.equal(compositionSummary(pairs, axis(side, opposite)), undefined)
        const slices = axisSlices(pairs, selected)
        assert.equal(compositionTotals(slices).value, denominator)
        assert.equal(slices.find((item) => item.chosen).value, 600)
      }
      const overall = compositionSummary(pairs, null)
      assert.equal(overall.value, 1000)
      assert.equal(reading(overall, 'cacheRate'), 58 / 120)
      const small = axis('right', { [row]: 'B', [col]: 'y' })
      const slices = axisSlices(pairs, small)
      const other = combineSmall(slices, 200, 3).at(-1)
      assert.equal(other.chosen, true)
      assert.equal(other.value, 5)
      assert.equal(compositionSummary(pairs, small).value, 205)
    }
})
test('card summaries distinguish stale selections, zero readings, missing data and partial coverage', () => {
  const pairs = grouped(
    [{ ...sample[0], cached: 0, output: 0, total: 10 }, sample[2]],
    'dir',
    'model',
    'output',
  )
  const summary = (side, select) =>
    compositionSummary(pairs, compositionAxis(side, { row: 'dir', col: 'model', select }))
  assert.equal(summary('left', { dir: 'gone' }), undefined)
  const zero = summary('left', { dir: 'A' })
  assert.equal(zero.value, 0)
  assert.equal(reading(zero, 'cacheRate'), 0)
  assert.equal(partialReads(zero), false)
  const missing = summary('left', { dir: 'B' })
  assert.equal(reading(missing, 'cacheRate'), null)
  assert.equal(partialReads(missing), false)
  const partial = summary('right', { dir: 'A', model: 'x' })
  assert.equal(reading(partial, 'cacheRate'), 0)
  assert.equal(partialReads(partial), true)
  assert.deepEqual([partial.cacheReadCalls, partial.calls], [1, 2])
})
test('two days produce distinct hours and a full daily sum', () => {
  const hours = Array.from({ length: 48 }, (_, i) => ({ day: 50 + Math.floor(i / 24), hour: i % 24 }))
  accumulate(hours, sample, 50, 51, 'total')
  assert.equal(hours[12].value, 12)
  assert.equal(hours[36].value, 25)
  assert.equal(hours[46].value, 21)
  assert.equal(hours[0].value, 0)
  const all = [{ day: 50, end: 51 }]
  accumulate(all, sample, 50, 51, 'total')
  assert.equal(all[0].value, 58)
  assert.equal(all[0].calls, 4)
})
test('point readings follow the time bucket, independently of the plotted metric', () => {
  const bins = [
    { day: 50, end: 51 },
    { day: 52, end: 52 },
  ]
  for (const metric of ['output', 'cacheRate', 'calls', 'input', 'total']) {
    accumulate(bins, sample, 50, 52, metric)
    const [point, empty] = bins
    assert.equal(point.value, metric === 'cacheRate' ? 8 / 30 : point[metric])
    assert.deepEqual([point.total, point.input, point.cached, point.output, point.calls], [58, 30, 8, 7, 4])
    assert.equal(reading(point, 'cacheRate'), 8 / 30)
    assert.deepEqual([empty.total, empty.input, empty.cached, empty.output, empty.calls], [0, 0, 0, 0, 0])
  }
  accumulate(bins, [sample[2]], 50, 52, 'output')
  assert.equal(bins[0].value, 0)
  assert.equal(bins[0].total, 21)
  assert.equal(bins[0].input, 0)
  assert.equal(bins[0].calls, 1)
})
test('TTFT and TPS pool valid observations, leaving gaps and preserving estimates', () => {
  const rows = [
    {
      ...sample[0],
      ttftMs: 400,
      ttftSamples: 1,
      generationMs: 100,
      generatedTokens: 2,
      tpsSamples: 1,
      estimatedSamples: 1,
    },
    {
      ...sample[1],
      ttftMs: 2600,
      ttftSamples: 2,
      generationMs: 900,
      generatedTokens: 5,
      tpsSamples: 2,
      estimatedSamples: 0,
    },
    { ...sample[2], output: 2000, total: 2000, unsplit: 0, tpsSamples: 0 },
  ]
  const summary = totals(rows)
  assert.equal(reading(summary, 'ttft'), 1000)
  assert.equal(reading(summary, 'tps'), 7)
  assert.equal(summary.estimatedSamples, 1)
  assert.equal(summary.tpsSamples, 3)
  const pairs = grouped(rows, 'dir', 'model', 'total')
  assert.equal(
    reading(
      pairs.find((p) => p.x === 'A'),
      'tps',
    ),
    7,
  )
  assert.equal(
    reading(
      pairs.find((p) => p.x === 'B'),
      'tps',
    ),
    null,
  )
  const periods = [
    { day: 50, end: 51 },
    { day: 52, end: 52 },
  ]
  for (const key of ['tps', 'ttft']) {
    accumulate(periods, rows, 50, 52, key)
    assert.equal(periods[0].value, reading(summary, key))
    assert.equal(periods[1].value, null)
    accumulate(periods, [rows[2]], 50, 52, key)
    assert.equal(periods[0].value, null)
    assert.equal(periods[0].estimatedSamples, 0)
  }
})
test('all seven columns sort unrounded values before pagination without changing pair identities', () => {
  const rows = Array.from({ length: 14 }, (_, i) => ({
    id: i,
    calls: i + 1,
    total: 100 + 3 * i,
    input: 70 + 2 * i,
    cacheInput: 70 + 2 * i,
    cacheReadCalls: i + 1,
    cached: i,
    output: 30 + i,
    ttftMs: 900 + i * 150,
    ttftSamples: 1,
    generationMs: 120000,
    generatedTokens: 30 + i,
    tpsSamples: 1,
    estimatedSamples: i % 2,
  }))
  for (const key of ['total', 'input', 'cacheRate', 'output', 'calls', 'ttft', 'tps']) {
    const descending = orderRows(rows, key, 'desc')
    assert.deepEqual(
      descending.slice(0, 5).map((r) => r.id),
      [13, 12, 11, 10, 9],
    )
    assert.deepEqual(
      descending.slice(10).map((r) => r.id),
      [3, 2, 1, 0],
    )
    assert.deepEqual(orderRows(descending, key, 'asc'), rows)
    assert.equal(rows[0].id, 0)
  }
})
test('model by provider compares weighted rates, keeps zero cache and puts gaps last in both directions', () => {
  const items = [
    {
      ...sample[0],
      provider: 'A',
      cached: 0,
      ttftMs: 500,
      ttftSamples: 1,
      generatedTokens: 2,
      generationMs: 500,
      tpsSamples: 1,
      estimatedSamples: 1,
    },
    {
      ...sample[1],
      provider: 'A',
      cached: 0,
      ttftMs: 2500,
      ttftSamples: 2,
      generatedTokens: 5,
      generationMs: 500,
      tpsSamples: 1,
    },
    {
      ...sample[1],
      provider: 'B',
      ttftMs: 1100,
      ttftSamples: 1,
      generatedTokens: 5,
      generationMs: 500,
      tpsSamples: 1,
    },
    { ...sample[2], provider: 'C' },
  ]
  const pairs = grouped(items, 'model', 'provider', 'total')
  for (const key of ['cacheRate', 'ttft', 'tps']) {
    assert.deepEqual(
      orderRows(pairs, key, 'asc').map((r) => r.y),
      ['A', 'B', 'C'],
    )
    assert.deepEqual(
      orderRows(pairs, key, 'desc').map((r) => r.y),
      ['B', 'A', 'C'],
    )
  }
  assert.equal(pairs[0].estimatedSamples, 1)
  assert.equal(reading(pairs[0], 'ttft'), 1000)
  assert.equal(reading(pairs[0], 'tps'), 7)
  assert.deepEqual(
    orderRows(
      items.filter((r) => r.provider === 'A'),
      'ttft',
      'desc',
    ).map((r) => r.day),
    [51, 50],
  )
})
test('strict cutoff retains the exact threshold, other keeps its children', () => {
  const items = [980, 10, 6, 4].map((value) => ({
    value,
    total: value,
    cacheInput: value,
    cached: 1,
    calls: 1,
    cacheReadCalls: 1,
    chosen: value === 4,
  }))
  const groups = combineSmall(items, 1000, 1)
  assert.equal(groups.length, 3)
  assert.equal(groups[1].value, 10)
  assert.equal(groups[2].children.length, 2)
  assert.equal(groups[2].cached, 2)
  assert.equal(reading(groups[2], 'cacheRate'), 0.2)
  assert.equal(groups[2].chosen, true)
  assert.equal(combineSmall(items, 1000, 0).length, 4)
})
test('new snapshots replace observed limits while retaining manual fields', () => {
  const local = { ...blank('codex'), tag: '个人', cards: [{ count: 1, expires: 1800000000 }] }
  const accounts = merged({ revision: 2, accounts: [local] }, [
    {
      id: 'codex',
      provider: 'ChatGPT',
      tier: 'plus',
      limits: [{ left: 44, reset: 1900000000, name: '7 天' }],
      at: 1800000000,
    },
  ])
  assert.equal(accounts.length, 1)
  assert.equal(accounts[0].limits[0].left, 44)
  assert.equal(accounts[0].cards[0].count, 1)
  assert.equal(accounts[0].tag, '个人')
  assert.equal(accounts[0].balance, null)
  assert.equal(days(new Date(2027, 0, 1, 0, 2) / 1000) - days(new Date(2026, 11, 31, 23, 50) / 1000), 1)
})
