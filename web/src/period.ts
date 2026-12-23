export const shortcuts = {
  hours: '最近 24 小时',
  today: '今天',
  recent: '最近 7 天',
  last30: '最近 30 天',
  all: '全部日期',
} as const

type Preset = keyof typeof shortcuts
export type Period = {
  first: number
  last: number
  preset?: Preset
  firstHour?: number
  lastHour?: number
}

export function shortcutPeriod(preset: Preset, today: number, firstDay: number, hour: number): Period {
  if (preset === 'hours') {
    // Index by local calendar day and clock hour, just like the stored usage rows.
    const firstHour = (hour + 1) % 24
    return { preset, first: firstHour === 0 ? today : today - 1, last: today, firstHour, lastHour: hour }
  }
  const start = { today, recent: today - 6, last30: today - 29, all: firstDay }[preset]
  return { preset, first: Math.min(start, today), last: today }
}

export function inPeriod(row: { day: number; hour: number }, period: Period) {
  return (
    row.day >= period.first &&
    row.day <= period.last &&
    (row.day !== period.first || row.hour >= (period.firstHour ?? 0)) &&
    (row.day !== period.last || row.hour <= (period.lastHour ?? 23))
  )
}

// The accumulator indexes hours from local midnight, so clip only after accumulating.
export function periodBins<T extends { hour?: number }>(bins: T[], period: Period) {
  if (bins[0]?.hour === undefined || period.firstHour === undefined) return bins
  return bins.slice(period.firstHour, period.firstHour + 24)
}

// "All" requests every day, but its graph starts at the earliest visible
// observation. Custom periods can precede the first observation.
export function missingHistory(period: Period, ranges?: { first: number; last: number }[]) {
  const first = period.preset === 'all' ? 0 : period.first
  const last = period.last
  if (!ranges || ranges.some((r) => r.first <= first && last <= r.last)) return
  return { first, last }
}
