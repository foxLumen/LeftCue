import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import test from 'node:test'
import { readBalance } from '../browser/balances.js'

const deepseek = 'https://platform.deepseek.com/usage'
const gemini = 'https://aistudio.google.com/billing'
const bigmodel = 'https://bigmodel.cn/finance-center/finance/overview'
const profile = 'https://bigmodel.cn/usercenter/settings/account'
const key = (kind, id) =>
  createHash('sha256')
    .update('leftcue:' + kind + ':' + id)
    .digest('hex')

// Synthetic rendered nodes. Reject attempts to read an entire element or
// its unrelated data. XPath matching is simulated separately from JS access.
function el(tag, ...children) {
  const attrs = typeof children[0] === 'object' && !children[0].nodeType ? children.shift() : {}
  const node = {
    tag,
    attrs,
    nodeType: 1,
    get textContent() {
      throw new Error('unexpected subtree access')
    },
    get innerText() {
      throw new Error('unexpected subtree access')
    },
    getAttribute(name) {
      return attrs[name]
    },
    querySelectorAll(selector) {
      return walk(this)
        .slice(1)
        .filter((n) => n.tag === selector)
    },
    matches(selector) {
      return selector
        .split(',')
        .some(
          (s) =>
            s === tag ||
            (attrs.role && s === '[role="' + attrs.role + '"]') ||
            (attrs.hidden && s === '[hidden]') ||
            (attrs.detail && s.includes('credit details')),
        )
    },
    closest(selector) {
      return this.matches(selector) ? this : this.parentElement?.closest(selector)
    },
    checkVisibility() {
      return !attrs.transparent && (!this.parentElement || this.parentElement.checkVisibility())
    },
    getClientRects() {
      return attrs.noBox ? [] : [{ width: 1, height: 1 }]
    },
  }
  node.childNodes = children.map((child) =>
    typeof child !== 'string'
      ? child
      : {
          nodeType: 3,
          raw: child,
          length: child.length,
          get nodeValue() {
            if (attrs.private) throw new Error('private field')
            return child
          },
        },
  )
  node.childElementCount = node.childNodes.filter((n) => n.nodeType === 1).length
  node.firstChild = node.childNodes[0]
  node.firstElementChild = node.childNodes.find((n) => n.nodeType === 1)
  node.childNodes.forEach((n, i) => {
    n.parentElement = node
    n.nextSibling = node.childNodes[i + 1]
    n.nextElementSibling = node.childNodes.slice(i + 1).find((child) => child.nodeType === 1)
  })
  return node
}
const div = (...children) => el('div', ...children)
const span = (...children) => el('span', ...children)
const row = (label, value) => div(div(label), div(value))
const walk = (node) => [node, ...(node.childNodes || []).flatMap(walk)]

function read(page, url, ...children) {
  return inFrame({}, page, url, ...children)
}
function inFrame({ window, payment }, page, url, ...children) {
  const location = new URL(url)
  const body = el('body', ...children, div({ private: true }, 'Unrelated billing history'))
  const document = {
    querySelectorAll(selector) {
      if (selector.startsWith('iframe')) return walk(body).filter((n) => n.tag === 'iframe')
      return walk(body).filter(({ attrs }) =>
        selector.includes('aria-label')
          ? attrs?.['aria-label']?.startsWith('Google Account')
          : attrs?.role === 'dialog',
      )
    },
    evaluate(selector, root) {
      const terms = Array.from(selector.matchAll(/,'([^']+)'\)/g), (match) => match[1])
      const nodes = walk(root === document ? body : root).filter((n) => {
        if (n.nodeType !== 3) return false
        if (selector.includes('eligible gcp credits') && selector.includes('contains('))
          return /eligible gcp credits/i.test(n.raw)
        if (selector.includes('div[not(*)]'))
          return n.parentElement.tag === 'div' && n.raw.includes('@') && n.raw.includes('*')
        return terms.some((label) => n.raw.trim().toLowerCase().startsWith(label))
      })
      return { snapshotLength: nodes.length, snapshotItem: (index) => nodes[index] }
    },
  }
  // Rehydrate only the function inside the isolated WebKit world.
  const isolated = new Function(
    'document',
    'location',
    'XPathResult',
    'window',
    'return (' + readBalance.toString() + ')',
  )
  return isolated(document, location, { ORDERED_NODE_SNAPSHOT_TYPE: 7 }, window)(page, payment)
}

