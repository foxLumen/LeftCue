import test from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'

async function renderer(t) {
  const server = await createServer({
    root: fileURLToPath(new URL('..', import.meta.url)),
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    appType: 'custom',
  })
  t.after(() => server.close())
  return async (component, props, usage = false) => {
    const { default: view } = await server.ssrLoadModule('/src/' + component + '.vue')
    if (!usage) return renderToString(createSSRApp(view, props))
    const { default: settings } = await server.ssrLoadModule('/src/UsageSettings.vue')
    const { default: bills } = await server.ssrLoadModule('/src/BillImport.vue')
    return renderToString(
      createSSRApp({
        render: () =>
          h(view, props, {
            grok: () => [
              h(settings, { visible: true, afterSave() {} }),
              h(bills, { visible: !props.cacheOnly, onImported() {} }),
            ],
          }),
      }),
    )
  }
}

test('both routes offer the same settings, without separate import or source controls', async (t) => {
  const render = await renderer(t)
  const previous = globalThis.location
  t.after(() => {
    if (previous) globalThis.location = previous
    else delete globalThis.location
  })
  for (const hash of ['#usage', '#accounts']) {
    globalThis.location = { hash }
    const html = await render('App')
    assert.doesNotMatch(html, /数据来源|账号资料与额度来源|source-grid/)
    assert.equal(html.match(/账号设置/g)?.length, 1)
    assert.doesNotMatch(html, /导入账单|导入用量账单/)
    const toolbar = html.match(/<div class="tools"[^>]*>([\s\S]*?)<\/div>/)[1]
    assert.match(toolbar, /class="device-name".*最近更新.*账号设置.*<\/svg>\s*刷新\s*<\/button>/s)
    assert.doesNotMatch(toolbar, /全部刷新/)
    assert.match(html, hash === '#usage' ? /刷新本机数据/ : /刷新全部账号额度/)
  }
})

test('historical switches remain accessible when live accounts are unavailable', async (t) => {
  const render = await renderer(t)
  const html = await render(
    'AccountSettings',
    {
      cacheOnly: true,
      accounts: [],
      quotas: [],
      preferences: { accounts: [], revision: 0 },
      now: 1,
      busy: false,
      checking: false,
      setBusy() {},
      cardRefresh: new Map(),
      agyWait: 0,
      agyNotice: '',
      sync: { sources: [{ source: 'agy', manualOnly: true }] },
    },
    true,
  )
  assert.match(html, /Cursor 与 Grok 归属/)
  assert.doesNotMatch(html, /识别账号|设置周额度权限|登录|来源清单/)
})

test('bill imports are collapsed inline with both export formats and can be suppressed in cache mode', async (t) => {
  const render = await renderer(t)
  const html = await render('BillImport', { visible: true, onImported() {} })
  assert.match(html, /<details[^>]*><summary[^>]*>导入用量账单/)
  assert.doesNotMatch(html, /<details[^>]+ open|<dialog/)
  assert.match(html, /导入 Grok 用量 CSV/)
  assert.match(html, /导入 Cursor 用量 CSV/)
  assert.equal(html.match(/type="file"/g)?.length, 2)
  assert.equal(html.match(/ multiple/g)?.length, 1)
  const hidden = await render('BillImport', { visible: false, onImported() {} })
  assert.doesNotMatch(hidden, /导入|type="file"/)
})

