import test from 'node:test'
import assert from 'node:assert/strict'
import { readSubscription } from '../browser/subscriptions.js'
import { combine } from '../browser/sites.js'

const addresses = {
  grokProfile: 'https://grok.com/dashboard/my-settings',
  grok: 'https://grok.com/dashboard/billing',
  grokUsage: 'https://grok.com/?_s=usage',
  chatgptProfile: 'https://chatgpt.com/settings/account',
  chatgpt: 'https://chatgpt.com/settings/billing',
  play: 'https://play.google.com/store/account/subscriptions?authuser=0',
}
const email = 'demo+read@example.invalid'

// A tiny synthetic DOM for this reader's selectors. Throw on broad text
// access, hidden fields, or forbidden content. No browser or network.
function element(tag, attrs = {}, ...contents) {
  const children = contents.filter((v) => typeof v === 'object')
  const node = {
    tag,
    children,
    childNodes: contents.map((n) => (typeof n === 'string' ? { nodeType: 3, nodeValue: n } : n)),
    childElementCount: children.length,
    attrs,
    label: contents.filter((v) => typeof v === 'string').join(''),
    get innerText() {
      assert.ok(!children.length && this.checkVisibility() && !this.poison, 'read outside a visible leaf')
      return this.label
    },
    getAttribute(key) {
      return attrs[key] ?? null
    },
    checkVisibility() {
      return !this.hidden && (!this.parentElement || this.parentElement.checkVisibility())
    },
    getClientRects() {
      return [{ width: this.zero ? 0 : 100, height: 12 }]
    },
    matches(selectors) {
      return selectors.split(',').some((s) => {
        const tagName = s.split('[')[0]
        if (tagName && tagName !== tag) return false
        return [...s.matchAll(/\[([\w-]+)(?:([*^]?=)"([^"]*)"( i)?)?\]/g)].every(([, k, op, v, ci]) => {
          if (!(k in attrs)) return false
          const a = ci ? attrs[k].toLowerCase() : attrs[k]
          if (op === '^=') return a.startsWith(v)
          if (op === '*=') return a.includes(v)
          return !op || a === v
        })
      })
    },
    closest(selector) {
      return this.matches(selector) ? this : this.parentElement?.closest(selector)
    },
    contains(value) {
      return value === this || children.some((n) => n.contains(value))
    },
    all() {
      return children.flatMap((n) => [n, ...n.all()])
    },
    querySelectorAll(selector) {
      return this.all().filter((n) => n.matches(selector))
    },
  }
  children.forEach((child, index) => {
    child.parentElement = node
    child.nextElementSibling = children[index + 1]
  })
  return node
}
const div = (...nodes) => element('div', {}, ...nodes)
const span = (text) => element('span', {}, text)
const region = (label, ...nodes) => element('div', { role: 'region', 'aria-label': label }, ...nodes)
const privateText = (text) => Object.assign(span(text), { poison: true })
const hidden = (node) => Object.assign(node, { hidden: true })

function read(page, root, url = addresses[page]) {
  const document = element('document', {}, root)
  document.getElementById = (id) => document.all().find((node) => node.attrs.id === id)
  document.evaluate = (xpath, scope) => {
    assert.ok(xpath.startsWith('.//text()['))
    const labels = [...xpath.matchAll(/starts-with\(normalize-space\(\.\),'([^']+)'\)/g)].map((m) => m[1])
    const workspace = xpath.includes("'current workspace'")
    const exact = /normalize-space\(\.\)='([^']+)'/.exec(xpath)?.[1]
    assert.ok(labels.length || workspace || exact)
    const matches = scope
      .all()
      .filter((n) =>
        exact
          ? n.label.trim() === exact
          : workspace
            ? n.label.toLowerCase().includes('current workspace')
            : labels.some((s) => n.label.trim().startsWith(s)),
      )
    return { snapshotLength: matches.length, snapshotItem: (i) => ({ parentElement: matches[i] }) }
  }
  // The reader is serialized, so no module variables are available.
  const inject = new Function(
    'document',
    'location',
    'XPathResult',
    'page',
    'return (' + readSubscription.toString() + ')(page)',
  )
  return inject(document, new URL(url), { ORDERED_NODE_SNAPSHOT_TYPE: 7 }, page)
}

