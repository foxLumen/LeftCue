import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  accountScheduler,
  canReadSite,
  clientDue,
  manualReadyAt,
  refreshMessage,
  refreshFeedback,
  siteReadyAt,
} from '../src/refresh.ts'
import { refreshTarget } from '../src/model.ts'

test('single-card refresh sends only a live client or linked wallet target, never a personal field', () => {
  const quota = {
    source: 'codex',
    id: 'codex-' + 'a'.repeat(32),
    provider: 'ChatGPT',
    email: 'example@example.invalid',
  }
  const a = { id: 's', type: 'subscription', quota }
  assert.equal(refreshTarget(a), quota.id)
  for (const extra of [{ inactive: true }, { unidentified: true }, { id: 'codex-current' }]) {
    assert.equal(refreshTarget({ ...a, quota: { ...quota, ...extra } }), undefined)
  }
  assert.equal(refreshTarget({ type: 'api', id: 'manual', wallet: { source: 'gemini' } }), undefined)
  assert.equal(
    refreshTarget({ type: 'api', id: 'linked', wallet: { source: 'gemini', browserKey: 'not-a-target' } }),
    'linked',
  )
  assert.match(refreshMessage({ started: false, reason: 'cooldown' }), /稍后/)
  const cooldown = { started: false, reason: 'cooldown' }
  assert.deepEqual(refreshFeedback(cooldown, 100, 118), { tone: 'countdown', until: 130 })
  for (const checked of [undefined, 88, 120])
    assert.deepEqual(refreshFeedback(cooldown, checked, 118), { tone: 'warning', until: 126 })
  assert.equal(refreshFeedback({ started: false, reason: 'recent' }, 100, 118).tone, undefined)
  assert.match(refreshMessage({ started: false, reason: 'recent' }), /最新/)
  assert.match(refreshMessage({ started: false, reason: 'unavailable' }), /来源/)
  assert.match(refreshMessage({ started: true }), /刷新中/)
})

test('opening a section observes the server deadline, manual refresh honors cooldown and failures', () => {
  const sources = [{ checked: 100, next: 1000, failures: 0 }]
  assert.equal(clientDue(sources, 999, false), false)
  assert.equal(clientDue(sources, 1000, false), true)
  assert.equal(clientDue(sources, 129, true), false)
  assert.equal(clientDue(sources, 130, true), true)
  assert.equal(clientDue([{ checked: 100, next: 101, failures: 0 }], 101, true), false)
  sources[0].failures++
  assert.equal(clientDue(sources, 999, true), false)
  assert.equal(clientDue([], 1200, true), false)
})

test('on-demand CLI readers never enable a bulk refresh and share a cooldown with the targeted action', () => {
  const cli = { source: 'agy', checked: 0, next: 0, failures: 0, manualOnly: true }
  const direct = { source: 'cursor', checked: 100, next: 400, failures: 0, canAuthorize: true }
  assert.equal(manualReadyAt(cli), 0)
  for (const manual of [false, true]) {
    assert.equal(clientDue([cli], 10_000, manual), false)
    assert.equal(clientDue([cli, direct], 120, manual), false)
    assert.equal(clientDue([cli, direct], 130, manual), manual)
    assert.equal(clientDue([cli, direct], 400, manual), true)
  }
  for (const source of [cli, direct]) {
    assert.equal(manualReadyAt({ ...source, checked: 100 }), 130)
    assert.equal(manualReadyAt({ ...source, checked: 100, failures: 3, next: 340 }), 340)
  }
  assert.equal(
    refreshTarget({
      type: 'subscription',
      quota: { source: 'agy', id: 'agy-' + 'a'.repeat(32), provider: 'Google' },
    }),
    'agy-' + 'a'.repeat(32),
  )
})

test('only the matching section can refresh a connected website after cooldown', () => {
  for (const site of ['chatgpt', 'grok', 'play', 'deepseek', 'gemini', 'bigmodel']) {
    const group = ['deepseek', 'gemini', 'bigmodel'].includes(site) ? 'api' : 'subscription'
    const other = group === 'api' ? 'subscription' : 'api'
    const last = { at: 100, state: 'ok' }
    const browser = { enabled: [site], sources: { [site]: last } }
    assert.equal(canReadSite(browser, group, 129), false)
    assert.equal(canReadSite(browser, group, 130), true)
    browser.nextRefresh = {}
    assert.equal(canReadSite(browser, group, 700), false)
    browser.nextRefresh = { [site]: 700 }
    assert.equal(siteReadyAt(browser, site), 700)
    assert.equal(canReadSite(browser, group, 699), false)
    assert.equal(canReadSite(browser, group, 700), true)
    assert.equal(canReadSite(browser, other, 700), false)
    for (const state of ['paused', 'expired', 'confirm', 'running', 'clear_failed']) {
      last.state = state
      assert.equal(canReadSite(browser, group, 86400), false)
    }
    last.state = 'skipped'
    assert.equal(canReadSite(browser, group, 699), false)
    assert.equal(canReadSite(browser, group, 86400), true)
    browser.enabled = []
    assert.equal(canReadSite(browser, group, 86400), false)
  }
})