test('Grok owns both history tools once even without a login, and Google keeps different accounts separate', async (t) => {
  const render = await renderer(t)
  const accounts = [
    { brand: 'Google', type: 'subscription', id: 'sub', alias: 'personal', provider: 'Google' },
    { brand: 'Grok', type: 'subscription', id: 'g', alias: 'one', provider: 'Grok' },
    { brand: 'Gemini', type: 'api', id: 'api', alias: 'work', provider: 'Gemini' },
    { brand: 'Grok', type: 'subscription', id: 'another', alias: 'two', provider: 'Grok' },
    { brand: 'DeepSeek', type: 'api', id: 'deep', alias: '', provider: 'DeepSeek' },
  ]
  const props = {
    accounts,
    quotas: [],
    preferences: { accounts: [], revision: 0 },
    now: 10,
    busy: false,
    checking: false,
    setBusy() {},
    cardRefresh: new Map(),
    agyWait: 0,
    agyNotice: '',
  }
  for (const extra of [
    {},
    { accounts: [] },
    { loading: true },
    { loadError: 'error' },
    { open: false },
    { cacheOnly: true },
  ]) {
    const html = await render('AccountSettings', { ...props, ...extra }, true)
    const sections = Object.fromEntries(
      [...html.matchAll(/<section class="service" aria-label="([^"]+)"[^>]*>([\s\S]*?)<\/section>/g)].map(
        ([, key, body]) => [key, body],
      ),
    )
    assert.equal(html.match(/aria-label="Grok"/g)?.length, 1)
    assert.match(sections.Grok, /Cursor 与 Grok 归属/)
    assert.equal(html.match(/Cursor 与 Grok 归属/g)?.length, 1)
    if (extra.cacheOnly) assert.doesNotMatch(html, /导入用量账单/)
    else {
      assert.match(sections.Grok, /导入用量账单/)
      assert.equal(html.match(/导入用量账单/g)?.length, 1)
    }
    if (!Object.keys(extra).length) {
      assert.equal(html.match(/aria-label="Google"/g)?.length, 1)
      assert.equal(sections.Google.match(/class="profile"/g)?.length, 2)
      assert.match(sections.Google, /订阅.*personal.*Gemini API.*work/s)
      assert.doesNotMatch(sections.Google, /导入用量账单/)
      assert.match(sections.DeepSeek, />API</)
      assert.doesNotMatch(sections.DeepSeek, /订阅/)
    } else assert.doesNotMatch(html, /personal|work|DeepSeek/)
  }
})

test('only the affected Grok login offers permission, and a linked website replaces it', async (t) => {
  const render = await renderer(t)
  const id = 'cursor-' + 'a'.repeat(32)
  const quota = {
    id,
    provider: 'Cursor',
    source: 'cursor',
    tier: 'premium',
    billingBrand: 'Grok',
    at: 149,
    email: 'test@example.invalid',
  }
  const view = (authorizeID, linked = false, failures = 0) =>
    render('AccountSettings', {
      accounts: [{ id, quota, brand: 'Grok', type: 'subscription', alias: '' }],
      quotas: [quota],
      preferences: { accounts: [], revision: 0 },
      now: 150,
      busy: false,
      checking: false,
      setBusy() {},
      cardRefresh: new Map(),
      agyWait: 0,
      agyNotice: '',
      sync: {
        sources: [{ source: 'cursor', canAuthorize: true, authorizeID, failures }],
        sites: linked ? { grok: id } : {},
      },
      browser: {
        available: true,
        enabled: linked ? ['grok'] : [],
        running: false,
        sources: linked ? { grok: { state: 'ok', at: 140 } } : {},
      },
    })
  assert.doesNotMatch(await view(undefined), /设置周额度权限/)
  assert.doesNotMatch(await view('other'), /设置周额度权限/)
  assert.doesNotMatch(await view(id, false, 1), /设置周额度权限/)
  const needed = await view(id)
  assert.match(needed, /始终允许/)
  assert.match(needed, /登录 Grok/)
  assert.match(needed, /设置周额度权限/)
  const linked = await view(id, true)
  assert.doesNotMatch(linked, /设置周额度权限|登录 Grok/)
  assert.match(linked, /退出/)
})