const ds = (...amounts) => div(div(span('充值余额')), div(...amounts.map((s) => span(s))))
const dsDialog = (...items) => div({ role: 'dialog' }, div('账号管理'), ...items)

test('DeepSeek skips the timestamp beside the title and pairs amounts with their adjacent currency codes', async () => {
  const card = (usd) =>
    div(
      div(span('充值余额'), span({ private: true }, '更新时间'), span('¥999')),
      div(span('¥3.00'), span('CNY'), span('·'), span('$4.00'), span(usd)),
    )
  assert.deepEqual(await read('deepseek', deepseek, card('USD')), {
    balances: [
      { currency: 'CNY', paid: 3 },
      { currency: 'USD', paid: 4 },
    ],
  })
  assert.equal(await read('deepseek', deepseek, card('CNY')), null)
  assert.deepEqual(await read('deepseek', deepseek, div('充值余额：¥5.00')), {
    balances: [{ currency: 'CNY', paid: 5 }],
  })
})

test('DeepSeek splits visible paid amounts by explicit currency, not by order or other balances', async () => {
  const value = ds('$12.34', 'USD', '/', '￥5.6', 'CNY')
  assert.deepEqual(
    await read('deepseek', deepseek, value, row('原始赠金额', '¥99'), div({ hidden: true }, ds('$888'))),
    {
      balances: [
        { currency: 'USD', paid: 12.34 },
        { currency: 'CNY', paid: 5.6 },
      ],
    },
  )
  assert.deepEqual(await read('deepseek', deepseek, ds('¥0', 'CNY', '|', '$3', 'USD')), {
    balances: [
      { currency: 'CNY', paid: 0 },
      { currency: 'USD', paid: 3 },
    ],
  })
  for (const card of [ds('12.34'), ds('$12', 'CNY'), ds('¥1', '¥2'), ds('¥1', '充值记录'), ds('€10')]) {
    assert.equal(await read('deepseek', deepseek, card), null)
  }
  assert.equal(await read('deepseek', deepseek, value, ds('$20')), null)
})

test('DeepSeek identity is read only inside a single visible account management dialog', async () => {
  const email = 'de***@example.invalid'
  const account = dsDialog(div(email), row('用户名', 'synthetic-name'))
  assert.deepEqual(await read('deepseekProfile', deepseek, account, div('other***@example.invalid')), {
    email,
    ownerKey: key('deepseek', 'synthetic-name'),
  })
  assert.deepEqual(await read('deepseekProfile', deepseek, dsDialog(div(email))), { email })
  for (const block of [
    div(email),
    div({ role: 'dialog' }, div(email)),
    dsDialog(div('user@example.invalid')),
    dsDialog(div(email), div('other***@example.invalid')),
    dsDialog(div({ transparent: true }, email)),
  ])
    assert.equal(await read('deepseekProfile', deepseek, block), null)
  assert.equal(await read('deepseekProfile', deepseek, account, dsDialog(div(email))), null)
})

const google = () => el('a', { 'aria-label': 'Google Account: Example (demo@example.invalid)' })
const billing = () => row('Billing account ID', '000000-ABCDEF-000000')
const prepay = () => row('Prepay balance', '$45.00')
const credit = () => row('Eligible GCP credits', 'US$9.10')

test('Gemini requires the account email and one visible billing ID, ignoring incentives and detail breakdowns', async () => {
  const result = await read(
    'gemini',
    gemini,
    google(),
    billing(),
    prepay(),
    credit(),
    row('Welcome credit', '$999'),
    row('Credit details', '$998'),
    div({ detail: true }, row('Eligible GCP credits', '$997')),
  )
  assert.deepEqual(result, {
    email: 'demo@example.invalid',
    ownerKey: key('gemini', '000000-ABCDEF-000000'),
    balances: [{ currency: 'USD', paid: 45, grant: 9.1 }],
  })
  for (const parts of [
    [billing(), prepay(), credit()],
    [google(), prepay(), credit()],
    [google(), billing(), prepay()],
    [google(), billing(), credit()],
    [google(), google(), billing(), prepay(), credit()],
    [google(), billing(), row('Billing account ID', '111111-ABCDEF-111111'), prepay(), credit()],
    [google(), billing(), prepay(), credit(), row('Eligible GCP credits', '$3')],
    [google(), billing(), prepay(), row('Welcome credit', '$55')],
  ])
    assert.equal(await read('gemini', gemini, ...parts), null)
})

