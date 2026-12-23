import test from 'node:test'
import assert from 'node:assert/strict'
import {
  apis,
  subscriptions,
  cardUpdate,
  latestAccountUpdate,
  readAccountSections,
  saveAccountSections,
  serviceName,
  serviceOptions,
  switchProduct,
} from '../src/accountSections.ts'

test('one service option covers both products and can be found by product name', () => {
  const rows = [
    { brand: 'Google', type: 'subscription' },
    { brand: 'Gemini', type: 'api' },
    { brand: 'ChatGPT', type: 'subscription' },
    { brand: 'Gemini', type: 'api' },
  ]
  const options = serviceOptions(rows)
  assert.deepEqual(
    options.map((o) => [o.key, o.note]),
    [
      ['Google', '3 个账号'],
      ['OpenAI', '1 个账号'],
    ],
  )
  assert.match(options[0].search, /Gemini API/)
  assert.match(options[1].search, /ChatGPT/)
  assert.deepEqual(
    rows.filter((r) => serviceName(r.brand) === 'Google').map((r) => r.brand),
    ['Google', 'Gemini', 'Gemini'],
  )
})

test('service names and editor choices use the same product pairs without guessing custom brands', () => {
  for (const [sub, api, name] of [
    ['Google', 'Gemini', 'Google'],
    ['ChatGPT', 'OpenAI', 'OpenAI'],
    ['Claude', 'Anthropic', 'Anthropic'],
    ['Z.ai', '智谱', '智谱'],
  ]) {
    assert.equal(serviceName(sub), name)
    assert.equal(serviceName(api), name)
    assert.equal(switchProduct(sub, 'api'), api)
    assert.equal(switchProduct(api, 'subscription'), sub)
  }
  for (const brand of ['Cursor', 'Grok', 'Gemini Proxy']) {
    assert.equal(serviceName(brand), brand)
    assert.equal(switchProduct(brand, 'api'), brand)
  }
})

test('account sections start expanded and persist independently without account details', (t) => {
  const storage = new Map()
  globalThis.window = {
    localStorage: {
      getItem: (key) => storage.get(key),
      setItem: (key, v) => storage.set(key, v),
    },
  }
  t.after(() => delete globalThis.window)
  const defaults = { subscription: true, api: true }
  assert.deepEqual(readAccountSections(), defaults)
  for (const subscription of [true, false]) {
    for (const api of [true, false]) {
      saveAccountSections({ subscription, api, account: 'private' })
      assert.deepEqual(readAccountSections(), { subscription, api })
      assert.deepEqual(JSON.parse(storage.get('leftcue.accountSections')), { subscription, api })
    }
  }
  storage.set('leftcue.accountSections', 'invalid')
  assert.deepEqual(readAccountSections(), defaults)
  storage.set('leftcue.accountSections', '{"subscription":false,"api":"false"}')
  assert.deepEqual(readAccountSections(), { subscription: false, api: true })
  Object.defineProperty(globalThis.window, 'localStorage', {
    get() {
      throw new Error('access denied')
    },
  })
  assert.deepEqual(readAccountSections(), defaults)
  assert.doesNotThrow(() => saveAccountSections(defaults))
})

test('card updates distinguish local edits, imports, website balances and account checks', () => {
  const a = { updated: 1000, brand: 'Gemini' }
  assert.deepEqual(cardUpdate(a), { label: '手动记录', at: 1000 })
  const wallet = { at: 100 }
  assert.deepEqual(cardUpdate({ ...a, wallet }), { label: '手动导入', at: 100 })
  wallet.browserKey = 'binding'
  assert.deepEqual(cardUpdate({ ...a, wallet }), { label: '本地余额记录', at: 100 })
  wallet.synced = true
  assert.deepEqual(cardUpdate({ ...a, wallet }), { label: '官网同步', at: 100 })
  const q = { brand: 'Grok', updated: 200, quota: { limitsAt: 120 } }
  assert.deepEqual(cardUpdate(q), { label: '周额度', at: 120 })
  assert.deepEqual(cardUpdate({ ...a, quota: { source: 'codex' } }), { label: '账号检查', at: 1000 })
  assert.deepEqual(cardUpdate({ ...a, quota: { source: 'agy' } }), { label: 'CLI 读取', at: 1000 })
})

test('only labeled Antigravity windows show a callback or an on-demand read and use the limits timestamp', () => {
  const card = { updated: 1000, brand: 'Google' }
  const quota = { source: 'agy', limitsAt: 900 }
  for (const [limitsSource, label] of [
    ['agy-passive', '会话回调'],
    ['agy-session', '按需读取'],
  ]) {
    assert.deepEqual(cardUpdate({ ...card, quota: { ...quota, limitsSource } }), { label, at: 900 })
    assert.deepEqual(cardUpdate({ ...card, quota: { source: 'agy', limitsSource } }), { label, at: 1000 })
    assert.equal(cardUpdate({ ...card, quota: { source: 'codex', limitsSource } }).label, '账号检查')
  }
  assert.equal(cardUpdate({ ...card, quota }).label, 'CLI 读取')
})