test('only the exact destination for the requested page is inspected', () => {
  const fake = privateText('Profile')
  fake.all = () => assert.fail('unrelated URL inspected')
  for (const [page, url] of Object.entries(addresses)) {
    const origin = new URL(url).origin
    for (const other of [
      url.replace('https:', 'http:'),
      url.replace(origin, origin + '.invalid'),
      url.replace(origin, origin + ':8443'),
      url.replace(origin, origin + '/other'),
    ]) {
      assert.equal(read(page, fake, other), null)
    }
  }
  assert.equal(read('grokProfile', fake, addresses.grok), null)
  assert.equal(read('constructor', fake, addresses.grok), null)
})

function profile(value, label = 'Email', ref = 'field') {
  return element(
    'section',
    {},
    element('h2', {}, 'Profile'),
    element('div', { id: 'field' }, label),
    element('div', { role: 'group', 'aria-labelledby': ref }, div(value)),
    privateText('another@example.invalid'),
  )
}

function settings({
  line = 'Resets Wed, Jan 1 at 12:45 AM',
  used = '32',
  percent = '32',
  title = 'Weekly Premium Limit',
  selected = 'true',
  extra = [],
  account = email,
} = {}) {
  const info = div(element('span', {}, span(percent + '%'), span('used')), span(line), ...extra)
  const meter = element('div', {
    role: 'progressbar',
    'aria-valuenow': used,
    'aria-valuemin': '0',
    'aria-valuemax': '100',
  })
  const dialog = element(
    'div',
    { role: 'dialog' },
    element('h2', {}, 'Settings'),
    element('button', { 'aria-current': selected }, span('Usage')),
    element('h1', {}, 'Usage'),
    element('h3', {}, title),
    Object.assign(element('div', { role: 'separator' }), { zero: true }),
    div(div(info), meter, privateText('private chart')),
    privateText('outside usage'),
  )
  return div(
    privateText('history'),
    element(
      'div',
      { 'aria-hidden': 'true' },
      element('button', { 'aria-haspopup': 'menu', 'aria-label': 'Account menu fixture, ' + account }),
    ),
    hidden(element('div', { role: 'dialog' }, privateText('hidden'))),
    dialog,
  )
}
test('Grok settings reads only the current weekly allowance; 12 AM, noon and actual seconds stay distinct', () => {
  const view = (options) => read('grokUsage', settings(options))
  assert.deepEqual(view(), { email, used: 32, resetLocal: '3-01-01T00:45' })
  for (const [when, clock] of [
    ['12:00 PM', '12:00'],
    ['1:04:05 PM', '13:04:05'],
    ['9:01 AM', '09:01'],
  ]) {
    assert.equal(view({ line: 'Resets Wed, Jan 1 at ' + when }).resetLocal, '3-01-01T' + clock)
  }
  for (const opts of [
    { line: 'Renews Wed, Jan 1 at 12:45 AM' },
    { line: 'Resets Wed, Jan 1 at 13:45 PM' },
    { used: '31' },
    { percent: '30' },
    { title: 'Other Limit' },
    { selected: 'false' },
    { extra: [span('Resets Sun, Feb 4 at 6:00 AM')] },
  ]) {
    // Keep the identity for the native account guard, never a partial reading.
    assert.deepEqual(view(opts), { email })
  }
  assert.equal(view({ account: 'mask***@example.invalid' }), null)
  assert.deepEqual(view({ account: 'other@example.invalid', selected: 'false' }), {
    email: 'other@example.invalid',
  })
  for (const key of ['zero', 'hidden']) {
    const root = settings()
    root.querySelectorAll('button')[0][key] = true
    assert.equal(read('grokUsage', root), null)
  }
  assert.equal(
    read(
      'grokUsage',
      div(
        settings(),
        element('button', { 'aria-haspopup': 'menu', 'aria-label': 'Account menu other, ' + email }),
      ),
    ),
    null,
  )
  for (const url of [
    'https://grok.com/',
    'https://grok.com/?_s=other',
    'https://grok.com/?_s=usage&extra=1',
    'https://grok.com/?_s=usage#other',
  ])
    assert.equal(read('grokUsage', settings(), url), null)
})
test('Grok reads a complete email from only the visible labelled Profile group', () => {
  assert.deepEqual(
    read('grokProfile', div(profile(span(email)), hidden(profile(span('other@example.invalid'))))),
    { email },
  )
  for (const wrong of [
    profile(span('de***@example.invalid')),
    profile(span('de…@example.invalid')),
    profile(span(email), 'Invoice email'),
    profile(span(email), 'Email', 'wrong'),
    profile(div(span(email), span('other@example.invalid'))),
    profile(hidden(span(email))),
    profile(Object.assign(span(email), { clientWidth: 50, scrollWidth: 100 })),
    profile(Object.assign(div(span(email)), { clientWidth: 50, scrollWidth: 100 })),
    profile(Object.assign(span(email), { zero: true })),
    div(profile(span(email)), profile(span(email))),
  ])
    assert.equal(read('grokProfile', wrong), null)
})