test('the header uses the earliest manual opportunity and distinguishes no available source', async () => {
  const { refreshAllAt, cooldownLabel } = await import('../src/refresh.ts')
  const accounts = [{ type: 'api', provider: 'DeepSeek', id: 'api' }]
  const sync = {
    sources: [
      { source: 'codex', checked: 100, next: 1000, failures: 0 },
      { source: 'agy', checked: 85, manualOnly: true, failures: 0, next: 800 },
    ],
    direct: { api: { connected: true, next: 120 } },
  }
  const browser = {
    available: true,
    enabled: ['grok'],
    sources: { grok: { state: 'skipped', at: 50 } },
    nextRefresh: { grok: 110 },
  }
  assert.equal(refreshAllAt(accounts, sync, browser, true), 110)
  // A covered website cannot unlock the header before an eligible source.
  const covered = { ...sync, sites: { grok: 'sub' }, manualReadyAt: { sub: 130, api: 120 } }
  assert.equal(refreshAllAt(accounts, covered, browser, false), 120)
  covered.manualReadyAt.sub = 110
  assert.equal(refreshAllAt(accounts, covered, browser, false), 110)
  browser.available = false
  assert.equal(refreshAllAt(accounts, sync, browser, true), 115)
  assert.equal(refreshAllAt(accounts, sync, browser, false), 120)
  sync.direct.api.connected = false
  assert.equal(refreshAllAt(accounts, sync, browser, false), 130)
  sync.sources[0].failures = 1
  assert.equal(refreshAllAt(accounts, sync, browser, false), 1000)
  sync.sources[0].checked = 0
  sync.sources[0].failures = 0
  assert.equal(refreshAllAt(accounts, sync, browser, false), 0)
  sync.sources = []
  assert.equal(refreshAllAt(accounts, sync, browser, false), Infinity)
  assert.equal(refreshAllAt([], undefined, undefined, false), Infinity)
  for (const value of [0, -1, Infinity, NaN]) assert.equal(cooldownLabel(value), '')
  assert.equal(cooldownLabel(0.1), '刷新冷却 00:01')
  assert.equal(cooldownLabel(30), '刷新冷却 00:30')
  assert.equal(cooldownLabel(60), '刷新冷却 01:00')
  assert.equal(cooldownLabel(900), '刷新冷却 15:00')
})

const both = { subscription: true, api: true }
const wallets = { subscription: false, api: true }
const neither = { subscription: false, api: false }
const settled = () => new Promise((resolve) => setImmediate(resolve))

function fixture(t) {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const events = []
  const applied = []
  const busy = []
  const io = {
    read: async () => ({ sync: { running: false } }),
    post: async () => ({ next: 300, running: false }),
  }
  const schedule = accountScheduler({
    read(after, signal) {
      events.push(after ? 'GET after ' + after : 'GET')
      return io.read(after, signal)
    },
    googleTarget: () => io.googleTarget?.(),
    check(body) {
      events.push(body)
      return io.post()
    },
    apply(value) {
      applied.push(value)
    },
    busy(active, manual) {
      busy.push(active ? (manual ? 'manual' : 'busy') : 'idle')
    },
    failed(kind) {
      events.push('error-' + kind)
    },
  })
  return { events, applied, busy, io, schedule }
}

test('account cards render before a single check, snapshots never restart it, server delay is in seconds', async (t) => {
  const { events, applied, io, schedule } = fixture(t)
  io.read = async () => ({ sync: { running: applied.length === 1 } })
  io.post = async () => {
    assert.ok(applied.length > 0)
    return { next: 60, running: true }
  }
  schedule.visit('accounts', both)
  await settled()
  const request = { page: 'accounts', section: 'both', mode: 'auto' }
  assert.deepEqual(events, ['GET', request, 'GET'])
  t.mock.timers.tick(1200)
  await settled()
  assert.deepEqual(events, ['GET', request, 'GET', 'GET'])
  t.mock.timers.tick(58_799)
  await settled()
  assert.equal(events.length, 4)
  t.mock.timers.tick(1)
  await settled()
  assert.deepEqual(events.slice(4), [request, 'GET'])
})