test('DeepSeek API balance origin survives disconnect and is independent of browser links', () => {
  const wallet = { source: 'deepseek', direct: true, at: 23, browserKey: 'old' }
  assert.deepEqual(cardUpdate({ wallet, brand: 'DeepSeek' }), { label: '官方接口', at: 23 })
  assert.equal(cardUpdate({ wallet: { ...wallet, direct: false } }).label, '本地余额记录')
  assert.equal(cardUpdate({ wallet: { ...wallet, direct: false, synced: true } }).label, '官网同步')
  assert.notEqual(cardUpdate({ wallet: { ...wallet, source: 'gemini' } }).label, '官方接口')
})

test('contact reuse requires a unique current local profile in the same service', async () => {
  const { localProfiles, sharedLogin } = await import('../src/accountSections.ts')
  const login = { brand: 'Google', quota: { source: 'agy', email: 'work@example.invalid' } }
  const wallet = { type: 'api', provider: 'Gemini', email: 'WORK@example.invalid' }
  assert.equal(sharedLogin(wallet, [login]), login)
  assert.equal(sharedLogin({ ...wallet, provider: 'OpenAI' }, [login]), undefined)
  assert.equal(sharedLogin({ ...wallet, email: 'other@example.invalid' }, [login]), undefined)
  assert.equal(sharedLogin(wallet, [login, login]), undefined)
  for (const patch of [
    { inactive: true },
    { stale: true },
    { failed: true },
    { email: 'w***@example.invalid' },
    { previous: ['email'] },
  ]) {
    assert.deepEqual(localProfiles([{ ...login, quota: { ...login.quota, ...patch } }], 'Gemini'), [])
  }
})

test('toolbar uses the newest actual reading across all cards, not a later profile check', () => {
  const rows = [
    { brand: 'Grok', updated: 900, quota: { limitsAt: 120 } },
    { brand: 'Gemini', updated: 800, wallet: { source: 'gemini', at: 140 } },
    { brand: 'Google', updated: 700, quota: { source: 'agy', limitsAt: 110 } },
  ]
  assert.equal(latestAccountUpdate([]), 0)
  assert.equal(latestAccountUpdate(rows), 140)
  assert.equal(
    latestAccountUpdate([...rows, { brand: 'ChatGPT', updated: 170, quota: { source: 'codex' } }]),
    170,
  )
})

test('DeepSeek is offered only for API accounts', () => {
  assert.ok(apis.includes('DeepSeek'))
  assert.ok(!subscriptions.includes('DeepSeek'))
  assert.equal(serviceName('DeepSeek'), 'DeepSeek')
  assert.equal(switchProduct('DeepSeek', 'subscription'), '')
  assert.equal(switchProduct(' deepseek ', 'api'), 'DeepSeek')
})

test('service filters start clear and persist only explicit built-in names, even after reset', async (t) => {
  const { loadSelectedServices, saveSelectedServices } = await import('../src/accountSections.ts')
  const data = new Map()
  globalThis.window = { localStorage: { getItem: (k) => data.get(k), setItem: (k, v) => data.set(k, v) } }
  t.after(() => delete globalThis.window)
  assert.deepEqual(loadSelectedServices(), [])
  saveSelectedServices(['Google', 'Google', 'Grok', 'private@example.invalid'])
  assert.deepEqual(loadSelectedServices(), ['Google', 'Grok'])
  assert.doesNotMatch([...data.values()].join(''), /private/)
  data.set('leftcue.settings.hiddenServices', '["Google"]')
  saveSelectedServices([])
  assert.deepEqual(loadSelectedServices(), [])
  globalThis.window.localStorage.getItem = () => '{'
  assert.deepEqual(loadSelectedServices(), [])
  Object.defineProperty(globalThis.window, 'localStorage', {
    get() {
      throw new Error('access denied')
    },
  })
  assert.deepEqual(loadSelectedServices(), [])
  assert.doesNotThrow(() => saveSelectedServices(['Grok']))
})

test('legacy exclusions preserve visible services without turning all or none into an active filter', async (t) => {
  const { loadSelectedServices } = await import('../src/accountSections.ts')
  let hidden = []
  globalThis.window = {
    localStorage: {
      getItem: (k) => (k === 'leftcue.settings.hiddenServices' ? JSON.stringify(hidden) : null),
    },
  }
  t.after(() => delete globalThis.window)
  assert.deepEqual(loadSelectedServices(), [])
  hidden = ['private@example.invalid']
  assert.deepEqual(loadSelectedServices(), [])
  hidden = ['Google', 'Grok', 'Google']
  const selected = loadSelectedServices()
  assert.ok(selected.includes('智谱') && selected.includes('OpenAI'))
  assert.ok(!selected.includes('Google') && !selected.includes('Grok'))
  hidden.push(...selected)
  assert.deepEqual(loadSelectedServices(), [])
})

test('editing metadata never advances a manual reading', async () => {
  const { measurementChanged } = await import('../src/accountSections.ts')
  for (const record of [
    { provider: 'Google', type: 'subscription', tier: 'plus', limits: [{ name: 'W', left: 0, reset: 3 }] },
    { provider: 'DeepSeek', type: 'api', currency: 'CNY', balance: 5 },
  ]) {
    assert.equal(measurementChanged(record, { ...record, alias: '工作', tag: '晚班', updated: 200 }), false)
    assert.equal(
      measurementChanged(record, { ...record, balance: 7, limits: [{ name: 'W', left: 10, reset: 3 }] }),
      true,
    )
  }
})