const meter = (attrs = {}) =>
  element('div', {
    role: 'meter',
    'aria-label': 'Weekly included usage',
    'aria-valuemin': '0',
    'aria-valuemax': '100',
    'aria-valuenow': '38.98214',
    'aria-valuetext': '38% used',
    ...attrs,
  })
const plan = (...nodes) =>
  region('Current plan', element('h2', {}, 'Premium'), div(span('Renews Oct 25, 2099')), ...nodes)
const renewal = { tier: 'premium', renewal: 'auto', date: '2099-10-25' }
const timed = (datetime, label) => element('time', { datetime }, label)
const timedPlan = (renews, ...rest) => region('Current plan', element('h2', {}, 'Premium'), renews, ...rest)
function localZone(zone, run) {
  const previous = process.env.TZ
  try {
    process.env.TZ = zone
    run()
  } finally {
    if (previous == null) delete process.env.TZ
    else process.env.TZ = previous
  }
}
test('explicit UTC seconds cross local date boundaries while weekly reset stays an instant', () => {
  const seconds = Date.parse('2099-12-20T23:01:02Z') / 1000
  const readAt = (clock) =>
    read(
      'grok',
      timedPlan(
        span('Renews Oct 25, 2099 at ' + clock + ' (UTC)'),
        meter(),
        span('Resets Dec 20, 2099, 23:01:02 UTC'),
      ),
    )
  localZone('Asia/Shanghai', () => {
    const item = readAt('18:44:09')
    assert.deepEqual(item, {
      ...renewal,
      date: '2099-10-26',
      clock: '02:44:09',
      used: 38.98214,
      resetAt: seconds,
    })
    assert.deepEqual(combine('grok', { email }, item, { email }), { source: 'grok', email, ...item })
  })
  localZone('America/Los_Angeles', () => {
    assert.deepEqual(readAt('01:44:09'), {
      ...renewal,
      date: '2099-10-24',
      clock: '18:44:09',
      used: 38.98214,
      resetAt: seconds,
    })
  })
  localZone('UTC', () => {
    assert.equal(readAt('00:00:00').clock, '00:00:00')
  })
})

test('a visible time element must annotate the same date and field, with seconds and an explicit zone', () => {
  localZone('Asia/Shanghai', () => {
    const raw = '2099-10-25T22:45:12-04:00'
    for (const caption of [
      timed(raw, 'Renews Oct 25, 2099'),
      div('Renews ', timed(raw, 'Oct 25, 2099')),
      div(span('Renews'), timed(raw, 'Oct 25, 2099')),
    ]) {
      const tree = timedPlan(
        caption,
        meter(),
        div('Resets ', timed('2099-12-20T15:04:03.000Z', 'Dec 20, 2099'), ' (UTC)'),
      )
      assert.deepEqual(read('grok', tree), {
        ...renewal,
        date: '2099-10-26',
        clock: '10:45:12',
        used: 38.98214,
        resetAt: Date.parse('2099-12-20T15:04:03Z') / 1000,
      })
    }
  })
})

