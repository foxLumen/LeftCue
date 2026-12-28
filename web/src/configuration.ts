import type { ModelSpec, Usage } from './model'

const capitalize = (text: string) => text.charAt(0).toUpperCase() + text.slice(1)
export function modelName(raw: string) {
  const gpt = /^gpt-(\d+(?:\.\d+)?)(?:-([a-z]+))?$/i.exec(raw)
  if (!gpt) return raw
  return 'GPT-' + gpt[1] + (gpt[2] ? ' ' + capitalize(gpt[2]) : '')
}

const levelName = (s: string) => {
  if (s === 'xhigh') return 'XHigh'
  return capitalize(s)
}
const levels = ['', 'off', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent']

// Some clients encode configuration in the model ID. Do not strip arbitrary
// suffixes from unrelated models, or treat e.g. Flash as a speed setting.
const cursorFormat = (agent: string) => agent === 'Cursor' || agent === 'Grok Build'

function parts(raw: string, cursor: boolean, effort: string, fast: boolean | null) {
  let base = cursor ? raw.replace(/^cursor-(?=grok-)/i, '') : raw
  let level = (effort || '').toLowerCase().replace(/^extra-high$/, 'xhigh')
  const encodedFast = cursor && /-fast$/i.test(base)
  if (encodedFast) base = base.slice(0, -5)
  const suffix = /-(none|minimal|low|medium|high|xhigh|max|ultra|persistent)(-thinking)?$/i.exec(base)
  if (
    suffix &&
    (cursor || level === suffix[1].toLowerCase() || (!level && /^(gpt|gemini|claude|grok)-/i.test(base)))
  ) {
    level = suffix[1].toLowerCase()
    base = base.slice(0, suffix.index) + (suffix[2] || '')
  }
  if (level === 'false') level = 'off'
  if (level === 'true') level = 'thinking'
  return { base, level, accelerated: fast ?? encodedFast }
}

export function modelItems(input: Usage[], catalog: ModelSpec[] = []) {
  const names = new Map<string, string>()
  const aliases = new Map<string, string>()
  const bases = new Map<string, string>()
  const order = new Map<string, number>()
  const byProvider = new Map<string, Set<string>>()
  const recorded = new Set<string>()
  function register(provider: string, raw: string, cursor: boolean, effort: string, fast: boolean | null) {
    const { base, level, accelerated } = parts(raw, cursor, effort, fast)
    const key = JSON.stringify([base, level, accelerated])
    if (!names.has(key)) {
      const label = [modelName(base)]
      if (level) label.push(levelName(level))
      if (accelerated) label.push('Fast')
      names.set(key, label.join(' · '))
      bases.set(key, base)
      order.set(key, levels.indexOf(level) * 2 + Number(accelerated))
      aliases.set(key, raw)
    } else if (!aliases.get(key)!.split('\n').includes(raw)) {
      aliases.set(key, aliases.get(key) + '\n' + raw)
    }
    if (!byProvider.has(provider)) byProvider.set(provider, new Set())
    byProvider.get(provider)!.add(key)
    return key
  }
  const rows = input.map((row) => {
    // Pi can use Cursor's model encoding without changing the executing agent.
    const cursor = row.cursorModel || cursorFormat(row.agent)
    const model = register(row.provider, row.model, cursor, row.effort, row.fast)
    recorded.add(model)
    return { ...row, rawModel: row.model, model }
  })
  for (const { provider, id, agent = '', efforts, fast } of catalog) {
    for (const level of efforts?.length ? efforts : ['']) {
      register(provider, id, cursorFormat(agent), level, false)
      if (fast) register(provider, id, cursorFormat(agent), level, true)
    }
  }
  const allowed = (key: string, providers?: string[]) =>
    !providers?.length || providers.some((p) => byProvider.get(p)?.has(key))
  function compatible(selection: string[], providers?: string[]) {
    return selection.filter((key) => names.has(key) && allowed(key, providers))
  }
  const collator = new Intl.Collator('en', { numeric: true, sensitivity: 'base' })
  const options = [...names.keys()].sort(
    (a, b) =>
      collator.compare(bases.get(a)!, bases.get(b)!) ||
      order.get(a)! - order.get(b)! ||
      collator.compare(names.get(a)!, names.get(b)!) ||
      a.localeCompare(b),
  )
  return { rows, names, bases, aliases, recorded, options, providers: [...byProvider.keys()], compatible }
}

export const singleModel = (filters: { model?: string[] }) => filters.model?.length === 1
export const isTiming = (key: string) => key === 'ttft' || key === 'tps'
export function trendMetric(filters: { model?: string[] }, metric: string) {
  return isTiming(metric) && !singleModel(filters) ? 'total' : metric
}
