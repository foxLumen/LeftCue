import {
  grouped,
  combineSmall,
  accumulate,
  totals,
  reading,
  orderRows,
  detailRows,
  compositionSummary,
  compositionAxis,
  axisSlices,
  partialReads,
  partialTurns,
  turnAverages,
  pricedCount,
  pricedTokens,
  pricingExceptions,
  referenceCount,
  inputBreakdown,
} from './statistics'
import { modelItems, isTiming as timing, singleModel, trendMetric } from './configuration'
import { directoryHints } from './directoryHints'
import markup from './analysis.html?raw'
import { overview } from './overview'
import { shortcuts, shortcutPeriod, inPeriod, periodBins } from './period'

// Keep model candidates separate from hour-level usage.
export function mountAnalysis(root, initialRows, today, historyStart, catalog, directoryPaths, onPeriod) {
  root.innerHTML = markup
  const events = new AbortController()
  const listen = (target, name, fn) => target.addEventListener(name, fn, { signal: events.signal })
  const ui = Object.fromEntries([...root.querySelectorAll('[data-ui]')].map((el) => [el.dataset.ui, el]))
  const dims = { provider: 'Provider', model: '模型', agent: 'Agent', dir: '工作目录' }
  const labels = {
    total: '总 Token',
    input: '总输入',
    cacheRate: '缓存命中率',
    output: '输出',
    sessions: '会话数',
    questions: '提问次数',
    calls: '用量记录',
    cost: '估算费用',
    ttft: '平均 TTFT',
    tps: '输出速度 TPS',
  }
  const isTurn = (m) => m === 'sessions' || m === 'questions'
  // Sessions may belong to several slices. Keep the composition additive.
  const tokenComposition = (m) => timing(m) || isTurn(m) || m === 'cacheRate' || m === 'cost'
  const shareMetric = (m) => (tokenComposition(m) ? 'total' : m)
  const short = { provider: 'Provider', model: '模型', agent: 'Agent', dir: '目录' }
  const icons = {
    edit: '<path d="m12.5 4.5 3 3m-13 10 4.7-1.1L17.3 6.3a2.1 2.1 0 0 0 0-3L16.7 2.7a2.1 2.1 0 0 0-3 0L3.6 12.8Z"/>',
    tag: '<path d="M2.5 3h7L18 11.5 11 18 2.5 9.5Z"/><circle cx="6.5" cy="6.7" r="1.1"/>',
    check: '<path d="m3 10 4.5 4.5L17 5"/>',
    line: '<path d="M2 15 7 9l4 3 7-8"/>',
    bar: '<path stroke-width="3" d="M4 17V9m6 8V3m6 14v-6"/>',
    pie: '<path d="M8 2a8 8 0 1 0 10 10H8Z"/><path d="M11 1.8V9h7.2a8.3 8.3 0 0 0-7.2-7.2Z"/>',
    donut:
      '<circle cx="10" cy="10" r="6.8" stroke-width="3.2" stroke-dasharray="28 3 9 3" transform="rotate(-90 10 10)"/>',
    horizontal: '<path stroke-width="3" d="M2 4h14M2 10h8M2 16h11"/>',
    arrow: '<path d="m5 8 5 5 5-5"/>',
    swap: '<path d="M2 6h16l-4-4m4 12H2l4 4"/>',
    folder:
      '<path d="M2 5a2 2 0 0 1 2-2h4l2 3h6a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2Z"/><path d="M2 9h16"/>',
    date: '<rect x="2" y="4" width="16" height="14" rx="3"/><path d="M6 2v4m8-4v4M2 9h16"/>',
    layers: '<path d="m2 6 8-4 8 4-8 4-8-4Zm0 4 8 4 8-4m-16 4 8 4 8-4"/>',
  }
  function icon(k, s = 15) {
    return (
      '<svg aria-hidden="true" width="' +
      s +
      '" height="' +
      s +
      '" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">' +
      icons[k] +
      '</svg>'
    )
  }
  const DAY = 86400000
  const pad = (n) => String(n).padStart(2, '0')
  const toDate = (d) => new Date(d * DAY)
  const iso = (d) => toDate(d).toISOString().slice(0, 10)
  const md = (d) => iso(d).slice(5).replace('-', '/')
  const toDay = (y, m, d) => Math.floor(Date.UTC(y, m, d) / DAY)
  const monthBase = (d, offset = 0) => {
    const dt = toDate(d)
    return toDay(dt.getUTCFullYear(), dt.getUTCMonth() + offset, 1)
  }
  const dateLabel = (d) => {
    const dt = toDate(d)
    return (
      (toDate(lastDay).getUTCFullYear() === dt.getUTCFullYear() ? '' : dt.getUTCFullYear() + ' 年 ') +
      (dt.getUTCMonth() + 1) +
      ' 月 ' +
      dt.getUTCDate() +
      ' 日'
    )
  }
  const periodName = ({ first, last, preset }) =>
    preset === 'hours' ? shortcuts.hours : dateLabel(first) + (first === last ? '' : ' 至 ' + dateLabel(last))
  let models = modelItems(initialRows, catalog),
    hints = directoryHints(directoryPaths),
    data = models.rows,
    lastDay = today,
    firstDay = historyStart
  const mini = overview(ui.mini)
  const validDay = (d) => Number.isInteger(d) && d >= 0 && d <= lastDay

  const grains = { hour: '时', day: '日', week: '周', month: '月', quarter: '季', year: '年' }
  let timeIndex = {}
  function bins({ first, last }, grain) {
    const key = first + '.' + last + '.' + grain
    if (timeIndex.key === key) return timeIndex.values
    const values = []
    for (let day = first; day <= last; ) {
      const date = toDate(day),
        y = date.getUTCFullYear(),
        m = date.getUTCMonth(),
        short = md(day),
        dayID = iso(day)
      if (grain === 'hour') {
        for (let hour = 0; hour < 24; hour++) {
          const label = (toDate(lastDay).getUTCFullYear() === y ? short : dayID) + ' ' + pad(hour) + ':00',
            desc = label + '–' + pad(hour + 1) + ':00'
          values.push({
            id: dayID + 'T' + pad(hour),
            day,
            hour,
            label,
            desc,
            end: day,
            test: (
              (d, h) => (r) =>
                r.day === d && r.hour === h
            )(day, hour),
          })
        }
        day++
        continue
      }
      let end = day,
        label = short,
        desc = dateLabel(day)
      if (grain === 'week') end = Math.min(last, day + 6 - ((date.getUTCDay() + 6) % 7))
      if (grain === 'month') end = Math.min(last, toDay(y, m + 1, 0))
      if (grain === 'quarter') end = Math.min(last, toDay(y, 3 * Math.floor(m / 3) + 3, 0))
      if (grain === 'year') end = Math.min(last, toDay(y + 1, 0, 0))
      if (grain === 'week') desc = short + (end === day ? '' : ' – ' + md(end))
      if (grain === 'month') desc = label = y + '-' + pad(m + 1)
      if (grain === 'quarter') desc = label = y + ' Q' + (Math.floor(m / 3) + 1)
      if (grain === 'year') desc = label = y + ' 年'
      const start = day
      values.push({
        id: grain + '-' + dayID,
        day,
        end,
        label,
        desc,
        test: (r) => r.day >= start && r.day <= end,
      })
      day = end + 1
    }
    timeIndex = { key, values }
    return values
  }
  const fmt = (v) => (v == null ? '—' : v.toLocaleString('en-US'))
  const sum = (rows, k) => rows.reduce((a, r) => a + r[k], 0)
  const uniques = (rows, k) => [...new Set(rows.map((r) => r[k]))]
  const percent = (n, d) =>
    !d
      ? '—'
      : n === 0
        ? '0%'
        : n === d
          ? '100%'
          : n / d < 0.0001
            ? '&lt;0.01%'
            : n / d > 0.99995
              ? '&gt;99.99%'
              : ((100 * n) / d).toFixed(2) + '%'
  const unit = (k) => (k === 'calls' ? ' 笔' : ' Token')
  const durationLabel = (ms) =>
    ms >= 1000 ? Number((ms / 1000).toFixed(2)) + ' s' : Number(ms.toFixed(1)) + ' ms'
  const sampleNote = (row, m) => {
    const count = m === 'ttft' ? row.ttftSamples : row.tpsSamples
    if (!count) return '无有效样本'
    const estimate = m === 'tps' && row.estimatedSamples
    return (
      fmt(count) +
      ' 个样本' +
      (!estimate ? '' : estimate === count ? ' · 估算' : ' · 含 ' + fmt(estimate) + ' 个估算')
    )
  }
  const money = (value) => {
    const symbol = state.currency === 'USD' ? '$' : '¥'
    if (value > 0 && value < 0.0001) return '＜' + symbol + '0.0001'
    const digits = value > 0 && value < 0.01 ? 4 : 2
    return (
      symbol + value.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
    )
  }
  const estimatedFX = (row) => (state.currency === 'USD' ? row.fxUsd : row.fxCny)
  function costNote(row, compact = false) {
    const priced = pricedCount(row, state.currency)
    if (!priced) return row.calls ? '暂无估价' : '暂无用量'
    const partial = priced < row.calls
    const note = compact
      ? partial
        ? '部分'
        : ''
      : '覆盖 ' + percent(pricedTokens(row, state.currency), row.total) + ' Token'
    const source = row.blended ? '含均价' : row.inferred ? '含近似价' : estimatedFX(row) ? '参考汇率' : ''
    return [note, source].filter(Boolean).join(' · ')
  }
  function pricingInfo(row) {
    return [
      '按 API 或平台公开价折算，不代表实际扣款。',
      row.localReference &&
        'DGX ' + fmt(row.localReference) + ' 笔按阿里云百炼北京同型号公开价估算，硬件成本另算。',
      row.reviewReference &&
        'ChatGPT 订阅的自动审批 ' +
          fmt(row.reviewReference) +
          ' 笔免费且不占额度，仅按 GPT-5.4 标准价折算参考价值。',
      row.composerReference &&
        'Composer 2（含 Fast）' + fmt(row.composerReference) + ' 笔按历史缓存读取参考价估算。',
      row.blended &&
        '无法识别路由时，Cursor 订阅取 Composer 2.5 与 Grok 4.6 的均价，Grok 订阅取 Grok 4.6 与 Grok 4.7 的均价。按单笔输入长度选标准档，缓存写入按普通输入计价。',
      row.inferred > (row.blended || 0) + referenceCount(row) && '含最新价格回推或其他近似估算。',
      estimatedFX(row) && '缺少当日汇率，采用参考汇率。',
    ]
      .filter(Boolean)
      .join('')
  }
  function costTip(row) {
    const calls = pricedCount(row, state.currency)
    const tokens = pricedTokens(row, state.currency)
    return (
      '<span>估算费用</span><b>' +
      metricText(row, 'cost') +
      '</b>' +
      '<span>笔数覆盖</span><b>' +
      percent(calls, row.calls) +
      '</b><small>' +
      fmt(calls) +
      ' / ' +
      fmt(row.calls) +
      ' 笔</small>' +
      '<span>Token 覆盖</span><b>' +
      percent(tokens, row.total) +
      '</b><small>' +
      fmt(tokens) +
      ' / ' +
      fmt(row.total) +
      ' Token</small>' +
      (row.blended ? '<span>按均价估算</span><b>' + fmt(row.blended) + ' 笔</b>' : '') +
      '<small class="ua-price-note">' +
      esc(pricingInfo(row)) +
      '</small>'
    )
  }
  function priceDetails(row, items) {
    ui.pricing.hidden = state.metric !== 'cost' || !row.calls
    if (ui.pricing.hidden) return
    const priced = pricedCount(row, state.currency)
    const missing = row.calls - priced
    const references = referenceCount(row)
    ui.pricingSummary.innerHTML = [
      '计价明细',
      '笔数覆盖 ' + percent(priced, row.calls),
      'Token 覆盖 ' + percent(pricedTokens(row, state.currency), row.total),
      missing && fmt(missing) + ' 笔未计价',
      row.blended && fmt(row.blended) + ' 笔按均价',
      references && fmt(references) + ' 笔按参考价',
    ]
      .filter(Boolean)
      .join(' · ')
    ui.pricingInfo.textContent = pricingInfo(row)
    const models = pricingExceptions(items, state.currency)
    ui.pricingGrid.innerHTML = models.length
      ? '<table aria-label="未计价、均价与参考价明细"><thead><tr><th>Provider</th><th>原始模型</th><th>未计价笔数</th><th>未计价 Token</th><th>均价笔数</th>' +
        (references ? '<th>参考价笔数</th>' : '') +
        '</tr></thead><tbody>' +
        models
          .map(
            (m) =>
              '<tr><td>' +
              esc(m.provider || '未识别') +
              '</td><td>' +
              esc(m.model || '未识别') +
              '</td><td>' +
              fmt(m.calls) +
              '</td><td>' +
              fmt(m.tokens) +
              '</td><td>' +
              fmt(m.blended) +
              '</td>' +
              (references ? '<td>' + fmt(m.references ?? 0) + '</td>' : '') +
              '</tr>',
          )
          .join('') +
        '</tbody></table>'
      : ''
  }
  function turnNote(row, metric) {
    if (!row.turnsKnown) return '暂无提问信息'
    if (metric === 'sessions' && row.missingSession)
      return (row.sessionIds?.size ? '部分覆盖 · ' : '') + fmt(row.missingSession) + ' 次缺少会话标识'
    if (row.turnsUnknown)
      return '部分覆盖 · ' + fmt(row.turnsKnown) + '/' + fmt(row.turnsKnown + row.turnsUnknown)
    return metric === 'sessions' ? '有提问的独立会话' : '仅统计用户发起'
  }
  function turnTip(row) {
    const avg = turnAverages(row, state.currency)
    const lines = [
      ['会话数', metricText(row, 'sessions', true)],
      ['提问次数', metricText(row, 'questions', true)],
    ]
    if (avg.questionsPerSession != null)
      lines.push(['每会话提问', fmt(Number(avg.questionsPerSession.toFixed(2))) + ' 次'])
    if (avg.tokensPerQuestion != null)
      lines.push(['每次提问消耗', fmt(Number(avg.tokensPerQuestion.toFixed(2))) + ' Token'])
    if (avg.costPerQuestion != null) lines.push(['每次提问估算费用', money(avg.costPerQuestion)])
    if (avg.costPerSession != null) lines.push(['每会话估算费用', money(avg.costPerSession)])
    return (
      lines.map(([label, value]) => '<span>' + label + '</span><b>' + value + '</b>').join('') +
      '<small>只统计用户发起的提问，跨分组的会话在合计中去重。</small>' +
      (row.turnsUnknown
        ? '<small>可判断提问的事件占 ' +
          fmt(row.turnsKnown) +
          '/' +
          fmt(row.turnsKnown + row.turnsUnknown) +
          '。</small>'
        : '') +
      (row.missingSession ? '<small>' + fmt(row.missingSession) + ' 次提问缺少会话标识。</small>' : '') +
      (lines.length > 2 ? '<small>均值按所选范围的合计计算。</small>' : '')
    )
  }
  function metricText(row, m, explain = false) {
    if (m === 'cacheRate') return cacheRate(row, explain)
    const v = reading(row, m, state.currency)
    if (v == null) return '—'
    if (isTurn(m)) return fmt(v) + (explain && partialTurns(row, m) ? ' · 部分' : '')
    if (m === 'cost') {
      const note = explain && costNote(row, true)
      return money(v) + (note ? ' · ' + note : '')
    }
    if (m === 'ttft') return durationLabel(v)
    if (m === 'tps')
      return (
        (v < 0.01 ? '＜0.01' : Number(v.toFixed(2))) +
        ' tok/s' +
        (explain && row.estimatedSamples
          ? row.estimatedSamples === row.tpsSamples
            ? ' · 估算'
            : ' · 含估算'
          : '')
      )
    return fmt(v)
  }
  const seriesLabel = (row, m) => metricText(row, m, true) + (tokenComposition(m) ? '' : unit(m))
  const cacheRate = (row, explain = true) =>
    percent(row.cached, row.cacheInput) + (explain && partialReads(row) ? ' · 部分' : '')
  function cacheCoverage(row) {
    if (!row.cacheReadCalls) return '无缓存读取数据'
    if (partialReads(row)) return '部分覆盖 · ' + fmt(row.cacheReadCalls) + '/' + fmt(row.calls) + ' 笔'
    return !row.cacheInput ? '无有效输入' : '覆盖 ' + fmt(row.cacheReadCalls) + ' 笔'
  }
  const itemName = (dim, key) => (dim === 'model' ? (models.names.get(key) ?? key) : key)
  const pairName = (p) => itemName(state.row, p.x) + ' × ' + itemName(state.col, p.y)
  let filterChoices = {}
  const providerCounts = new Map()
  function countSources(rows, filters, slot) {
    const { provider, ...other } = filters
    providerCounts.clear()
    for (const row of rows) {
      if (slot && !slot.test(row)) continue
      if (!matchesFilters(row, other)) continue
      providerCounts.set(row.provider, (providerCounts.get(row.provider) || 0) + row.calls)
    }
  }
  const providerOrder = [
    'ChatGPT 订阅',
    'OpenAI API',
    'Google 订阅',
    'Gemini API',
    'DeepSeek 账号',
    'DeepSeek 订阅',
    'DeepSeek API',
    'Cursor 订阅',
    'Grok 订阅',
    'Grok API',
    'DGX 本地',
  ]
  const providerRank = (s) => (providerOrder.includes(s) ? providerOrder.indexOf(s) : 100)
  function reindex() {
    filterChoices = Object.fromEntries(Object.keys(dims).map((dim) => [dim, uniques(data, dim)]))
    filterChoices.provider = models.providers.sort((a, b) => providerRank(a) - providerRank(b))
    filterChoices.model = models.options
    for (const d of ['agent', 'dir']) {
      const rank = new Map()
      for (const r of data) rank.set(r[d], (rank.get(r[d]) || 0) + r.total)
      filterChoices[d].sort((a, b) => rank.get(b) - rank.get(a))
    }
  }
  const esc = (value) =>
    String(value)
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;')
      .replaceAll("'", '&#39;')
  const titleAttr = (text) => (text ? ' title="' + esc(text) + '"' : '')
  const quickPeriod = (preset) => shortcutPeriod(preset, lastDay, firstDay, new Date().getHours())
  function fresh() {
    return {
      period: quickPeriod('recent'),
      grain: 'hour',
      viewport: null,
      slot: '',
      row: 'dir',
      col: 'model',
      metric: 'total',
      currency: 'CNY',
      filters: {},
      select: {},
      trend: 'bar',
      shape: 'donut',
      cut: 1,
      expanded: {},
      page: 1,
      size: 5,
      table: 'all',
      subtotal: false,
      sort: '',
      direction: 'desc',
    }
  }
  let state = fresh()

  const validDim = (k) => Object.keys(dims).includes(k)
  function reconcileModels(filters) {
    if (!filters.model) return
    filters.model = models.compatible(filters.model, filters.provider)
    if (!filters.model.length) delete filters.model
  }
  function restore(old, previousHints) {
    const s = fresh()
    if (!old) return s
    if (Object.hasOwn(shortcuts, old.period?.preset)) s.period = quickPeriod(old.period.preset)
    else if (validDay(old.period?.first) && validDay(old.period?.last) && old.period.first <= old.period.last)
      s.period = { first: old.period.first, last: old.period.last }
    if (Object.keys(grains).includes(old.grain)) s.grain = old.grain
    const samePeriod = ['first', 'last', 'firstHour', 'lastHour'].every(
      (key) => old.period?.[key] === s.period[key],
    )
    if (samePeriod) {
      if (old.slot && periodBins(bins(s.period, s.grain), s.period).some((bin) => bin.id === old.slot))
        s.slot = old.slot
      if (Array.isArray(old.viewport) && old.viewport.length === 2 && old.viewport.every(Number.isFinite))
        s.viewport = [...old.viewport]
    }
    if (validDim(old.row) && validDim(old.col) && old.row !== old.col) {
      s.row = old.row
      s.col = old.col
    }
    if (old.currency === 'USD') s.currency = 'USD'
    if (old.metric !== 'calls' && Object.keys(labels).includes(old.metric)) s.metric = old.metric
    else if (old.metric === 'cached') s.metric = 'cacheRate'
    s.select = {}
    s.filters = {}
    const rows = data
    const remapDirectory = hints.remap(previousHints)
    for (const dim of Object.keys(dims)) {
      const restoreKey = (key) => (dim === 'dir' ? remapDirectory(key) : key)
      const valid = uniques(rows, dim),
        selection = restoreKey(old.select?.[dim]),
        rawFilter = old.filters?.[dim]
      if ([s.row, s.col].includes(dim) && valid.includes(selection)) s.select[dim] = selection
      const items = [...new Set(Array.isArray(rawFilter) ? rawFilter : [rawFilter])]
        .map(restoreKey)
        .filter((v) => filterChoices[dim].includes(v))
      if (items.length) s.filters[dim] = items
    }
    reconcileModels(s.filters)
    s.trend = old.trend === 'bar' ? 'bar' : 'line'
    if (['pie', 'donut', 'horizontal'].includes(old.shape)) s.shape = old.shape
    if ([0, 0.5, 1].includes(old.cut)) s.cut = old.cut
    for (const side of ['left', 'right']) {
      const { base, other } = compositionAxis(side, s)
      const previous = old.expanded?.[side]
      const expanded = base && other === 'dir' ? remapDirectory(previous) : previous
      if (expanded === (base || '筛选总量')) s.expanded[side] = expanded
    }
    if (old.expanded?.total === '筛选总量') s.expanded.total = '筛选总量'
    if ([5, 10, 20].includes(old.size)) s.size = old.size
    if (ledgerMetrics.includes(old.sort)) {
      s.sort = old.sort
      s.direction = old.direction === 'asc' ? 'asc' : 'desc'
    }
    if (old.table === 'selected' && s.select[s.row] && s.select[s.col]) s.table = 'selected'
    s.subtotal = old.subtotal === true
    if (samePeriod && Number.isInteger(old.page) && old.page > 0) s.page = old.page
    return s
  }
  // Persist only presentational preferences. Datasets and local paths stay out of web storage.
  function save() {
    try {
      localStorage.setItem(
        'leftcue-view',
        JSON.stringify({
          grain: state.grain,
          currency: state.currency,
          trend: state.trend,
          shape: state.shape,
          cut: state.cut,
          size: state.size,
          row: state.row,
          col: state.col,
        }),
      )
    } catch {}
  }
  const pickers = new Map()
  let menu = null
  function optionPath(field, value) {
    if (!value) return ''
    if (field === 'focus-total') return hints.pair(state, pairsNow[value])
    const dim = field === 'focus-left' ? state.row : field === 'focus-right' ? state.col : field
    return hints.path(dim, value)
  }
  function picker(field, desc, values, current, extra = '', on = false, locked = false) {
    if (validDim(field)) {
      const active = current.length > 0
      const name = dims[field]
      const all = '全部' + (['Provider', 'Agent'].includes(name) ? ' ' : '') + name
      const display = current.map((v) => values.find(([id]) => id === v)?.[1] || v)
      const title = active ? display.join('、') : all
      const summary =
        active && display.length > 1 && name === 'Provider'
          ? name
          : display.length <= 2
            ? title
            : display.slice(0, 2).join('、') + ' 等'
      const count = current.length > 1 ? '<small class="ua-n">' + current.length + '</small>' : ''
      pickers.set(field, { desc, values, current: [...current], multi: true, all })
      return (
        '<button type="button" class="ua-picker" data-pick="' +
        field +
        '" data-on="' +
        active +
        '" aria-haspopup="listbox" aria-expanded="false" aria-label="' +
        desc +
        '，多选，' +
        esc(title) +
        '"' +
        titleAttr(hints.selection(field, current)) +
        '>' +
        extra +
        '<span class="ua-label">' +
        esc(summary) +
        '</span>' +
        count +
        icon('arrow', 13) +
        '</button>'
      )
    }
    const chosen = values.find((x) => x[0] === current) || values[0]
    if (!locked && !['size', 'cut', 'detailTime'].includes(field)) {
      pickers.set(field, { desc, values, current: chosen[0] })
      return (
        '<button type="button" class="ua-picker" data-pick="' +
        field +
        '" data-on="' +
        on +
        '" aria-haspopup="listbox" aria-expanded="false" aria-label="' +
        desc +
        '，' +
        esc(chosen[1]) +
        '"' +
        titleAttr(optionPath(field, chosen[0])) +
        '>' +
        extra +
        '<span class="ua-label">' +
        esc(chosen[1]) +
        '</span>' +
        icon('arrow', 13) +
        '</button>'
      )
    }
    const options = values
      .map(
        ([id, text]) =>
          '<option value="' +
          esc(id) +
          '"' +
          (id === current ? ' selected' : '') +
          '>' +
          esc(text) +
          '</option>',
      )
      .join('')
    return (
      '<label class="ua-picker" data-on="' +
      on +
      '" data-single="' +
      locked +
      '">' +
      extra +
      '<span aria-hidden="true" class="ua-label">' +
      esc(chosen[1]) +
      '</span>' +
      (locked ? '' : icon('arrow', 13)) +
      '<select aria-label="' +
      desc +
      '" data-field="' +
      field +
      '"' +
      (locked ? ' disabled' : '') +
      '>' +
      options +
      '</select></label>'
    )
  }
  function closePicker(restoreFocus = false) {
    if (!menu) return
    const { trigger } = menu
    menu = null
    ui.menu.hidden = true
    ui.search.value = ''
    ui.search.removeAttribute('aria-activedescendant')
    ui.results.innerHTML = ''
    trigger.setAttribute('aria-expanded', 'false')
    if (restoreFocus) trigger.focus({ preventScroll: true })
  }
  function positionPicker() {
    const active = menu
    if (!active) return
    const panel = ui.menu
    const b = active.trigger.getBoundingClientRect(),
      frame = root.getBoundingClientRect()
    const min = active.field === 'model' ? 324 : active.field === 'provider' ? 296 : 238
    const width = Math.min(Math.max(b.width, min), frame.width - 24)
    const left = Math.max(10, Math.min(b.left - frame.left - 1, frame.width - width - 12))
    panel.style.width = width + 'px'
    panel.style.left = left + 'px'
    const height = panel.offsetHeight
    const roomBelow = Math.min(frame.bottom, window.innerHeight) - b.bottom
    if (active.above == null)
      active.above = roomBelow < height + 10 && b.top - Math.max(0, frame.top) > height + 10
    panel.style.top =
      Math.max(
        6,
        Math.min(
          frame.height - height - 6,
          active.above ? b.top - frame.top - height - 6 : b.bottom - frame.top + 4,
        ),
      ) + 'px'
  }
  function activateOption(index, scroll = true) {
    if (!menu) return
    const list = ui.results
    if (list.children[menu.index]) list.children[menu.index].dataset.active = 'false'
    menu.index = index
    const option = list.children[index]
    if (!option) {
      ui.search.removeAttribute('aria-activedescendant')
      return
    }
    option.dataset.active = 'true'
    ui.search.setAttribute('aria-activedescendant', option.id)
    if (!scroll) return
    if (option.offsetTop < list.scrollTop) list.scrollTop = option.offsetTop
    else if (option.offsetTop + option.offsetHeight > list.scrollTop + list.clientHeight)
      list.scrollTop = option.offsetTop + option.offsetHeight - list.clientHeight
  }
  const normalized = (s) =>
    s
      .normalize('NFKC')
      .toLowerCase()
      .replace(/[\s·]+/gu, '')
  function filterMenu(preserve = false) {
    if (!menu) return
    const previousScroll = ui.results.scrollTop
    const tokens = ui.search.value.trim().split(/\s+/u).map(normalized)
    const entries = menu.values.filter(([value, name]) => {
      const label = normalized(name)
      const alias = normalized(models.aliases.get(value) || '')
      return tokens.every((q) => label.includes(q) || alias.includes(q))
    })
    menu.entries = entries
    ui.count.textContent = entries.length + ' 项'
    ui.results.innerHTML = entries.length
      ? entries
          .map(([value, name, meta], i) => {
            const chosen = menu.multi ? menu.current.includes(value) : value === menu.current
            const check = menu.multi ? '<i aria-hidden="true">' + icon('check', 13) + '</i>' : ''
            const count =
              menu.field === 'provider'
                ? '<small class="ua-samplecount">' + fmt(providerCounts.get(value) || 0) + ' 笔</small>'
                : meta
                  ? '<small class="acc-meta">' + esc(meta) + '</small>'
                  : ''
            return (
              '<button type="button" role="option" aria-selected="' +
              chosen +
              '" id="usage-item-' +
              i +
              '" data-opt="' +
              i +
              '"' +
              titleAttr(optionPath(menu.field, value)) +
              '>' +
              check +
              '<span>' +
              esc(name) +
              '</span>' +
              count +
              (!menu.multi && chosen ? icon('check', 15) : '') +
              '</button>'
            )
          })
          .join('')
      : '<div class="ua-missing" role="status">没有匹配项</div>'
    if (menu.field === 'slot') ui.chosen.textContent = state.slot ? '已选 1 项' : '全部时段'
    if (menu.multi)
      ui.chosen.textContent = menu.current.length ? '已选 ' + menu.current.length + ' 项' : menu.all
    positionPicker()
    ui.results.scrollTop = preserve ? previousScroll : 0
    const i = preserve
      ? menu.index
      : ui.search.value.trim()
        ? 0
        : menu.multi
          ? -1
          : entries.findIndex(([id]) => id === menu.current)
    activateOption(entries.length ? Math.min(entries.length - 1, i) : -1, !preserve)
  }
  function openPicker(trigger) {
    const field = trigger.dataset.pick,
      wasOpen = menu?.trigger === trigger
    closePicker()
    if (wasOpen || !pickers.has(field)) return
    menu = { ...pickers.get(field), field, trigger, index: -1, entries: [] }
    trigger.setAttribute('aria-expanded', 'true')
    ui.menu.hidden = false
    ui.multi.hidden = !menu.multi && field !== 'slot'
    ui.menuReset.textContent = field === 'slot' ? '重置时段' : '重置'
    if (field === 'slot') ui.chosen.textContent = state.slot ? '已选 1 项' : '全部时段'
    ui.results.setAttribute('aria-multiselectable', String(!!menu.multi))
    const label =
      {
        slot: '时段',
        row: '第一维度',
        col: '第二维度',
        'focus-left': dims[state.row],
        'focus-right': dims[state.col],
        'focus-total': '组合',
      }[field] || dims[field]
    ui.search.placeholder =
      field === 'slot'
        ? '搜索日期或时段'
        : field === 'provider'
          ? '搜索 Provider 或方式'
          : '搜索' + (label === 'Agent' || label === 'Provider' ? ' ' : '') + label
    ui.search.setAttribute('aria-label', ui.search.placeholder)
    if (field === 'model') ui.search.placeholder = '搜索模型、档位或 Fast'
    ui.results.setAttribute('aria-label', menu.desc)
    ui.search.value = ''
    filterMenu()
    ui.search.focus({ preventScroll: true })
  }
  function updateMulti(values) {
    if (!menu?.multi) return
    const field = menu.field
    const filters = state.filters
    if (values.length) filters[field] = values
    else delete filters[field]
    if (field === 'provider') reconcileModels(filters)
    resetPage()
    draw(true)
    menu.values = pickers.get(field).values
    menu.current = [...values]
    menu.trigger = root.querySelector('[data-pick="' + field + '"]')
    menu.trigger.setAttribute('aria-expanded', 'true')
    filterMenu(true)
    ui.search.focus({ preventScroll: true })
    save()
  }
  function chooseOption(index) {
    const entry = menu?.entries[index]
    if (!entry) return
    const { trigger, field } = menu
    if (menu.multi) {
      const value = entry[0]
      menu.index = index
      updateMulti(
        menu.current.includes(value) ? menu.current.filter((v) => v !== value) : [...menu.current, value],
      )
      return
    }
    closePicker()
    applyField(field, entry[0], trigger)
    root.querySelector('[data-pick="' + field + '"]')?.focus({ preventScroll: true })
  }
  listen(root, 'input', (event) => {
    if (event.target === ui.search) filterMenu()
  })
  listen(root, 'pointermove', (event) => {
    const el = menu && event.target.closest('[data-opt]')
    if (el && event.pointerType !== 'touch') activateOption(Number(el.dataset.opt), false)
  })
  listen(root, 'keydown', (event) => {
    if (event.isComposing || event.keyCode === 229) return
    if (!menu) {
      if (event.target.dataset.pick && ['ArrowDown', 'ArrowUp'].includes(event.key)) {
        event.preventDefault()
        openPicker(event.target)
      }
      return
    }
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      closePicker(true)
      return
    }
    if (event.key === 'Tab' && (menu.multi || menu.field === 'slot')) {
      if (event.target === ui.search && !event.shiftKey) {
        event.preventDefault()
        ui.multi.querySelector('[data-multi=reset]').focus()
        return
      }
      if (event.target.dataset.multi === 'reset' && event.shiftKey) {
        event.preventDefault()
        ui.search.focus()
        return
      }
      if (event.target.dataset.multi === 'reset' || (event.target.dataset.multi === 'done' && event.shiftKey))
        return
    }
    if (event.key === 'Tab') {
      closePicker(true)
      return
    }
    if (event.target !== ui.search) return
    if (event.key === 'Enter') {
      event.preventDefault()
      chooseOption(menu.index)
    }
    if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && menu.entries.length) {
      event.preventDefault()
      const n = menu.entries.length
      const up = event.key === 'ArrowUp'
      activateOption(menu.index < 0 ? (up ? n - 1 : 0) : (menu.index + (up ? -1 : 1) + n) % n)
    }
  })
  for (const type of ['pointerdown', 'focusin'])
    listen(root, type, (event) => {
      if (menu && !ui.menu.contains(event.target) && !menu.trigger.contains(event.target)) closePicker()
    })
  listen(window, 'resize', positionPicker)
  const match = (item, selection) => Object.entries(selection).every(([dim, value]) => item[dim] === value)
  const matchesFilters = (item, filters) =>
    Object.entries(filters).every(([dim, values]) => !values.length || values.includes(item[dim]))
  function switches(key, choices) {
    return Object.entries(choices)
      .map(
        ([code, label]) =>
          '<button type="button" data-' +
          key +
          '="' +
          code +
          '" aria-pressed="' +
          (state[key] === code) +
          '">' +
          (icons[code] ? icon(code, 14) : '') +
          label +
          '</button>',
      )
      .join('')
  }
  let calendar = null
  function renderPeriod() {
    const { first, last, preset, firstHour } = state.period
    const dates = periodName(state.period)
    const detail =
      preset === 'hours'
        ? md(first) + ' ' + pad(firstHour) + ':00 至今'
        : first !== last
          ? '共 ' + (last - first + 1) + ' 天'
          : ''
    let box = ''
    if (calendar) {
      const start = calendar.start
      const hint = start ? dateLabel(start) + ' · 直接确定，或再选结束日期' : '选择日期'
      const quick = Object.entries(shortcuts)
        .map(
          ([key, label]) =>
            `<button type="button" data-cal="${key}" aria-pressed="${!start && preset === key}">${label}</button>`,
        )
        .join('')
      const week = Array.from('一二三四五六日', (v) => '<small>' + v + '</small>').join('')
      const month = calendar.month,
        dt = toDate(month),
        next = monthBase(month, 1),
        offset = (dt.getUTCDay() + 6) % 7
      const days = Array.from({ length: next - month }, (_, i) => {
        const d = month + i,
          valid = validDay(d)
        const selected = start ? d === start : d >= first && d <= last
        const fill = !selected ? '' : start || d === first || d === last ? 'edge' : 'mid'
        return (
          '<button type="button" data-date="' +
          d +
          '" data-fill="' +
          fill +
          '" aria-label="' +
          dateLabel(d) +
          '" aria-pressed="' +
          selected +
          '"' +
          (valid ? '' : ' disabled') +
          '>' +
          (i + 1) +
          '</button>'
        )
      }).join('')
      box =
        '<div class="cal-box" role="dialog" aria-label="统计日期"><div class="cal-shortcuts" role="group" aria-label="快捷日期">' +
        quick +
        '</div><div class="cal-head"><button type="button" data-cal="prev" aria-label="上个月"' +
        (month <= 0 ? ' disabled' : '') +
        '>‹</button><strong>' +
        dt.getUTCFullYear() +
        ' 年 ' +
        (dt.getUTCMonth() + 1) +
        ' 月</strong><button type="button" data-cal="next" aria-label="下个月"' +
        (next > lastDay ? ' disabled' : '') +
        '>›</button></div><span class="cal-hint" aria-live="polite">' +
        hint +
        '</span><div class="cal-grid">' +
        week +
        '<span></span>'.repeat(offset) +
        days +
        '</div><div class="cal-bottom"><button type="button" data-cal="cancel">取消</button><button type="button" data-cal="apply"' +
        (start ? '' : ' disabled') +
        '>确定</button></div></div>'
    }
    ui.period.innerHTML =
      '<button class="ua-dates" type="button" data-cal="toggle" aria-haspopup="dialog" aria-expanded="' +
      !!calendar +
      '" aria-label="统计日期，' +
      dates +
      '">' +
      icon('date', 15) +
      dates +
      (detail ? '<small>' + detail + '</small>' : '') +
      icon('arrow', 13) +
      '</button>' +
      box
    if (calendar?.start) {
      const days = ui.period.querySelectorAll('[data-date]:not(:disabled)')
      const preview = (d) =>
        days.forEach((day) => {
          const n = Number(day.dataset.date),
            start = calendar?.start
          day.dataset.fill =
            n === start || n === d ? 'edge' : n > Math.min(start, d) && n < Math.max(start, d) ? 'mid' : ''
        })
      days.forEach((day) => {
        day.onmouseenter = day.onfocus = () => preview(Number(day.dataset.date))
        day.onmouseleave = day.onblur = () => preview(calendar?.start)
      })
    }
  }
  function setDates(a, b) {
    if (!validDay(a) || !validDay(b)) return
    setPeriod({ first: Math.min(a, b), last: Math.max(a, b) })
  }
  let hourTimer = 0
  function scheduleHour() {
    clearTimeout(hourTimer)
    if (state.period.preset !== 'hours') return
    const next = new Date()
    next.setHours(next.getHours() + 1, 0, 0, 0)
    hourTimer = setTimeout(() => {
      // The app refreshes the day and its history together after midnight.
      const now = new Date()
      if (
        lastDay === toDay(now.getFullYear(), now.getMonth(), now.getDate()) &&
        state.period.lastHour !== now.getHours()
      ) {
        stopTap()
        state = restore(state)
        draw()
      }
      scheduleHour()
    }, next.getTime() - Date.now())
  }
  function setPeriod(period) {
    state.period = period
    onPeriod?.(period)
    scheduleHour()
    if (period.first === period.last || period.preset === 'hours') state.grain = 'hour'
    stopTap()
    clearTimeout(saveTimer)
    state.slot = ''
    state.viewport = null
    resetPage()
    calendar = null
    draw()
    save()
  }
  function calendarAction(btn) {
    const { cal, date } = btn.dataset
    const keyboard = btn.matches(':focus-visible')
    if (Object.hasOwn(shortcuts, cal)) setPeriod(quickPeriod(cal))
    else if (cal === 'apply' && calendar?.start) setDates(calendar.start, calendar.start)
    else if (calendar && (cal === 'prev' || cal === 'next')) {
      calendar.month = monthBase(calendar.month, cal === 'prev' ? -1 : 1)
      renderPeriod()
      if (keyboard) ui.period.querySelector('[data-cal="' + cal + '"]')?.focus({ preventScroll: true })
      return
    } else if (date && calendar) {
      const d = Number(date)
      if (calendar.start) setDates(calendar.start, d)
      else {
        calendar.start = d
        renderPeriod()
      }
    } else {
      if (cal === 'cancel' || (cal === 'toggle' && calendar)) calendar = null
      else calendar = { start: null, month: monthBase(state.period.last) }
      renderPeriod()
    }
    if (keyboard) {
      const next = calendar
        ? '[data-date="' + (calendar.start ?? state.period.first) + '"]'
        : '[data-cal="toggle"]'
      ui.period.querySelector(next)?.focus({ preventScroll: true })
    }
  }
  function dismissCalendar(focus) {
    if (!calendar) return
    calendar = null
    renderPeriod()
    if (focus) ui.period.querySelector('[data-cal="toggle"]')?.focus({ preventScroll: true })
  }
  listen(root, 'keydown', (e) => {
    if (e.key === 'Escape' && calendar) {
      e.preventDefault()
      dismissCalendar(true)
    }
  })
  listen(root, 'pointerdown', (e) => {
    if (calendar && !ui.period.contains(e.target)) dismissCalendar(false)
  })
  listen(root, 'focusin', (e) => {
    if (calendar && !ui.period.contains(e.target)) dismissCalendar(false)
  })
  const clamp = (n, lo, hi) => Math.max(lo, Math.min(hi, n))
  function scaleMax(value) {
    if (!value) return 1
    const step = 10 ** Math.floor(Math.log10(value))
    return [1, 1.2, 1.6, 2, 2.5, 3, 4, 5, 6, 8, 10]
      .map((n) => (state.metric === 'cost' ? n * step : Math.ceil(n * step)))
      .find((t) => t >= value)
  }
  const scaleLabel = (n) =>
    n >= 1e8 ? Number((n / 1e8).toFixed(3)) + '亿' : n >= 1e4 ? Number((n / 1e4).toFixed(3)) + '万' : fmt(n)
  function seriesFor(input, period, grain, k) {
    const list = bins(period, grain)
    accumulate(list, input, period.first, period.last, k, state.currency)
    return periodBins(list, period)
  }
  let graph = null,
    moveFrame = 0,
    saveTimer = 0,
    clickTimer = 0,
    hover = -1
  const minSpan = (n) => Math.min(n, state.grain === 'hour' ? 6 : 2)
  function clipWindow(start, span, n) {
    const length = clamp(span, minSpan(n), n)
    return [clamp(start, 0, n - length), length]
  }
  const extent = () => state.viewport || [0, graph.list.length]
  const locateBin = (f) => clamp(Math.floor(extent()[0] + extent()[1] * f), 0, graph.list.length - 1)
  const readView = () => {
    const a = graph.list[locateBin(0)],
      b = graph.list[locateBin(0.999999999)]
    if (state.grain === 'hour')
      return a.label + ' – ' + (a.day === b.day ? '' : md(b.day) + ' ') + pad(b.hour + 1) + ':00'
    return a.label + ' – ' + b.label
  }
  function inputTip(row) {
    const { parts, residual } = inputBreakdown(row)
    const lines = parts.map(({ label, value, count }) => {
      const partial = count > 0 && count < row.calls
      const note = partial ? ' · 部分 ' + fmt(count) + '/' + fmt(row.calls) + ' 笔' : ''
      return '<span>' + label + note + '</span><b>' + fmt(value) + '</b>'
    })
    if (residual != null)
      lines.push(
        '<span>未命中输入</span><b>' + fmt(residual) + '</b><small>未命中输入含可能的缓存写入</small>',
      )
    return '<span>总输入</span><b>' + fmt(row.input) + '</b>' + lines.join('')
  }
  let inputAnchor
  function hideInput() {
    inputAnchor?.removeAttribute('aria-describedby')
    inputAnchor = null
    ui.inputTip.hidden = true
  }
  function placeInput() {
    if (!inputAnchor) return
    const rect = inputAnchor.getBoundingClientRect()
    if (rect.bottom < 0 || rect.top > window.innerHeight || !rect.width) return hideInput()
    const tip = ui.inputTip
    const x = rect.left + (rect.width - tip.offsetWidth) / 2
    const above = rect.top - tip.offsetHeight - 6
    const y = above >= 6 ? above : rect.bottom + 6
    tip.style.left = clamp(x, 6, window.innerWidth - tip.offsetWidth - 6) + 'px'
    tip.style.top = clamp(y, 6, window.innerHeight - tip.offsetHeight - 6) + 'px'
  }
  function wireTip(button, row, render = inputTip) {
    const show = () => {
      const data = row || (graph?.list.length === 1 ? graph.list[0] : null)
      if (!data) return
      hideInput()
      const tip = ui.inputTip
      tip.innerHTML = render(data)
      tip.hidden = false
      inputAnchor = button
      button.setAttribute('aria-describedby', tip.id)
      placeInput()
    }
    button.onpointerenter = (e) => {
      if (e.pointerType !== 'touch') show()
    }
    button.addEventListener('pointerleave', (e) => {
      if (inputAnchor === button && e.pointerType !== 'touch' && !button.matches(':focus-visible'))
        hideInput()
    })
    button.addEventListener('focus', () => {
      if (button.matches(':focus-visible')) show()
    })
    button.addEventListener('blur', () => {
      if (inputAnchor === button) hideInput()
    })
    if (!button.dataset.metric) {
      button.onclick = (e) => {
        e.stopPropagation()
        show()
      }
    }
    button.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') hideInput()
    })
  }
  listen(document, 'pointerdown', (e) => {
    if (inputAnchor && !inputAnchor.contains(e.target)) hideInput()
  })
  // Keyboard navigation may scroll a table cell into view just after focus.
  const onScroll = () => {
    if (!inputAnchor) return
    if (inputAnchor.matches(':focus-visible')) placeInput()
    else hideInput()
  }
  listen(ui.matrix, 'scroll', onScroll)
  listen(window, 'scroll', onScroll)
  listen(window, 'resize', hideInput)
  function trendTip(row) {
    return graph.k === 'cost' ? costTip(row) : isTurn(graph.k) ? turnTip(row) : inputTip(row)
  }
  function readPoint() {
    if (inputAnchor && ui.reading.contains(inputAnchor)) hideInput()
    const { list, k, active, summary, ceiling } = graph
    const point = list[hover]
    const b = point || active
    ui.probe.hidden = !point
    if (!b) {
      ui.reading.innerHTML =
        '全部时段 ' +
        (tokenComposition(k) ? labels[k] : '') +
        ' <strong>' +
        seriesLabel(summary, k) +
        '</strong>'
      return
    }
    ui.reading.innerHTML =
      '<span class="ua-point-time">' +
      (b === active ? '已选 · ' : '') +
      b.desc +
      '</span>' +
      trendMetrics()
        .map((m) => {
          if (m === 'input' && !point)
            return '<button type="button" data-input>总输入 <strong>' + fmt(b.input) + '</strong></button>'
          return (
            '<span' +
            (timing(m) ? ' title="' + sampleNote(b, m) + '"' : '') +
            '>' +
            labels[m] +
            ' <strong>' +
            metricText(b, m, true) +
            '</strong></span>'
          )
        })
        .join('') +
      (point ? '<span class="ua-sr">' + trendTip(point) + '</span>' : '')
    if (!point) {
      wireTip(ui.reading.querySelector('[data-input]'), b)
      return
    }
    const [start, span] = extent()
    const width = ui.probe.clientWidth
    const x = clamp(((hover + 0.5 - start) * width) / span, 0, width)
    ui.probe.dataset.missing = String(point.value == null)
    const y = ui.probe.clientHeight * (point.value == null ? 0.55 : 1 - point.value / ceiling)
    ui.probe.style.setProperty('--point-x', x + 'px')
    ui.probe.style.setProperty('--point-y', y + 'px')
    const tip = ui.pointTip
    tip.innerHTML =
      isTurn(k) || k === 'cost'
        ? trendTip(point)
        : '<span>总 Token</span><b>' +
          fmt(point.total) +
          '</b><span>缓存命中率</span><b>' +
          cacheRate(point) +
          '</b>' +
          inputTip(point)
    const w = tip.offsetWidth,
      h = tip.offsetHeight
    // A narrow plot cannot fit the tip beside the point. Use the side with
    // more room in the viewport so the last rows stay readable after a tap.
    let left = clamp(x - w / 2, 0, width - w)
    const offset = ui.probe.getBoundingClientRect().top
    let top = y + offset > window.innerHeight / 2 ? y - h - 9 : y + 9
    if (x + w + 10 <= width || x >= w + 10) {
      left = x + w + 10 <= width ? x + 10 : x - w - 10
      top = clamp(y - h / 2, -5, ui.probe.clientHeight - h + 5)
    }
    top = clamp(top, 6 - offset, window.innerHeight - h - offset - 6)
    tip.style.left = Math.round(left) + 'px'
    tip.style.top = Math.round(top) + 'px'
  }
  function drawMini() {
    const { list, ceiling } = graph
    mini.draw(
      list.map((b) => b.value),
      ceiling,
    )
  }
  function drawChart() {
    moveFrame = 0
    if (!graph || graph.list.length <= 1) return
    const { list, active, ceiling } = graph,
      n = list.length
    const [start, span] = extent(),
      end = start + span,
      hourly = state.grain === 'hour',
      W = ui.scroller.clientWidth || 840,
      H = 140
    const px = W / span,
      x = (i) => (i + 0.5 - start) * px,
      y = (i) => (list[i].value == null ? null : H * (1 - list[i].value / ceiling))
    const first = clamp(Math.floor(start), 0, n - 1),
      last = clamp(Math.ceil(end) - 1, 0, n - 1)
    const f = (v) => Number(v.toFixed(2))
    const visible = (i) => x(i) >= 0 && x(i) <= W
    const ticks = Math.max(2, Math.floor(W / (hourly && span <= 72 ? 70 : 58)))
    const raw = span / ticks
    const multiples = hourly
      ? [1, 2, 3, 4, 6, 8, 12, 24, 48, 72, 120, 168, 336, 720, 1440, 2160, 4320]
      : [1, 2, 3, 5, 7, 10, 14, 21, 28, 60, 90, 180, 365]
    const step = multiples.find((v) => v >= raw) || Math.ceil(raw)
    let labels = '',
      rules = '',
      marks = '',
      path = '',
      dots = '',
      prev = -100
    for (let j = 0; j <= 2; j++)
      rules += '<path d="M0 ' + j * 70 + 'H' + W + '" stroke="var(--line)" fill="none"/>'
    for (let i = Math.floor(first / step) * step; i <= last; i += step) {
      const b = list[i]
      if (!visible(i)) continue
      const label = hourly
        ? step >= 24
          ? md(b.day)
          : b.hour === 0
            ? md(b.day)
            : pad(b.hour) + ':00'
        : b.label
      const pos = clamp(x(i), label.length > 6 ? 24 : 17, W - (label.length > 6 ? 24 : 17))
      if (pos - prev < 46) continue
      labels += '<span style="left:' + f((pos / W) * 100) + '%">' + label + '</span>'
      prev = pos
      if (hourly ? b.hour === 0 : step > 1)
        rules +=
          '<path d="M' +
          f(Math.max(0, x(i) - px * 0.5)) +
          ' 0v140" stroke="var(--frame)" stroke-dasharray="3 4"/>'
    }
    const line = state.trend === 'line',
      barWidth = Math.min(56, Math.max(0.7, px * 0.7))
    for (let i = Math.max(0, first - 1); i <= Math.min(n - 1, last + 1); i++) {
      const cx = f(x(i)),
        cy = list[i].value == null ? null : f(y(i)),
        b = list[i],
        chosen = b === active
      if (line && cy != null) {
        const gap = !path || list[i - 1]?.value == null
        path += (gap ? 'M' : 'L') + cx + ',' + cy + ' '
        if ((px >= 14 || chosen || (gap && list[i + 1]?.value == null)) && visible(i))
          dots +=
            '<circle cx="' +
            cx +
            '" cy="' +
            cy +
            '" r="' +
            (chosen ? 4.3 : 2.3) +
            '" stroke="var(--brand)" stroke-width="1.5" fill="' +
            (chosen ? 'var(--brand)' : 'var(--paper)') +
            '"/>'
      } else if (b.value === 0 && (graph.k === 'cacheRate' || graph.k === 'cost' || isTurn(graph.k))) {
        marks +=
          '<path d="M' +
          f(cx - barWidth / 2) +
          ' ' +
          H +
          'h' +
          f(barWidth) +
          '" stroke="var(--bar)" stroke-width="2"/>'
      } else if (b.value > 0) {
        marks +=
          '<rect x="' +
          f(cx - barWidth / 2) +
          '" y="' +
          cy +
          '" width="' +
          f(barWidth) +
          '" height="' +
          f(H - cy) +
          '" rx="' +
          Math.min(2, barWidth / 5) +
          '" fill="' +
          (chosen ? 'var(--brand)' : 'var(--bar)') +
          '"/>'
      }
      if (chosen && visible(i))
        rules +=
          '<rect x="' +
          f(cx - Math.max(2, px / 2)) +
          '" width="' +
          f(Math.max(4, px)) +
          '" height="140" fill="var(--tint)"/>'
    }
    if (line)
      marks =
        '<path fill="none" stroke="var(--brand)" stroke-width="' +
        (px > 5 ? 2 : 1.35) +
        '" stroke-linejoin="round" d="' +
        path +
        '"/>' +
        dots
    ui.bars.innerHTML =
      '<svg width="100%" height="140" aria-hidden="true">' +
      rules +
      '<svg width="100%" y="-5" height="150"><g transform="translate(0,5)">' +
      marks +
      '</g></svg></svg>'
    ui.dates.innerHTML = labels
    ui.lens.style.left = (100 * start) / n + '%'
    ui.lens.style.width = (100 * span) / n + '%'
    ui.scope.textContent = readView()
    const rolling = state.period.preset === 'hours'
    ui.from.textContent = md(list[0].day) + (rolling ? ' ' + pad(state.period.firstHour) + ':00' : '')
    ui.to.textContent = md(list[n - 1].end) + (rolling ? ' ' + pad(state.period.lastHour + 1) + ':00' : '')
    ui.bars.setAttribute('aria-label', '用量趋势，' + readView() + '，左右方向键逐项查看，回车选择，双击复位')
    ui.zooms.querySelector('[data-zoom=in]').disabled = span <= minSpan(n) + 1e-5
    ui.zooms.querySelector('[data-zoom=out]').disabled = span >= n - 1e-5
    ui.zooms.querySelector('[data-zoom=reset]').disabled = span >= n - 1e-5
    readPoint()
  }
  function queueChart() {
    if (!moveFrame) moveFrame = requestAnimationFrame(drawChart)
  }
  function shiftView(a, w, store = true) {
    const n = graph.list.length
    state.viewport = clipWindow(a, w, n)
    hover = -1
    queueChart()
    clearTimeout(saveTimer)
    if (store) saveTimer = setTimeout(save, 180)
  }
  function zoomAt(factor, anchor = 0.5) {
    const [a, w] = extent(),
      n = graph.list.length
    const len = clamp(w * factor, minSpan(n), n)
    shiftView(a + anchor * (w - len), len)
  }
  function zoomAction(action) {
    if (!graph || graph.list.length < 2) return
    if (action === 'reset') shiftView(0, graph.list.length)
    else zoomAt(action === 'in' ? 0.5 : 2)
  }
  function chooseTime(i, preview = false) {
    const bin = graph.list[i]
    if (!bin) return
    state.slot = state.slot === bin.id ? '' : bin.id
    resetPage()
    draw()
    if (preview && state.slot) setPointer(i)
    save()
  }
  function timeline(input, k, periodRows) {
    const { period, grain, slot } = state
    const list = seriesFor(input, period, grain, k)
    const active = slot ? list.find((b) => b.id === slot) : null
    countSources(periodRows, state.filters, active)
    const peak = list.reduce((max, b) => Math.max(max, b.value ?? 0), 0)
    const ratio = k === 'cacheRate'
    const ceiling = ratio ? 1 : isTurn(k) ? 2 * Math.ceil(scaleMax(peak) / 2) : scaleMax(peak),
      single = list.length === 1
    const reveal = !!active && graph?.active?.id !== active.id
    graph = { list, active, ceiling, k, summary: totals(input) }
    hover = -1
    ui.probe.hidden = true
    ui.scale.hidden =
      ui.trend.hidden =
      ui.zooms.hidden =
      ui.brush.hidden =
      ui.overview.hidden =
      ui.reading.parentElement.hidden =
        single
    const axisLabel = (n) =>
      ratio
        ? n * 100 + '%'
        : k === 'ttft'
          ? durationLabel(n)
          : k === 'cost'
            ? (state.currency === 'USD' ? '$' : '¥') + Number(n.toPrecision(5))
            : scaleLabel(n)
    ui.scale.innerHTML =
      peak || ratio
        ? [ceiling, ceiling / 2, 0].map((n) => '<span>' + axisLabel(n) + '</span>').join('')
        : timing(k) || reading(graph.summary, k, state.currency) == null
          ? '<span>—</span>'
          : '<span></span><span>0</span>'
    ui.noSamples.hidden = !tokenComposition(k) || list.some((b) => b.value != null) || single
    ui.noSamples.textContent = ratio
      ? '当前范围没有可计算缓存命中率的输入'
      : k === 'cost'
        ? '当前范围暂无可估算的费用'
        : isTurn(k)
          ? '当前范围无法统计' + labels[k]
          : '当前范围暂无 ' + (k === 'ttft' ? 'TTFT' : 'TPS') + ' 样本'
    ui.grain.innerHTML = Object.entries(grains)
      .map(
        ([code, label]) =>
          '<button type="button" data-grain="' +
          code +
          '" aria-label="按' +
          (label === '时' ? '小时' : label === '季' ? '季度' : label) +
          '统计" aria-pressed="' +
          (code === grain) +
          '">' +
          label +
          '</button>',
      )
      .join('')
    ui.trend.innerHTML = switches('trend', { line: '折线图', bar: '柱状图' })
    ui.bars.dataset.still = String(single)
    if (single) {
      ui.bars.innerHTML =
        '<span class="ua-single"><span>' +
        list[0].desc +
        ' · ' +
        (tokenComposition(k) ? labels[k] : '所选日期合计') +
        '</span><strong>' +
        seriesLabel(list[0], k) +
        '</strong></span>'
      ui.bars.setAttribute(
        'aria-label',
        list[0].desc +
          ' ' +
          seriesLabel(list[0], k) +
          (k === 'cost' ? '，查看计价覆盖率' : isTurn(k) ? '，查看统计口径和均值' : '，查看输入明细'),
      )
      ui.dates.innerHTML = ui.times.innerHTML = ''
      state.viewport = [0, 1]
    } else {
      const n = list.length
      state.viewport = state.viewport ? clipWindow(...state.viewport, n) : [0, n]
      if (reveal) {
        const i = list.indexOf(active),
          [a, w] = extent()
        if (i + 0.5 < a || i + 0.5 > a + w) state.viewport = clipWindow(i + 0.5 - w / 2, w, n)
      }
      ui.times.innerHTML = picker(
        'slot',
        '筛选时段',
        [['', '全部时段'], ...list.map((b) => [b.id, b.desc])],
        active ? active.id : '',
        '',
        !!active,
      )
      drawMini()
      drawChart()
    }
    return active ? input.filter(active.test) : input
  }
  const pointers = new Map()
  let drag = null,
    pinch = null,
    gesture = null
  const ratioAt = (e, node = ui.bars) => {
    const rect = node.getBoundingClientRect()
    return clamp((e.clientX - rect.left) / Math.max(1, rect.width), 0, 1)
  }
  const setPointer = (i) => {
    if (i !== hover) {
      hover = i
      if (!moveFrame) readPoint()
    }
  }
  const stopTap = () => {
    clearTimeout(clickTimer)
    clickTimer = 0
  }
  function bindChart(node, isMini) {
    node.onwheel = (e) => {
      if (!graph || graph.list.length < 2) return
      const [a, w] = extent(),
        unit = e.deltaMode === 1 ? 14 : e.deltaMode === 2 ? node.clientWidth : 1
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault()
        stopTap()
        if (!gesture) zoomAt(Math.exp(clamp(e.deltaY * unit * 0.012, -0.6, 0.6)), ratioAt(e, node))
      } else if (e.shiftKey || Math.abs(e.deltaX) > Math.abs(e.deltaY)) {
        const dx = e.deltaX || e.deltaY
        e.preventDefault()
        stopTap()
        shiftView(a + (dx * unit * w) / Math.max(1, node.clientWidth), w)
      }
    }
    node.addEventListener(
      'wheel',
      (e) => {
        if (e.ctrlKey || e.metaKey || e.shiftKey || Math.abs(e.deltaX) > Math.abs(e.deltaY))
          e.preventDefault()
      },
      { passive: false },
    )
    node.addEventListener(
      'gesturestart',
      (e) => {
        if (!graph || graph.list.length < 2) return
        e.preventDefault()
        stopTap()
        gesture = { w: extent()[1], frac: ratioAt(e, node) }
      },
      { passive: false },
    )
    node.addEventListener(
      'gesturechange',
      (e) => {
        if (!gesture || !e.scale) return
        e.preventDefault()
        zoomAt(gesture.w / e.scale / extent()[1], gesture.frac)
      },
      { passive: false },
    )
    node.addEventListener('gestureend', () => {
      gesture = null
    })
    node.onpointerdown = (e) => {
      if (!graph || graph.list.length < 2 || e.button !== 0) return
      const [a, w] = extent()
      node.setPointerCapture(e.pointerId)
      pointers.set(e.pointerId, e.clientX)
      if (pointers.size === 2) {
        const [x, y] = [...pointers.values()]
        const f = ratioAt({ clientX: (x + y) / 2 }, node)
        pinch = { width: w, d: Math.max(2, Math.abs(x - y)), center: a + w * f }
        drag = null
        stopTap()
        return
      }
      const part = isMini ? e.target.closest('[data-drag]')?.dataset.drag || 'jump' : 'chart'
      drag = { part, id: e.pointerId, x: e.clientX, y: e.clientY, a, w, changed: false }
      if (isMini && part === 'jump') {
        shiftView(ratioAt(e, node) * graph.list.length - w / 2, w)
        drag.a = extent()[0]
        drag.part = 'move'
        drag.changed = true
      }
    }
    node.onpointermove = (e) => {
      if (!graph || graph.list.length < 2) return
      if (pointers.has(e.pointerId)) pointers.set(e.pointerId, e.clientX)
      if (pinch && pointers.size === 2) {
        const [x, y] = [...pointers.values()]
        const f = ratioAt({ clientX: (x + y) / 2 }, node)
        const width = clamp(
          (pinch.width * pinch.d) / Math.max(1, Math.abs(x - y)),
          minSpan(graph.list.length),
          graph.list.length,
        )
        shiftView(pinch.center - width * f, width)
        return
      }
      if (!drag || drag.id !== e.pointerId) {
        if (!isMini && e.pointerType !== 'touch' && !pointers.size) setPointer(locateBin(ratioAt(e)))
        return
      }
      const delta = e.clientX - drag.x
      if (!drag.changed && Math.abs(delta) < 3) return
      stopTap()
      drag.changed = true
      const { a, w, part } = drag,
        n = graph.list.length
      const diff = (delta * (isMini ? n : w)) / Math.max(1, node.clientWidth)
      if (part === 'chart') {
        ui.bars.dataset.grab = 'true'
        shiftView(a - diff, w)
      }
      if (part === 'move') shiftView(a + diff, w)
      if (part === 'start') {
        const next = clamp(a + diff, 0, a + w - minSpan(n))
        shiftView(next, a + w - next)
      }
      if (part === 'end') shiftView(a, clamp(w + diff, minSpan(n), n - a))
    }
    const finish = (e) => {
      const old = drag
      pointers.delete(e.pointerId)
      if (pointers.size < 2) pinch = null
      if (old?.id === e.pointerId) {
        drag = null
        ui.bars.dataset.grab = 'false'
        if (e.type === 'pointerup' && !isMini && !old.changed && Math.abs(e.clientY - old.y) < 6) {
          const idx = locateBin(ratioAt(e))
          stopTap()
          const rendered = graph
          clickTimer = setTimeout(() => {
            if (graph === rendered) chooseTime(idx, e.pointerType === 'touch')
          }, 270)
        }
      }
    }
    node.onpointerup = node.onpointercancel = node.onlostpointercapture = finish
    node.onpointerleave = () => {
      if (!isMini && !drag) setPointer(-1)
    }
    if (!isMini) {
      node.onfocus = () => {
        if (node.matches(':focus-visible') && graph?.list.length > 1)
          setPointer(graph.active ? graph.list.indexOf(graph.active) : locateBin(0.5))
      }
      node.onblur = () => setPointer(-1)
    }
    node.ondblclick = (e) => {
      e.preventDefault()
      stopTap()
      zoomAction('reset')
    }
    node.onkeydown = (e) => {
      if (!graph || graph.list.length < 2) return
      if (e.key === 'Escape') {
        setPointer(-1)
        return
      }
      const [a, w] = extent(),
        n = graph.list.length,
        dir = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0
      if (e.key === '+' || e.key === '=' || e.key === '-' || e.key === '0') {
        e.preventDefault()
        zoomAction(e.key === '0' ? 'reset' : e.key === '-' ? 'out' : 'in')
        return
      }
      if (!isMini && (e.key === 'Enter' || e.key === ' ')) {
        e.preventDefault()
        chooseTime(hover >= 0 ? hover : locateBin(0.5), true)
        return
      }
      if (!dir && !['Home', 'End'].includes(e.key)) return
      e.preventDefault()
      if (!isMini && !e.shiftKey) {
        const next =
          e.key === 'Home'
            ? 0
            : e.key === 'End'
              ? n - 1
              : clamp((hover >= 0 ? hover : locateBin(0.5)) + dir, 0, n - 1)
        if (next + 0.5 < a || next + 0.5 > a + w) shiftView(next + 0.5 - w / 2, w)
        setPointer(next)
        return
      }
      const side = e.target.dataset.drag,
        delta = dir * (e.shiftKey ? Math.max(1, Math.round(w / 5)) : 1)
      if (side === 'start') {
        const left = clamp(dir ? a + delta : e.key === 'Home' ? 0 : a + w - minSpan(n), 0, a + w - minSpan(n))
        shiftView(left, a + w - left)
      } else if (side === 'end')
        shiftView(a, clamp(dir ? w + delta : e.key === 'Home' ? minSpan(n) : n - a, minSpan(n), n - a))
      else shiftView(dir ? a + delta : e.key === 'Home' ? 0 : n - w, w)
    }
  }
  bindChart(ui.bars, false)
  wireTip(ui.bars, null, trendTip)
  bindChart(ui.brush, true)
  const resize = new ResizeObserver(() => {
    if (graph?.list.length > 1 && ui.scroller.clientWidth) {
      drawMini()
      queueChart()
    }
  })
  resize.observe(ui.scroller)
  const colors = [
    'light-dark(#108675,#49c5a6)',
    'light-dark(#5369ce,#8896fa)',
    'light-dark(#de9340,#ffb75e)',
    'light-dark(#ab60ac,#d892dc)',
    'light-dark(#3b94bb,#61bbdc)',
    'light-dark(#d55c6c,#f78b99)',
    'light-dark(#81943e,#b5c86a)',
    'light-dark(#885cc8,#b59bf6)',
    'light-dark(#ba7052,#ef9674)',
    'light-dark(#338e8e,#63cccb)',
    'light-dark(#627898,#a6b8df)',
    'light-dark(#bc8144,#dbaa77)',
    'light-dark(#bb608c,#eb8cbe)',
    'light-dark(#4e84aa,#80bce1)',
    'light-dark(#6c846a,#a3cb9c)',
  ]
  const palettes = {}
  function setPalettes() {
    for (const d of Object.keys(dims)) {
      const names = d === 'model' ? [...models.recorded] : filterChoices[d]
      const order = {
        dir: [1, 2, 4, 0, 3, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14],
        model: [0, 1, 7, 3, 4, 2, 5],
        agent: [3, 4],
        provider: [4, 2, 3, 6],
      }[d]
      palettes[d] = new Map(names.map((v, i) => [v, colors[order[i] ?? i % colors.length]]))
    }
  }
  function slices(pairs, axis, selected) {
    if (!axis)
      return pairs.map((p, idx) => ({
        name: pairName(p),
        path: hints.pair(state, p),
        id: idx,
        value: p.value,
        total: p.total,
        calls: p.calls,
        cached: p.cached,
        cacheReadCalls: p.cacheReadCalls,
        cacheInput: p.cacheInput,
        chosen: p === selected,
      }))
    return axisSlices(pairs, axis)
      .map((item) => ({ ...item, name: itemName(axis.dim, item.key), path: hints.path(axis.dim, item.key) }))
      .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name, 'zh'))
  }
  const chartData = {}
  function sector(start, end, hollow) {
    const pt = (angle, r) =>
      [100 + r * Math.sin(angle * 2 * Math.PI), 100 - r * Math.cos(angle * 2 * Math.PI)].join(' ')
    if (end - start >= 1 - 1e-12)
      return (
        'M100 12 A88 88 0 1 1 100 188 A88 88 0 1 1 100 12 Z' +
        (hollow ? ' M100 41 A59 59 0 1 0 100 159 A59 59 0 1 0 100 41 Z' : '')
      )
    const flag = end - start > 0.5 ? 1 : 0
    const arc = 'M' + pt(start, 88) + ' A88 88 0 ' + flag + ' 1 ' + pt(end, 88)
    return (
      arc + (hollow ? ' L' + pt(end, 59) + ' A59 59 0 ' + flag + ' 0 ' + pt(start, 59) + 'Z' : ' L100 100 Z')
    )
  }
  function pane(side, v, k) {
    const global = side === 'total'
    const axis = global ? null : compositionAxis(side, state)
    const dim = axis?.dim
    const items = slices(pairsNow, axis, v)
    const base = axis?.base || '筛选总量'
    const baseName = axis?.base ? itemName(axis.other, base) : '筛选总量'
    const selected = items.find((el) => el.chosen)
    const summary = compositionSummary(pairsNow, axis)
    const denominator = global ? summary.value : sum(items, 'value')
    const groups = combineSmall(items, denominator, state.cut)
    const combined = groups.find((item) => item.children)
    const expanded = !!combined && state.expanded[side] === base
    chartData[side] = { groups, combined, denominator, items, base }
    const pie = state.shape !== 'horizontal',
      hollow = state.shape === 'donut'
    const focus = global ? (selected ? String(selected.id) : '') : axis.focus || ''
    const opts = global
      ? items.map((item) => [String(item.id), item.name])
      : uniques(pairsNow, axis.part).map((n) => [n, itemName(dim, n)])
    const allText = global
      ? '全部组合'
      : '全部' + (['agent', 'provider'].includes(dim) ? ' ' : '') + dims[dim]
    const switcher = picker(
      'focus-' + side,
      global ? '查看组合' : '查看' + dims[dim],
      [['', allText], ...opts],
      focus,
    )
    const itemLabel = global ? '组合' : short[dim]
    const title = global ? '占筛选总量' : itemLabel + '占比'
    const pickedLabel = (key) =>
      ['provider', 'agent'].includes(key) ? '所选 ' + short[key] + ' ' : '所选' + short[key]
    const scopeLabel = axis?.base ? pickedLabel(axis.other) : '筛选'
    const summaryLabel = global ? '筛选' : pickedLabel(dim)
    // The amount is always total tokens, while the share tracks the chart metric.
    const shareBase =
      k === 'total' ? scopeLabel + '总量' : (axis?.base ? scopeLabel + '的' : '筛选范围内的') + labels[k]
    const shareLabel = '占' + shareBase
    const describe = (item) =>
      [
        esc(item.name),
        '总 Token ' + fmt(item.total),
        shareLabel + ' ' + percent(item.value, denominator),
        '缓存命中率 ' + cacheRate(item),
      ].join('，')
    const count =
      items.length + ' 个' + (!global && ['provider', 'agent'].includes(dim) ? ' ' : '') + itemLabel
    const share = selected
      ? '<strong data-share>' + percent(selected.value, denominator) + '</strong>'
      : '<span class="mx-count">' + count + '</span>'
    const heading =
      '<div class="mx-heading"><h3>' +
      title +
      '</h3>' +
      share +
      '</div><div class="mx-focus">' +
      switcher +
      '</div>'
    // A pair is the numerator of all three shares. Show its amount only once.
    let context = ''
    if (global && selected) context = '<span>组合用量</span><b>' + fmt(selected.value) + unit(k) + '</b>'
    else if (axis?.base)
      context =
        '<span>占比基准</span><b' +
        titleAttr(axis.other === 'dir' ? hints.path(axis.other, base) : baseName) +
        '>' +
        shareBase +
        '</b>'
    const caption = summary
      ? '<div class="mx-caption">' +
        context +
        '<span>' +
        summaryLabel +
        '合计</span><b>' +
        fmt(summary.value) +
        unit(k) +
        '</b></div><div class="mx-cachestats" title="' +
        cacheCoverage(summary) +
        '"><span>' +
        summaryLabel +
        '缓存命中率</span><b>' +
        cacheRate(summary) +
        '</b></div>'
      : context && '<div class="mx-caption">' + context + '</div>'
    let marks = '',
      running = 0
    const rows = groups
      .map((item) => {
        const { name, id, value, chosen } = item
        const paint = item.children
            ? 'light-dark(#96a1ad,#9aa9b7)'
            : global
              ? colors[[2, 5, 7, 4, 0, 1, 3, 6, 8, 9, 10, 11, 12, 13, 14][id % colors.length]]
              : palettes[dim].get(item.key),
          ratio = denominator ? value / denominator : 0
        if (pie && ratio > 0) {
          marks +=
            '<path class="mx-slice" data-slice="' +
            id +
            '" data-bank="' +
            side +
            '" d="' +
            sector(running / denominator, (running + value) / denominator, hollow) +
            '" fill-rule="evenodd" fill="' +
            paint +
            '"/>'
        }
        running += value
        const bar = pie ? '' : '<span class="ua-rail" aria-hidden="true"><span></span></span>'
        const more = item.children ? ' aria-expanded="' + expanded + '"' : ''
        return (
          '<button type="button" class="mx-legend" data-choice="' +
          id +
          '" data-side="' +
          side +
          '" aria-pressed="' +
          chosen +
          '"' +
          more +
          ' aria-label="' +
          describe(item) +
          '" style="--paint:' +
          paint +
          ';--amount:' +
          100 * ratio +
          '%"><i></i><span>' +
          esc(name) +
          (item.children ? icon('arrow', 13) : '') +
          '</span><strong>' +
          percent(value, denominator) +
          '</strong>' +
          bar +
          '</button>'
        )
      })
      .join('')
    let ring = ''
    if (pie) {
      if (!denominator)
        marks = '<path fill="var(--line)" fill-rule="evenodd" d="' + sector(0, 1, hollow) + '"/>'
      const distribution = itemLabel + (dim === 'provider' ? '<br>' : '') + '分布'
      const center = hollow ? '<div class="mx-mid">' + (selected ? count : distribution) + '</div>' : ''
      ring =
        '<div class="mx-circle"><svg viewBox="0 0 200 200" aria-hidden="true">' +
        marks +
        '</svg>' +
        center +
        '</div>'
    }
    let extra = ''
    if (expanded) {
      const lines = combined.children
        .map(
          (item) =>
            '<button class="mx-subitem" type="button" data-member="' +
            item.id +
            '" data-bank="' +
            side +
            '" aria-pressed="' +
            item.chosen +
            '" aria-label="' +
            describe(item) +
            '"><span>' +
            esc(item.name) +
            '</span><span>' +
            percent(item.value, denominator) +
            '</span></button>',
        )
        .join('')
      extra =
        '<div class="mx-extra"><div><b>其他 · ' +
        fmt(combined.value) +
        unit(k) +
        '</b><span>各项' +
        shareLabel +
        '的比例</span></div>' +
        lines +
        '</div>'
    }
    const contents =
      '<div class="mx-basis">' +
      ring +
      '<div class="mx-preview" aria-hidden="true" hidden><b data-name></b>' +
      '<span>总 Token</span><strong data-value></strong><span>' +
      shareLabel +
      '</span><strong data-pct></strong><span>缓存命中率</span><strong data-cache></strong></div></div>' +
      '<div class="mx-scroll" role="group" aria-label="' +
      title +
      '，' +
      count +
      '"><div class="mx-list">' +
      rows +
      '</div>' +
      extra +
      '</div>'
    return (
      '<section class="ua-pane" data-pane="' +
      side +
      '" data-form="' +
      state.shape +
      '" aria-label="' +
      (global ? '各组合占筛选总量' : esc(baseName) + '的' + itemLabel + '构成') +
      '">' +
      heading +
      '<div class="mx-summary">' +
      caption +
      '</div>' +
      contents +
      '</section>'
    )
  }
  function wireCharts() {
    ui.comparison.querySelectorAll('[data-pane]').forEach((panel) => {
      const area = panel.querySelector('.mx-scroll')
      const cue = () => {
        area.dataset.more = area.scrollHeight - area.clientHeight - area.scrollTop > 1
      }
      area.onscroll = cue
      const picked =
        panel.querySelector('.mx-extra [aria-pressed=true]') ||
        panel.querySelector('.mx-legend[aria-pressed=true]')
      const requested =
        panel.dataset.pane === revealOther && panel.querySelector('.mx-legend[data-choice=other]')
      const target = requested || picked
      if (
        target &&
        area.scrollHeight > area.clientHeight &&
        (target.offsetTop + target.offsetHeight > area.clientHeight || requested)
      ) {
        const previous = target.previousElementSibling
        const showPrevious =
          !requested &&
          previous &&
          previous.offsetTop + area.clientHeight >= target.offsetTop + target.offsetHeight
        area.scrollTop = showPrevious ? previous.offsetTop : target.offsetTop
      }
      cue()
      const { groups, denominator, combined } = chartData[panel.dataset.pane]
      const chart = panel.querySelector('.mx-circle')
      const preview = panel.querySelector('.mx-preview')
      const legend = panel.querySelectorAll('[data-choice],[data-slice],[data-member]')
      const nodeId = (node) => node.dataset.choice ?? node.dataset.slice ?? node.dataset.member
      function show(node) {
        if (!node) {
          preview.hidden = true
          if (chart) chart.dataset.preview = 'false'
          legend.forEach((node) => (node.dataset.over = 'false'))
          return
        }
        const id = nodeId(node)
        const p =
          groups.find((item) => String(item.id) === id) ||
          combined?.children.find((item) => String(item.id) === id)
        if (!p) return
        const name = preview.querySelector('[data-name]')
        name.textContent = p.name
        if (p.path) name.append(document.createElement('br'), p.path)
        preview.querySelector('[data-value]').textContent = fmt(p.total)
        preview.querySelector('[data-pct]').innerHTML = percent(p.value, denominator)
        preview.querySelector('[data-cache]').innerHTML = cacheRate(p)
        preview.hidden = false
        // If the pane header has scrolled away, use the space immediately
        // above or below the focused row/sector instead.
        preview.style.transform = ''
        const tip = preview.getBoundingClientRect()
        if (tip.top < 6) {
          const mark = node.getBoundingClientRect()
          const above = mark.top - tip.height - 4
          const top = clamp(above >= 6 ? above : mark.bottom + 4, 6, window.innerHeight - tip.height - 6)
          preview.style.transform = 'translateY(' + Math.round(top - tip.top) + 'px)'
        }
        if (chart) chart.dataset.preview = 'true'
        const key = combined?.children.includes(p) ? 'other' : id
        legend.forEach((node) => (node.dataset.over = nodeId(node) === key || nodeId(node) === id))
      }
      legend.forEach((node) => {
        node.onpointermove = (event) => {
          if (
            event.pointerType !== 'touch' &&
            (event.movementX || event.movementY) &&
            node.dataset.over !== 'true'
          )
            show(node)
        }
        node.onfocus = () => {
          if (node.matches(':focus-visible')) show(node)
        }
        node.onmouseleave = node.onblur = () => show(null)
      })
    })
    revealOther = ''
  }
  let revealOther = ''
  function selectPair(index) {
    const pair = pairsNow[index]
    if (!pair) return
    state.select = { [state.row]: pair.x, [state.col]: pair.y }
    for (const side of ['left', 'right'])
      if (state.expanded[side] !== compositionAxis(side, state).base) delete state.expanded[side]
    state.table = 'selected'
    state.page = 1
  }
  function clearSelection() {
    state.select = {}
    state.table = 'all'
    resetPage()
  }
  function focusPane(side, value) {
    const { dim, other } = compositionAxis(side, state)
    if (!value) delete state.select[dim]
    else state.select[dim] = value
    delete state.expanded[side === 'left' ? 'right' : 'left']
    state.page = 1
    if (state.select[dim] && state.select[other]) {
      const index = pairsNow.findIndex(
        (p) => p.x === state.select[state.row] && p.y === state.select[state.col],
      )
      if (index >= 0) {
        selectPair(index)
        return
      }
      delete state.select[other]
      delete state.expanded[side]
    }
    state.table = 'all'
  }
  function choosePart(side, id) {
    const entry = chartData[side]?.items.find((row) => row.id === id)
    if (!entry) return
    if (side === 'total') {
      if (entry.chosen) clearSelection()
      else selectPair(id)
      return
    }
    focusPane(side, entry.chosen ? '' : entry.key)
  }
  function pager(page, n, size) {
    const max = Math.max(1, Math.ceil(n / size)),
      start = (page - 1) * size + 1,
      end = Math.min(page * size, n)
    const step = (side, id, disabled) =>
      '<button type="button" class="ua-page ua-' +
      side +
      '" data-nav="page" data-go="' +
      id +
      '" aria-label="' +
      (side === 'prev' ? '上一页' : '下一页') +
      '"' +
      (disabled ? ' disabled' : '') +
      '>' +
      icon('arrow', 15) +
      '</button>'
    const settings = picker(
      'size',
      '每页行数',
      [5, 10, 20].map((s) => [String(s), '每页 ' + s + ' 行']),
      String(size),
    )
    const pages =
      max > 1
        ? step('prev', page - 1, page === 1) +
          '<span>' +
          page +
          ' / ' +
          max +
          '</span>' +
          step('next', page + 1, page === max)
        : ''
    return (
      '<span aria-live="polite">第 ' +
      start +
      '–' +
      end +
      ' 行，共 ' +
      n +
      ' 行</span><div>' +
      settings +
      pages +
      '</div>'
    )
  }
  const trendMetrics = () =>
    Object.keys(labels).filter((m) => m !== 'calls' && (!timing(m) || singleModel(state.filters)))
  const ledgerMetrics = [
    'sessions',
    'questions',
    'calls',
    ...Object.keys(labels).filter((m) => !isTurn(m) && m !== 'calls'),
  ]
  function columnHeading(field, title, sortKey) {
    if (field === 'time') {
      const choose = picker(
        'detailTime',
        '明细时间范围',
        [
          ['hour', '时间（时）'],
          ['period', '所选时段合计'],
        ],
        state.subtotal ? 'period' : 'hour',
      )
      return '<th scope="col" class="ua-detail-time">' + choose + '</th>'
    }
    if (!ledgerMetrics.includes(field)) return '<th scope="col">' + title + '</th>'
    const current = sortKey === field
    const desc = current && state.direction === 'desc'
    const sorted = current ? ' aria-sort="' + (desc ? 'descending' : 'ascending') + '"' : ''
    const name = title
    return (
      '<th scope="col"' +
      sorted +
      '><button type="button" data-sort="' +
      field +
      '" aria-label="按' +
      name +
      (desc ? '升序' : '降序') +
      '排列" title="' +
      name +
      ' · 点击切换排序">' +
      title +
      '<span class="ua-sort" aria-hidden="true"><i data-order="asc"></i><i data-order="desc"></i></span></button></th>'
    )
  }
  function ledger(items, pairs, selected, index) {
    const { row: a, col: b, metric: k, size } = state
    const all = state.table === 'all' || !selected
    const partial = !selected && Object.keys(state.select).length === 1
    const fields = ['model', 'provider', 'dir', 'agent'].filter((field) => field !== a && field !== b)
    const scope = all && !partial ? items : items.filter((r) => match(r, state.select))
    const subtotal = !all && state.subtotal
    const sortKey = state.sort || (all || subtotal ? k : '')
    const entries = all
      ? pairs
          .map((p, i) => ({ id: i, [a]: p.x, [b]: p.y, ...p }))
          .filter((r) => !partial || match(r, state.select))
      : detailRows(scope, subtotal)
    const rows = sortKey
      ? orderRows(entries, sortKey, state.direction, state.currency)
      : entries
          .slice()
          .sort(
            (x, y) =>
              y.day - x.day ||
              y.hour - x.hour ||
              (reading(y, k, state.currency) ?? -1) - (reading(x, k, state.currency) ?? -1),
          )
    const columns = all ? [a, b] : ['time', ...fields]
    const titles = { ...dims, time: '时间（时）', ...labels }
    const sub = partial
      ? itemName(...Object.entries(state.select)[0]) + ' · ' + rows.length + ' 个组合'
      : all
        ? '按' + short[a] + '和' + short[b] + '汇总'
        : pairName(selected)
    const views = [
      ['selected', '所选组合'],
      ['all', '全部组合'],
    ]
      .map(
        ([value, label]) =>
          '<button type="button" data-table="' +
          value +
          '" aria-pressed="' +
          (value === state.table) +
          '">' +
          label +
          '</button>',
      )
      .join('')
    ui.details.innerHTML =
      '<div><h3>用量明细</h3><span' +
      titleAttr((partial || !all) && hints.path('dir', state.select.dir)) +
      '>' +
      esc(sub) +
      '</span></div>' +
      (selected ? '<div class="ua-modes" role="group" aria-label="表格范围">' + views + '</div>' : '')
    state.page = Math.min(Math.max(1, state.page), Math.ceil(rows.length / size))
    const start = (state.page - 1) * size
    const visibleRows = []
    const numeric = (r) => {
      const index = visibleRows.push(r) - 1
      return ledgerMetrics
        .map((m) => {
          if (isTurn(m)) {
            const notice = partialTurns(r, m) ? '<small>部分覆盖</small>' : ''
            return (
              '<td><button type="button" data-turn="' +
              index +
              '" aria-label="' +
              labels[m] +
              ' ' +
              metricText(r, m, true) +
              '，查看统计口径和均值">' +
              metricText(r, m) +
              '</button>' +
              notice +
              '</td>'
            )
          }
          if (m === 'input') {
            return (
              '<td><button type="button" data-input aria-label="总输入 ' +
              fmt(r.input) +
              ' Token，查看输入明细">' +
              fmt(r.input) +
              '</button></td>'
            )
          }
          if (m === 'cacheRate') return '<td title="' + cacheCoverage(r) + '">' + cacheRate(r) + '</td>'
          if (m === 'cost') {
            const notice = costNote(r, true)
            return (
              '<td><button type="button" data-cost="' +
              index +
              '" aria-label="估算费用 ' +
              metricText(r, m) +
              '，查看计价覆盖率">' +
              metricText(r, m) +
              '</button>' +
              (notice ? '<small>' + notice + '</small>' : '') +
              '</td>'
            )
          }
          const note = timing(m) && reading(r, m) != null ? '<small>' + sampleNote(r, m) + '</small>' : ''
          return '<td>' + metricText(r, m) + note + '</td>'
        })
        .join('')
    }
    const periodStart = graph.active?.day ?? state.period.first
    const periodEnd = graph.active?.end ?? state.period.last
    const span =
      graph.active?.hour != null
        ? graph.active.label
        : !graph.active && state.period.preset === 'hours'
          ? shortcuts.hours
          : periodStart === periodEnd
            ? iso(periodStart)
            : md(periodStart) + ' – ' + md(periodEnd)
    const context = (r, field) => {
      if (field === 'time' && subtotal) return '<td>' + span + '</td>'
      if (field === 'time') return '<td>' + iso(r.day) + ' ' + pad(r.hour) + ':00</td>'
      return '<td' + titleAttr(hints.path(field, r[field])) + '>' + esc(itemName(field, r[field])) + '</td>'
    }
    const header = [...columns, ...ledgerMetrics]
      .map((field) => columnHeading(field, titles[field], sortKey))
      .join('')
    const body = rows
      .slice(start, start + size)
      .map((r) => {
        if (all) {
          return (
            '<tr data-pair="' +
            r.id +
            '" data-current="' +
            (r.id === index) +
            '"><td><button type="button" data-pair="' +
            r.id +
            '"' +
            titleAttr(hints.path(a, r[a])) +
            ' aria-label="查看 ' +
            esc(itemName(a, r[a])) +
            ' 与 ' +
            esc(itemName(b, r[b])) +
            ' 的用量明细">' +
            esc(itemName(a, r[a])) +
            icon('arrow', 13) +
            '</button></td>' +
            context(r, b) +
            numeric(r) +
            '</tr>'
          )
        }
        return '<tr>' + columns.map((field) => context(r, field)).join('') + numeric(r) + '</tr>'
      })
      .join('')
    const firstCall = scope.find((r) => r.calls)
    const total =
      rows.length > 1
        ? '<tfoot><tr><th scope="row" colspan="' +
          columns.length +
          '">' +
          (partial ? '所选合计' : all ? '筛选合计' : '组合合计') +
          '</th>' +
          numeric({
            ...(scope === items ? graph.active || graph.summary : totals(scope)),
            mixed: scope.some(
              (r) => r.calls && (r.model !== firstCall.model || r.provider !== firstCall.provider),
            ),
          }) +
          '</tr></tfoot>'
        : ''
    ui.matrix.innerHTML =
      '<table aria-label="' +
      (all ? '筛选范围内的组合总量' : subtotal ? '所选组合的时段合计' : '所选组合的每小时用量') +
      '" data-all="' +
      all +
      '"><thead><tr>' +
      header +
      '</tr></thead><tbody>' +
      body +
      '</tbody>' +
      total +
      '</table>'
    ui.matrix.querySelectorAll('[data-input]').forEach((button, i) => wireTip(button, visibleRows[i]))
    ui.matrix
      .querySelectorAll('[data-turn]')
      .forEach((button) => wireTip(button, visibleRows[button.dataset.turn], turnTip))
    ui.matrix
      .querySelectorAll('[data-cost]')
      .forEach((button) => wireTip(button, visibleRows[button.dataset.cost], costTip))
    ui.pager.innerHTML = pager(state.page, rows.length, size)
  }
  let pairsNow = []
  function compare(items, k) {
    const { row: a, col: b } = state
    const pairs = grouped(items, a, b, k)
    pairsNow = pairs
    ui.axes.innerHTML =
      '<h3>' +
      (tokenComposition(state.metric) ? '总 Token 构成' : '用量构成') +
      '</h3>' +
      picker('row', '第一维度', Object.entries(dims), a) +
      '<button type="button" data-action="swap" class="ua-swap" aria-label="交换两个维度">' +
      icon('swap', 17) +
      '</button>' +
      picker('col', '第二维度', Object.entries(dims), b)
    ui.cut.innerHTML = picker(
      'cut',
      '合并小占比项',
      [
        ['1', '合并低于 1% 的项'],
        ['0.5', '合并低于 0.5% 的项'],
        ['0', '不合并'],
      ],
      String(state.cut),
    )
    ui.shape.innerHTML = switches('shape', { pie: '扇形图', donut: '环形图', horizontal: '条形图' })
    ui.ledger.hidden = !pairs.length
    if (!pairs.length) {
      clearSelection()
      ui.comparison.innerHTML = '<div class="ua-empty">当前筛选范围内没有用量记录</div>'
      ui.matrix.innerHTML = ui.details.innerHTML = ui.pager.innerHTML = ''
      return
    }
    const index = pairs.findIndex((r) => state.select[a] === r.x && state.select[b] === r.y)
    if (
      !pairs.some(
        (r) => (!state.select[a] || r.x === state.select[a]) && (!state.select[b] || r.y === state.select[b]),
      )
    )
      clearSelection()
    if (index < 0) state.table = 'all'
    const v = pairs[index] || null
    if (Object.keys(state.select).length)
      ui.axes.innerHTML += '<button type="button" class="ua-back" data-action="unpick">返回总览</button>'
    const charts = pane('left', v, k) + pane('right', v, k) + pane('total', v, k)
    ui.comparison.innerHTML = '<div class="ua-panes">' + charts + '</div>'
    wireCharts()
    ledger(items, pairs, v, index)
  }
  function draw(keepMenu = false) {
    hideInput()
    if (keepMenu !== true) closePicker()
    pickers.clear()
    root.style.setProperty('--pad', '9px')
    state.metric = trendMetric(state.filters, state.metric)
    const { period, metric: k, filters } = state
    const periodRows = data.filter((d) => inPeriod(d, period))
    const base = periodRows.filter((d) => matchesFilters(d, filters))
    const items = timeline(base, k, periodRows)
    renderPeriod()
    ui.filters.innerHTML =
      Object.keys(dims)
        .map((dim) => {
          const choices =
              dim === 'model' ? models.compatible(filterChoices.model, filters.provider) : filterChoices[dim],
            current = filters[dim] || []
          return picker(
            dim,
            '筛选' + dims[dim],
            choices.map((v) => [v, itemName(dim, v)]),
            current,
            dim === 'dir' ? icon('folder', 15) : '',
          )
        })
        .join('') +
      (Object.keys(filters).length
        ? '<button type="button" data-action="clear" class="ua-clear">清除筛选</button>'
        : '')
    ui.currency.innerHTML = switches('currency', { CNY: '人民币', USD: '美元' })
    const values = graph.active || graph.summary
    const unknown = sum(items, 'unsplit')
    const notes = {
      total: unknown ? '含未拆分 ' + fmt(unknown) : '输入 + 输出',
      input: '占总量 ' + percent(values.input, values.total),
      cacheRate: cacheCoverage(values),
      output: '占总量 ' + percent(values.output, values.total),
      sessions: turnNote(values, 'sessions'),
      questions: turnNote(values, 'questions'),
      cost: costNote(values),
      ttft: sampleNote(values, 'ttft'),
      tps: sampleNote(values, 'tps'),
    }
    ui.kpis.dataset.performance = String(singleModel(filters))
    ui.kpis.innerHTML = trendMetrics()
      .map(
        (code) =>
          '<button type="button" data-metric="' +
          code +
          '" aria-pressed="' +
          (k === code) +
          '"><span>' +
          labels[code] +
          '</span><strong>' +
          metricText(values, code) +
          '</strong><small>' +
          notes[code] +
          '</small></button>',
      )
      .join('')
    ui.kpis
      .querySelectorAll('[data-metric="sessions"], [data-metric="questions"]')
      .forEach((button) => wireTip(button, values, turnTip))
    wireTip(ui.kpis.querySelector('[data-metric="cost"]'), values, costTip)
    priceDetails(values, items)
    compare(items, shareMetric(k))
    ui.foot.innerHTML =
      (unknown ? '<span>未拆分用量只计入总量，只有合计的 Work 会话按最后更新时间计一笔。</span>' : '') +
      '<span>总输入已包含缓存读取和写入。缓存命中率按有读取记录的缓存读取量除以对应输入量计算，排除工具输入。部分覆盖仅统计已提供的记录。</span>' +
      '<span>TTFT 为首 Token 平均等待时间。TPS 仅使用有对应耗时的输出，按总输出除以总耗时计算。</span>'
  }
  function update(control) {
    const signature = [
      'field',
      'metric',
      'currency',
      'action',
      'grain',
      'slot',
      'trend',
      'shape',
      'nav',
      'pair',
      'go',
      'side',
      'choice',
      'slice',
      'member',
      'bank',
      'table',
      'sort',
    ]
      .filter((k) => control.hasAttribute('data-' + k))
      .map((k) => '[data-' + k + '="' + control.dataset[k] + '"]')
      .join('')
    const keyboard = control.matches(':focus-visible')
    draw()
    save()
    if (keyboard && signature)
      Array.from(root.querySelectorAll(signature))
        .find((b) => b.getClientRects().length)
        ?.focus({ preventScroll: true })
  }
  function swap() {
    ;[state.row, state.col] = [state.col, state.row]
    state.expanded = {}
  }
  function locate() {
    const n = orderRows(pairsNow, state.sort || state.metric, state.direction, state.currency).findIndex(
      (r) => r.x === state.select[state.row] && r.y === state.select[state.col],
    )
    state.page = Math.max(1, 1 + Math.floor(n / state.size))
  }
  function resetPage() {
    state.page = 1
    state.expanded = {}
  }
  listen(root, 'change', (event) => {
    if (event.target.dataset.field) applyField(event.target.dataset.field, event.target.value, event.target)
  })
  function applyField(field, value, control) {
    if (field === 'focus-total') {
      if (value === '') clearSelection()
      else selectPair(Number(value))
    } else if (field === 'focus-left' || field === 'focus-right') focusPane(field.slice(6), value)
    else if (field === 'cut') {
      state.cut = Number(value)
      state.expanded = {}
    } else if (field === 'detailTime') {
      state.subtotal = value === 'period'
      state.page = 1
    } else if (field === 'size') {
      const first = (state.page - 1) * state.size
      state.size = Number(value)
      state.page = Math.floor(first / state.size) + 1
    } else if (field === 'row' || field === 'col') {
      if (value === state[field === 'row' ? 'col' : 'row']) swap()
      else {
        state[field] = value
        state.select = {}
        resetPage()
      }
    } else {
      if (field === 'slot') state.slot = value
      else if (validDim(field)) {
        if (value?.length) state.filters[field] = Array.isArray(value) ? value : [value]
        else delete state.filters[field]
      }
      resetPage()
    }
    update(control)
  }
  listen(root, 'click', (event) => {
    const btn = event.target.closest('button,[data-slice],tr[data-pair]')
    if (!btn || btn.disabled) return
    const attrs = btn.dataset
    if (attrs.multi === 'done') {
      closePicker(true)
      return
    }
    if (attrs.multi === 'reset') {
      ui.search.value = ''
      if (menu?.field === 'slot') {
        closePicker()
        state.slot = ''
        resetPage()
        draw()
        save()
        ui.times.querySelector('button')?.focus({ preventScroll: true })
      } else updateMulti([])
      return
    }
    if ('opt' in attrs) {
      chooseOption(Number(attrs.opt))
      return
    }
    if (attrs.cal || attrs.date) {
      calendarAction(btn)
      return
    }
    if (calendar) dismissCalendar(false)
    if (attrs.pick) {
      openPicker(btn)
      return
    }
    if (attrs.zoom) {
      zoomAction(attrs.zoom)
      return
    }
    if (btn === ui.bars || attrs.drag) return
    if (attrs.grain) {
      if (attrs.grain === state.grain) return
      state.grain = attrs.grain
      state.slot = ''
      state.viewport = null
      resetPage()
    } else if ('slot' in attrs) {
      state.slot = state.slot === attrs.slot ? '' : attrs.slot
      resetPage()
    } else if (attrs.sort) {
      const left = ui.matrix.scrollLeft
      const descending = btn.closest('th').getAttribute('aria-sort') === 'descending'
      state.sort = attrs.sort
      state.direction = event.target.closest('[data-order]')?.dataset.order || (descending ? 'asc' : 'desc')
      state.page = 1
      update(btn)
      ui.matrix.scrollLeft = left
      return
    } else if (attrs.currency) {
      if (state.currency === attrs.currency) return
      state.currency = attrs.currency
      if ((state.sort || state.metric) === 'cost') state.page = 1
    } else if (attrs.metric) {
      state.metric = attrs.metric
      resetPage()
    } else if (attrs.action === 'clear') {
      state.filters = {}
      clearSelection()
      resetPage()
    } else if (attrs.action === 'unpick') clearSelection()
    else if (attrs.action === 'swap') swap()
    else if (attrs.table) {
      state.table = attrs.table
      state.page = 1
      if (state.table === 'all') locate()
    } else if (attrs.trend) state.trend = attrs.trend
    else if (attrs.shape) state.shape = attrs.shape
    else if (attrs.nav === 'page') {
      state.page = Number(attrs.go)
    } else if ((attrs.choice ?? attrs.slice) === 'other') {
      const side = attrs.side ?? attrs.bank
      const base = chartData[side].base
      if (state.expanded[side] === base) delete state.expanded[side]
      else {
        state.expanded[side] = base
        revealOther = side
      }
    } else if ('pair' in attrs) selectPair(Number(attrs.pair))
    else if ('choice' in attrs || 'slice' in attrs || 'member' in attrs)
      choosePart(attrs.side ?? attrs.bank, Number(attrs.choice ?? attrs.slice ?? attrs.member))
    update(btn)
  })
  function indexRows() {
    reindex()
    setPalettes()
  }
  indexRows()
  try {
    state = restore(JSON.parse(localStorage.getItem('leftcue-view') || 'null'))
  } catch {
    state = fresh()
  }
  onPeriod?.(state.period)
  draw()
  return {
    refresh(rows, day, start, catalog, directoryPaths) {
      const previousHints = hints
      models = modelItems(rows, catalog)
      hints = directoryHints(directoryPaths)
      data = models.rows
      lastDay = day
      firstDay = start
      indexRows()
      state = restore(state, previousHints)
      draw()
    },
    dispose() {
      events.abort()
      resize.disconnect()
      mini.dispose()
      stopTap()
      clearTimeout(saveTimer)
      clearTimeout(hourTimer)
      cancelAnimationFrame(moveFrame)
    },
  }
}