test('one Google identity offers reuse only for its matching Play session', async (t) => {
  const render = await renderer(t)
  const id = 'agy-' + 'b'.repeat(32)
  const quota = {
    id,
    source: 'agy',
    provider: 'Google',
    tier: 'ultra',
    tierAt: 40,
    email: 'person@example.invalid',
    at: 50,
  }
  const profile = {
    id,
    provider: 'Google',
    brand: 'Google',
    type: 'subscription',
    email: quota.email,
    quota,
    alias: '',
  }
  const account = {
    id: 'api',
    brand: 'Gemini',
    provider: 'Gemini',
    type: 'api',
    alias: '',
    email: 'PERSON@example.invalid',
  }
  const view = (
    email,
    play,
    state,
    { wallet, q = quota, others = [], playState = 'ok', sharedGoogle = false, linked = false } = {},
  ) =>
    render('AccountSettings', {
      accounts: [
        { ...profile, quota: q },
        { ...account, email, wallet },
      ],
      quotas: [q, ...others],
      sync: { sites: linked ? { play, gemini: account.id } : { play }, sources: [] },
      preferences: { accounts: [], revision: 1 },
      browser: {
        available: true,
        enabled: linked ? ['play', 'gemini'] : ['play'],
        sources: {
          play: { state: playState, at: 50 },
          gemini: state ? { state, at: 50, sharedGoogle } : undefined,
        },
      },
      now: 65,
      busy: false,
      checking: false,
      setBusy() {},
      cardRefresh: new Map(),
      agyWait: 0,
      agyNotice: '',
    })
  const html = await view(account.email, id)
  assert.match(html, /复用 Google 登录/)
  assert.match(await view(account.email, id, 'login_timeout'), /复用 Google 登录/)
  assert.doesNotMatch(await view('other@example.invalid', id, 'login_timeout'), /复用 Google 登录/)
  assert.doesNotMatch(await view('other@example.invalid', id, 'login_timeout'), /网页登录|重新登录|>登录</)
  assert.equal(html.match(/class="profile"/g)?.length, 1)
  assert.doesNotMatch(await view('other@example.invalid', id), /复用 Google 登录/)
  assert.doesNotMatch(await view(account.email, 'other'), /复用 Google 登录/)
  await t.test('an unsuccessful first attempt can be retried explicitly', async () => {
    assert.match(await view(account.email, id, 'paused'), /复用 Google 登录/)
    assert.doesNotMatch(await view('other@example.invalid', id, 'paused'), /复用 Google 登录/)
  })
  await t.test('only a former wallet can reconnect with a stale matching Play identity', async () => {
    const q = { ...quota, stale: true }
    const wallet = { source: 'gemini', browserKey: 'a'.repeat(64), at: 12, balances: [] }
    const restore = (overrides = {}) => view(account.email, id, undefined, { q, wallet, ...overrides })
    const html = await restore()
    assert.match(html, /复用 Google 登录/)
    assert.equal(html.match(/class="profile"/g)?.length, 2)
    assert.match(await restore({ playState: 'skipped' }), /复用 Google 登录/)
    const shared = { q, wallet, sharedGoogle: true }
    for (const state of ['paused', 'skipped', 'expired', 'login_timeout']) {
      const retry = await view(account.email, id, state, shared)
      assert.match(retry, /复用 Google 登录/)
      assert.doesNotMatch(retry, />取消关联</)
    }
    const linked = await view(account.email, id, 'paused', { ...shared, linked: true })
    assert.doesNotMatch(linked, /复用 Google 登录/)
    assert.match(linked, />取消关联</)
    assert.doesNotMatch(await restore({ playState: 'paused' }), /复用 Google 登录/)
    assert.doesNotMatch(await restore({ wallet: undefined }), /复用 Google 登录/)
    assert.doesNotMatch(await restore({ wallet: { ...wallet, browserKey: '' } }), /复用 Google 登录/)
    assert.doesNotMatch(await view(account.email, 'other', undefined, { q, wallet }), /复用 Google 登录/)
    assert.doesNotMatch(await view('other@example.invalid', id, undefined, { q, wallet }), /复用 Google 登录/)
    const duplicate = { ...q, id: 'agy-' + 'c'.repeat(32), inactive: true }
    assert.doesNotMatch(await restore({ others: [duplicate] }), /复用 Google 登录/)
    for (const bad of [{ failed: true }, { inactive: true }, { unidentified: true }, { previous: ['email'] }])
      assert.doesNotMatch(await restore({ q: { ...q, ...bad } }), /复用 Google 登录/)
    const email = 'p****n@example.invalid'
    assert.doesNotMatch(await view(email, id, undefined, { q: { ...q, email }, wallet }), /复用 Google 登录/)
  })
})

