import test from 'node:test'
import assert from 'node:assert/strict'
import { modelItems, singleModel, trendMetric } from '../src/configuration.ts'
import { detailRows, grouped, orderRows, totals, reading, accumulate } from '../src/statistics.ts'

const sample = [
  ['ultra', true, 'P', 250],
  ['ultra', false, 'P', 120],
  ['high', false, 'P', 1000],
  ['high', null, 'P', null],
  ['ultra', true, 'Q', 75],
  ['ultra', true, 'P', 500],
  ['', null, 'Q', null],
].map(([effort, fast, provider, ttft], i) => ({
  model: 'gpt-6.3-astra',
  effort,
  fast,
  provider,
  dir: 'D',
  agent: 'A',
  day: 100,
  hour: i,
  input: i + 10,
  cached: i,
  output: 10,
  total: i + 20,
  calls: 1,
  ttftMs: ttft || 0,
  ttftSamples: ttft ? 1 : 0,
  tpsSamples: ttft ? 1 : 0,
  generatedTokens: ttft ? 10 : 0,
  generationMs: ttft ? i * 100 + 100 : 0,
  estimatedSamples: ttft ? 1 : 0,
}))

test('standard speed includes unmarked records without changing source data', () => {
  const { names, rows, aliases } = modelItems(sample)
  assert.deepEqual(
    [...names.values()],
    ['GPT-6.3 Astra · Ultra · Fast', 'GPT-6.3 Astra · Ultra', 'GPT-6.3 Astra · High', 'GPT-6.3 Astra'],
  )
  assert.equal(rows[4].model, rows[0].model)
  assert.notEqual(rows[1].model, rows[0].model)
  assert.equal(rows[3].model, rows[2].model)
  assert.equal(rows[3].fast, null)
  assert.equal(rows[2].fast, false)
  assert.equal(aliases.get(rows[4].model), 'gpt-6.3-astra')
  assert.equal(sample[0].model, 'gpt-6.3-astra')
  assert.deepEqual(totals(rows), totals(sample))
  const onlyUnknown = modelItems([sample[3]])
  assert.equal(rows[3].model, onlyUnknown.rows[0].model)
  assert.equal(onlyUnknown.names.get(rows[3].model), 'GPT-6.3 Astra · High')
})

test('provider capabilities are independent of usage and do not leak into other services', () => {
  const catalog = [
    { provider: 'P', id: 'gpt-6.3-astra', efforts: ['high', 'ultra', 'persistent'], fast: true },
    { provider: 'P', id: 'gpt-6.3-astra', efforts: ['low'], fast: false },
    { provider: 'Q', id: 'gpt-6.3-astra', efforts: ['low'], fast: false },
    { provider: 'Q', id: 'other', fast: true },
  ]
  const { rows, names, recorded, compatible } = modelItems(sample, catalog)
  const keys = [...names.keys()]
  const labels = (p) => compatible(keys, p).map((k) => names.get(k))
  assert.deepEqual(totals(rows), totals(sample))
  assert.equal(recorded.size, 4)
  assert.ok(labels(['P']).includes('GPT-6.3 Astra · Persistent · Fast'))
  assert.ok(!labels(['P']).includes('GPT-6.3 Astra · Low · Fast'))
  assert.deepEqual(labels(['Q']), [
    'GPT-6.3 Astra · Ultra · Fast',
    'GPT-6.3 Astra',
    'GPT-6.3 Astra · Low',
    'other',
    'other · Fast',
  ])
  assert.deepEqual(compatible(keys, ['P', 'Q']), keys)
  assert.deepEqual(compatible([rows[1].model], ['Q']), [])
  assert.deepEqual(compatible([rows[0].model], ['Q']), [rows[0].model])
  assert.equal(modelItems([], catalog).names.size, 9)
  assert.equal(modelItems([], catalog).rows.length, 0)
})

test('encoded levels and Cursor Fast variants have a single searchable identity', () => {
  const sources = [
    ['cursor-grok-4.6-xhigh', 'off', 'Cursor'],
    ['grok-4.6', 'xhigh', 'Cursor'],
    ['cursor-grok-4.6-high-fast', '', 'Cursor'],
    ['composer-2.5-fast', '', 'Cursor'],
    ['claude-4.6-opus-medium-thinking', '', 'Cursor'],
    ['gemini-4-hydrogen-tiered-high', 'high', 'Antigravity'],
    ['deepseek-v4-flash', '', 'Cursor'],
    ['local-model-fast', '', 'Pi'],
    ['gpt-6.3-astra-ultra', '', 'Codex'],
  ].map(([model, effort, agent]) => ({ ...sample[3], model, effort, agent }))
  const { names, rows, aliases, bases } = modelItems(sources, [
    { provider: 'P', id: 'grok-4.6', agent: 'Cursor', efforts: ['high', 'xhigh'], fast: true },
  ])
  assert.equal(rows[0].model, rows[1].model)
  assert.match(aliases.get(rows[0].model), /cursor-grok-4.6-xhigh/)
  assert.equal(bases.get(rows[2].model), 'grok-4.6')
  assert.deepEqual(
    rows.map((r) => names.get(r.model)),
    [
      'grok-4.6 · XHigh',
      'grok-4.6 · XHigh',
      'grok-4.6 · High · Fast',
      'composer-2.5 · Fast',
      'claude-4.6-opus-thinking · Medium',
      'gemini-4-hydrogen-tiered · High',
      'deepseek-v4-flash',
      'local-model-fast',
      'GPT-6.3 Astra · Ultra',
    ],
  )
})