test('zoned minute clocks keep their precision for weekly resets only', () => {
  for (const reset of [
    span('Resets Dec 20, 2099 at 10:20 (UTC)'),
    span('Resets Dec 20, 2099 at 18:20 UTC+8'),
    timed('2099-12-20T10:20Z', 'Resets Dec 20, 2099 (UTC)'),
  ]) {
    assert.deepEqual(read('grok', timedPlan(span('Renews Oct 25, 2099 10:20 UTC'), meter(), reset)), {
      ...renewal,
      used: 38.98214,
      resetAt: Date.parse('2099-12-20T10:20Z') / 1000,
      resetPrecision: 'minute',
    })
  }
})

test('date and unzoned values never introduce a clock or a reset instant', () => {
  for (const [renews, resets] of [
    [span('Renews Oct 25, 2099'), span('Resets Dec 20, 2099 (UTC)')],
    [timed('2099-10-25', 'Renews Oct 25, 2099'), timed('2099-12-20', 'Resets Dec 20, 2099 (UTC)')],
    [
      timed('2099-10-25T18:44Z', 'Renews Oct 25, 2099'),
      timed('2099-12-20T11:22', 'Resets Dec 20, 2099 (UTC)'),
    ],
    [
      timed('2099-10-25T10:20:00', 'Renews Oct 25, 2099'),
      timed('2099-12-20T11:22:33', 'Resets Dec 20, 2099 (UTC)'),
    ],
  ])
    assert.deepEqual(read('grok', timedPlan(renews, meter(), resets)), {
      ...renewal,
      used: 38.98214,
      resetDayUTC: '2099-12-20',
    })
  assert.deepEqual(read('grok', plan(timed('2099-10-25T23:59:59Z', 'Oct 25, 2099'))), renewal)
  assert.deepEqual(read('grok', plan(meter(), span('Resets Dec 20, 2099 11:22:33'))), {
    ...renewal,
    used: 38.98214,
  })
})