test('BigModel separates available and lifetime amounts and manual keys stay outside HTML', async (t) => {
  const render = await renderer(t)
  const wallet = {
    source: 'bigmodel',
    at: 10,
    direct: true,
    balances: [
      {
        currency: 'CNY',
        total: 11.1,
        available: 10.1,
        frozen: 1,
        giftTotal: 22,
        spendTotal: 100,
        rechargeTotal: 89.1,
      },
    ],
  }
  const html = await render('BalanceSummary', { wallet, now: 15, currency: 'CNY', spent: null })
  assert.match(
    html,
    /可用余额.*10.10.*<details[^>]*>.*当前余额.*11.10.*冻结金额.*1.00.*累计充值.*89.10.*累计赠送.*22.00.*累计消费.*100.00/s,
  )
  assert.doesNotMatch(html, /现金余额|赠金余额|有效期/)
  const prefs = {
    accounts: ['智谱', 'DeepSeek'].map((provider, i) => ({
      id: 'a' + i,
      provider,
      type: 'api',
      brand: provider,
      alias: '',
    })),
    revision: 1,
  }
  const view = (direct) =>
    render('AccountSettings', {
      accounts: prefs.accounts,
      preferences: prefs,
      quotas: [],
      now: 15,
      sync: { sources: [], bigModelAvailable: true, directAvailable: true, direct },
      browser: { available: true, running: false, enabled: [], sources: {} },
      busy: false,
      checking: false,
      setBusy() {},
      cardRefresh: new Map(),
      agyWait: 0,
      agyNotice: '',
    })
  const settings = await view()
  assert.equal(settings.match(/手动输入/g)?.length, 2)
  assert.doesNotMatch(settings, /打开账单/)
  const one = await view({ a0: { connected: true, saved: true } })
  assert.doesNotMatch(one, /打开账单/)
  assert.equal(one.match(/手动输入/g)?.length, 1)
  assert.match(one, /解除授权/)
  const bound = await view({
    a0: { connected: true, saved: true, keyMask: 'ab••••12', keyPath: '~/.pi/agent/auth.json' },
  })
  assert.match(bound, /ab••••12.*更换密钥.*解除授权.*~\/.pi\/agent\/auth.json/s)
  assert.doesNotMatch(bound, /钥匙串|前往官网/)
  assert.doesNotMatch(settings, /type="password"|设置周额度权限|网页登录|重新登录/)
})

test('API edits keep only relevant fields and do not expose IDs or backup billing on linked accounts', async (t) => {
  const render = await renderer(t)
  const account = {
    id: 'private-id',
    provider: 'DeepSeek',
    type: 'api',
    alias: '',
    email: 'account@example.invalid',
    tag: '开发账号',
    providerAccountId: 'private-provider-id',
    currency: 'CNY',
    balance: 10,
    spent: null,
    limits: [],
    cards: [],
    wallet: {
      direct: true,
      at: 1,
      source: 'deepseek',
      owner: 'unchanged',
      balances: [{ currency: 'CNY', total: 15, paid: 15, grant: 0 }],
    },
  }
  const edit = (a, connected) =>
    render('AccountEditor', {
      account: a,
      choices: [],
      unidentified: false,
      now: 10,
      limitNow: 10,
      fresh: false,
      busy: false,
      error: '',
      balanceConnected: connected,
    })
  const bound = await edit(account, true)
  assert.match(bound, /编辑 DeepSeek API 账号.*账号别名.*标签/s)
  assert.doesNotMatch(
    bound,
    /本地记录 ID|平台账号 ID|账号类型|币种|服务商|手填余额|可用余额|本月已用|API 账单|账号标记|密钥|private-id|private-provider-id|account@example/,
  )
  const snapshot = await edit(account, false)
  assert.match(snapshot, /更新或清除余额/)
  assert.doesNotMatch(snapshot, /备用手填余额|本机结算账号标记|平台账号 ID|本地记录 ID/)
  const manual = await edit({ ...account, wallet: undefined, email: '' }, false)
  assert.match(manual, /币种.*可用余额.*<details[^>]*>.*补充月用量/s)
  assert.doesNotMatch(manual, /平台账号 ID|本地记录 ID|API 账单/)
})