test('usage checks use the last expanded sections, skip collapsed groups and pause while hidden', async (t) => {
  const { events, schedule } = fixture(t)
  schedule.visit('usage', wallets)
  await settled()
  const request = { page: 'usage', section: 'api', mode: 'auto' }
  assert.deepEqual(events, [request])
  t.mock.timers.tick(300_000)
  await settled()
  assert.deepEqual(events, [request, request])
  schedule.visit(undefined, wallets)
  t.mock.timers.tick(900_000)
  await settled()
  assert.equal(events.length, 2)
  schedule.visit('accounts', neither)
  await settled()
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events.slice(2), ['GET'])
  schedule.visit('usage', neither)
  await settled()
  assert.equal(events.length, 3)
  schedule.visit('usage', wallets)
  await settled()
  assert.deepEqual(events.at(-1), request)
})

test('usage settings read on demand and follow explicit actions with both sections collapsed', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('usage', neither)
  schedule.reload()
  await schedule.action(async () => events.push('closed'))
  assert.deepEqual(events, [])
  schedule.settings(true)
  schedule.settings(true)
  await settled()
  assert.deepEqual(events, ['GET'])
  let running = true
  io.read = async () => ({ sync: { running }, resetIn: 1 })
  await schedule.action(async () => events.push('authorize'))
  await settled()
  running = false
  t.mock.timers.tick(1200)
  await settled()
  schedule.hold(true)
  schedule.reload()
  assert.deepEqual(events, ['GET', 'authorize', 'GET', 'GET'])
  schedule.hold(false)
  await settled()
  schedule.manual()
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, ['GET', 'authorize', 'GET', 'GET', 'GET'])
})

test('usage settings observe existing automatic checks without adding or rescheduling one', async (t) => {
  const { events, io, schedule } = fixture(t)
  const request = { page: 'usage', section: 'both', mode: 'auto' }
  io.read = async () => ({ sync: { running: false }, resetIn: 2 })
  schedule.visit('usage', both)
  schedule.settings(true)
  await settled()
  assert.deepEqual(events, [request, 'GET'])
  t.mock.timers.tick(299_999)
  await settled()
  assert.deepEqual(events, [request, 'GET'])
  t.mock.timers.tick(1)
  await settled()
  assert.deepEqual(events, [request, 'GET', request, 'GET'])
  schedule.settings(false)
  t.mock.timers.tick(300_000)
  await settled()
  assert.deepEqual(events, [request, 'GET', request, 'GET', request])
})

test('closing usage settings invalidates old reads and stops polls without cancelling a due check', async (t) => {
  const { events, applied, io, schedule } = fixture(t)
  const request = { page: 'usage', section: 'api', mode: 'auto' }
  schedule.visit('usage', wallets)
  await settled()
  const pending = Promise.withResolvers()
  io.read = () => pending.promise
  schedule.settings(true)
  schedule.settings(false)
  schedule.settings(true)
  io.read = async () => ({ browser: { running: true }, sync: { running: false } })
  pending.resolve({ stale: true, sync: { running: true } })
  await settled()
  assert.equal(applied.length, 1)
  assert.equal(applied[0].stale, undefined)
  t.mock.timers.tick(1200)
  await settled()
  assert.deepEqual(events, [request, 'GET', 'GET', 'GET'])
  schedule.hold(true)
  schedule.reload()
  t.mock.timers.tick(300_000)
  schedule.settings(false)
  schedule.hold(false)
  await settled()
  assert.deepEqual(events, [request, 'GET', 'GET', 'GET', request])
})

test('hidden or closed usage settings cannot publish stale failures or continue actions', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('usage', neither)
  schedule.settings(true)
  await settled()
  const action = Promise.withResolvers()
  const task = schedule.action(async (current) => {
    await action.promise
    assert.equal(current(), false)
  })
  schedule.settings(false)
  action.resolve()
  await task
  const pending = Promise.withResolvers()
  io.read = () => pending.promise
  schedule.settings(true)
  schedule.visit(undefined, neither)
  schedule.settings(true)
  pending.reject(new Error('offline'))
  await settled()
  schedule.visit('usage', neither)
  schedule.reload()
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, ['GET', 'GET'])
})

test('usage settings retry failed reads locally and block actions on a cache-only snapshot', async (t) => {
  const { events, io, schedule } = fixture(t)
  io.read = async () => {
    throw new Error('offline')
  }
  schedule.visit('usage', neither)
  schedule.settings(true)
  await settled()
  assert.deepEqual(events, ['GET', 'error-read'])
  io.read = async () => ({ cacheOnly: true, sync: { running: true } })
  t.mock.timers.tick(60_000)
  await settled()
  await schedule.action(async () => events.push('unexpected'))
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, ['GET', 'error-read', 'GET'])
})