test('invalid or conflicting times and unrelated monthly resets cannot supply weekly precision', () => {
  for (const node of [
    span('Renews Oct 25, 2099 24:00:00 UTC'),
    span('Renews Oct 25, 2099 10:60:11 UTC'),
    timed('2099-10-26T00:01:02Z', 'Renews Oct 25, 2099'),
    timed('2099-10-25T12:00:00+18:00', 'Renews Oct 25, 2099'),
    timed('2099-10-25T09:10:11Z', 'Renews Oct 25, 2099 09:10:12 UTC'),
    div('Renews ', hidden(timed('2099-10-25T23:00:00Z', 'Oct 25, 2099'))),
    div(
      span('Renews'),
      timed('2099-10-25T23:00:00Z', 'Oct 25, 2099'),
      timed('2099-10-25T23:30:00Z', 'Oct 25, 2099'),
    ),
    div(
      'Renews ',
      timed('2099-10-25T23:00:00Z', 'Oct 25, 2099'),
      timed('2099-10-25T23:30:00Z', 'Oct 25, 2099'),
    ),
  ])
    assert.equal(read('grok', timedPlan(node)), null)
  const caption = () => span('Resets Dec 20, 2099 at 09:10:11 (UTC)')
  for (const blocks of [
    [region('Monthly additional usage', caption())],
    [element('div', { 'aria-label': 'Additional usage' }, caption())],
    [meter({ 'aria-label': 'Extra usage' }), caption()],
    [caption(), caption()],
    [timed('2099-12-20T23:00:00-06:00', 'Resets Dec 20, 2099 (UTC)')],
    [timed('2099-12-20T11:22:60Z', 'Resets Dec 20, 2099 (UTC)')],
  ])
    assert.deepEqual(read('grok', plan(meter(), ...blocks)), { ...renewal, used: 38.98214 })
})
test('Grok preserves the precise used reading and exact UTC calendar day, ignoring extra and payment regions', () => {
  const detail = region('Extra credits', meter(), privateText('Resets Jan 1, 2100 (UTC)'))
  const invoice = region('Payment methods', privateText('Expires Feb 1, 2099'))
  const root = div(
    plan(
      div(meter()),
      div(span('Resets Dec 20, 2099 (UTC)')),
      privateText('Product details'),
      detail,
      invoice,
    ),
    region('Billing history', privateText('Renews Apr 1, 2099')),
    hidden(plan()),
  )
  assert.deepEqual(read('grok', root), { ...renewal, used: 38.98214, resetDayUTC: '2099-12-20' })
  for (const n of [0, 100]) {
    const valid = meter({ 'aria-valuenow': String(n), 'aria-valuetext': n + '% used' })
    assert.deepEqual(read('grok', plan(valid)), { ...renewal, used: n })
  }
})
test('ambiguous or malformed Grok usage does not invalidate a separately verified renewal', () => {
  for (const a of [
    { 'aria-label': 'Extra usage' },
    { 'aria-valuemin': '1' },
    { 'aria-valuemax': '99' },
    { 'aria-valuenow': '-1' },
    { 'aria-valuenow': '100.1' },
    { 'aria-valuenow': 'NaN' },
    { 'aria-valuenow': '' },
    { 'aria-valuetext': '38% remaining' },
    { 'aria-valuetext': '39% used' },
  ]) {
    assert.deepEqual(read('grok', plan(meter(a), span('Resets Dec 20, 2099 (UTC)'))), renewal)
  }
  for (const values of [
    [meter(), meter()],
    [hidden(meter())],
    [element('div', { 'aria-hidden': 'true' }, meter())],
  ])
    assert.deepEqual(read('grok', plan(...values)), renewal)
  for (const values of [
    ['Resets Dec 20, 2099'],
    ['Resets Feb 29, 2099 (UTC)'],
    ['Resets Dec 20, 2099 (UTC)', 'Resets Feb 1, 2099 (UTC)'],
  ])
    assert.deepEqual(read('grok', plan(meter(), ...values.map(span))), { ...renewal, used: 38.98214 })
})
test('an incomplete, hidden, conflicting or unrelated plan never supplies a date', () => {
  for (const root of [
    div(plan(), plan()),
    plan(span('Renews Nov 7, 2099')),
    plan(span('Canceled')),
    hidden(plan()),
    region('Current plan', element('h2', {}, 'Premium+'), span('Renews Oct 25, 2099')),
    region('Current plan', element('h2', {}, 'Premium'), span('Renews Feb 29, 2099')),
    region('Current plan', element('h2', {}, 'Premium'), hidden(span('Renews Oct 25, 2099'))),
    region('Other', element('h2', {}, 'Premium'), span('Renews Oct 25, 2099')),
  ])
    assert.equal(read('grok', root), null)
})

const main = (...nodes) => element('main', {}, ...nodes)
const accountRow = (key, value) => div(div(div(div(span(key)))), div(value))
const profileBlock = (options = {}) =>
  div(
    options.message || span('Details of your current workspace.'),
    options.account || accountRow('Email', email),
    options.plan || accountRow('Plan', 'Pro'),
    privateText('Not an email field'),
    privateText('other@example.invalid'),
  )