test('BigModel retains a visible unbound status and hashes only explicit account IDs', async () => {
  const contact = div('联系邮箱：未设置 ', span('绑定邮箱'))
  const id = div('账号ID：', span('50000012345678'))
  const ownerKey = key('bigmodel', '50000012345678')
  const syntheticPhone = '138' + '0'.repeat(8)
  assert.deepEqual(await read('bigmodelProfile', profile, id, contact), { ownerKey, unbound: true })
  assert.deepEqual(await read('bigmodelProfile', profile, id, row('联系邮箱', 'hello@example.invalid')), {
    ownerKey,
    email: 'hello@example.invalid',
  })
  assert.equal(await read('bigmodelProfile', profile, contact), null)
  assert.equal(await read('bigmodelProfile', profile, id), null)
  assert.equal(await read('bigmodelProfile', profile, contact, row('账号ID', syntheticPhone)), null)
  assert.equal(await read('bigmodelProfile', profile, contact, row('手机号', syntheticPhone)), null)
})

test('BigModel requires all four visible numeric fields and skips all-zero loading frames', async () => {
  const amounts = (total) => [
    row('当前余额', total),
    row('现金余额', '0.00 元'),
    row('赠金余额', '0.00 元'),
    row('冻结金额', '0.00 元'),
  ]
  assert.deepEqual(await read('bigmodel', bigmodel, ...amounts('12.30 元')), {
    balances: [{ currency: 'CNY', total: 12.3, paid: 0, grant: 0, frozen: 0 }],
  })
  for (const parts of [
    amounts('0.00 元'),
    amounts('$12'),
    amounts('12 元').slice(0, 3),
    amounts('加载中'),
    amounts('12 元').concat(row('现金余额', '3 元')),
  ]) {
    assert.equal(await read('bigmodel', bigmodel, ...parts), null)
  }
})

test('invalid origins, paths and unrecognized page names do not extract anything', async () => {
  for (const [page, url] of [
    ['deepseek', deepseek.replace('https:', 'http:')],
    ['deepseek', deepseek + '/transactions'],
    ['deepseek', deepseek.replace('.com/', '.com.example.invalid/')],
    ['deepseek', gemini],
    ['__proto__', deepseek],
  ]) {
    assert.equal(await read(page, url, ds('¥50')), null)
  }
})

test('AI Studio joins the matching visible payment widget to the selected Google user only', async () => {
  const parent = { length: 1 }
  const child = { parent, top: parent, name: 'payments-widget-containerIframe' }
  parent[0] = child
  parent.frames = parent
  const url = 'https://payments.google.com/payments/u/1/embedded_landing_page'
  const payment = await inFrame(
    { window: child },
    'prepay',
    url,
    div('Prepay'),
    row('Credit balance', '$5.00'),
    row('Auto-reload', '$60'),
  )
  assert.deepEqual(payment, { user: '1', index: 0, paid: 5 })
  const widget = div(div(div(div(span('Credit balance')))), div(div('$5.00'), div('Auto-reload')))
  assert.deepEqual(await inFrame({ window: child }, 'prepay', url, div('Prepay'), widget), payment)
  for (const wrong of [url + '/other', url.replace('payments.google.com', 'example.invalid')])
    assert.equal(
      await inFrame({ window: child }, 'prepay', wrong, div('Prepay'), row('Credit balance', '$5.00')),
      null,
    )
  assert.equal(await inFrame({ window: child }, 'prepay', url, row('Credit balance', '$5.00')), null)
  assert.equal(
    await inFrame({ window: child }, 'prepay', url, div('Prepay'), row('Credit balance', '¥5.00')),
    null,
  )
  const frame = () => Object.assign(el('iframe'), { contentWindow: child })
  const bill = (user, amount, ...extra) =>
    inFrame(
      { window: parent, payment: amount },
      'gemini',
      'https://aistudio.google.com/u/' + user + '/billing',
      google(),
      row('Billing account', 'My Billing Account'),
      el('button', 'ID: 000000-ABCDEF-000000', span('file_copy')),
      el('button', '$12.50 eligible GCP credits'),
      frame(),
      ...extra,
    )
  assert.deepEqual(await bill(1, payment), {
    email: 'demo@example.invalid',
    ownerKey: key('gemini', '000000-ABCDEF-000000'),
    balances: [{ currency: 'USD', paid: 5, grant: 12.5 }],
  })
  assert.equal(await bill(0, payment), null)
  assert.equal(await bill(1, { ...payment, index: 1 }), null)
  assert.equal(await bill(1, payment, frame()), null)
  assert.equal(await bill(1, payment, el('button', '$13.50 eligible GCP credits')), null)
  assert.equal(await bill(1, payment, el('button', 'ID: 000000-000000-000000')), null)
})