test('usage checks held during login keep their deadline through a failed settings read', async (t) => {
  const { events, io, schedule } = fixture(t)
  const request = { page: 'usage', section: 'api', mode: 'auto' }
  schedule.visit('usage', wallets)
  schedule.settings(true)
  await settled()
  events.length = 0
  schedule.hold(true)
  t.mock.timers.tick(300_000)
  schedule.reload()
  const read = io.read
  io.read = async () => {
    throw new Error('offline')
  }
  schedule.hold(false)
  await settled()
  assert.deepEqual(events, [request, 'GET', 'error-read'])
  io.read = read
  t.mock.timers.tick(60_000)
  await settled()
  assert.deepEqual(events, [request, 'GET', 'error-read', 'GET'])
  t.mock.timers.tick(240_000)
  await settled()
  assert.deepEqual(events, [request, 'GET', 'error-read', 'GET', request, 'GET'])
})

test('a cache-only settings snapshot cancels a check that came due during the read', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('usage', wallets)
  await settled()
  events.length = 0
  const pending = Promise.withResolvers()
  io.read = () => pending.promise
  schedule.settings(true)
  t.mock.timers.tick(300_000)
  pending.resolve({ cacheOnly: true, sync: { running: false } })
  await settled()
  assert.deepEqual(events, ['GET'])
})

test('account settings reuse the account snapshot and do not interrupt card actions', async (t) => {
  const { events, schedule } = fixture(t)
  schedule.visit('accounts', neither)
  await settled()
  schedule.settings(true)
  await schedule.action(async (current) => {
    schedule.settings(false)
    assert.equal(current(), true)
    events.push('card')
  })
  await settled()
  assert.deepEqual(events, ['GET', 'card', 'GET'])
})

test('a stale snapshot cannot write, start old checks, or race with a new visit', async (t) => {
  const { events, applied, io, schedule } = fixture(t)
  const pending = Promise.withResolvers()
  io.read = () => pending.promise
  schedule.visit('accounts', both)
  schedule.visit(undefined, both)
  schedule.visit('usage', wallets)
  assert.deepEqual(events, ['GET'])
  pending.resolve({ sync: { running: true } })
  await settled()
  assert.equal(applied.length, 0)
  assert.deepEqual(events, ['GET', { page: 'usage', section: 'api', mode: 'auto' }])
})

test('manual check includes both groups, single-card operations and imports only reload snapshots', async (t) => {
  const { events, schedule } = fixture(t)
  schedule.visit('accounts', wallets)
  await settled()
  events.length = 0
  schedule.manual()
  await settled()
  assert.deepEqual(
    events.filter((value) => typeof value === 'object'),
    [{ page: 'accounts', section: 'both', mode: 'manual' }],
  )
  events.length = 0
  schedule.action(async () => events.push('card'))
  await settled()
  schedule.reload()
  await settled()
  assert.deepEqual(events, ['card', 'GET', 'GET'])
})

test('passive updates appear on the next scheduled snapshot without starting a CLI or a new timer', async (t) => {
  const { events, applied, io, schedule } = fixture(t)
  const source = { source: 'agy', manualOnly: true, checked: 100, next: 130, failures: 0 }
  let at = 100
  io.read = async () => ({
    sync: { running: false, sources: [source] },
    quotas: [{ source: 'agy', limitsSource: 'agy-passive', limitsAt: at }],
  })
  schedule.visit('accounts', { subscription: true, api: false })
  await settled()
  assert.equal(applied.at(-1).quotas[0].limitsAt, 100)
  events.length = 0
  at = 300
  t.mock.timers.tick(299_999)
  await settled()
  assert.deepEqual(events, [])
  t.mock.timers.tick(1)
  await settled()
  assert.deepEqual(events, [{ page: 'accounts', section: 'subscription', mode: 'auto' }, 'GET'])
  assert.equal(applied.at(-1).quotas[0].limitsAt, 300)
})

test('explicit CLI discovery can poll while both sections are closed, without repeating the action', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('accounts', neither)
  await settled()
  io.read = async () => ({ sync: { running: events.length === 3 } })
  const action = async () => events.push('explicit')
  schedule.action(action)
  schedule.action(action)
  await settled()
  assert.deepEqual(events, ['GET', 'explicit', 'GET'])
  t.mock.timers.tick(1200)
  await settled()
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, ['GET', 'explicit', 'GET', 'GET'])
})

test('cache-only visits display the local snapshot and never initiate checks', async (t) => {
  const { events, io, schedule } = fixture(t)
  io.read = async () => ({ cacheOnly: true, sync: { running: false } })
  schedule.visit('accounts', both)
  await settled()
  schedule.manual()
  await settled()
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, ['GET', 'GET'])
})

test('manual refresh just before the automatic deadline replaces that deadline', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('accounts', wallets)
  await settled()
  events.length = 0
  t.mock.timers.tick(299_999)
  const pending = Promise.withResolvers()
  io.read = () => pending.promise
  schedule.manual()
  t.mock.timers.tick(1)
  pending.resolve({ sync: { running: false } })
  await settled()
  assert.deepEqual(events, [{ page: 'accounts', section: 'both', mode: 'manual' }, 'GET'])
})