test('flat catalog is complete, alphabetical and independent of usage frequency and dates', () => {
  const catalog = [
    { provider: 'P', id: 'zeta', efforts: ['high', 'low'], fast: true },
    { provider: 'Q', id: 'zeta', efforts: ['low', 'medium'], fast: false },
    { provider: 'P', id: 'Alpha', fast: false },
  ]
  const historical = { ...sample[0], model: 'old', effort: '', fast: null }
  const used = { ...sample[0], model: 'zeta', effort: 'high' }
  for (const rows of [
    [historical, used],
    [{ ...used, day: 3, total: 50000 }, historical],
  ]) {
    const { options, names, compatible } = modelItems(rows, catalog)
    assert.deepEqual(
      options.map((k) => names.get(k)),
      [
        'Alpha',
        'old',
        'zeta · Low',
        'zeta · Low · Fast',
        'zeta · Medium',
        'zeta · High',
        'zeta · High · Fast',
      ],
    )
    assert.deepEqual(
      compatible(options, ['Q']).map((k) => names.get(k)),
      ['zeta · Low', 'zeta · Medium'],
    )
    assert.deepEqual(compatible(options, ['P', 'Q']), options)
  }
  assert.equal(modelItems([], catalog).options.length, 6)
  const builds = modelItems(
    ['Cursor', 'Grok Build'].map((agent) => ({ ...used, agent, model: 'cursor-grok-4.6-high-fast' })),
  )
  assert.equal(builds.options.length, 1)
  assert.equal(builds.names.get(builds.options[0]), 'grok-4.6 · High · Fast')
})

test('performance trend is opt-in via one complete model selection only', () => {
  const {
    rows: [fast, standard],
  } = modelItems(sample)
  for (const filters of [{}, { provider: ['P'] }, { model: [] }, { model: [fast.model, standard.model] }]) {
    assert.equal(singleModel(filters), false)
    assert.equal(trendMetric(filters, 'ttft'), 'total')
    assert.equal(trendMetric(filters, 'tps'), 'total')
    assert.equal(trendMetric(filters, 'cacheRate'), 'cacheRate')
  }
  const filters = { model: [fast.model] }
  assert.equal(singleModel(filters), true)
  assert.equal(trendMetric(filters, 'tps'), 'tps')
  assert.equal(trendMetric(filters, 'ttft'), 'ttft')
})

test('trends, composition and ledger keep the same grouping and totals across providers', () => {
  const { rows } = modelItems(sample)
  for (const [a, b] of [
    ['model', 'provider'],
    ['provider', 'model'],
    ['dir', 'model'],
    ['agent', 'dir'],
  ]) {
    const pairs = grouped(rows, a, b, 'total')
    assert.deepEqual(totals(pairs), totals(sample))
    assert.equal(
      pairs.reduce((sum, p) => sum + p.value, 0),
      totals(sample).total,
    )
  }
  const pairs = grouped(rows, 'model', 'provider', 'total')
  assert.equal(pairs.length, 5)
  const match = rows[0].model
  const fast = pairs.filter((p) => p.x === match)
  assert.equal(fast.length, 2)
  assert.deepEqual(
    orderRows(fast, 'ttft', 'asc').map((r) => [r.y, reading(r, 'ttft')]),
    [
      ['Q', 75],
      ['P', 375],
    ],
  )
  assert.deepEqual(
    orderRows(fast, 'tps', 'desc').map((r) => r.y),
    ['P', 'Q'],
  )
  assert.equal(orderRows(pairs, 'tps', 'desc').at(-1).tpsSamples, 0)
  const bins = [{ day: 100, end: 100 }]
  accumulate(
    bins,
    rows.filter((r) => r.model === match),
    100,
    100,
    'ttft',
  )
  assert.equal(bins[0].value, 275)
  assert.deepEqual(totals(bins), totals(fast))
})

test('Pi keeps its Agent across both switches and uses Cursor model syntax only on the bridge', () => {
  const pi = { ...sample[3], agent: 'Pi', model: 'cursor-grok-4.6-high-fast', effort: '' }
  const { rows, names } = modelItems([
    { ...pi, cursorModel: true, provider: 'Cursor 订阅' },
    { ...pi, cursorModel: true, provider: 'Grok 订阅' },
    { ...pi, agent: 'Grok Build', provider: 'Grok 订阅' },
    pi,
  ])
  assert.equal(names.get(rows[0].model), 'grok-4.6 · High · Fast')
  assert.equal(rows[0].model, rows[1].model)
  assert.equal(rows[1].model, rows[2].model)
  assert.equal(names.get(rows[3].model), pi.model)
  const selected = rows.filter((row) => row.agent === 'Pi')
  assert.equal(grouped(selected, 'agent', 'model', 'total').find((r) => r.y === rows[0].model).calls, 2)
  assert.equal(detailRows(selected, true).length, 3)
  assert.equal(totals(selected).calls, 3)
})
