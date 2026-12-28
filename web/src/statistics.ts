import type { Usage, Timing, CacheUsage, EstimatedCost, TurnUsage } from './model'

type Dimension = 'dir' | 'provider' | 'model' | 'agent'
type Metric = 'total' | 'input' | 'output' | 'calls'
type TurnMetric = 'sessions' | 'questions'
type Trend = Metric | TurnMetric | 'cost' | 'cacheRate' | 'ttft' | 'tps'
type Currency = 'CNY' | 'USD'
type Totals = Pick<Usage, Metric> &
  Timing &
  CacheUsage &
  EstimatedCost &
  TurnUsage & {
    sessionIds?: Set<string>
  }
type Summary = Totals & Required<EstimatedCost> & Required<Omit<TurnUsage, 'sessionKeys'>>
type Pair = Summary & { x: string; y: string; value: number; mixed: boolean }
type Detail = Omit<Usage, 'day' | 'hour'> & Summary & { day?: number; hour?: number }
const additive = {
  total: 0,
  input: 0,
  output: 0,
  cached: 0,
  cacheInput: 0,
  cacheReadCalls: 0,
  cacheWrite: 0,
  cacheWriteCalls: 0,
  plainInput: 0,
  plainCalls: 0,
  splitCalls: 0,
  toolInput: 0,
  calls: 0,
  questions: 0,
  turnsKnown: 0,
  turnsUnknown: 0,
  missingSession: 0,
  costCny: 0,
  costUsd: 0,
  pricedCny: 0,
  pricedUsd: 0,
  pricedTokensCny: 0,
  pricedTokensUsd: 0,
  blended: 0,
  localReference: 0,
  reviewReference: 0,
  composerReference: 0,
  inferred: 0,
  fxCny: 0,
  fxUsd: 0,
}
const metrics = Object.keys(additive) as (keyof typeof additive)[]
const empty: Summary = {
  ...additive,
  sessionIds: undefined,
  sessionKeys: undefined,
  ttftMs: 0,
  ttftSamples: 0,
  generationMs: 0,
  generatedTokens: 0,
  tpsSamples: 0,
  estimatedSamples: 0,
}

function addReading(sum: Summary, row: Totals) {
  for (const key of metrics) sum[key] += row[key] ?? (key === 'plainCalls' ? row.splitCalls || 0 : 0)
  // Unversioned snapshots can lack both coverage fields. Their token rows
  // have no observable turns. Never infer questions from request counts.
  if (!row.turnsKnown && !row.turnsUnknown) sum.turnsUnknown += row.calls || 0
  // Keep identities through every aggregation. Merging counts would double
  // count a conversation after a model switch or across the hour boundary.
  if (row.sessionIds || row.sessionKeys) {
    const ids = (sum.sessionIds ??= new Set())
    for (const key of row.sessionIds ?? row.sessionKeys!.split(',')) if (key) ids.add(key)
  }
  if (row.ttftSamples > 0 && row.ttftMs > 0) {
    sum.ttftMs += row.ttftMs
    sum.ttftSamples += row.ttftSamples
  }
  if (row.tpsSamples > 0 && row.generatedTokens > 0 && row.generationMs > 0) {
    sum.generationMs += row.generationMs
    sum.generatedTokens += row.generatedTokens
    sum.tpsSamples += row.tpsSamples
    sum.estimatedSamples += row.estimatedSamples || 0
  }
}

export function totals(rows: Totals[]) {
  const sum = { ...empty }
  for (const row of rows) addReading(sum, row)
  return sum
}

type CacheSample = Pick<Totals, 'cached' | 'cacheInput' | 'cacheReadCalls' | 'calls'>
export function partialReads(row: CacheSample) {
  return row.cacheReadCalls > 0 && row.cacheReadCalls < row.calls
}

// The residual of a known read includes writes when those are not reported.
// If reads are partial, show only observed subtotals, never a residual.
export function inputBreakdown(row: CacheUsage & { calls: number }) {
  const part = (label: string, value: number, count: number) => ({
    label,
    value: count > 0 ? value : null,
    count,
  })
  const ordinary = row.plainCalls ?? row.splitCalls
  const residual = row.calls > 0 && row.cacheReadCalls === row.calls && ordinary < row.calls
  const parts = [
    part('未缓存输入', row.plainInput, ordinary),
    part('缓存读取', row.cached, row.cacheReadCalls),
    part('缓存写入', row.cacheWrite, row.cacheWriteCalls),
  ]
  if (row.toolInput) parts.push(part('工具输入', row.toolInput, row.calls))
  return { parts, residual: residual ? row.cacheInput - row.cached : null }
}

export function pricedCount(row: EstimatedCost, currency: Currency) {
  return (currency === 'USD' ? row.pricedUsd : row.pricedCny) ?? 0
}