test('stale POST after a tab switch does not enqueue reads or replace the current deadline', async (t) => {
  const { events, io, schedule } = fixture(t)
  const pending = Promise.withResolvers()
  io.post = () => pending.promise
  schedule.visit('accounts', both)
  await settled()
  schedule.visit('usage', wallets)
  io.post = async () => ({ next: 300, running: false })
  pending.resolve({ next: 1, running: true })
  await settled()
  t.mock.timers.tick(1000)
  await settled()
  assert.deepEqual(events, [
    'GET',
    { page: 'accounts', section: 'both', mode: 'auto' },
    { page: 'usage', section: 'api', mode: 'auto' },
  ])
})

test('collapsing both sections cancels running snapshot polls and stale schedule responses', async (t) => {
  const { events, io, schedule } = fixture(t)
  const pending = Promise.withResolvers()
  io.post = () => pending.promise
  io.read = async () => ({ sync: { running: true } })
  schedule.visit('accounts', both)
  await settled()
  schedule.visit('accounts', neither)
  pending.resolve({ next: 1, running: true })
  await settled()
  events.length = 0
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, [])
})

test('a pending browser action blocks new checks and resumes on the current page only', async (t) => {
  const { events, schedule } = fixture(t)
  schedule.visit('accounts', both)
  await settled()
  events.length = 0
  schedule.hold(true)
  t.mock.timers.tick(300_000)
  schedule.reload()
  await settled()
  assert.deepEqual(events, [])
  schedule.visit('usage', wallets)
  schedule.hold(false)
  await settled()
  assert.deepEqual(events, [{ page: 'usage', section: 'api', mode: 'auto' }])
})

test('a failed check retries later without touching the saved cards or opening a login', async (t) => {
  const { events, applied, io, schedule } = fixture(t)
  io.post = async () => {
    throw new Error('offline')
  }
  schedule.visit('accounts', { subscription: true, api: false })
  await settled()
  assert.equal(applied.length, 1)
  assert.equal(events.at(-1), 'error-check')
  t.mock.timers.tick(59_999)
  await settled()
  assert.equal(events.length, 3)
  schedule.visit(undefined, neither)
  t.mock.timers.tick(1)
  await settled()
  assert.equal(events.length, 3)
})

test('a transient initial snapshot failure recovers before any automatic read, hiding cancels retry', async (t) => {
  const { events, io, schedule } = fixture(t)
  let fail = true
  io.read = async () => {
    if (fail) throw new Error('offline')
    return { sync: { running: false } }
  }
  schedule.visit('accounts', both)
  await settled()
  assert.deepEqual(events, ['GET', 'error-read'])
  fail = false
  t.mock.timers.tick(60_000)
  await settled()
  assert.deepEqual(events.slice(2), ['GET', { page: 'accounts', section: 'both', mode: 'auto' }, 'GET'])
  fail = true
  schedule.manual()
  await settled()
  schedule.visit(undefined, neither)
  events.length = 0
  t.mock.timers.tick(900_000)
  await settled()
  assert.deepEqual(events, [])
})

test('a reset discovered after a single-card refresh shortens the deadline only for subscriptions', async (t) => {
  const { events, io, schedule } = fixture(t)
  schedule.visit('accounts', both)
  await settled()
  io.read = async () => ({ sync: { running: false }, resetIn: 35 })
  schedule.reload()
  await settled()
  events.length = 0
  t.mock.timers.tick(34_999)
  await settled()
  assert.deepEqual(events, [])
  t.mock.timers.tick(1)
  await settled()
  assert.equal(events[0]?.mode, 'auto')
  schedule.visit('accounts', wallets)
  await settled()
  events.length = 0
  t.mock.timers.tick(35_000)
  await settled()
  assert.deepEqual(events, [])
})

test('a failed card brings forward just one automatic check for the expanded section', async (t) => {
  const { events, io, schedule } = fixture(t)
  for (const [section, expanded] of [
    ['api', wallets],
    ['subscription', { subscription: true, api: false }],
    ['both', both],
  ]) {
    io.read = async () => ({ sync: { running: false } })
    schedule.visit('accounts', expanded)
    await settled()
    events.length = 0
    t.mock.timers.tick(30_000)
    const retryIn =
      section === 'api'
        ? { api: 60, subscription: 5 }
        : { subscription: 60, api: section === 'both' ? 90 : 5 }
    io.read = async () => ({ sync: { running: false }, retryIn })
    await schedule.action(async () => events.push('card'))
    await settled()
    io.read = async () => ({ sync: { running: false } })
    t.mock.timers.tick(59_999)
    await settled()
    assert.deepEqual(events, ['card', 'GET'])
    t.mock.timers.tick(1)
    await settled()
    assert.deepEqual(events.slice(2), [{ page: 'accounts', section, mode: 'auto' }, 'GET'])
    t.mock.timers.tick(210_000)
    await settled()
    assert.equal(events.length, 4)
  }
})

