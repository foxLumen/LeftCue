import test from 'node:test'
import assert from 'node:assert/strict'
import {
  accumulate,
  detailRows,
  grouped,
  orderRows,
  reading,
  totals,
  pricedTokens,
  pricingExceptions,
} from '../src/statistics.ts'
import { modelItems } from '../src/configuration.ts'

const rows = [
  { day: 1, hour: 1, calls: 2, costCny: 2.14, pricedCny: 2, costUsd: 0.3, pricedUsd: 2, inferred: 1 },
  { day: 1, hour: 2, calls: 1, costUsd: 0.01, pricedUsd: 1 },
  { day: 2, hour: 1, calls: 1 },
  { day: 3, hour: 1, calls: 1, pricedCny: 1, pricedUsd: 1 },
].map((entry) => ({
  agent: 'Pi',
  dir: 'project',
  provider: 'A',
  model: 'X',
  total: 24,
  unsplit: 0,
  ...entry,
}))

test('prices and coverage add independently in each currency across summaries and details', () => {
  for (const row of [
    totals(rows),
    grouped(rows, 'dir', 'agent', 'total')[0],
    detailRows(rows, true)[0],
    totals(detailRows(rows, false)),
  ]) {
    assert.equal(reading(row, 'cost'), 2.14)
    assert.equal(reading(row, 'cost', 'USD'), 0.31)
    assert.deepEqual([row.pricedCny, row.pricedUsd, row.inferred, row.calls], [3, 4, 1, 5])
    assert.equal(row.total, 96)
  }
})

test('price trends distinguish missing conversion, no price, free usage and empty periods', () => {
  const bins = [1, 2, 3, 4].map((day) => ({ day, end: day }))
  accumulate(bins, rows, 1, 4, 'cost')
  assert.deepEqual(
    bins.map((b) => b.value),
    [2.14, null, 0, null],
  )
  accumulate(bins, rows, 1, 4, 'cost', 'USD')
  assert.deepEqual(
    bins.map((b) => b.value),
    [0.31, null, 0, null],
  )
  assert.deepEqual([bins[0].calls, bins[0].pricedUsd, bins[0].inferred], [3, 3, 1])
  assert.equal(reading(rows[1], 'cost'), null)
  assert.equal(reading(rows[1], 'cost', 'USD'), 0.01)
})

test('sorting uses unrounded cost in the selected currency and puts gaps last in both directions', () => {
  const items = [
    { id: 'a', pricedCny: 1, costCny: 0.002, pricedUsd: 1, costUsd: 0.0004 },
    { id: 'b', pricedCny: 1, costCny: 0.003, pricedUsd: 1, costUsd: 0.0003 },
    { id: 'gap' },
    { id: 'free', pricedCny: 1, pricedUsd: 1 },
  ]
  const order = (dir, currency) => orderRows(items, 'cost', dir, currency).map((r) => r.id)
  assert.deepEqual(order('asc'), ['free', 'a', 'b', 'gap'])
  assert.deepEqual(order('desc'), ['b', 'a', 'free', 'gap'])
  assert.deepEqual(order('desc', 'USD'), ['a', 'b', 'free', 'gap'])
})

test('coverage counts actual tokens per currency through summaries, groups, details and trends', () => {
  const mixed = [
    { ...rows[0], calls: 3, total: 50, pricedTokensCny: 15, pricedTokensUsd: 15, blended: 1 },
    { ...rows[1], pricedTokensUsd: 24 },
    rows[2],
  ]
  const bins = [{ day: 1, end: 2 }]
  accumulate(bins, mixed, 1, 2, 'cost')
  for (const row of [
    totals(mixed),
    grouped(mixed, 'provider', 'agent', 'total')[0],
    detailRows(mixed, true)[0],
    totals(detailRows(mixed, false)),
    bins[0],
  ]) {
    assert.equal(row.total, 98)
    assert.equal(row.blended, 1)
    assert.equal(pricedTokens(row, 'CNY'), 15)
    assert.equal(pricedTokens(row, 'USD'), 39)
  }
  accumulate(bins, [rows[2]], 1, 2, 'cost', 'USD')
  assert.equal(bins[0].blended, 0)
  assert.equal(pricedTokens(bins[0], 'USD'), 0)
})