export function pricedTokens(row: EstimatedCost, currency: Currency) {
  return (currency === 'USD' ? row.pricedTokensUsd : row.pricedTokensCny) ?? 0
}

// Reference estimates are already included in the priced and inferred totals.
export function referenceCount(row: EstimatedCost) {
  return (row.localReference ?? 0) + (row.reviewReference ?? 0) + (row.composerReference ?? 0)
}

// Filter on the display configuration first, then report the literal IDs
// that need a price mapping. Different aliases may share a display key.
export function pricingExceptions(rows: (Usage & { rawModel: string })[], currency: Currency) {
  const groups = new Map<
    string,
    { provider: string; model: string; calls: number; tokens: number; blended: number; references?: number }
  >()
  for (const row of rows) {
    const calls = row.calls - pricedCount(row, currency)
    const references = referenceCount(row)
    if (!calls && !row.blended && !references) continue
    const { provider, rawModel: model } = row
    const key = JSON.stringify([provider, model])
    let group = groups.get(key)
    if (!group) {
      group = { provider, model, calls: 0, tokens: 0, blended: 0 }
      groups.set(key, group)
    }
    group.calls += calls
    if (calls) group.tokens += row.total - pricedTokens(row, currency)
    group.blended += row.blended ?? 0
    if (references) group.references = (group.references ?? 0) + references
  }
  return [...groups.values()].sort(
    (a, b) =>
      b.tokens - a.tokens ||
      b.calls - a.calls ||
      b.blended - a.blended ||
      (b.references ?? 0) - (a.references ?? 0),
  )
}

// Missing observations are gaps. Never average bucket averages or combine
// untimed outputs with durations from another request.
export function reading(
  row: Totals & { mixed?: boolean },
  metric: Trend,
  currency: Currency = 'CNY',
): number | null {
  if (metric === 'questions') return row.turnsKnown ? (row.questions ?? 0) : null
  if (metric === 'sessions') {
    if (!row.turnsKnown) return null
    const n = row.sessionIds?.size ?? (row.sessionKeys ? new Set(row.sessionKeys.split(',')).size : 0)
    return !n && row.missingSession ? null : n
  }
  if (metric === 'cost') {
    if (!pricedCount(row, currency)) return null
    return (currency === 'USD' ? row.costUsd : row.costCny) ?? 0
  }
  if (metric === 'cacheRate') return row.cacheInput > 0 ? row.cached / row.cacheInput : null
  if (row.mixed && (metric === 'ttft' || metric === 'tps')) return null
  if (metric === 'ttft') return row.ttftSamples && row.ttftMs ? row.ttftMs / row.ttftSamples : null
  if (metric === 'tps')
    return row.tpsSamples && row.generationMs && row.generatedTokens
      ? (row.generatedTokens * 1000) / row.generationMs
      : null
  return row[metric]
}

export function partialTurns(row: Totals, metric: TurnMetric) {
  return reading(row, metric) != null && !!(row.turnsUnknown || (metric === 'sessions' && row.missingSession))
}

// A range average describes the selected records, not the cost of a
// particular question. Only divide a fully observed numerator and divisor.
export function turnAverages(row: Totals, currency: Currency) {
  const sessions = !row.turnsUnknown && !row.missingSession && reading(row, 'sessions')
  const questions = !row.turnsUnknown && reading(row, 'questions')
  const cost = row.calls && pricedCount(row, currency) === row.calls ? reading(row, 'cost', currency) : null
  return {
    questionsPerSession: sessions && questions ? questions / sessions : null,
    tokensPerQuestion: row.calls && questions ? row.total / questions : null,
    costPerSession: cost != null && sessions ? cost / sessions : null,
    costPerQuestion: cost != null && questions ? cost / questions : null,
  }
}

// Keep the chart's original pair order and identities. Sort unrounded
// readings across the entire ledger, with missing values last either way.
export function orderRows<T extends Totals>(
  rows: T[],
  column: Trend,
  direction: 'asc' | 'desc',
  currency: Currency = 'CNY',
) {
  const sign = direction === 'asc' ? 1 : -1
  return rows.slice().sort((a, b) => {
    const x = reading(a, column, currency),
      y = reading(b, column, currency)
    if (x == null || y == null) return Number(x == null) - Number(y == null)
    return sign * (x - y)
  })
}

export function grouped(rows: Usage[], a: Dimension, b: Dimension, metric: Metric) {
  const pairs = new Map<string, { pair: Pair; first?: Usage }>()
  for (const row of rows) {
    const x = row[a],
      y = row[b],
      id = JSON.stringify([x, y])
    let entry = pairs.get(id)
    if (!entry) {
      entry = { pair: { x, y, value: 0, mixed: false, ...empty } }
      pairs.set(id, entry)
    }
    const { pair } = entry
    // Keep raw sample totals for the overall summary, but never compare
    // speeds across providers or different model configurations.
    if (row.calls) {
      const first = (entry.first ??= row)
      if (row.model !== first.model || row.provider !== first.provider) pair.mixed = true
    }
    pair.value += row[metric]
    addReading(pair, row)
  }
  return Array.from(pairs.values(), ({ pair }) => pair).sort(
    (r, s) => s.value - r.value || r.x.localeCompare(s.x, 'zh') || r.y.localeCompare(s.y, 'zh'),
  )
}