test('settings, collapsed sections, expired hints and read-only snapshots cannot schedule card retries', async (t) => {
  const { events, io, schedule } = fixture(t)
  for (const [page, open, retryIn, cacheOnly] of [
    ['usage', both, { subscription: 1 }],
    ['accounts', neither, { api: 1 }],
    ['accounts', both, { api: 0, subscription: -1 }],
    ['accounts', both, { api: 1 }, true],
  ]) {
    io.read = async () => ({ sync: { running: false }, retryIn, cacheOnly })
    schedule.visit(page, open)
    schedule.settings(true)
    await settled()
    events.length = 0
    t.mock.timers.tick(60_000)
    await settled()
    assert.deepEqual(events, [])
  }
})

test('DeepSeek connection and the manual deadline are scoped to the API card id', async () => {
  const { directCard, directDue, directMessage } = await import('../src/refresh.ts')
  const a = { type: 'api', id: 'first', provider: 'DeepSeek' }
  const state = { connected: true, failed: true, next: 600 }
  const sync = { directAvailable: true, direct: { first: state } }
  assert.equal(directCard(a, sync), state)
  assert.equal(directCard({ ...a, id: 'second' }, sync).connected, false)
  assert.equal(directCard(a, {}), undefined)
  for (const extra of [
    { type: 'subscription' },
    { provider: 'Gemini' },
    { wallet: { source: 'gemini' } },
    { id: 'agy-' + 'f'.repeat(32) },
  ]) {
    assert.equal(directCard({ ...a, ...extra }, sync), undefined)
  }
  assert.equal(directDue([a], sync, 599), false)
  assert.equal(directDue([a], sync, 600), true)
  assert.equal(directDue([{ ...a, id: 'second' }], sync, 600), false)
  assert.match(directMessage('connect-deepseek', state), /失败/)
  assert.match(directMessage('connect-deepseek', { connected: false }), /未连接/)
  assert.match(directMessage('connect-deepseek', { connected: true }), /已连接/)
  assert.match(directMessage('disconnect-deepseek'), /已断开/)
  assert.match(directMessage('disconnect-deepseek', state), /未能断开/)
})

test('refresh all includes collapsed accounts without resuming background checks', async (t) => {
  const { events, schedule, io } = fixture(t)
  schedule.visit('accounts', neither)
  await settled()
  events.length = 0
  io.read = async () => ({ sync: { running: events.length === 2 } })
  schedule.manual()
  await settled()
  t.mock.timers.tick(1200)
  await settled()
  t.mock.timers.tick(900000)
  await settled()
  assert.deepEqual(events, [{ page: 'accounts', section: 'both', mode: 'manual' }, 'GET', 'GET'])
})

test('other cards can finish while a first POST is still pending, without repeating it', async (t) => {
  const { events, schedule } = fixture(t)
  schedule.visit('accounts', both)
  await settled()
  events.length = 0
  const hold = Promise.withResolvers()
  const first = async () => {
    events.push('first')
    await hold.promise
  }
  const task = schedule.action(first)
  await schedule.action(first)
  await schedule.action(async () => events.push('second'))
  await settled()
  assert.deepEqual(events, ['first', 'second', 'GET'])
  hold.resolve()
  await task
  await settled()
  assert.deepEqual(events, ['first', 'second', 'GET', 'GET'])
})

test('a profile-only Grok refresh reports the unchanged week and only unlocks its explicit authorization', async () => {
  const { cursorReadyAt, weeklyRefreshMessage } = await import('../src/refresh.ts')
  const cursor = { source: 'cursor', canAuthorize: true, authorizeID: 'grok1', checked: 100, failures: 0 }
  assert.equal(cursorReadyAt(cursor, 'grok1'), 0)
  assert.equal(cursorReadyAt(cursor, 'grok2'), 130)
  const old = { billingBrand: 'Grok', limitsAt: 60, at: 100 }
  assert.match(weeklyRefreshMessage(60, old, true), /账号设置/)
  assert.match(weeklyRefreshMessage(60, old, false), /未更新/)
  assert.equal(weeklyRefreshMessage(60, { ...old, limitsAt: 101 }, true), '')
})