test('changes and revocation require a separate safe-default confirmation', async (t) => {
  const render = await renderer(t)
  for (const action of ['绑定', '更换', '解除', '退出']) {
    const title = action + '？'
    const view = await render('AccountConfirmation', {
      title,
      confirm: '确认' + action,
      disabled: true,
      danger: action === '解除',
    })
    assert.match(view, /<dialog[^>]*aria-label=/)
    assert.match(view, /<button[^>]*autofocus[^>]*>取消<\/button>/)
    assert.match(view, /<button[^>]*disabled[^>]*>确认/)
    assert.doesNotMatch(view, /type="submit"/)
  }
})

test('settings list owns account editing and service visibility, with secondary actions collapsed', async (t) => {
  const render = await renderer(t)
  const accounts = [
    { id: 'abc', brand: 'Google', provider: 'Google', type: 'subscription', alias: '私用' },
    { id: 'def', brand: 'Gemini', provider: 'Gemini', type: 'api', alias: '测试' },
    { id: 'ghi', brand: 'DeepSeek', provider: 'DeepSeek', type: 'api', alias: '' },
    { id: 'jkl', brand: '智谱', provider: '智谱', type: 'api', alias: '' },
  ]
  const props = {
    accounts,
    preferences: { accounts, revision: 2 },
    quotas: [],
    now: 5,
    busy: false,
    checking: false,
    setBusy() {},
    cardRefresh: new Map(),
    agyWait: 0,
    agyNotice: '',
    sync: { sources: [], directAvailable: true, bigModelAvailable: true },
    browser: { available: true, enabled: [], sources: {}, running: false },
  }
  const html = await render('AccountSettings', props, true)
  assert.match(html, /筛选服务商，多选，全部服务商/)
  assert.match(html, /class="ua-picker"[^>]+data-on="false"/)
  assert.doesNotMatch(html, /管理显示|清除筛选|已存密钥|>详情<|>编辑</)
  assert.match(html, /手动添加/)
  assert.equal(html.match(/修改(订阅|账号)资料/g)?.length, 4)
  assert.match(
    html,
    /<details[^>]*class="account-more"[^>]*>.*<summary[^>]*class="product-summary".*手动输入/s,
  )
  assert.doesNotMatch(html, /<details[^>]+ open(?: |>)/)
  for (const name of ['Google', 'DeepSeek', '智谱']) assert.ok(html.includes(name + ' API Key'))
  assert.doesNotMatch(html, /type="password"|type="file"[^>]*api-key/)
  assert.doesNotMatch(
    await render('AccountSettings', { ...props, cacheOnly: true }),
    /API Key|手动添加|管理显示/,
  )
})

test('settings filter includes only selected services and card edits stay inline without changing it', async (t) => {
  const render = await renderer(t)
  const saved = ['Google', 'DeepSeek', '智谱'].map((provider, i) => ({
    id: 'row' + i,
    provider,
    type: i ? 'api' : 'subscription',
    tag: '工作',
    alias: '测试' + i,
    limits: [],
    cards: [],
  }))
  const props = {
    accounts: saved.map((a) => ({ ...a, brand: a.provider, saved: a })),
    preferences: { accounts: saved, revision: 1 },
    quotas: [],
    now: 1,
    busy: false,
    checking: false,
    setBusy() {},
    cardRefresh: new Map(),
    agyWait: 0,
    agyNotice: '',
  }
  let selected = []
  const writes = []
  globalThis.window = {
    localStorage: {
      getItem: (k) => (k === 'leftcue.settings.selectedServices' ? JSON.stringify(selected) : null),
      setItem: (...args) => writes.push(args),
    },
  }
  t.after(() => delete globalThis.window)
  const visible = (html) =>
    [...html.matchAll(/<section class="service" aria-label="([^"]+)"([^>]*)>/g)]
      .filter(([, , attrs]) => !attrs.includes('display:none'))
      .map(([, name]) => name)
  const view = (target) => render('AccountSettings', { ...props, target })
  for (const names of [[], ['Google'], ['Google', '智谱'], ['Grok'], []]) {
    selected = names
    const html = await view()
    assert.deepEqual(
      visible(html),
      names.length && !names.includes('Grok') ? names : ['Google', 'DeepSeek', '智谱'],
    )
    assert.doesNotMatch(html, /class="editor-form"/)
  }
  selected = ['Google']
  const edit = await view({ edit: 'record/row1', tag: true })
  assert.deepEqual(visible(edit), ['Google', 'DeepSeek'])
  assert.match(edit, /筛选服务商，多选，Google/)
  assert.equal(edit.match(/<dialog\b/g)?.length, 1)
  assert.equal(edit.match(/<header\b/g)?.length, 1)
  assert.equal(edit.match(/class="editor-form"/g)?.length, 1)
  assert.match(
    edit,
    /<dialog aria-labelledby="settings-title"[^>]*><div class="settings-view"(?![^>]*display:none)/,
  )
  assert.match(
    edit,
    /账号设置.*测试0.*class="[^"]*chosen[^"]*".*?class="account-more"[^>]* open.*?测试1.*?class="editor-form".*?编辑 DeepSeek API 账号.*?class="tag-field".*?测试2/s,
  )
  assert.doesNotMatch(edit, /class="back-link"|class="editor-dialog"/)
  const add = await view({ edit: '' })
  assert.match(add, /class="toolbar".*?手动添加.*?class="editor-form".*?添加订阅账号.*?测试0/s)
  assert.deepEqual(visible(add), ['Google'])
  assert.deepEqual(writes, [])
})