test('ChatGPT only projects the two scoped subscription rows of the current workspace', () => {
  for (const tier of ['Pro', 'Plus', 'Go']) {
    const account = main(
      profileBlock({ plan: accountRow('Plan', tier) }),
      region('Payment methods', privateText('Email')),
    )
    assert.deepEqual(read('chatgptProfile', account), { email, tier: tier.toLowerCase() })
  }
  for (const root of [
    profileBlock(),
    main(profileBlock({ plan: accountRow('Plan', 'Team') })),
    main(profileBlock({ account: accountRow('Email', 'd***@example.invalid') })),
    main(profileBlock({ message: hidden(span('current workspace')) })),
    main(profileBlock({ account: hidden(accountRow('Email', email)) })),
    main(profileBlock({ account: div(div(span('Email')), div(email)) })),
    main(profileBlock({ plan: span('No plan') }), profileBlock({ account: span('No email') })),
    main(profileBlock(), profileBlock()),
    main(profileBlock({ message: span('previous workspace') }), span('current workspace')),
  ])
    assert.equal(read('chatgptProfile', root), null)
})
test('ChatGPT billing reads only the labelled plan container and never infers email', () => {
  const line = 'Your plan auto-renews on Feb 2, 2099.'
  const plan = (name = 'Pro 100', status = line) => div(div(div('ChatGPT ' + name)), div(status))
  const chat = element('div', { 'data-message-author-role': 'user' }, privateText('ChatGPT Plus'))
  assert.deepEqual(read('chatgpt', main(plan(), privateText('other@example.invalid'), chat)), {
    tier: 'prolite',
    date: '2099-02-02',
    renewal: 'auto',
  })
  assert.deepEqual(read('chatgpt', main(plan('Go', 'Your subscription ends on Feb 2, 2099'))), {
    tier: 'go',
    date: '2099-02-02',
    renewal: 'end',
  })
  for (const root of [
    plan(),
    main(plan(), plan()),
    main(plan('Business')),
    main(hidden(plan())),
    main(plan('Plus', ''), div(line)),
    main(div(div(div('ChatGPT Pro')), div(line), privateText('extra field'))),
    main(plan('Plus', 'Last invoice on Feb 2, 2099')),
  ])
    assert.equal(read('chatgpt', root), null)
})

test('Play requires an unambiguous avatar, an Active Google AI card and an unambiguous authuser', () => {
  const avatar = () => element('a', { 'aria-label': 'Google Account: Demo (' + email + ')' })
  const card = () =>
    element(
      'li',
      {},
      span('Google AI Ultra (20 TB)'),
      span('Next payment: Jun 16, 2099'),
      privateText('Product information'),
    )
  const active = () => region('Active', card())
  const root = div(avatar(), active())
  assert.deepEqual(read('play', root), { email, tier: 'ultra', renewal: 'auto', date: '2099-06-16' })
  const paid = div(
    avatar(),
    region(
      'Active',
      element('li', {}, span('Google AI Ultra (20 TB)'), span('Next payment: $12.00 on Jan 1, 2099')),
    ),
  )
  for (const url of ['', '?hl=en', '?authuser=' + encodeURIComponent(email)])
    assert.deepEqual(read('play', paid, addresses.play.split('?')[0] + url), {
      email,
      tier: 'ultra',
      renewal: 'auto',
      date: '2099-01-01',
    })
  for (const url of [
    '?account=1',
    '?authuser=',
    '?authuser=other%40example.invalid',
    '?authuser=0&authuser=1',
  ])
    assert.equal(read('play', root, addresses.play.split('?')[0] + url), null)
  for (const bad of [
    div(avatar(), avatar(), active()),
    div(hidden(avatar()), active()),
    div(avatar(), region('Active', card(), card())),
    div(avatar(), region('Expired', card())),
    active(),
  ])
    assert.equal(read('play', bad), null)
})

const chatBilling = (line) => read('chatgpt', main(div(div(div('ChatGPT Plus')), div(line))))
const playBilling = (line) =>
  read(
    'play',
    div(
      element('a', { 'aria-label': 'Google Account: Demo (' + email + ')' }),
      region('Active', element('li', {}, span('Google AI Pro (2 TB)'), line)),
    ),
  )