test('provider-specific balance setup never sends a card to another key prompt', async () => {
  const { directCard, walletEndpoint, directMessage } = await import('../src/refresh.ts')
  const account = { provider: '智谱', type: 'api', id: 'a' }
  assert.equal(directCard(account, { directAvailable: true }), undefined)
  assert.equal(directCard(account, { bigModelAvailable: true }).connected, false)
  assert.equal(
    directCard({ ...account, wallet: { source: 'deepseek' } }, { bigModelAvailable: true }),
    undefined,
  )
  assert.equal(walletEndpoint('智谱', false), 'connect-bigmodel')
  assert.equal(walletEndpoint('智谱', true), 'disconnect-bigmodel')
  assert.equal(walletEndpoint('DeepSeek', false), 'connect-deepseek')
  assert.match(directMessage('connect-bigmodel', { connected: true, saved: true }), /自动刷新/)
})

test('balance timeouts do not instruct users to authorize again', async () => {
  const { walletWarning } = await import('../src/refresh.ts')
  const status = { connected: true, failed: true, problem: 'timeout' }
  assert.match(walletWarning(status), /超时.*自动重试/)
  assert.doesNotMatch(walletWarning(status), /密钥|授权|登录/)
  assert.match(walletWarning({ ...status, connected: false, problem: 'changed' }), /重新选择/)
  assert.match(walletWarning({ ...status, problem: 'denied' }), /原绑定/)
})

test('disconnect is tied to the exact grant seen by the user even for an identical mask', async () => {
  const { matchesGrant } = await import('../src/refresh.ts')
  const state = { connected: true, keyMask: 'ab••••12', grantVersion: 'c'.repeat(64) }
  assert.equal(matchesGrant(state, state.grantVersion), true)
  assert.equal(matchesGrant(state, 'e'.repeat(64)), false)
  assert.equal(matchesGrant({ ...state, connected: false }, state.grantVersion), false)
  assert.equal(matchesGrant({ connected: true }, undefined), false)
})

test('manual feedback precedes the first read, coalesces duplicate clicks and clears on failure', async (t) => {
  const { schedule, events, busy, io } = fixture(t)
  schedule.visit('accounts', wallets)
  await settled()
  events.length = 0
  const gate = Promise.withResolvers()
  io.read = () => gate.promise
  schedule.manual()
  schedule.manual()
  assert.equal(busy.at(-1), 'manual')
  const check = { page: 'accounts', section: 'both', mode: 'manual' }
  assert.deepEqual(events, [check])
  await settled()
  assert.deepEqual(events, [check, 'GET'])
  gate.reject(new Error('unavailable'))
  await settled()
  assert.deepEqual(events, [check, 'GET', 'error-read'])
  assert.equal(busy.at(-1), 'idle')
  io.read = async () => ({ sync: { running: false } })
  schedule.manual()
  await settled()
  assert.deepEqual(events.slice(3), ['GET', check, 'GET'])
  assert.equal(busy.at(-1), 'idle')
})

test('new revisions publish a fast result while the slow website is still running, without new checks', async (t) => {
  const { schedule, events, applied, busy, io } = fixture(t)
  const fast = Promise.withResolvers()
  const slow = Promise.withResolvers()
  io.read = async (after) => {
    if (after === 'start') return fast.promise
    if (after === 'client done') return slow.promise
    return { revision: 'start', sync: { running: true }, amount: 5 }
  }
  schedule.visit('accounts', both)
  await settled()
  assert.deepEqual(events.slice(-2), ['GET', 'GET after start'])
  assert.equal(busy.at(-1), 'idle')
  assert.equal(applied.at(-1).amount, 5)
  fast.resolve({ revision: 'client done', sync: { running: false }, browser: { running: true }, amount: 10 })
  await settled()
  assert.equal(applied.at(-1).amount, 10)
  assert.equal(events.at(-1), 'GET after client done')
  assert.equal(busy.at(-1), 'idle')
  slow.resolve({ revision: 'all done', sync: { running: false }, amount: 15 })
  await settled()
  assert.equal(applied.at(-1).amount, 15)
  t.mock.timers.tick(1200)
  await settled()
  assert.equal(events.length, 5)
  assert.equal(events.filter((event) => event.mode).length, 1)
})

test('a snapshot listener never delays a second card, reload, or navigation and stale reads cannot publish', async (t) => {
  const { schedule, events, applied, io } = fixture(t)
  const waits = []
  io.read = async (after, signal) => {
    if (!after) return { revision: 'active', sync: { running: true } }
    const gate = Promise.withResolvers()
    waits.push({ gate, signal })
    return gate.promise
  }
  schedule.visit('accounts', neither)
  await settled()
  await schedule.action(async () => events.push('card one'))
  await settled()
  await schedule.action(async () => events.push('card two'))
  await settled()
  assert.equal(waits.length, 2)
  assert.ok(waits[0].signal.aborted)
  assert.deepEqual(events.slice(-3), ['card two', 'GET', 'GET after active'])
  schedule.reload()
  await settled()
  assert.ok(waits[1].signal.aborted)
  assert.equal(waits.length, 3)
  schedule.visit('usage', wallets)
  await settled()
  assert.ok(waits[2].signal.aborted)
  assert.equal(events.at(-1).page, 'usage')
  const count = events.length
  waits[0].gate.reject(new Error('cancelled'))
  for (const { gate } of waits.slice(1)) gate.resolve({ sync: { running: false }, stale: true })
  await settled()
  assert.ok(!applied.some((v) => v.stale))
  assert.equal(events.length, count)
})

