import type { Usage, Timing, CacheUsage } from './model'

type Dimension = 'dir' | 'provider' | 'model' | 'agent'
type Metric = 'total' | 'input' | 'output' | 'calls'
type Trend = Metric | 'cacheRate' | 'ttft' | 'tps'
type Totals = Pick<Usage, Metric> & Timing & CacheUsage
type Pair = Totals & { x: string; y: string; value: number; mixed: boolean }
type Detail = Omit<Usage, 'day' | 'hour'> & { day?: number; hour?: number }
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
}
const metrics = Object.keys(additive) as (keyof typeof additive)[]
const empty: Totals = {
  ...additive,
  ttftMs: 0,
  ttftSamples: 0,
  generationMs: 0,
  generatedTokens: 0,
  tpsSamples: 0,
  estimatedSamples: 0,
}

function addReading(sum: Totals, row: Totals) {
  for (const key of metrics) sum[key] += row[key] ?? (key === 'plainCalls' ? row.splitCalls || 0 : 0)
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

// Missing observations are gaps. Never average bucket averages or combine
// untimed outputs with durations from another request.
export function reading(row: Totals & { mixed?: boolean }, metric: Trend): number | null {
  if (metric === 'cacheRate') return row.cacheInput > 0 ? row.cached / row.cacheInput : null
  if (row.mixed && (metric === 'ttft' || metric === 'tps')) return null
  if (metric === 'ttft') return row.ttftSamples && row.ttftMs ? row.ttftMs / row.ttftSamples : null
  if (metric === 'tps')
    return row.tpsSamples && row.generationMs && row.generatedTokens
      ? (row.generatedTokens * 1000) / row.generationMs
      : null
  return row[metric]
}

// Keep the chart's original pair order and identities. Sort unrounded
// readings across the entire ledger, with missing values last either way.
export function orderRows<T extends Totals>(rows: T[], column: Trend, direction: 'asc' | 'desc') {
  const sign = direction === 'asc' ? 1 : -1
  return rows.slice().sort((a, b) => {
    const x = reading(a, column),
      y = reading(b, column)
    if (x == null || y == null) return Number(x == null) - Number(y == null)
    return sign * (x - y)
  })
}

export function grouped(rows: Usage[], a: Dimension, b: Dimension, metric: Metric) {
  const pairs = new Map<string, { pair: Pair; first: Usage }>()
  for (const row of rows) {
    const x = row[a],
      y = row[b],
      id = JSON.stringify([x, y])
    let entry = pairs.get(id)
    if (!entry) {
      entry = { pair: { x, y, value: 0, mixed: false, ...empty }, first: row }
      pairs.set(id, entry)
    }
    const { pair, first } = entry
    // Keep raw sample totals for the overall summary, but never compare
    // speeds across providers or different model configurations.
    if (row.model !== first.model || row.provider !== first.provider) pair.mixed = true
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

interface Interval extends Totals {
  day: number
  end: number
  hour?: number
  value: number | null
}

// The caller supplies continuous calendar bins. Use actual day offsets, never
// aggregate by hour of day or day of week across the selected range.
export function accumulate(list: Interval[], rows: Usage[], first: number, last: number, metric: Trend) {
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
  for (const b of list) b.value = reading(b, metric)
}