test('pricing exceptions keep original model and provider even for matching model filters', () => {
  const entry = { ...rows[2], agent: 'Cursor', model: 'cursor-grok-4.6-high', calls: 1, total: 7 }
  const data = modelItems([
    entry,
    { ...entry, provider: 'B', total: 17 },
    { ...entry, model: 'grok-4.6-high', total: 12, pricedUsd: 1, pricedTokensUsd: 12 },
    { ...entry, calls: 3, total: 100, pricedTokensCny: 90, pricedTokensUsd: 90, pricedCny: 2, pricedUsd: 2 },
    {
      ...entry,
      model: 'auto',
      total: 5,
      pricedCny: 1,
      pricedUsd: 1,
      pricedTokensCny: 5,
      pricedTokensUsd: 5,
      blended: 1,
    },
    { ...entry, model: 'question', calls: 0, total: 0 },
  ]).rows
  assert.equal(data[0].model, data[2].model)
  assert.deepEqual(pricingExceptions(data, 'CNY'), [
    { provider: 'A', model: entry.model, calls: 2, tokens: 17, blended: 0 },
    { provider: 'B', model: entry.model, calls: 1, tokens: 17, blended: 0 },
    { provider: 'A', model: 'grok-4.6-high', calls: 1, tokens: 12, blended: 0 },
    { provider: 'A', model: 'auto', calls: 0, tokens: 0, blended: 1 },
  ])
  assert.deepEqual(
    pricingExceptions(
      data.filter((r) => r.provider === 'A' && r.model === data[0].model),
      'USD',
    ),
    [{ provider: 'A', model: entry.model, calls: 2, tokens: 17, blended: 0 }],
  )
})

test('identical route names keep separate Cursor and Grok blend counts under filters', () => {
  const seed = {
    ...rows[0],
    model: 'grok-bot-automation',
    pricedTokensCny: 24,
    pricedTokensUsd: 24,
    blended: 2,
  }
  const items = modelItems([
    { ...seed, provider: 'Cursor 订阅' },
    { ...seed, provider: 'Grok 订阅' },
    { ...seed, provider: 'Grok 订阅', day: 2 },
  ]).rows
  for (const currency of ['CNY', 'USD']) {
    assert.deepEqual(pricingExceptions(items, currency), [
      { provider: 'Grok 订阅', model: seed.model, calls: 0, tokens: 0, blended: 4 },
      { provider: 'Cursor 订阅', model: seed.model, calls: 0, tokens: 0, blended: 2 },
    ])
    assert.equal(totals(items.filter((row) => row.provider === 'Cursor 订阅')).blended, 2)
  }
})

test('reference estimates count once and retain their source across totals, trends and filters', () => {
  const seed = { ...rows[0], pricedTokensCny: 24, pricedTokensUsd: 24, inferred: 2 }
  const items = modelItems([
    { ...seed, provider: 'DGX 本地', model: 'Qwen4-35B-A3B', localReference: 2 },
    { ...seed, provider: 'ChatGPT 订阅', model: 'codex-auto-review', reviewReference: 2, day: 2 },
    { ...seed, provider: 'Cursor 订阅', model: 'composer-2-fast', composerReference: 2, day: 3 },
    { ...seed, provider: 'Cursor 订阅', model: 'composer-2-fast', composerReference: 1, day: 4 },
    { ...seed, provider: 'Cursor 订阅', model: 'auto', blended: 2, day: 5 },
  ]).rows
  const bins = [{ day: 1, end: 5 }]
  const fields = (r) => [r.localReference, r.reviewReference, r.composerReference, r.blended, r.inferred]
  for (const currency of ['CNY', 'USD']) {
    accumulate(bins, items, 1, 5, 'cost', currency)
    for (const all of [
      totals(items),
      totals(detailRows(items, true)),
      totals(grouped(items, 'dir', 'agent', 'total')),
      bins[0],
    ]) {
      assert.deepEqual(fields(all), [2, 2, 3, 2, 10])
      assert.equal(all.calls, 10)
      assert.equal(all.pricedCny, 10)
      assert.equal(all.pricedUsd, 10)
    }
    const filtered = items.filter((r) => r.provider === 'Cursor 订阅')
    assert.deepEqual(fields(totals(filtered)), [0, 0, 3, 2, 6])
    accumulate(bins, filtered, 1, 5, 'cost', currency)
    assert.deepEqual(fields(bins[0]), [0, 0, 3, 2, 6])
    const exceptions = pricingExceptions(items, currency)
    assert.equal(exceptions.length, 4)
    assert.equal(exceptions.find((e) => e.model === 'composer-2-fast').references, 3)
    assert.equal(exceptions.find((e) => e.model === 'codex-auto-review').references, 2)
    assert.equal(exceptions.find((e) => e.model === 'Qwen4-35B-A3B').references, 2)
    assert.ok(exceptions.every((e) => e.calls === 0 && e.tokens === 0))
  }
})