test('only account settings contains an editor. Subscription identity and measurements start folded', async (t) => {
  const render = await renderer(t)
  const account = {
    id: 'note',
    provider: 'ChatGPT',
    type: 'subscription',
    tag: '个人',
    alias: '',
    limits: [],
    cards: [],
    until: 0,
    renewal: '',
    tier: 'plus',
    balance: null,
    spent: null,
  }
  const props = {
    account,
    choices: [],
    profiles: [],
    unidentified: false,
    now: 5,
    limitNow: 5,
    fresh: false,
    busy: false,
    error: '',
  }
  const html = await render('AccountEditor', props)
  assert.doesNotMatch(html, /<dialog|aria-label="账号类型"/)
  assert.match(html, /编辑 ChatGPT 订阅账号/)
  assert.match(html, /<details[^>]*><summary[^>]*>账号标识.*平台账号 ID/s)
  assert.match(html, /<details[^>]*><summary[^>]*>额度与重置.*剩余额度/s)
  const interrupted = await render('AccountEditor', { ...props, unavailable: '账号信息未能更新' })
  assert.match(interrupted, /账号信息未能更新.*重试/s)
  assert.match(interrupted, /class="editor-save"[^>]*disabled/)
  assert.match(interrupted, /class="editor-remove"[^>]*disabled/)
  assert.doesNotMatch(interrupted, /<button[^>]*disabled[^>]*>取消/)
  const add = await render('AccountEditor', { ...props, fresh: true })
  assert.match(add, /aria-label="账号类型".*订阅.*API/s)
})

test('saved and file keys can be replaced, old single card keys keep their own revocation rules', async (t) => {
  const render = await renderer(t)
  const props = {
    id: 'fake',
    provider: '智谱',
    pending: false,
    connected: true,
    mask: 'ab••••12',
    grantVersion: 'a'.repeat(64),
    wait: 0,
  }
  const stored = await render('WalletKeys', { ...props, stored: true })
  assert.match(stored, /ab••••12.*更换密钥.*解除授权/s)
  assert.doesNotMatch(stored, /密码|前往官网|\.json/)
  const original = await render('WalletKeys', props)
  assert.match(original, /解除授权/)
  assert.doesNotMatch(original, /更换密钥/)
  assert.doesNotMatch(original, /<button[^>]*disabled[^>]*>\s*解除授权/)
  const stale = await render('WalletKeys', { ...props, grantVersion: undefined })
  assert.match(stale, /<button[^>]*disabled[^>]*>\s*解除授权/)
})

test('editing a saved API Key label is separate from account details, key entry and authorization', async (t) => {
  const render = await renderer(t)
  const props = { source: 'deepseek', item: { id: 'test', alias: '测试项目', mask: 'ab••••12', inUse: true } }
  const label = await render('KeyAlias', props)
  assert.match(label, /测试项目.*修改密钥别名/s)
  assert.doesNotMatch(label, /password|解除授权|更换密钥/)
  assert.match(await render('KeyAlias', { ...props, item: { ...props.item, alias: '' } }), /添加密钥别名/)
})