test('Gemini expiry dates belong to the named balance, never a subscription or conflicting credits', async () => {
  const sample = (...dates) => read('gemini', gemini, google(), billing(), prepay(), credit(), ...dates)
  const pair = await sample(row('Prepay expiration date', '2099-10-10'), row('GCP 赠金到期日', '2099-01-31'))
  assert.deepEqual(pair.balances[0], {
    currency: 'USD',
    paid: 45,
    grant: 9.1,
    paidUntil: '2099-10-10',
    grantUntil: '2099-01-31',
  })
  const bad = await sample(
    row('Subscription renewal', '2099-09-09'),
    row('预付余额到期日', '2099-02-29'),
    row('GCP 赠金到期日', '2099-01-31'),
    row('GCP 赠金到期日', '2099-02-28'),
  )
  assert.deepEqual(bad.balances[0], { currency: 'USD', paid: 45, grant: 9.1 })
})

import { googleCredits, parseGrant } from '../browser/googleCredits.js'
test('Google credits detail amount and expiration stay separate from the available balance', () => {
  const detail = '$12.34 of $71.00 available'
  assert.deepEqual(parseGrant('Expires: Nov 25, 2099', detail), {
    grantUntil: '2099-11-25',
    detailGrant: 12.34,
  })
  assert.equal(parseGrant('Expires: Feb 29, 2099', detail), undefined)
  assert.equal(parseGrant('Expires: Nov 25, 2099', '$0.00 of $71.00 available'), undefined)
})

import { googleDate, prepaySummary } from '../browser/googleCredits.js'
test('Payments summary only accepts a single credit from the named frame and exact grid', () => {
  const cell = (innerText) => ({
    innerText,
    checkVisibility: () => true,
    getClientRects: () => [1],
    closest: () => null,
  })
  const row = { ...cell(''), querySelectorAll: () => ['Nov 25, 2098', '$5.00', 'Dec 1, 2099'].map(cell) }
  const rows = [row]
  const grid = {
    ...cell(''),
    querySelectorAll: (s) => (s === 'thead th' ? ['Purchased', 'Amount', 'Expires'].map(cell) : rows),
  }
  const run = Function(
    'document',
    'window',
    'location',
    'parseDate',
    'return (' + prepaySummary.toString() + ')(false,parseDate)',
  )
  const parent = []
  const frame = { name: 'payments-widget-containerIframe', parent, top: parent }
  parent.push(frame)
  const read = () =>
    run(
      { querySelectorAll: () => [grid] },
      frame,
      new URL('https://payments.google.com/gp/w/u/1/embedded/prepaycredits'),
      googleDate,
    )
  assert.deepEqual(read(), { paid: 5, user: '1', index: 0, paidUntil: '2099-12-01' })
  rows.push(row)
  assert.equal(read(), null)
  rows.pop()
  frame.name = 'other'
  assert.equal(read(), null)
  assert.equal(googleDate('Feb 29, 2099'), undefined)
})