test('a failed wait retries only the snapshot and closing settings cancels the next listener', async (t) => {
  const { schedule, events, applied, io } = fixture(t)
  const failed = Promise.withResolvers()
  const stale = Promise.withResolvers()
  let signal
  io.read = async (after, cancel) => {
    if (!after) return { revision: 'v1', sync: { running: true }, amount: 7 }
    const first = !signal
    signal = cancel
    return first ? failed.promise : stale.promise
  }
  schedule.visit('usage', neither)
  schedule.settings(true)
  await settled()
  assert.deepEqual(events, ['GET', 'GET after v1'])
  failed.reject(new Error('offline'))
  await settled()
  assert.equal(events.at(-1), 'error-read')
  assert.equal(applied.at(-1).amount, 7)
  t.mock.timers.tick(59999)
  await settled()
  assert.equal(events.length, 3)
  t.mock.timers.tick(1)
  await settled()
  assert.deepEqual(events.slice(-2), ['GET', 'GET after v1'])
  schedule.settings(false)
  assert.ok(signal.aborted)
  stale.reject(new Error('cancelled'))
  await settled()
  t.mock.timers.tick(900000)
  await settled()
  assert.equal(events.length, 5)
})

test('usage clicks during a background read show feedback immediately and queue only one scan', async () => {
  const { usageChecks } = await import('../src/refresh.ts')
  const first = Promise.withResolvers()
  const scan = Promise.withResolvers()
  const events = []
  const check = usageChecks(
    async (manual) => {
      events.push(manual ? 'POST' : 'GET')
      await (manual ? scan : first).promise
    },
    (active) => events.push(active ? 'busy' : 'idle'),
  )
  void check()
  void check(true)
  void check(true)
  assert.deepEqual(events, ['GET', 'busy'])
  first.resolve()
  await settled()
  assert.deepEqual(events, ['GET', 'busy', 'POST'])
  void check(true)
  scan.resolve()
  await settled()
  assert.deepEqual(events, ['GET', 'busy', 'POST', 'idle'])
  await check(true)
  assert.deepEqual(events.slice(-3), ['busy', 'POST', 'idle'])
})

test('a failed usage refresh releases the button and never retries the POST by itself', async () => {
  const { usageChecks } = await import('../src/refresh.ts')
  const events = []
  const check = usageChecks(
    async () => {
      events.push('POST')
      if (events.length === 2) throw new Error('offline')
    },
    (active) => events.push(active ? 'busy' : 'idle'),
  )
  await assert.rejects(check(true), /offline/)
  assert.deepEqual(events, ['busy', 'POST', 'idle'])
  await check(true)
  assert.deepEqual(events, ['busy', 'POST', 'idle', 'busy', 'POST', 'idle'])
})

test('refresh-all can check another login before its sibling cools down', async () => {
  const { refreshAllAt } = await import('../src/refresh.ts')
  const sync = {
    sources: [{ source: 'cursor', checked: 500, failures: 0, next: 800 }],
    manualReadyAt: { desktop: 530, cli: 260, old: 50 },
  }
  const logins = [
    { source: 'cursor', id: 'desktop' },
    { source: 'cursor', id: 'cli' },
    { source: 'cursor', id: 'old', inactive: true },
  ]
  assert.equal(refreshAllAt([], sync, undefined, false, logins), 260)
  sync.manualReadyAt.cli = 700
  assert.equal(refreshAllAt([], sync, undefined, false, logins), 530)
})

test('one explicit manual POST includes Google even if the page hides before the response', async (t) => {
  const { events, io, schedule } = fixture(t)
  const googleId = 'agy-' + 'a'.repeat(32)
  io.googleTarget = () => googleId
  schedule.visit('accounts', wallets)
  await settled()
  const blocked = Promise.withResolvers()
  io.post = () => blocked.promise
  schedule.manual()
  assert.deepEqual(events.at(-1), { page: 'accounts', section: 'both', mode: 'manual', googleId })
  schedule.visit(undefined, neither)
  blocked.resolve({ running: true, next: 5 })
  await settled()
  t.mock.timers.tick(5000)
  await settled()
  assert.deepEqual(
    events.filter((event) => event.mode),
    [
      { page: 'accounts', section: 'api', mode: 'auto' },
      { page: 'accounts', section: 'both', mode: 'manual', googleId },
    ],
  )
})