// The model key already identifies the displayed configuration. A period
// subtotal removes only the time bucket, retaining all four dimensions.
export function detailRows(rows: Usage[], subtotal: boolean) {
  const details = new Map<string, Detail>()
  for (const row of rows) {
    const dims = [row.model, row.provider, row.agent, row.dir]
    const key = JSON.stringify(subtotal ? dims : [row.day, row.hour, ...dims])
    let entry = details.get(key)
    if (!entry) {
      entry = { ...row, ...empty, unsplit: 0 }
      if (subtotal) {
        delete entry.day
        delete entry.hour
      }
      details.set(key, entry)
    }
    addReading(entry, row)
    entry.unsplit += row.unsplit
  }
  return [...details.values()]
}

interface Amount extends CacheSample {
  total: number
  value: number
}
export function compositionTotals(items: Amount[]) {
  const sum = (key: keyof Amount) => items.reduce((acc, item) => acc + item[key], 0)
  return {
    value: sum('value'),
    total: sum('total'),
    calls: sum('calls'),
    cached: sum('cached'),
    cacheInput: sum('cacheInput'),
    cacheReadCalls: sum('cacheReadCalls'),
  }
}

// An axis names both the picker and its slices. Only the opposite
// selection narrows the denominator, so a pick can still show its share.
export function compositionAxis(
  side: 'left' | 'right',
  state: { row: Dimension; col: Dimension; select: Partial<Record<Dimension, string>> },
) {
  const [dim, other] = side === 'left' ? [state.row, state.col] : [state.col, state.row]
  const part = side === 'left' ? 'x' : 'y'
  return { dim, other, part, focus: state.select[dim], base: state.select[other] } as const
}

// A card summarizes its own pick across the filtered period. Only the chart
// slices below are restricted by the opposite pick.
export function compositionSummary(pairs: Pair[], axis: ReturnType<typeof compositionAxis> | null) {
  if (!axis) return compositionTotals(pairs)
  if (!axis.focus) return undefined
  const selected = pairs.filter((pair) => pair[axis.part] === axis.focus)
  return selected.length ? compositionTotals(selected) : undefined
}

export function axisSlices(pairs: Pair[], { part, base, focus }: ReturnType<typeof compositionAxis>) {
  const anchor = part === 'x' ? 'y' : 'x'
  const parts = new Map<string, Pair[]>()
  for (const pair of pairs) {
    if (base && pair[anchor] !== base) continue
    const key = pair[part]
    const entries = parts.get(key)
    if (entries) entries.push(pair)
    else parts.set(key, [pair])
  }
  return Array.from(parts, ([key, members], id) => ({
    id,
    key,
    ...compositionTotals(members),
    chosen: key === focus,
  }))
}

interface Slice extends Amount {
  chosen: boolean
}
export function combineSmall<T extends Slice>(items: T[], denominator: number, cut: number) {
  const kept: T[] = [],
    children: T[] = []
  for (const item of items) {
    if (cut > 0 && denominator > 0 && item.value * 100 < cut * denominator) children.push(item)
    else kept.push(item)
  }
  if (!children.length) return kept
  return [
    ...kept,
    {
      id: 'other',
      name: '其他（' + children.length + ' 项）',
      ...compositionTotals(children),
      chosen: children.some((c) => c.chosen),
      children,
    },
  ]
}

interface Interval extends Summary {
  day: number
  end: number
  hour?: number
  value: number | null
}

// The caller supplies continuous calendar bins. Use actual day offsets, never
// aggregate by hour of day or day of week across the selected range.
export function accumulate(
  list: Interval[],
  rows: Usage[],
  first: number,
  last: number,
  metric: Trend,
  currency: Currency = 'CNY',
) {
  const byDay = new Map<number, number>()
  const hourly = list[0]?.hour !== undefined
  list.forEach((b, i) => {
    Object.assign(b, empty)
    if (!hourly) for (let d = b.day; d <= b.end; d++) byDay.set(d, i)
  })
  for (const row of rows) {
    if (row.day < first || row.day > last) continue
    const i = hourly ? (row.day - first) * 24 + row.hour : byDay.get(row.day)
    if (i === undefined) continue
    const bin = list[i]
    // Keep all readings even when only one metric sets the chart height.
    // A session-only total cannot be reconstructed from input and output.
    addReading(bin, row)
  }
  for (const b of list) b.value = reading(b, metric, currency)
}
