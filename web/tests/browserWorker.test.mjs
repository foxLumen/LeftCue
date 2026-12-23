import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash, webcrypto } from 'node:crypto'
import vm from 'node:vm'
import { pages } from '../browser/sites.js'

const output = execFileSync(process.execPath, ['browser/plans.js'], {
  cwd: new URL('../', import.meta.url),
  encoding: 'utf8',
})
const plans = JSON.parse(output)

// Match the native invocation without granting the JS any access to a real browser.
function reader(step, document, url = step.url) {
  let now = 0
  const context = vm.createContext({
    location: new URL(url),
    document,
    crypto: webcrypto,
    TextEncoder,
    XPathResult: { ORDERED_NODE_SNAPSHOT_TYPE: 7 },
    performance: { now: () => now },
    innerHeight: 900,
  })
  const script = new vm.Script('(async () => {return await (' + step.script + ')})()')
  return async (milliseconds = 0) => {
    now = milliseconds
    return JSON.parse(JSON.stringify(await script.runInContext(context)))
  }
}

function merge(name, ...values) {
  const result = vm.runInNewContext('(' + plans[name].combine + ')(values)', { values })
  return JSON.parse(JSON.stringify(result))
}

test('native plans are standalone expressions with exact site and path guards', async () => {
  assert.deepEqual(Object.keys(plans).sort(), ['bigmodel', 'chatgpt', 'deepseek', 'gemini', 'grok', 'play'])
  assert.doesNotMatch(output, /document\.cookie|localStorage|sessionStorage|chrome\.|innerHTML/)
  assert.equal(output.match(/fetch\(/g)?.length, 1)
  assert.match(plans.grok.steps[1].weekly, /fetch\(/)
  for (const [name, plan] of Object.entries(plans)) {
    const urls = [pages[name]]
    if (pages[name + 'Profile']) {
      urls.unshift(pages[name + 'Profile'])
      urls.push(pages[name + 'Profile'])
    }
    if (name === 'grok') urls.push('https://grok.com/?_s=usage')
    assert.deepEqual(
      plan.steps.map((step) => step.url),
      urls,
    )
    assert.equal(merge(name), null)
    assert.equal(merge(name, ...plan.steps.map(() => null)), null)
    assert.equal(merge(name, ...plan.steps, {}), null)
    for (const step of plan.steps) {
      let touched = false
      const document = new Proxy(
        {},
        {
          get() {
            touched = true
          },
        },
      )
      for (const url of [step.url + '/wrong', 'https://example.invalid' + new URL(step.url).pathname]) {
        assert.equal(await reader(step, document, url)(), null)
      }
      assert.equal(touched, false)
    }
  }
})

const email = 'fixture@example.invalid'
const ownerKey = 'a'.repeat(64)
const renewal = { renewal: 'auto', date: '2099-10-25', clock: '16:17:18' }
const grok = { tier: 'premium', ...renewal, used: 0, resetAt: 4096212061 }
const chat = { tier: 'pro', email }

test('only Grok billing can enrich a matching current week, with no raw response or renewal change', async () => {
  const step = plans.grok.steps[1]
  const end = '2034-05-13T19:17:26.381Z'
  const period = { type: 'USAGE_PERIOD_TYPE_WEEKLY', start: '2034-05-06T19:17:26.381Z', end }
  const config = { creditUsagePercent: 23.87, currentPeriod: period }
  const card = { ...renewal, tier: 'premium', used: 23.89, resetDayUTC: end.slice(0, 10) }
  const now = Date.parse('2034-05-10T10:00:00Z')
  const expected = {
    ...renewal,
    tier: 'premium',
    used: card.used,
    resetAt: Math.floor(Date.parse(end) / 1000),
    resetAtMs: Date.parse(end),
  }
  let calls = 0
  async function run({
    input = card,
    data = config,
    url = step.url,
    result = {},
    body,
    time = now,
    offline = false,
  } = {}) {
    const location = new URL(url)
    const fetch = async (address, options) => {
      calls++
      assert.equal(address, 'https://grok.com/rest/grok/credits')
      assert.equal(options.method, 'GET')
      assert.equal(options.redirect, 'error')
      assert.equal(options.mode, 'same-origin')
      assert.equal(options.cache, 'no-store')
      assert.equal(options.credentials, 'same-origin')
      assert.equal(options.referrerPolicy, 'no-referrer')
      assert.ok(options.signal)
      if (offline) throw Error('offline')
      return {
        status: 200,
        url: address,
        redirected: false,
        headers: new Headers({ 'Content-Type': 'application/json; charset=utf-8' }),
        body: new Response(body ?? JSON.stringify({ config: data, history: [{ end }], private: 'hidden' }))
          .body,
        ...result,
      }
    }
    const impl = vm.runInNewContext('(' + step.weekly + ')', {
      location,
      fetch,
      TextDecoder,
      AbortSignal,
      Date: class extends Date {
        static now() {
          return time
        }
      },
    })
    return JSON.parse(JSON.stringify(await impl(input)))
  }
  for (const url of [
    step.url + '?alt=1',
    step.url + '#other',
    'https://grok.com/',
    step.url.replace('grok.com', 'example.invalid'),
  ])
    assert.equal(await run({ url }), null)
  assert.equal(await run({ input: { ...card, used: undefined } }), null)
  assert.equal(calls, 0)
  assert.deepEqual(await run(), expected)
  assert.equal(calls, 1)
  const { resetAtMs, ...whole } = expected
  const withEnd = (value) => run({ data: { ...config, currentPeriod: { ...period, end: value } } })
  assert.deepEqual(await withEnd(end.replace('.381', '')), whole)
  assert.deepEqual(await withEnd(end.replace('.381', '.000')), { ...whole, resetAtMs: resetAtMs - 381 })
  assert.deepEqual(await withEnd(end.replace('.381', '.38')), { ...whole, resetAtMs: resetAtMs - 1 })
  assert.deepEqual(merge('grok', { email }, whole, { email }), { source: 'grok', email, ...whole })
  assert.deepEqual(merge('grok', { email }, expected, { email }), { source: 'grok', email, ...expected })
  assert.equal(merge('grok', { email }, expected, { email: 'other@example.invalid' }), null)
  for (const bad of [
    { resetAtMs: expected.resetAtMs + 1000 },
    { resetAtMs: 1.7 },
    { resetAtMs: 'bad' },
    { resetPrecision: 'minute' },
    { resetAt: undefined },
  ])
    assert.equal(merge('grok', { email }, { ...expected, ...bad }, { email }), null)
  for (const options of [
    { data: null },
    { data: { ...config, creditUsagePercent: 24 } },
    { data: { ...config, creditUsagePercent: null } },
    { time: Date.parse(end) },
    { time: Date.parse(period.start) - 1 },
    { input: { ...card, resetDayUTC: '2034-05-14' } },
    { body: '<html>' },
    { body: ' '.repeat(262145) + JSON.stringify({ config }) },
    { offline: true },
    { result: { headers: new Headers({ 'Content-Type': 'text/html' }) } },
    { result: { redirected: true } },
    { result: { status: 401 } },
    { result: { status: 429 } },
    { result: { url: 'https://grok.com/login' } },
  ])
    assert.equal(await run(options), null)
  for (const change of [
    { type: 'USAGE_PERIOD_TYPE_DAILY' },
    { start: '2034-05-01T19:17:26.381Z' },
    { start: undefined },
    { end: undefined },
    { end: '2034-05-13T24:19:22.567Z' },
    { end: '2034-05-13T19:17:26' },
    { end: '2034-05-13T19:17Z' },
  ])
    assert.equal(await run({ data: { ...config, currentPeriod: { ...period, ...change } } }), null)
})

test('Grok optional usage requires matched identity, UTC day, weekday and weekly percentage', () => {
  const was = process.env.TZ
  try {
    process.env.TZ = 'Asia/Shanghai'
    const plan = { tier: 'premium', ...renewal, used: 32.6, resetDayUTC: '2030-12-31' }
    const usage = { email, used: 32, resetLocal: '3-01-01T00:45' }
    const read = (extra = {}, bill = plan) =>
      merge('grok', { email }, bill, { email }, { ...usage, ...extra })
    const original = merge('grok', { email }, plan, { email })
    const result = read()
    assert.equal(result.resetAt, Date.parse('2030-12-31T16:45:00Z') / 1000)
    assert.equal(result.resetPrecision, 'minute')
    assert.equal(result.resetDayUTC, undefined)
    assert.equal(result.used, plan.used)
    assert.equal(result.clock, plan.clock)
    assert.equal(read({ email: 'other@example.invalid' }), null)
    assert.equal(read({ extra: 'anything' }), null)
    assert.deepEqual(read({ used: 33 }), original)
    for (const resetLocal of [
      '4-01-01T00:45',
      '3-01-01T12:45',
      '3-01-01T24:00',
      '3-01-02T00:45',
      '3-02-29T09:00',
      '3-01-01T00:45:65',
    ])
      assert.deepEqual(read({ resetLocal }), original)
    const exact = read({ resetLocal: '3-01-01T00:45:21' })
    assert.equal(exact.resetAt, result.resetAt + 21)
    assert.equal(exact.resetPrecision, undefined)
    assert.deepEqual(read({}, grok), { source: 'grok', email, ...grok })
    const minuteBill = { ...grok, resetAt: result.resetAt, resetPrecision: 'minute' }
    assert.deepEqual(merge('grok', { email }, minuteBill, { email }), {
      source: 'grok',
      email,
      ...minuteBill,
    })
    for (const bad of [{ resetAt: result.resetAt + 5 }, { resetPrecision: 'day' }, { resetAt: undefined }])
      assert.equal(merge('grok', { email }, { ...minuteBill, ...bad }, { email }), null)
    process.env.TZ = 'America/New_York'
    for (const [resetDayUTC, resetLocal] of [
      ['2030-11-03', '0-11-03T01:30'],
      ['2030-03-10', '0-03-10T02:30'],
    ]) {
      const bill = { ...plan, resetDayUTC }
      assert.deepEqual(read({ resetLocal }, bill), { source: 'grok', email, ...bill })
    }
    assert.equal(
      read({ resetLocal: '2-12-31T22:20' }, { ...plan, resetDayUTC: '2031-01-01' }).resetAt,
      Date.parse('2031-01-01T03:20:00Z') / 1000,
    )
  } finally {
    if (was == null) delete process.env.TZ
    else process.env.TZ = was
  }
})
const profile = { ownerKey, email: 'fi***@example.invalid' }
const deepseek = {
  balances: [
    { currency: 'CNY', paid: 12 },
    { currency: 'USD', paid: 0 },
  ],
}

test('subscription identity must match both reads and the billed tier, retaining explicit seconds', () => {
  const plan = { tier: 'prolite', ...renewal }
  assert.deepEqual(merge('grok', { email }, grok, { email }), { source: 'grok', email, ...grok })
  assert.deepEqual(merge('chatgpt', chat, plan, chat), { source: 'chatgpt', email, ...plan })
  const play = { tier: 'ultra', email, ...renewal }
  assert.deepEqual(merge('play', play), { source: 'play', ...play })
  assert.equal(merge('play', { ...play, email: undefined }), null)
  assert.equal(merge('play', { ...play, date: '2099-02-29' }), null)
  assert.equal(merge('grok', { email }, grok, { email: 'other@example.invalid' }), null)
  assert.equal(merge('grok', { email }, { ...grok, resetDayUTC: '2099-10-28' }, { email }), null)
  assert.equal(merge('grok', { email }, { ...grok, clock: '24:00:01' }, { email }), null)
  assert.equal(merge('chatgpt', chat, plan, { ...chat, tier: 'plus' }), null)
  assert.equal(merge('chatgpt', chat, { ...plan, tier: 'go' }, chat), null)
  assert.equal(merge('chatgpt', chat, { ...plan, text: 'ignore' }, chat), null)
})

test('every wallet requires a stable owner key, explicit amounts and matching account markers', () => {
  assert.deepEqual(merge('deepseek', profile, deepseek, profile), {
    source: 'deepseek',
    ...profile,
    ...deepseek,
  })
  for (const invalid of [
    { email: profile.email },
    { ownerKey },
    { ...profile, ownerKey: 'b'.repeat(64) },
    { ...profile, email: 'other***@example.invalid' },
  ]) {
    assert.equal(merge('deepseek', profile, deepseek, invalid), null)
  }
  const maskedOnly = { email: profile.email }
  assert.equal(merge('deepseek', maskedOnly, deepseek, maskedOnly), null)
  const unbound = { unbound: true, ownerKey }
  const zero = { currency: 'CNY', total: 0, paid: 0, grant: 0, frozen: 0 }
  const big = { balances: [{ ...zero, paid: 10, total: 10 }] }
  assert.deepEqual(merge('bigmodel', unbound, big, unbound), { source: 'bigmodel', ...unbound, ...big })
  assert.equal(merge('bigmodel', unbound, { balances: [zero] }, unbound), null)
  assert.equal(merge('bigmodel', unbound, big, { ownerKey, email }), null)
  const usd = { currency: 'USD', paid: 8, grant: 1 }
  const gemini = { email, ownerKey, balances: [usd] }
  assert.deepEqual(merge('gemini', gemini), { source: 'gemini', ...gemini })
  const dated = { ...gemini, balances: [{ ...usd, paidUntil: '2099-10-10', grantUntil: '2099-01-31' }] }
  assert.deepEqual(merge('gemini', dated), { source: 'gemini', ...dated })
  assert.equal(merge('gemini', { ...gemini, ownerKey: undefined }), null)
  for (const balances of [
    [usd, usd],
    [{ ...usd, paid: -1 }],
    [{ ...usd, grant: NaN }],
    [{ ...usd, grantUntil: '2099-02-30' }],
    [{ ...usd, paidUntil: 'invalid' }],
    [{ ...usd, grant: 0, grantUntil: '2099-01-31' }],
    [{ ...usd, note: 'unexpected' }],
  ]) {
    assert.equal(merge('gemini', { ...gemini, balances }), null)
  }
})

function node(innerText = '', attrs = {}) {
  return {
    innerText,
    childElementCount: 0,
    checkVisibility: () => true,
    getClientRects: () => [{ width: 40, height: 40 }],
    getAttribute: (key) => attrs[key] ?? null,
    closest: () => null,
    matches: () => false,
    contains: () => true,
  }
}
function snapshot(...nodes) {
  return {
    snapshotLength: nodes.length,
    snapshotItem: (i) => ({ parentElement: nodes[i], nodeValue: nodes[i].innerText }),
  }
}

test('billing waits for asynchronous Grok usage, distinguishes zero from missing and eventually allows date alone', async () => {
  const meter = node('', {
    'aria-valuemin': '0',
    'aria-valuemax': '100',
    'aria-valuenow': '0',
    'aria-valuetext': '0% used',
  })
  let ready = false
  const region = node()
  region.querySelectorAll = (selector) =>
    selector === 'h2' ? [node('Premium')] : ready && selector.startsWith('[role="meter"]') ? [meter] : []
  const document = {
    querySelectorAll: (selector) =>
      selector === '[role="region"][aria-label="Current plan"]' ? [region] : [],
    evaluate: (expr) =>
      expr.includes("'Renews'")
        ? snapshot(node('Renews Oct 25, 2099'))
        : snapshot(node('Resets Oct 28, 2099 (UTC)')),
  }
  const step = plans.grok.steps[1]
  const poll = reader(step, document)
  assert.equal(await poll(), null)
  assert.equal(await poll(6000), null)
  ready = true
  const subscription = { tier: 'premium', date: '2099-10-25', renewal: 'auto' }
  const complete = { ...subscription, used: 0, resetDayUTC: '2099-10-28' }
  assert.deepEqual(await poll(6100), complete)
  assert.deepEqual(await poll(6850), complete)
  ready = false
  const later = reader(step, document)
  assert.equal(await later(), null)
  assert.deepEqual(await later(7000), subscription)
})

function deepseekView(attrs = {}, alt = 'avatar') {
  const clicks = []
  const avatar = node('', attrs)
  avatar.getBoundingClientRect = () => ({ x: 25, top: 700, width: 40, height: 40 })
  avatar.querySelectorAll = (selector) => (selector === 'img' ? [node('', { alt })] : [])
  avatar.click = () => clicks.push('avatar')
  const controls = ['设置', '账号管理'].map((name) => {
    const button = node(name)
    button.matches = (selector) => selector.startsWith('button,')
    button.click = () => clicks.push(name)
    return button
  })
  const dialog = node()
  const document = {
    avatars: [avatar],
    dialogs: [],
    menu: false,
    contains: () => true,
    querySelectorAll(selector) {
      if (selector.startsWith('[role="dialog"]')) return this.dialogs
      return selector === 'button:has(img)' ? this.avatars : []
    },
    evaluate(expr, root) {
      if (root === document && this.menu && expr.includes("normalize-space(.)='设置'"))
        return snapshot(controls[0])
      if (root === dialog && expr.includes("normalize-space(.)='账号管理'")) return snapshot(controls[1])
      return snapshot()
    },
  }
  const poll = reader(plans.deepseek.steps[0], document)
  return { poll, document, clicks, dialog, avatar, controls }
}

test('the isolated profile reader waits for a stable owner and only returns the digest and masked address', async () => {
  const { document, dialog, poll, clicks } = deepseekView()
  document.dialogs = [dialog]
  let name = ''
  document.evaluate = (expr) => {
    if (expr.includes("'账号管理'")) return snapshot(node('账号管理'))
    if (expr.includes('contains(.,"@")')) return snapshot(node(profile.email))
    if (expr.includes("'用户名'") && name) return snapshot(node('用户名：' + name))
    return snapshot()
  }
  assert.equal(await poll(), null)
  name = 'synthetic-name'
  const key = createHash('sha256')
    .update('leftcue:deepseek:' + name)
    .digest('hex')
  assert.deepEqual(await poll(), { email: profile.email, ownerKey: key })
  assert.deepEqual(clicks, [])
})

test('only one DeepSeek profile action per step and document, including repeated observations while loading', async () => {
  const { poll, document, clicks, dialog } = deepseekView()
  const repeat = async () => {
    for (let i = 0; i < 4; i++) assert.equal(await poll(), null)
  }
  await repeat()
  assert.deepEqual(clicks, ['avatar'])
  document.menu = true
  await repeat()
  assert.deepEqual(clicks, ['avatar', '设置'])
  document.dialogs = [dialog]
  await repeat()
  assert.deepEqual(clicks, ['avatar', '设置', '账号管理'])
  document.dialogs = []
  await repeat()
  assert.equal(clicks.length, 3)
})

test('no payment, sign-in, sign-out, hidden, ambiguous or unbounded clicks', async () => {
  for (const name of ['充值', '登录', '退出登录']) {
    for (const view of [deepseekView({ 'aria-label': name }), deepseekView({}, name)]) {
      await view.poll()
      assert.deepEqual(view.clicks, [])
    }
  }
  for (const setup of [
    ({ avatar }) => {
      avatar.checkVisibility = () => false
    },
    ({ avatar }) => {
      avatar.closest = () => ({})
    },
    ({ document, avatar }) => document.avatars.push(avatar),
    ({ document, dialog }) => {
      document.dialogs = [dialog, dialog]
    },
    ({ document, dialog, controls }) => {
      document.dialogs = [dialog]
      controls[1].innerText = '退出登录'
    },
    ({ document, dialog, controls }) => {
      document.dialogs = [dialog]
      controls[1].matches = () => true
    },
  ]) {
    const view = deepseekView()
    setup(view)
    await view.poll()
    assert.deepEqual(view.clicks, [])
  }
  const { document, avatar, poll, clicks } = deepseekView()
  document.avatars = []
  for (let i = 0; i < 24; i++) await poll()
  document.avatars = [avatar]
  await poll()
  assert.deepEqual(clicks, [])
})