async function creditDialog({
  account = '000000-abcdef-000000',
  email = 'demo@example.invalid',
  split,
  change,
  buttons,
  bill = {
    email: 'demo@example.invalid',
    ownerKey: key('gemini', '000000-ABCDEF-000000'),
    balances: [{ grant: 3 }],
  },
} = {}) {
  const visible = {
    isConnected: true,
    checkVisibility: () => true,
    getClientRects: () => [{}],
    closest: () => null,
  }
  const value = { ...visible, textContent: account }
  const id = {
    ...visible,
    textContent: split ? 'ID:' : 'ID: ' + account,
    nextElementSibling: split ? value : null,
  }
  const spans = buttons ? buttons.flatMap((b) => b.querySelectorAll('span')) : split ? [id, value] : [id]
  const selector = { querySelectorAll: (s) => (s === 'button' ? buttons || [] : spans) }
  const avatar = { ...visible, getAttribute: () => 'Google Account: Example (' + email + ')' }
  let clicks = 0
  const button = {
    ...visible,
    innerText: '$3 eligible GCP credits',
    textContent: '$3 eligible GCP credits',
    closest: (s) =>
      s === 'ms-billing-account-selector' ? selector : clicks && s.includes('aria-hidden') ? {} : null,
    hasAttribute: () => false,
    click: () => clicks++,
  }
  const row = {
    ...visible,
    querySelectorAll: () => [{}, { innerText: 'Expires: Jan 1, 2030' }, { innerText: '$3 of $4 available' }],
  }
  const document = {
    querySelectorAll: (s) => (s.includes('aria-label') ? [avatar] : s.includes('tbody') ? [row] : [button]),
  }
  const run = new Function('document', 'location', 'setTimeout', 'return (' + googleCredits.toString() + ')')
  const wait = (resolve) => {
    if (typeof change === 'function') change()
    if (change === 'dialog') value.textContent = '000000-AAAAAA-000000'
    resolve()
  }
  const pending = run(document, new URL(gemini), wait)(bill, parseGrant)
  if (change === 'digest') value.textContent = '000000-AAAAAA-000000'
  return { result: await pending, clicks }
}

test('Google credits refuses a different billing ID before clicking', async () => {
  assert.deepEqual(await creditDialog({ account: '000000-AAAAAA-000000' }), { result: null, clicks: 0 })
})
test('Google credits requires exact email before clicking', async () => {
  assert.deepEqual(await creditDialog({ email: 'otherdemo@example.invalid' }), { result: null, clicks: 0 })
})
test('Google credits rechecks a separate ID value across both waits', async () => {
  assert.deepEqual(await creditDialog({ split: true, change: 'digest' }), { result: null, clicks: 0 })
  assert.deepEqual(await creditDialog({ split: true, change: 'dialog' }), { result: null, clicks: 1 })
})
test('Google credits opens matching inline and separate IDs', async () => {
  for (const split of [true, false]) {
    const { result, clicks } = await creditDialog({ split, email: 'Demo@example.invalid' })
    assert.equal(clicks, 1)
    assert.equal(result.balances[0].grantUntil, '2030-01-01')
  }
})

test('AI Studio direct-text billing ID survives the credits dialog only while unique and unchanged', async () => {
  const parent = []
  const child = { parent, top: parent, name: 'payments-widget-containerIframe' }
  parent.push(child)
  parent.frames = parent
  const id = el('button', 'ID: 000000-ABCDEF-000000', span('file_copy'))
  Object.defineProperty(id.firstElementChild, 'textContent', { value: 'file_copy' })
  id.isConnected = id.firstChild.isConnected = true
  const bill = await inFrame(
    { window: parent, payment: { user: '0', index: 0, paid: 5 } },
    'gemini',
    gemini,
    google(),
    id,
    el('button', '$3 eligible GCP credits'),
    Object.assign(el('iframe'), { contentWindow: child }),
  )
  assert.equal(bill.balances[0].paid, 5)
  const { result, clicks } = await creditDialog({ bill, buttons: [id] })
  assert.equal(clicks, 1)
  assert.deepEqual(result.balances[0], {
    currency: 'USD',
    paid: 5,
    grant: 3,
    detailGrant: 3,
    grantUntil: '2030-01-01',
  })
  const duplicate = el('button', 'ID: 000000-AAAAAA-000000')
  duplicate.isConnected = duplicate.firstChild.isConnected = true
  assert.deepEqual(await creditDialog({ bill, buttons: [duplicate] }), { result: null, clicks: 0 })
  assert.deepEqual(await creditDialog({ bill, buttons: [id, duplicate] }), { result: null, clicks: 0 })
  id.attrs.hidden = true
  assert.deepEqual(await creditDialog({ bill, buttons: [id] }), { result: null, clicks: 0 })
  id.attrs.hidden = false
  const change = () =>
    Object.defineProperty(id.firstChild, 'nodeValue', { value: duplicate.firstChild.nodeValue })
  assert.deepEqual(await creditDialog({ bill, buttons: [id], change }), { result: null, clicks: 1 })
})