test('ChatGPT and Play carry exact visible instants through account matching, including local day changes', () => {
  localZone('Asia/Shanghai', () => {
    const chat = chatBilling('Your plan auto-renews on Feb 2, 2099 at 23:59:01 UTC.')
    assert.deepEqual(chat, { tier: 'plus', renewal: 'auto', date: '2099-02-03', clock: '07:59:01' })
    const profile = { email, tier: 'plus' }
    assert.deepEqual(combine('chatgpt', profile, chat, profile), { source: 'chatgpt', email, ...chat })
    const google = playBilling(span('Next payment: $12.00 on Jun 16, 2099 at 09:25:58 PM (GMT-04:00)'))
    assert.deepEqual(google, { email, tier: 'pro', renewal: 'auto', date: '2099-06-17', clock: '09:25:58' })
    assert.deepEqual(combine('play', null, google, null), { source: 'play', ...google })
    assert.deepEqual(chatBilling('您的订阅将于 2099年6月16日 07:04:02（UTC+08:00）到期。'), {
      tier: 'plus',
      renewal: 'end',
      date: '2099-06-16',
      clock: '07:04:02',
    })
    assert.deepEqual(playBilling(span('到期：2099-06-16T02:00:00Z')), {
      email,
      tier: 'pro',
      renewal: 'end',
      date: '2099-06-16',
      clock: '10:00:00',
    })
  })
})

test('ChatGPT and Play require precise timezone evidence on the very same date', () => {
  localZone('UTC', () => {
    const iso = '2099-06-16T04:05:06+08:00'
    assert.deepEqual(chatBilling(div('Your subscription expires on ', timed(iso, 'Jun 16, 2099'), '.')), {
      tier: 'plus',
      renewal: 'end',
      date: '2099-06-15',
      clock: '20:05:06',
    })
    assert.deepEqual(playBilling(timed(iso, 'Next payment: Jun 16, 2099')), {
      email,
      tier: 'pro',
      renewal: 'auto',
      date: '2099-06-15',
      clock: '20:05:06',
    })
    assert.equal(chatBilling(timed(iso, 'Your plan auto-renews on Jun 15, 2099')), null)
    assert.equal(playBilling(timed(iso, 'Next payment: Jun 15, 2099')), null)
    for (const date of ['2099-06-16', 'Jun 16, 2099 12:30 UTC', 'Jun 16, 2099 at 12:30:50']) {
      assert.deepEqual(chatBilling('Your plan auto-renews on ' + date), {
        tier: 'plus',
        renewal: 'auto',
        date: '2099-06-16',
      })
      assert.deepEqual(playBilling(span('Next payment: ' + date)), {
        email,
        tier: 'pro',
        renewal: 'auto',
        date: '2099-06-16',
      })
    }
    assert.equal(playBilling(div('Next payment: ', hidden(timed(iso, 'Jun 16, 2099')))), null)
    assert.equal(chatBilling('Your plan auto-renews on Jun 16, 2099 12:30:50 UTC+15:00'), null)
    assert.equal(playBilling(span('Next payment: Jun 16, 2099 12:30:65 UTC')), null)
  })
})

test('Play reads only the active sibling table and the same product row', () => {
  const row = (...items) => element('tr', {}, ...items.map((item) => element('td', {}, item)))
  const product = () => element('a', {}, div('Google AI Ultra (20 TB)'))
  const due = () => div('Next payment: $99.99 on Jan 16, 2099')
  const card = () => row(product(), due())
  const section = (label, ...rows) =>
    div(element('h2', {}, label), element('table', {}, element('tbody', {}, ...rows)))
  const play = (...parts) =>
    read('play', div(element('button', { 'aria-label': 'Google Account: Demo (' + email + ')' }), ...parts))
  assert.deepEqual(play(section('Active', card()), section('Expired', card())), {
    email,
    tier: 'ultra',
    renewal: 'auto',
    date: '2099-01-16',
  })
  assert.equal(play(section('Expired', card())), null)
  assert.equal(play(section('Active', row(product()), row(due()))), null)
  assert.equal(play(section('Active', card(), card())), null)
  assert.equal(play(section('Active', card()), section('Active', card())), null)
})
