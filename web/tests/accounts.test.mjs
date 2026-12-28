import test from 'node:test'
import assert from 'node:assert/strict'
import {
  accountDraft,
  accountLabel,
  blank,
  cardSummary,
  clientName,
  creditName,
  dateTime,
  resetUTC,
  grokResetPayload,
  grokResetTarget,
  identified,
  importedSubscription,
  linkChoices,
  limitExpired,
  localDateTime,
  localSeconds,
  localTimeZone,
  manualTerm,
  validPlatformId,
  refreshTarget,
  merged,
  profileSummary,
  quotaName,
  snapshotNotes,
  subscriptionClock,
  subscriptionDate,
  subscriptionDays,
  subscriptionPayload,
  subscriptionTarget,
  tierName,
  timeLeft,
} from '../src/model.ts'

test('Grok calendar reset stays valid across local midnight and expires at UTC day change', () => {
  const limit = { name: '每周共享', reset: 0, resetDayUTC: '2030-03-03' }
  assert.equal(limitExpired(limit, Date.parse('2030-03-03T23:59:59Z') / 1000), false)
  assert.equal(limitExpired(limit, Date.parse('2030-03-04T00:00:00Z') / 1000), true)
  assert.equal(limitExpired({ reset: 123 }, 123), true)
  assert.equal(limitExpired({ reset: 0 }, 123), false)
})

const now = new Date(2026, 6, 15, 10).getTime() / 1000
const day = 86400
const codex = {
  source: 'codex',
  id: 'codex-' + 'b'.repeat(26) + 'abc123',
  provider: 'ChatGPT',
  at: now - 120,
  tier: 'pro',
  renewal: 'auto',
  until: now + day,
  limits: [{ name: '5 小时', left: 0, reset: now + 200 }],
  cardCount: 0,
  credits: 0,
}
const agy = {
  source: 'agy',
  id: 'agy-' + '8'.repeat(32),
  provider: 'Google',
  at: now,
  credits: 0,
  limits: [
    { name: '模型组 A', left: 15, reset: now + 3600 },
    { name: '模型组 B', left: 60, reset: now + 7000 },
  ],
}
const manual = {
  ...blank('note'),
  alias: '手动一',
  tag: '个人',
  tier: 'plus',
  renewal: 'end',
  until: now + 2 * day,
  limits: [{ name: '7 天', left: 8, reset: now + 600 }],
  cards: [{ count: 4, expires: now + day }],
  updated: now - 4800,
}
const prefs = (...accounts) => ({ revision: 1, accounts })

const google = { ...agy, email: 'test@example.invalid', displayName: '示例显示名' }
const verifiedGoogle = { ...google, tier: 'ultra', tierAt: now - day }
const verifiedChat = { ...codex, email: google.email, tier: 'Plus', until: 0, renewal: '' }
const imported = { source: 'play', tier: 'ultra', date: '2026-07-16', renewal: 'auto', at: now }

test('a subscription day without a time allows seconds to be added on Google and ChatGPT', () => {
  for (const [account, source] of [
    [verifiedGoogle, 'play'],
    [verifiedChat, 'chatgpt'],
  ]) {
    const subscription = { ...imported, source, tier: account.tier }
    const read = (extra) =>
      subscriptionDate({ quota: { ...account, subscription: { ...subscription, ...extra } } }, now)
    assert.equal(read({}).missingClock, true)
    assert.equal(read({ clock: '00:00:00', clockVerified: true }).manualClock, false)
    assert.equal(read({ clock: '18:30:11' }).manualClock, true)
  }
})

test('subscription import requires an active identified account, paid plan and no direct date fields', () => {
  for (const q of [verifiedGoogle, verifiedChat]) {
    const target = subscriptionTarget(q, [q], now)
    assert.equal(target.id, q.id)
    assert.equal(target.blocked, '')
    assert.equal(subscriptionTarget(q, [q], now, true), undefined)
    for (const change of [
      { stale: true },
      { inactive: true },
      { failed: true },
      { unidentified: true },
      { email: '' },
      { tier: 'free' },
      { tier: 'team' },
      { until: now + day },
      { renewal: 'auto' },
    ])
      assert.equal(subscriptionTarget({ ...q, ...change }, [q], now), undefined)
    assert.ok(subscriptionTarget({ ...q, previous: ['tier'] }, [q], now).blocked)
  }
  assert.equal(subscriptionTarget({ ...verifiedGoogle, tierAt: 0 }, [], now), undefined)
  const q = { ...verifiedGoogle, subscription: imported }
  const stale = subscriptionTarget({ ...q, previous: ['tier'] }, [q], now)
  assert.ok(stale.blocked)
  assert.equal(stale.saved, imported)
  assert.equal(subscriptionPayload(stale, google.email, imported, now), null)
  assert.ok(subscriptionTarget({ ...q, tierAt: now + 1 }, [q], now).blocked)
  assert.equal(subscriptionTarget(q, [q], now).blocked, '')
})

test('a second known ChatGPT workspace blocks new dates but keeps the old record accessible for clearing', () => {
  const q = { ...verifiedChat, subscription: { ...imported, source: 'chatgpt', tier: 'plus' } }
  const old = { ...verifiedChat, inactive: true, id: 'codex-' + 'c'.repeat(32), email: q.email.toUpperCase() }
  const target = subscriptionTarget(q, [verifiedGoogle, q, old], now)
  assert.ok(target.blocked)
  assert.equal(target.saved, q.subscription)
  assert.equal(subscriptionPayload(target, q.email, q.subscription, now, true), null)
  assert.equal(subscriptionTarget(q, [verifiedGoogle, q], now).blocked, '')
})

test('confirmation allows only normalized subscription fields and requires matching email and workspace', () => {
  for (const q of [verifiedGoogle, verifiedChat]) {
    const target = subscriptionTarget(q, [q], now)
    const chat = q === verifiedChat
    const card = {
      tier: q.tier.toLowerCase(),
      renewal: 'auto',
      date: '2026-07-15',
      text: 'ignored',
      amount: 9,
    }
    const email = q.email.toUpperCase()
    assert.equal(subscriptionPayload(target, 'other@example.invalid', card, now, true), null)
    if (chat) assert.equal(subscriptionPayload(target, email, card, now), null)
    for (const patch of [
      { date: '2026-07-14' },
      { date: '2026-02-30' },
      { renewal: 'unknown' },
      { tier: 'free' },
    ])
      assert.equal(subscriptionPayload(target, email, { ...card, ...patch }, now, true), null)
    assert.deepEqual(subscriptionPayload(target, email, card, now, true), {
      source: chat ? 'chatgpt' : 'play',
      id: q.id,
      email,
      tier: q.tier,
      renewal: 'auto',
      date: '2026-07-15',
      ...(chat ? { workspaceConfirmed: true } : {}),
    })
  }
})

test('calendar-only dates outrank manual fallback without changing it, and never override direct dates', () => {
  const saved = { ...manual, provider: 'Google', linkedId: google.id }
  const view = (q) => merged(prefs(saved), [q], now)[0]
  const q = { ...verifiedGoogle, subscription: imported }
  const a = view(q)
  assert.deepEqual(accountDraft(a, 'new'), saved)
  assert.equal(subscriptionDate(a, now).label, '下次续费')
  assert.equal(subscriptionDate(a, now).remaining, '剩余 1 天')
  assert.equal(subscriptionDate(a, now + day).remaining, '今天')
  assert.equal(subscriptionDate(a, now + 2 * day).remaining, '待更新')
  assert.equal(
    subscriptionDate(view({ ...q, subscription: { ...imported, renewal: 'end' } }), now + 2 * day).remaining,
    '已到期',
  )
  assert.equal(subscriptionDays('2026-07-16', new Date(2026, 6, 15, 23, 59).getTime() / 1000), 1)
  assert.equal(subscriptionDays('2026-07-16', new Date(2026, 6, 16, 0, 0).getTime() / 1000), 0)
  for (const change of [
    { tier: 'pro' },
    { subscription: undefined },
    { subscription: { ...imported, source: 'chatgpt' } },
  ]) {
    const fallback = view({ ...q, ...change })
    assert.equal(importedSubscription(fallback.quota), undefined)
    assert.equal(subscriptionDate(fallback, now).remaining, '剩余 2 天')
  }
  const direct = view({ ...q, until: now + 5 * day, renewal: 'auto' })
  assert.equal(subscriptionDate(direct, now).remaining, '剩余 5 天')
})

test('one Google refresh can recover a stale snapshot and rejects unrelated logins', () => {
  const target = (q) => refreshTarget({ type: 'subscription', quota: q })
  for (const q of [
    { ...google, inactive: true },
    { ...google, unidentified: true },
    { ...google, id: 'agy-current' },
    { ...google, provider: 'ChatGPT' },
    { ...google, source: 'codex' },
  ])
    assert.equal(target(q), undefined)
  for (const q of [google, { ...google, failed: true }, { ...google, stale: true }, verifiedGoogle])
    assert.equal(target(q), google.id)
})

test('a callback updates one Google login only and preserves dates, fallback credits and manual limits', () => {
  const saved = { ...manual, provider: 'Google', linkedId: google.id, credits: 35 }
  const old = { ...verifiedGoogle, limitsSource: 'agy-session', subscription: imported }
  const callback = {
    ...old,
    at: now + 30,
    tierAt: now + 30,
    limitsAt: now + 30,
    limitsSource: 'agy-passive',
    credits: undefined,
    limits: [{ name: 'Gemini 每周', left: 0, reset: now + day }],
  }
  const other = { ...google, id: 'agy-' + 'b'.repeat(32), email: 'other@example.invalid', inactive: true }
  const rows = merged(prefs(saved), [callback, old, other], now + 30)
  assert.equal(rows.length, 2)
  const [current, inactive] = rows
  assert.equal(current.quota.tierAt, callback.at)
  assert.equal(current.quota.limitsSource, 'agy-passive')
  assert.equal(current.tier, callback.tier)
  assert.deepEqual(current.limits, callback.limits)
  assert.equal(current.credits, 35)
  assert.equal(subscriptionDate(current, now).imported, imported)
  assert.deepEqual(accountDraft(current, 'unused'), saved)
  assert.equal(inactive.tier, '')
  assert.equal(inactive.credits, 0)
  assert.equal(inactive.quota.limitsSource, undefined)
  assert.equal(subscriptionDate(inactive, now).imported, undefined)
  assert.equal(refreshTarget(inactive), undefined)
})

test('Google tier labels never change provider, display name or the underlying saved tier', () => {
  for (const [tier, label] of [
    ['plus', 'Plus'],
    ['pro', 'Pro'],
    ['free', 'Free'],
    ['ultra', 'Ultra'],
  ]) {
    assert.equal(tierName('Google', tier), 'Google AI ' + label)
    assert.equal(tierName('ChatGPT', tier), label)
  }
  assert.equal(tierName('Google', 'Google AI Ultra'), 'Google AI Ultra')
  assert.equal(tierName('Cursor', 'premium'), 'premium')
  assert.equal(tierName('ChatGPT', 'proLite'), 'Pro')
  const pro = { ...verifiedChat, tier: 'proLite' }
  const target = subscriptionTarget(pro, [pro], now)
  assert.equal(
    subscriptionPayload(target, pro.email, { ...imported, tier: 'prolite' }, now, true).tier,
    pro.tier,
  )
  const local = { ...manual, provider: 'Google', tier: 'Pro', linkedId: google.id }
  const [a] = merged(prefs(local), [{ ...google, tier: 'ultra', tierAt: now }], now)
  assert.equal(a.provider, 'Google')
  assert.equal(a.displayName, google.displayName)
  assert.equal(a.tier, 'ultra')
  assert.deepEqual(accountDraft(a, 'unused'), local)
  assert.equal(merged(prefs(local), [google], now)[0].tier, 'Pro')
})

const cursor = {
  source: 'cursor',
  provider: 'Cursor',
  id: 'cursor-' + '1'.repeat(32),
  displayName: '示例显示名',
  email: 'demo@example.invalid',
  tier: 'premium',
  profileSource: 'Cursor 桌面 + CLI',
  profileAt: now - day,
  subscriptionStatus: 'active',
  limits: null,
  at: now - 5,
}

const grokCard = { ...imported, source: 'grok', tier: 'premium' }
const grok = { ...cursor, billingBrand: 'Grok', subscription: grokCard }

test('Grok day-only, local and verified renewal times keep their precision and origin', () => {
  const date = '2026-07-15'
  const clock = '12:34:56'
  const at = localSeconds(date + 'T' + clock)
  const view = (subscription, when) => subscriptionDate({ quota: { ...grok, subscription } }, when)
  const dayOnly = view({ ...grokCard, date }, at)
  assert.equal(dayOnly.missingClock, true)
  assert.equal(dayOnly.manualClock, false)
  assert.equal(dayOnly.remaining, '今天')
  for (const renewal of ['auto', 'end']) {
    for (const clockVerified of [true, false]) {
      const card = { ...grokCard, date, renewal, clock, clockVerified, synced: true }
      assert.equal(view(card, at - 1).missingClock, false)
      assert.equal(view(card, at - 1).manualClock, !clockVerified)
      assert.equal(view(card, at - 1).remaining, '今天')
      assert.equal(view(card, at).remaining, renewal === 'auto' ? '待更新' : '已到期')
      assert.equal(subscriptionClock(card, date, renewal), clock)
      assert.equal(subscriptionClock(card, '2026-08-15', renewal), '')
      assert.equal(subscriptionClock(card, date, renewal === 'auto' ? 'end' : 'auto'), '')
    }
  }
})

test('Grok resets use the UTC day, preserve entered precision and clear only an existing supplement', () => {
  const at = Date.parse('2026-07-15T23:59:58Z') / 1000
  const resetDayUTC = '2026-07-16'
  const limit = { name: '每周共享', left: 26.53, resetDayUTC, reset: 0 }
  const q = { ...grok, limitsAt: at - 1, limits: [limit] }
  const opened = grokResetTarget(q, [q], at)
  const fields = { id: cursor.id, email: cursor.email, resetDayUTC }
  assert.deepEqual(opened, { ...fields, clock: '' })
  assert.equal(grokResetPayload(opened, opened, '', at), undefined)
  assert.deepEqual(grokResetPayload(opened, opened, '00:00', at), { ...fields, clock: '00:00' })
  assert.deepEqual(grokResetPayload(opened, opened, '00:00:00', at), { ...fields, clock: '00:00:00' })
  assert.deepEqual(grokResetPayload(opened, opened, '00:00:05', at), { ...fields, clock: '00:00:05' })
  for (const bad of [
    '0:00:05',
    '24:00',
    '12:60',
    '12:60:15',
    '13:59:60',
    '00:00:00Z',
    '00:01:23.4',
    '00:01:23.45',
    '00:01:23.4567',
    '00:01:23.000Z',
    '00:01.456',
    '00:60:01.025',
    '   ',
    '00:00:',
  ])
    assert.equal(grokResetPayload(opened, opened, bad, at), undefined)
  assert.equal(grokResetPayload(opened, opened, '00:00:00', at + 2), undefined)
  assert.equal(grokResetPayload(opened, opened, '00:00', at + 2), undefined)
  const minute = { ...limit, resetManual: true, reset: at + 62, resetPrecision: 'minute' }
  const afterMinute = { ...q, limits: [minute] }
  const minuteTarget = grokResetTarget(afterMinute, [afterMinute], at)
  assert.deepEqual(minuteTarget, { ...fields, clock: '00:01' })
  assert.deepEqual(grokResetPayload(minuteTarget, minuteTarget, '', at), { ...fields, clock: '' })
  assert.deepEqual(grokResetPayload(minuteTarget, minuteTarget, '00:01:00', at), {
    ...fields,
    clock: '00:01:00',
  })
  assert.equal(grokResetPayload(minuteTarget, { ...minuteTarget, clock: '00:01:00' }, '00:02', at), undefined)
  const exact = { ...limit, resetManual: true, reset: at + 7 }
  const updated = { ...q, limits: [exact] }
  const target = grokResetTarget(updated, [updated], at)
  assert.deepEqual(resetUTC(limit), { day: resetDayUTC, clock: '' })
  assert.deepEqual(resetUTC(exact), { day: resetDayUTC, clock: '00:00:05' })
  assert.deepEqual(resetUTC({ reset: at + 7 }), { day: resetDayUTC, clock: '00:00:05' })
  assert.equal(limitExpired(exact, at + 6), false)
  assert.equal(limitExpired(exact, at + 7), true)
  assert.equal(grokResetTarget(updated, [updated], at + 7), undefined)
  assert.deepEqual(grokResetPayload(target, target, '', at), { ...fields, clock: '' })
  assert.deepEqual(grokResetPayload(target, target, '02:03:04', at), { ...fields, clock: '02:03:04' })
  for (const current of [
    undefined,
    target,
    { ...opened, id: 'other' },
    { ...opened, email: 'other@example.invalid' },
    { ...opened, resetDayUTC: '2026-07-23' },
  ])
    assert.equal(grokResetPayload(opened, current, '00:00:05', at), undefined)
})

test('Grok UTC edits keep milliseconds without rounding, including clears and changes within one second', () => {
  const resetDayUTC = '2026-07-16'
  const reset = Date.parse(resetDayUTC + 'T00:00:05Z') / 1000
  const limit = {
    name: '每周共享',
    left: 48,
    reset,
    resetDayUTC,
    resetAtMs: reset * 1000 + 9,
    resetManual: true,
  }
  const q = { ...grok, limitsAt: reset - 100, limits: [limit] }
  const opened = grokResetTarget(q, [q], reset + 0.008)
  assert.deepEqual(opened, { id: cursor.id, email: cursor.email, resetDayUTC, clock: '00:00:05.009' })
  for (const clock of ['00:00:05.009', '00:00:06.000', '00:00:06.123', '']) {
    assert.deepEqual(grokResetPayload(opened, opened, clock, reset + 0.008), { ...opened, clock })
  }
  assert.equal(grokResetPayload(opened, opened, opened.clock, reset + 0.009), undefined)
  assert.equal(grokResetTarget(q, [q], reset + 0.009), undefined)
  const changed = { ...opened, clock: '00:00:05.010' }
  assert.equal(grokResetPayload(opened, changed, '', reset), undefined)
  const official = { ...q, limits: [{ ...limit, resetManual: false }] }
  assert.equal(grokResetTarget(official, [official], reset), undefined)
})

test('Grok reset edits require one active verified owner and an editable website window', () => {
  const dayOnly = { name: '每周共享', left: 5, resetDayUTC: '2026-07-16', reset: 0 }
  const q = { ...grok, limits: [dayOnly], limitsAt: now - 1 }
  assert.ok(grokResetTarget(q, [q], now))
  assert.equal(grokResetTarget(q, [q], now, true), undefined)
  assert.equal(
    grokResetTarget(q, [q, { ...cursor, id: 'cursor-' + '2'.repeat(32), inactive: true }], now),
    undefined,
  )
  for (const patch of [
    { billingBrand: undefined },
    { tier: 'free' },
    { inactive: true },
    { stale: true },
    { failed: true },
    { email: '' },
    { previous: ['tier'] },
    { limitsAt: undefined },
    { limits: [dayOnly, dayOnly] },
    { limits: [{ ...dayOnly, resetDayUTC: '2026-07-12' }] },
    { limits: [{ ...dayOnly, reset: now + day, resetDayUTC: undefined }] },
    { limits: [{ ...dayOnly, reset: now + day }] },
    { limits: [{ ...dayOnly, reset: now + day * 3, resetManual: true }] },
    { subscription: { ...grokCard, date: '2026-07-15', renewal: 'end', clock: '10:00:00' } },
  ]) {
    const changed = { ...q, ...patch }
    assert.equal(grokResetTarget(changed, [changed], now), undefined)
  }
})

test('generated account labels and legacy linked aliases never expose the ID in views or edit drafts', () => {
  for (const [q, legacy, client, name] of [
    [codex, 'Codex · ABC123', 'Codex', 'Codex'],
    [agy, 'Antigravity · 888888', 'Antigravity', 'Antigravity'],
    [cursor, 'Cursor · 111111', 'Cursor', 'Cursor'],
    [grok, 'Cursor · 111111', 'Cursor', 'Grok'],
  ]) {
    const saved = { ...manual, provider: q.provider, alias: legacy, linkedId: q.id }
    const [automatic] = merged(prefs(), [q], now)
    const [linked] = merged(prefs(saved), [q], now)
    const [missing] = merged(prefs(saved), [], now)
    assert.equal(quotaName(q), name)
    for (const view of [automatic, linked]) {
      assert.equal(view.alias, '')
      assert.equal(accountDraft(view, 'new').alias, '')
    }
    assert.equal(linked.saved.alias, '')
    assert.equal(missing.alias, '')
    assert.equal(accountDraft(missing, 'unused').alias, '')
    assert.equal(saved.alias, legacy)
  }
  const old = { ...manual, id: 'codex', alias: 'Codex 本机快照' }
  assert.equal(merged(prefs(old), [], now)[0].alias, '')
})

test('manual aliases are not rewritten or decorated, even when they resemble old ID suffixes', () => {
  for (const alias of ['我的账号', '团队 · 111111', 'Cursor · ABC123', 'Cursor', 'Grok']) {
    const saved = { ...manual, provider: 'Cursor', alias, linkedId: cursor.id }
    for (const quotas of [[cursor], [grok], []]) {
      const [a] = merged(prefs(saved), quotas, now)
      assert.equal(a.alias, alias)
      assert.deepEqual(accountDraft(a, 'unused'), saved)
    }
  }
  const detached = { ...manual, alias: 'Codex · ABC123' }
  assert.equal(merged(prefs(detached), [], now)[0].alias, detached.alias)
})

test('short suffixes distinguish picker options without becoming aliases', () => {
  const q = { ...codex, providerAccountId: 'acct-test-123', suffix: '6MN' }
  const legacy = { ...manual, linkedId: q.id, alias: 'Codex · ABC123' }
  const custom = { ...legacy, alias: '自定义', providerAccountId: 'manual-id' }
  for (const snapshot of [q, { ...q, at: now + 60, email: 'mail@example.invalid', inactive: true }]) {
    assert.equal(quotaName(snapshot), 'Codex · 6MN')
    for (const p of [prefs(), prefs(legacy)]) {
      const [view] = merged(p, [snapshot], now)
      assert.equal(view.alias, '')
      assert.equal(view.quota.providerAccountId, q.providerAccountId)
      const draft = accountDraft(view, 'edit')
      assert.equal(draft.alias, view.alias)
      assert.equal(draft.providerAccountId, undefined)
    }
    const [view] = merged(prefs(custom), [snapshot], now)
    assert.equal(view.alias, '自定义')
    assert.deepEqual(accountDraft(view, 'edit'), custom)
  }
  assert.equal(quotaName({ ...q, suffix: q.providerAccountId }), 'Codex')
  assert.equal(quotaName({ ...grok, suffix: '7X3' }), 'Grok · 7X3')
  assert.equal(quotaName({ ...q, id: 'codex-current', unidentified: true }), 'Codex · 未识别账号 · 6MN')
})

test('account pickers do not leak email, display name, provider or local IDs', () => {
  const email = 'picker@example.invalid'
  const q = { ...codex, email, displayName: email, providerAccountId: 'acc-test-222' }
  assert.equal(accountLabel('测试', q), '测试 · ••••••')
  assert.equal(accountLabel('测试', { ...q, email: 'p***r@example.invalid' }), '测试 · ••••••')
  assert.equal(accountLabel('测试', { ...q, email: '' }), '测试')
})

test('new and detected accounts start with optional empty aliases', () => {
  assert.equal(blank('new').alias, '')
  for (const q of [codex, agy, grok]) {
    const [view] = merged(prefs(), [{ ...q, displayName: 'User', suffix: 'ABC' }], now)
    assert.equal(view.displayName, 'User')
    assert.equal(accountDraft(view, 'edit').alias, '')
  }
})

test('the optional provider ID is for account identifiers only', () => {
  for (const id of ['', 'user-123|profile.A_B:C', '1'.repeat(128)]) assert.equal(validPlatformId(id), true)
  for (const id of ['x'.repeat(129), 'me@example.invalid', 'one two', 'sk-test', 'SK_demo', 'AIzaDemo'])
    assert.equal(validPlatformId(id), false)
})

test('source and stable ID fix automatic order across refreshes, login switches, edits and Grok billing', () => {
  const first = { ...codex, id: 'codex-' + '1'.repeat(32), inactive: true, at: now - 500 }
  const last = { ...cursor, id: 'cursor-' + '9'.repeat(32) }
  const order = [first.id, codex.id, agy.id, cursor.id, last.id]
  const local = { ...manual, id: 'z' }
  const api = { ...blank('a'), type: 'api', provider: 'OpenAI', alias: 'A' }
  const linked = { ...manual, linkedId: first.id, alias: 'Z' }
  const snapshots = [last, agy, codex, first, cursor]
  const refreshed = [grok, { ...first, inactive: false, at: now }, last, { ...codex, inactive: true }, agy]
  for (const quotas of [snapshots, refreshed]) {
    const settings = prefs(local, { ...linked, alias: quotas === snapshots ? 'Z' : 'A' }, api)
    const original = structuredClone(quotas)
    const result = merged(settings, quotas, now)
    assert.deepEqual(
      result.map((a) => a.quota?.id || a.id),
      [...order, 'z', 'a'],
    )
    assert.deepEqual(
      linkChoices(settings, quotas, linked.id).map((q) => q.id),
      order,
    )
    assert.deepEqual(quotas, original)
  }
  const [active] = merged(prefs(), [...snapshots, ...refreshed], now)
  assert.equal(active.quota.id, first.id)
  assert.equal(active.quota.inactive, false)
})

test('Grok requires a personal Premium account, matching Profile email and explicit billing confirmation', () => {
  const email = cursor.email.toUpperCase()
  for (const subscriptionStatus of [undefined, '', 'active', 'ACTIVE', 'canceled', 'Cancelled']) {
    const q = { ...cursor, tier: 'Premium', subscriptionStatus }
    const other = { ...verifiedChat, email }
    const target = subscriptionTarget(q, [q, other], now)
    const card = { ...grokCard, renewal: 'end', text: 'ignored' }
    assert.equal(target.source, 'grok')
    assert.equal(target.blocked, '')
    assert.equal(subscriptionPayload(target, email, card, now), null)
    assert.equal(subscriptionPayload(target, 'invoice@example.invalid', card, now, true), null)
    assert.deepEqual(subscriptionPayload(target, email, card, now, true), {
      source: 'grok',
      id: cursor.id,
      email,
      tier: q.tier,
      renewal: 'end',
      date: card.date,
      workspaceConfirmed: true,
    })
  }
  for (const patch of [
    { subscriptionStatus: 'expired' },
    { subscriptionStatus: 'trialing' },
    { tier: 'pro' },
    { source: undefined },
    { id: 'cursor-current' },
    { unidentified: true },
    { email: '' },
    { stale: true },
    { inactive: true },
    { failed: true },
    { renewal: 'end' },
    { until: now },
  ])
    assert.equal(subscriptionTarget({ ...cursor, ...patch }, [], now), undefined)
  assert.equal(subscriptionTarget(cursor, [cursor], now, true), undefined)
  const old = { ...cursor, id: 'cursor-' + '8'.repeat(32), email, inactive: true }
  const target = subscriptionTarget(grok, [grok, old], now)
  assert.ok(target.blocked)
  assert.equal(target.saved, grokCard)
  assert.equal(subscriptionPayload(target, email, grokCard, now, true), null)
})

test('only a verified Grok billing brand changes display, keeping Cursor links and manual fallback after clearing', () => {
  const linked = { ...manual, provider: 'Cursor', linkedId: cursor.id }
  for (const q of [cursor, { ...cursor, subscription: grokCard }, { ...grok, unidentified: true }]) {
    assert.equal(merged(prefs(), [q], now)[0].brand, 'Cursor')
    assert.equal(importedSubscription(q), undefined)
  }
  for (const subscription of [grokCard, undefined]) {
    const q = { ...grok, subscription }
    const accounts = merged(prefs(linked), [q], now)
    assert.equal(accounts.length, 1)
    const [a] = accounts
    assert.equal(a.brand, 'Grok')
    assert.equal(tierName(a.brand, a.tier), 'Premium')
    assert.equal(a.provider, 'Cursor')
    assert.deepEqual(accountDraft(a, 'new'), linked)
    assert.equal(subscriptionDate(a, now).imported, subscription)
    assert.equal(subscriptionDate(a, now).label, subscription ? '下次续费' : '订阅到期')
    const [unlinked] = merged(prefs(), [q], now)
    assert.equal(unlinked.alias, '')
    assert.deepEqual(accountDraft(unlinked, 'new'), {
      ...blank('new'),
      alias: '',
      provider: 'Cursor',
      linkedId: cursor.id,
    })
  }
})

test('canceled Grok hides old renewal but allows clearing it or importing an explicit end date', () => {
  for (const subscriptionStatus of ['canceled', 'CANCELLED']) {
    const q = { ...grok, subscriptionStatus }
    const target = subscriptionTarget(q, [q], now)
    assert.equal(importedSubscription(q), undefined)
    assert.equal(target.saved, grokCard)
    assert.equal(subscriptionPayload(target, cursor.email, grokCard, now, true), null)
    const end = { ...grokCard, renewal: 'end' }
    assert.equal(subscriptionPayload(target, cursor.email, end, now, true).renewal, 'end')
    assert.equal(importedSubscription({ ...q, subscription: end }), end)
  }
})

test('Cursor links only by its own stable identity, never by display name or email', () => {
  const old = { ...cursor, inactive: true, id: 'cursor-' + '2'.repeat(32) }
  const rejected = [
    { ...cursor, source: 'codex' },
    { ...cursor, provider: 'Google' },
    { ...cursor, id: agy.id },
    { ...cursor, id: 'cursor-' + 'A'.repeat(32) },
    { ...cursor, id: 'cursor-current', unidentified: true },
  ]
  for (const q of rejected) assert.equal(identified(q), false)
  assert.deepEqual(linkChoices(prefs(), rejected, 'a'), [])
  assert.equal(identified(cursor), true)
  assert.equal(quotaName(cursor), 'Cursor')
  const saved = { ...manual, provider: 'Cursor', email: cursor.email }
  const snapshots = [cursor, old, { ...cursor, at: now - 500, tier: 'free' }]
  assert.equal(merged(prefs(saved), snapshots, now).length, 3)
  assert.deepEqual(linkChoices(prefs(saved), snapshots, 'new'), [cursor, old])
  const linked = { ...saved, linkedId: old.id }
  const [current, previous] = merged(prefs(linked), snapshots, now)
  assert.equal(current.tier, 'premium')
  assert.equal(current.renewal, '')
  assert.equal(current.until, 0)
  assert.equal(current.displayName, cursor.displayName)
  assert.equal(accountLabel(quotaName(current.quota), current), 'Cursor · ••••••')
  assert.deepEqual(accountDraft(current, 'fresh'), {
    ...blank('fresh'),
    provider: 'Cursor',
    alias: '',
    linkedId: cursor.id,
  })
  assert.equal(previous.displayName, cursor.displayName)
  assert.equal(previous.tier, 'premium')
  assert.equal(previous.until, linked.until)
  assert.equal(previous.renewal, linked.renewal)
  assert.deepEqual(accountDraft(previous, 'local'), linked)
  assert.deepEqual(linkChoices(prefs(linked), snapshots, 'a'), [cursor])
  assert.deepEqual(linkChoices(prefs(linked), snapshots, linked.id), [cursor, old])
  assert.equal(merged(prefs(linked), [cursor], now).length, 2)
})

test('legacy usernames stay out of labels, views, drafts, snapshot notes and link choices', () => {
  const saved = {
    ...manual,
    provider: 'Google',
    linkedId: agy.id,
    username: '手填名',
    email: 'manual@example.invalid',
  }
  const snapshot = {
    ...agy,
    username: '旧快照名',
    displayName: '桌面显示名',
    profileSource: 'Antigravity 桌面',
    profileAt: now - day - 1,
  }
  const original = structuredClone([saved, snapshot])
  const [view] = merged(prefs(saved), [snapshot], now)
  const draft = accountDraft(view, 'new')
  const [choice] = linkChoices(prefs(), [snapshot], 'new')
  for (const visible of [view, view.saved, view.quota, draft, choice]) {
    assert.equal(Object.hasOwn(visible, 'username'), false)
  }
  assert.equal(view.alias, saved.alias)
  assert.equal(view.email, saved.email)
  assert.equal(view.displayName, snapshot.displayName)
  assert.equal(accountLabel(view.alias, view), '手动一 · ••••••')
  assert.equal(accountLabel('账号', snapshot), '账号')
  assert.equal(accountLabel('账号', saved), '账号 · ••••••')
  assert.equal(draft.displayName, undefined)
  assert.equal(draft.email, saved.email)
  assert.deepEqual(snapshotNotes({ ...snapshot, previous: ['username', 'displayName', 'email'] }), [
    '显示名、邮箱沿用上次记录',
  ])
  const [different, local] = merged(prefs(saved), [{ ...snapshot, id: 'agy-' + '9'.repeat(32) }], now)
  assert.equal(different.email, undefined)
  assert.equal(local.displayName, undefined)
  assert.equal(Object.hasOwn(local, 'username'), false)
  assert.deepEqual([saved, snapshot], original)
})

test('profile age and subscription state are independent of successful quota polling and renewal dates', () => {
  assert.equal(clientName('cursor'), 'Cursor')
  assert.equal(clientName('agy'), 'Antigravity')
  assert.equal(clientName('codex'), 'Codex')
  assert.notEqual(creditName('Cursor'), 'Codex 积分')
  assert.deepEqual(profileSummary(cursor, now), {
    status: '有效',
    stale: false,
    info: 'Cursor 桌面 + CLI · 资料缓存 ' + dateTime(now - day),
  })
  assert.deepEqual(profileSummary(cursor, now + 1), {
    status: '有效',
    stale: true,
    info: 'Cursor 桌面 + CLI · 资料缓存 ' + dateTime(now - day) + ' · 已超过 24 小时',
  })
  assert.deepEqual(profileSummary(agy, now), { status: '', stale: false, info: '' })
  const [a] = merged(prefs(), [cursor], now)
  assert.equal(a.updated, cursor.at)
  assert.deepEqual(subscriptionDate(a, now), { label: '订阅日期', remaining: '未提供', soon: false })
})

test('snapshot email prefers a known address without overwriting manual identity', () => {
  const local = { ...manual, linkedId: codex.id, email: 'manual@example.invalid' }
  const q = { ...codex, email: 'auto@example.invalid' }
  const [view] = merged(prefs(local), [q], now)
  assert.equal(view.alias, '手动一')
  assert.equal(view.tag, '个人')
  assert.equal(view.email, q.email)
  assert.equal(accountLabel(view.alias, view), '手动一 · ••••••')
  assert.deepEqual(accountDraft(view, 'new'), local)
  const [noEmail] = merged(prefs(local), [{ ...q, email: '' }], now)
  assert.equal(noEmail.email, local.email)
})

test('emails never link accounts and automatic identities stay out of drafts', () => {
  const email = 'shared@example.invalid'
  const q = { ...codex, email }
  const temporary = { ...agy, id: 'agy-current', unidentified: true, email }
  const api = { ...blank('api'), provider: 'OpenAI', type: 'api', alias: '接口', email }
  const views = merged(prefs({ ...manual, email }, api), [q, temporary], now)
  assert.equal(views.length, 4)
  const [automatic, transient, local, account] = views
  assert.equal(accountLabel(quotaName(automatic.quota), automatic), 'Codex · ••••••')
  assert.equal(local.quota, undefined)
  assert.equal(accountLabel(account.alias, account), '接口 · ••••••')
  assert.deepEqual(accountDraft(account, 'new'), api)
  assert.deepEqual(accountDraft(automatic, 'new'), {
    ...blank('new'),
    linkedId: q.id,
    alias: '',
  })
  assert.deepEqual(accountDraft(transient, 'new'), {
    ...blank('new'),
    provider: 'Google',
    alias: '',
  })
})

test('same-provider accounts stay separate until explicitly linked, and unlinking restores the manual entry', () => {
  const other = { ...codex, id: 'codex-' + 'c'.repeat(32), inactive: true }
  const quotas = [codex, other, agy]
  const input = prefs(manual)
  const original = structuredClone(input)
  const unlinked = merged(input, quotas, now)
  assert.equal(unlinked.length, 4)
  assert.equal(unlinked[0].alias, '')
  assert.equal(unlinked[1].alias, '')
  assert.equal(unlinked[3].tier, 'plus')
  const linked = { ...manual, linkedId: codex.id }
  const [a, ...rest] = merged(prefs(linked), quotas, now)
  assert.equal(rest.length, 2)
  assert.equal(a.alias, manual.alias)
  assert.equal(a.tag, '个人')
  assert.equal(a.tier, 'pro')
  assert.equal(a.renewal, 'auto')
  assert.equal(a.until, codex.until)
  assert.equal(a.updated, codex.at)
  assert.equal(a.limits[0].left, 0)
  assert.equal(a.cardCount, 0)
  assert.equal(a.credits, 0)
  assert.deepEqual(a.cards, [])
  assert.deepEqual(linkChoices(prefs(linked), quotas, 'another'), [other, agy])
  assert.deepEqual(linkChoices(prefs(linked), quotas, linked.id), quotas)
  const draft = accountDraft(a, 'new')
  assert.deepEqual(draft, linked)
  delete draft.linkedId
  const detached = merged(prefs(draft), quotas, now)
  assert.equal(detached.length, 4)
  assert.equal(detached[3].tier, 'plus')
  assert.equal(detached[3].until, manual.until)
  assert.equal(detached[3].cardCount, 4)
  draft.cards[0].count = 77
  assert.deepEqual(input, original)
})

test('temporary and legacy snapshots cannot absorb existing notes or carry data into a new login', async () => {
  const temporary = { ...agy, id: 'agy-current', unidentified: true }
  const log = { ...codex, id: 'codex', unidentified: true }
  for (const q of [temporary, log, { ...agy, unidentified: true }, { ...codex, provider: 'Google' }]) {
    assert.equal(identified(q), false)
    assert.equal(quotaName(q), clientName(q.source) + ' · 未识别账号')
    assert.deepEqual(linkChoices(prefs(), [q], 'new'), [])
  }
  const old = { ...manual, id: 'codex' }
  const result = merged(prefs(old), [temporary, log, codex], now)
  assert.equal(result.length, 4)
  assert.equal(result[3].tag, old.tag)
  const { accountRowKey } = await import('../src/accountSections.ts')
  const keys = result.map(accountRowKey)
  assert.equal(new Set(keys).size, result.length)
  assert.equal(
    accountDraft(
      result.find((row) => accountRowKey(row) === keys[3]),
      'new',
    ).id,
    old.id,
  )
  assert.notEqual(accountRowKey(result[0]), accountRowKey({ ...result[3], id: result[0].id }))
  assert.deepEqual(
    result.slice(0, 3).map((a) => a.quota.id),
    [log.id, codex.id, temporary.id],
  )
  assert.equal(result[1].tag, '开发账号')
  const loose = accountDraft(result[2], 'new')
  assert.deepEqual(loose, { ...blank('new'), provider: 'Google', alias: '' })
  const auto = accountDraft(result[1], 'new')
  assert.deepEqual(auto, { ...blank('new'), alias: '', linkedId: codex.id })
  const otherLogin = { ...codex, id: 'codex-' + 'e'.repeat(32) }
  assert.equal(merged(prefs({ ...manual, linkedId: codex.id }), [temporary, otherLogin], now).length, 3)
})

test('partial fields, failed snapshots and zero credits retain distinct meanings', () => {
  const local = { ...manual, provider: 'Google', linkedId: agy.id, credits: 255 }
  const q = {
    ...agy,
    partial: true,
    failed: true,
    stale: true,
    inactive: true,
    previous: ['limits', 'credits'],
  }
  const [current] = merged(prefs(local), [q], now)
  assert.equal(current.limits.length, 2)
  assert.equal(current.tier, local.tier)
  assert.equal(current.until, local.until)
  assert.equal(current.credits, 0)
  assert.equal(creditName(q.provider), 'Google AI 积分')
  assert.equal(creditName(codex.provider), 'Codex 积分')
  assert.deepEqual(snapshotNotes(q), [
    '非当前账号',
    '刷新失败',
    '快照已过期',
    '仅返回部分数据',
    '额度、Google AI 积分沿用上次记录',
  ])
  assert.deepEqual(accountDraft(current, 'id'), local)
  const [missing] = merged(prefs(local), [{ ...q, limits: null, credits: undefined, at: 0 }], now)
  assert.equal(missing.credits, 255)
  assert.deepEqual(missing.limits, local.limits)
  assert.equal(missing.updated, 0)
  const [api] = merged(prefs({ ...blank('api'), type: 'api', alias: 'API', balance: 0, spent: 0 }), [], now)
  assert.equal(api.balance, 0)
  assert.equal(api.spent, 0)
})

test('automatic card count caps supplementary dates and never double-counts batches', () => {
  const q = { ...codex, cardCount: 5, cards: [{ count: 2, expires: now + day }] }
  const saved = {
    ...manual,
    cardCount: 8,
    cards: [
      { count: 1, expires: now - 1 },
      { count: 3, expires: now + day },
      { count: 1, expires: now + day * 2 },
    ],
  }
  const result = cardSummary(saved, q, now)
  assert.deepEqual(result, {
    count: 5,
    undated: 2,
    expired: 0,
    batches: [
      { count: 2, expires: now + day, manual: false },
      { count: 1, expires: now + day * 2, manual: true },
    ],
  })
  const clipped = cardSummary({ ...saved, cards: [{ count: 7, expires: now + day * 2 }] }, q, now)
  assert.equal(clipped.batches[1].count, 3)
  assert.equal(clipped.count, 5)
  assert.equal(clipped.undated, 0)
  const later = cardSummary(saved, q, now + day)
  assert.equal(later.expired, 2)
  assert.equal(later.count, 3)
  assert.equal(later.batches.length, 1)
  assert.equal(cardSummary(manual, codex, now).count, 0)
  assert.equal(cardSummary(manual, undefined, now + day).count, 0)
  assert.equal(cardSummary(blank('x'), undefined, now).count, null)
  assert.equal(cardSummary({ ...blank('x'), cardCount: 0 }, undefined, now).count, 0)
})

test('subscription renewal and end dates use calendar days and overdue renewals stay pending', () => {
  assert.deepEqual(subscriptionDate(codex, now), { label: '下次续费', remaining: '剩余 1 天', soon: true })
  assert.equal(subscriptionDate(codex, codex.until).remaining, '待更新')
  assert.equal(subscriptionDate(manual, manual.until).remaining, '已到期')
  assert.equal(subscriptionDate({ ...manual, until: now + 60 }, now).remaining, '今天到期')
  assert.equal(subscriptionDate({ ...codex, until: now + 600 }, now).remaining, '今天续费')
  assert.equal(subscriptionDate({ ...manual, until: now + 10 * day }, now).soon, false)
  assert.equal(subscriptionDate(blank('x'), now).remaining, '未提供')
})

test('manual subscriptions keep the day separate from an explicit midnight or precise clock', () => {
  const term = manualTerm('2026-07-15', '')
  assert.deepEqual(term, { untilDay: '2026-07-15', until: 0 })
  const saved = { ...manual, ...term }
  assert.equal(subscriptionDate(saved, now).remaining, '今天到期')
  assert.equal(subscriptionDate(saved, now + day).remaining, '已到期')
  assert.equal(subscriptionDate({ ...saved, renewal: 'auto' }, now + day).remaining, '待更新')
  assert.equal(subscriptionDate({ ...saved, ...manualTerm('2026-07-15', '00:00') }, now).remaining, '已到期')
  assert.equal(localDateTime(manualTerm('2026-07-15', '10:11:19').until), '2026-07-15T10:11:19')
  assert.equal(manualTerm('2026-02-29', ''), null)
  assert.equal(manualTerm('', '12:00'), null)
  assert.deepEqual(manualTerm('', ''), { until: 0 })
})

test('account timestamps and editable local fields round-trip to the second', () => {
  const at = new Date(2026, 0, 9, 7, 6, 5).getTime() / 1000
  assert.equal(localTimeZone, Intl.DateTimeFormat().resolvedOptions().timeZone)
  assert.equal(dateTime(at), '2026-01-09 07:06:05')
  assert.equal(dateTime(at - 5), '2026-01-09 07:06:00')
  assert.equal(localDateTime(at), '2026-01-09T07:06:05')
  assert.equal(localSeconds(localDateTime(at)), at)
  assert.equal(localSeconds('2026-01-09T07:06'), at - 5)
  assert.equal(localSeconds('2026-01-09T07:06:59', at), at + 54)
  assert.equal(localSeconds(''), 0)
  assert.equal(localDateTime(0), '')
  assert.equal(dateTime(0), '未提供')
  assert.equal(timeLeft(17), '17 秒')
  for (const invalid of ['2026-02-30T00:00', '2026-02-01', '2026-05-01T13:01:75', 'not a date'])
    assert.equal(localSeconds(invalid), null)
})

test('renewal and expiry warnings cover two local calendar days, today, and overdue records', () => {
  const until = new Date(2026, 6, 16, 23, 59, 52).getTime() / 1000
  const begin = new Date(2026, 6, 14, 0).getTime() / 1000
  const midnight = new Date(2026, 6, 17, 0).getTime() / 1000
  for (const renewal of ['auto', 'end']) {
    const exact = { ...manual, renewal, until }
    const dayOnly = {
      ...manual,
      quota: { ...verifiedGoogle, subscription: { ...imported, renewal } },
    }
    for (const account of [exact, dayOnly]) {
      assert.equal(subscriptionDate(account, begin - 1).soon, false)
      for (const at of [begin, now, until - 1, until, midnight, midnight + day])
        assert.equal(subscriptionDate(account, at).soon, true)
    }
    const passed = renewal === 'auto' ? '待更新' : '已到期'
    assert.equal(subscriptionDate(exact, until - 1).remaining, renewal === 'auto' ? '今天续费' : '今天到期')
    assert.equal(subscriptionDate(exact, until).remaining, passed)
    assert.equal(subscriptionDate(dayOnly, until).imported.date, '2026-07-16')
    assert.equal(subscriptionDate(dayOnly, midnight - 1).remaining, '今天')
    assert.equal(subscriptionDate(dayOnly, midnight).remaining, passed)
  }
  assert.equal(subscriptionDate(blank('missing'), now).soon, false)
})

async function cardRenderer(t, component = 'Accounts') {
  const { createServer } = await import('vite')
  const { createSSRApp } = await import('vue')
  const { renderToString } = await import('vue/server-renderer')
  const { fileURLToPath } = await import('node:url')
  const server = await createServer({
    root: fileURLToPath(new URL('..', import.meta.url)),
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    appType: 'custom',
  })
  t.after(() => server.close())
  const { default: view } = await server.ssrLoadModule('/src/' + component + '.vue')
  const defaults = component === 'Accounts' ? { limitNow: now, quotas: [], cardRefresh: new Map() } : {}
  return (props) => renderToString(createSSRApp(view, { now, ...defaults, ...props }))
}

test('subscription cards share reset presentation, retain Google refresh and keep wallet dates separate', async (t) => {
  const renderCard = await cardRenderer(t)
  const limit = { name: '每周共享', left: 0, reset: now + day + 63 }
  const source = { source: 'agy', manualOnly: true, checked: 0, next: 0, failures: 0 }
  const q = { ...verifiedGoogle, limitsSource: 'agy-passive', limits: [limit] }
  const render = (extra = {}) =>
    renderCard({
      preferences: prefs(),
      quotas: [q],
      sources: [source],
      ...extra,
    })
  const html = await render()
  assert.doesNotMatch(html, /会话回调|按需读取|手动更新|账号检查/)
  assert.match(html, /已更新/)
  assert.match(html, /Google AI Ultra/)
  assert.match(html, /Google AI 积分/)
  assert.match(html, /设置日期/)
  assert.doesNotMatch(html, /同步会员|刷新 CLI|test@example.invalid/)
  const buttons = (text) => text.match(/<button[^>]*aria-label="刷新账号[^>]*>[^<]*<\/button>/g) || []
  assert.equal(buttons(html).length, 1)
  assert.match(buttons(html)[0], />\s*刷新\s*<\/button>/)
  assert.match(buttons(await render({ sources: [{ ...source, checked: now - 10 }] }))[0], /disabled/)
  assert.match(buttons(await render({ refreshing: [q.id] }))[0], /disabled/)
  assert.doesNotMatch(buttons(await render({ refreshing: ['other'] }))[0], /disabled/)
  assert.match(buttons(await render({ cacheOnly: true }))[0], /disabled/)
  const notice = {
    endpoint: 'refresh-account',
    id: q.id,
    message: '已是最新记录',
    pending: false,
    until: now + 8,
  }
  assert.match(await render({ cardRefresh: new Map([[q.id, notice]]) }), /已是最新记录/)
  assert.doesNotMatch(
    await render({ cardRefresh: new Map([['other', { ...notice, id: 'other' }]]) }),
    /已是最新记录/,
  )

  for (const text of [
    html,
    await render({ quotas: [{ ...codex, limits: [limit] }] }),
    await render({ quotas: [{ ...grok, limits: [limit] }] }),
    await render({ quotas: [], preferences: prefs({ ...manual, limits: [limit] }) }),
  ]) {
    assert.match(text, /0%/)
    assert.match(text, /role="timer"[^>]*>剩余 1 天 00:01:03/)
    assert.ok(text.includes(dateTime(limit.reset) + ' UTC'))
  }
  const reset = (patch) => render({ quotas: [{ ...q, limits: [{ ...limit, ...patch }] }] })
  assert.match(await reset({ reset: 0 }), /重置时间未提供/)
  const past = await reset({ reset: now })
  assert.match(past, /待更新/)
  assert.doesNotMatch(past, /role="timer"|acc-track/)
  const dayOnly = await reset({ reset: 0, resetDayUTC: '2026-07-16' })
  assert.match(dayOnly, /2026-07-16 UTC/)
  assert.doesNotMatch(dayOnly, /role="timer"|2026-07-16 00:00/)
  const wallet = {
    source: 'gemini',
    at: now,
    balances: [{ currency: 'USD', grant: 2, grantUntil: '2026-07-20', paid: 0 }],
  }
  const api = await render({
    preferences: prefs({ ...blank('api'), type: 'api', provider: 'Gemini', wallet }),
    quotas: [],
  })
  assert.match(api, /剩余 5 天/)
  assert.match(api.replace(/<!--.*?-->/g, ''), /2026-07-20[^<]*<\/time>\s*到期/)
  assert.doesNotMatch(api, /重置|role="timer"/)
})

test('wallet footers match subscriptions and retain the last success when a later check fails', async (t) => {
  const renderCard = await cardRenderer(t)
  const card = { ...blank('api'), type: 'api', provider: 'DeepSeek', alias: '示例', balance: 11 }
  const wallet = {
    source: 'deepseek',
    direct: true,
    at: now - 150,
    balances: [
      { currency: 'CNY', total: 12, paid: 10, grant: 2 },
      { currency: 'USD', total: 0, paid: 0, grant: 0 },
    ],
  }
  const render = (account, state, extra = {}) =>
    renderCard({
      preferences: prefs(account),
      directSync: { directAvailable: true, direct: { api: state } },
      ...extra,
    })
  const initial = await render(card)
  assert.match(initial, /<button[^>]*disabled[^>]*aria-label="刷新账号/)
  assert.match(initial, />\s*修改资料\s*<\/button>/)
  assert.doesNotMatch(initial, /<input|<textarea|连接 API|断开 API|手动更新/)
  const snapshot = { ...card, wallet }
  const disconnected = await render(snapshot)
  assert.ok(disconnected.includes(dateTime(wallet.at)))
  assert.match(disconnected, /可用余额.*12.00.*<details[^>]*>.*余额明细/s)
  assert.match(disconnected, /充值余额/)
  assert.match(disconnected, /赠金余额/)
  assert.match(disconnected, /0\.00/)
  assert.match(disconnected, /<button[^>]*disabled[^>]*aria-label="刷新账号/)
  const connected = await render(
    snapshot,
    { connected: true, failed: true, next: now + 5 },
    { checks: { api: now } },
  )
  const footer = connected.split('class="acc-edit"').at(-1)
  assert.ok(footer.includes(dateTime(wallet.at)))
  assert.ok(footer.includes(dateTime(now)))
  assert.ok(footer.includes('上次更新 ' + dateTime(wallet.at)))
  assert.match(footer, /<\/time> · 刷新失败/)
  assert.equal(footer.match(/<button/g)?.length, 2)
  assert.match(disconnected, /<\/time> · 已更新/)
  const unchanged = await render(snapshot, { connected: true }, { checks: { api: now } })
  assert.match(unchanged, /<\/time> · 未更新/)
  assert.doesNotMatch(unchanged, /刷新失败/)
  assert.doesNotMatch(connected, /断开 API|连接 API|官方接口/)
  assert.match(connected, /刷新失败/)
  assert.match(connected, /<button[^>]*disabled[^>]*aria-label="刷新账号/)
  assert.doesNotMatch(connected, /<button[^>]*disabled[^>]*aria-label="断开 API/)
  const browser = await render({
    ...card,
    wallet: {
      source: 'deepseek',
      synced: true,
      browserKey: 'binding',
      at: now,
      balances: [{ currency: 'CNY', paid: 5 }],
    },
  })
  assert.doesNotMatch(browser, /官网同步|<button[^>]*disabled[^>]*aria-label="刷新账号/)
  assert.doesNotMatch(browser, /当前余额|官方接口 ·/)
  assert.doesNotMatch(await render(card, undefined, { cacheOnly: true }), /连接 API/)
  const unrelated = { ...card, provider: 'Gemini' }
  assert.doesNotMatch(await render(unrelated), /连接 API/)
  assert.equal(accountDraft(merged(prefs(snapshot), [], now)[0], 'unused').balance, 11)
  assert.match(await render(snapshot, { connected: false, failed: true }), /刷新失败/)
  const ready = await render(snapshot, { connected: true })
  assert.match(ready, /<button[^>]*aria-label="刷新账号/)
  assert.doesNotMatch(
    ready,
    /连接 API|断开 API|官方接口|官网同步|<button[^>]*disabled[^>]*aria-label="刷新账号/,
  )
  const inFlight = await render(
    snapshot,
    { connected: true },
    { cardRefresh: new Map([['api', { pending: true, endpoint: 'refresh-account' }]]) },
  )
  assert.match(inFlight, /<button[^>]*disabled[^>]*aria-label="刷新账号[^>]*>刷新中…/)
  assert.ok(inFlight.includes(dateTime(wallet.at)))
  const payment = { ...wallet.balances[0], grantUntil: '2026-07-20' }
  assert.match(await render({ ...card, wallet: { ...wallet, balances: [payment] } }), /到期/)
})

test('login and confirmation stay on the selected account and mismatches cannot bind', async (t) => {
  const render = await cardRenderer(t, 'BrowserSync')
  const account = { ...blank('api'), type: 'api', provider: 'Gemini', email: 'test@example.invalid' }
  const browser = { available: true, running: false, sources: {}, enabled: [] }
  const props = { source: 'gemini', account, revision: 1, checking: false, setBusy: () => {}, browser }
  const html = await render(props)
  assert.match(html, />打开账单</)
  assert.doesNotMatch(html, /<select|其他登录方式|查看账单|退出/)
  browser.sources.gemini = { state: 'confirm', ticket: 'test-ticket', email: account.email }
  const pending = await render(props)
  assert.match(pending, /disabled[^>]*>确认关联/)
  assert.doesNotMatch(pending, /test@example/)
  browser.sources.gemini.email = 'other@example.invalid'
  assert.doesNotMatch(await render(props), /确认关联/)
  browser.sources.gemini = { state: 'ok' }
  browser.enabled.push('gemini')
  assert.match(await render(props), />退出</)
})

test('subscription and reset card expiry share a timer only for precise dates', async (t) => {
  const render = await cardRenderer(t)
  const card = {
    ...manual,
    limits: [],
    until: now + 62,
    cards: [{ count: 2, expires: now + 3601 }],
    cardCount: 2,
  }
  const html = (await render({ preferences: prefs(card) })).replace(/<!--.*?-->/g, '')
  assert.match(html, /role="timer"[^>]*>剩余 00:01:02/)
  assert.match(html, /2 张 · 剩余 01:00:01/)
  const dayOnly = await render({
    preferences: prefs(),
    quotas: [{ ...verifiedGoogle, limits: [], subscription: imported }],
  })
  assert.match(dayOnly, /剩余 1 天/)
  assert.doesNotMatch(dayOnly, /role="timer"|2026-07-16 00:00/)
})
test('a past Gemini balance does not imply a live connection', async (t) => {
  const render = await cardRenderer(t)
  const wallet = { source: 'gemini', at: now, balances: [], synced: true, browserKey: 'a'.repeat(64) }
  const account = { ...blank('api'), type: 'api', provider: 'Gemini', wallet }
  const preferences = prefs(account)
  const browser = { available: true, running: false, enabled: ['play'], sources: {} }
  const offline = await render({ preferences, browser })
  assert.match(offline, /<\/time> · 未关联/)
  assert.match(offline, /aria-label="设置余额同步 [^"]+"[^>]*>设置同步</)
  assert.doesNotMatch(offline, /已更新/)
  const cached = await render({ preferences, browser, cacheOnly: true })
  assert.doesNotMatch(cached, /未关联|设置同步/)
  assert.match(cached, /当前仅查看缓存/)
  browser.enabled.push('gemini')
  browser.sources.gemini = { state: 'paused', sharedGoogle: true, at: now }
  const paused = await render({ preferences, browser })
  assert.match(paused, /<\/time> · 已暂停/)
  assert.match(paused, />设置同步</)
  browser.sources.gemini.state = 'ok'
  const active = await render({ preferences, browser })
  assert.match(active, /<\/time> · 已更新/)
  assert.match(active, /只刷新此账号/)
  const other = { ...account, id: 'other', wallet: { ...wallet, browserKey: 'b'.repeat(64) } }
  const both = await render({
    preferences: prefs(account, other),
    browser,
    directSync: { sites: { gemini: other.id } },
  })
  assert.equal(both.match(/<\/time> · 未关联/g)?.length, 1)
  assert.equal(both.match(/>设置同步</g)?.length, 1)
  assert.equal(both.match(/只刷新此账号/g)?.length, 1)
  const settings = await cardRenderer(t, 'AccountSettings')
  const two = prefs(account, other)
  const html = await settings({
    preferences: two,
    accounts: merged(two, [], now),
    quotas: [],
    browser,
    sync: { sources: [], sites: { gemini: other.id } },
    cardRefresh: new Map(),
    busy: false,
    checking: false,
    setBusy() {},
    agyNotice: '',
    agyWait: 0,
  })
  assert.equal(html.match(/当前登录已关联其他 Gemini API 账号/g)?.length, 1)
  assert.equal(html.match(/>取消关联</g)?.length, 1)
})

test('an orphaned Gemini session cannot claim a different historical balance', async (t) => {
  const render = await cardRenderer(t)
  const settings = await cardRenderer(t, 'AccountSettings')
  const wallet = { source: 'gemini', at: now, balances: [], synced: true, browserKey: 'b'.repeat(64) }
  const account = { ...blank('other'), type: 'api', provider: 'Gemini', wallet }
  const preferences = prefs(account)
  for (const state of ['ok', 'paused']) {
    const browser = {
      available: true,
      running: false,
      enabled: ['gemini'],
      sources: { gemini: { state, sharedGoogle: true, at: now } },
    }
    const linked = await render({ preferences, browser, directSync: { sites: { gemini: account.id } } })
    assert.match(linked, state === 'ok' ? /已更新/ : /已暂停/)
    for (const sync of [{ sources: [], sites: { play: 'agy' } }, { sources: [] }]) {
      const card = await render({ preferences, browser, directSync: sync })
      assert.match(card, /<\/time> · 未关联/)
      assert.match(card, />设置同步</)
      assert.doesNotMatch(card, /只刷新此账号|已更新|已暂停/)
      const html = await settings({
        preferences,
        accounts: merged(preferences, [], now),
        quotas: [],
        browser,
        sync,
        cardRefresh: new Map(),
        busy: false,
        checking: false,
        setBusy() {},
        agyNotice: '',
        agyWait: 0,
      })
      assert.match(html, /请先清理下方「未关联账号」中的 Gemini 登录。/)
      assert.match(html, />未关联账号<.*>取消关联</s)
      assert.equal(html.match(/>取消关联</g)?.length, 1)
      assert.doesNotMatch(html, /复用 Google 登录|已关联其他 Gemini API 账号/)
    }
  }
})

test('unconnected wallets lead to setup and verified ones refresh normally', async (t) => {
  const render = await cardRenderer(t)
  const panel = await cardRenderer(t, 'BrowserSync')
  for (const [provider, source, host] of [
    ['智谱', 'bigmodel', 'bigmodel.cn'],
    ['Gemini', 'gemini', 'aistudio.google.com'],
    ['DeepSeek', 'deepseek', 'platform.deepseek.com'],
  ]) {
    const account = {
      ...blank('api'),
      type: 'api',
      provider,
      alias: '测试',
      wallet: { source, at: now, balances: [] },
    }
    const preferences = prefs(account)
    const browser = { available: true, running: false, enabled: [], sources: {} }
    const target = { id: 'api', source }
    const card = await render({ preferences, browser })
    assert.match(card, /设置此账号的余额同步/)
    assert.doesNotMatch(card, /<button[^>]*disabled[^>]*aria-label="刷新账号/)
    const html = await panel({
      account,
      revision: preferences.revision,
      browser,
      source: target.source,
      checking: false,
      setBusy: () => {},
    })
    assert.match(html, />打开账单</)
    assert.ok(html.includes('href="https://' + host + '/'))
    assert.match(html, /rel="noopener noreferrer"/)
    assert.doesNotMatch(html, /网页登录|重新登录|>登录</)
    account.wallet.browserKey = 'link'
    browser.enabled.push(source)
    browser.sources[source] = { state: 'paused', at: now }
    assert.match(await render({ preferences, browser }), /设置此账号的余额同步/)
    browser.sources[source].state = 'ok'
    assert.match(await render({ preferences, browser }), /只刷新此账号/)
    assert.doesNotMatch(await render({ preferences, browser, cacheOnly: true }), /设置此账号的余额同步/)
  }
})

test('footers distinguish last attempts from successful updates and only show verified names', async (t) => {
  const render = await cardRenderer(t)
  const row = { ...grok, at: now, limitsAt: now - 7200, displayName: 'Example Name', billingBrand: 'Grok' }
  const props = { preferences: prefs(), quotas: [row], checks: { [row.id]: now } }
  const html = await render(props)
  for (const label of ['未更新', 'Example Name', dateTime(now), dateTime(now - 7200)])
    assert.ok(html.includes(label), label)
  assert.doesNotMatch(html, /本机记录|资料缓存|官网同步|数据来源| · 手填|Cursor 桌面|仅返回部分数据/)
  row.displayName = 'private@example.invalid'
  row.failed = true
  const failed = await render(props)
  assert.match(failed, /刷新失败/)
  assert.doesNotMatch(failed, /private@example|edit-name/)
})
test('account settings group verified Google and matching Gemini profiles without granting wallet access', async (t) => {
  const render = await cardRenderer(t, 'AccountSettings')
  const preferences = prefs({
    ...blank('api'),
    type: 'api',
    provider: 'Gemini',
    alias: '示例',
    email: verifiedGoogle.email,
  })
  const quotas = [verifiedGoogle]
  const accounts = merged(preferences, quotas, now)
  const html = await render({
    preferences,
    quotas,
    accounts,
    cardRefresh: new Map(),
    busy: false,
    checking: false,
    setBusy: () => {},
    agyNotice: '',
    agyWait: 0,
  })
  assert.equal(html.match(/class="profile"/g)?.length, 1)
  assert.match(html, />Google</)
  assert.match(html, />订阅</)
  assert.match(html, /Gemini API/)
  assert.doesNotMatch(html, /其他登录方式|<select|本机已识别|本机记录/)
  assert.doesNotMatch(html, /test@example|查看额度看板|查看账单/)
})

test('a managed login can only be cleared from its matching account', async (t) => {
  const render = await cardRenderer(t, 'AccountSettings')
  const preferences = prefs(
    ...['first', 'second'].map((id) => ({ ...blank(id), type: 'api', alias: id, provider: 'Gemini' })),
  )
  const accounts = merged(preferences, [], now)
  const browser = {
    available: true,
    running: false,
    enabled: ['gemini'],
    sources: { gemini: { state: 'ok', at: now }, grok: { state: 'skipped', at: now } },
  }
  const html = await render({
    preferences,
    accounts,
    quotas: [],
    browser,
    sync: { sources: [], sites: { gemini: 'second' } },
    cardRefresh: new Map(),
    busy: false,
    checking: false,
    setBusy: () => {},
    agyNotice: '',
    agyWait: 0,
  })
  assert.equal(html.match(/>退出</g)?.length, 1)
  assert.ok(html.indexOf('>退出<') > html.indexOf('second'))
  assert.doesNotMatch(html, /其他登录方式|未关联账号|<select|>登录</)
})

test('incomplete attempts never create logout actions or extra profiles', async (t) => {
  const render = await cardRenderer(t, 'AccountSettings')
  const preferences = prefs(
    { ...blank('a'), provider: 'DeepSeek', type: 'api' },
    { ...blank('b'), provider: '智谱', type: 'api' },
  )
  for (const state of ['skipped', 'expired', 'paused', 'login_timeout']) {
    const browser = {
      available: true,
      running: false,
      enabled: [],
      sources: { grok: { at: now, state }, deepseek: { at: now, state }, bigmodel: { at: now, state } },
    }
    const html = await render({
      preferences,
      accounts: merged(preferences, [], now),
      quotas: [],
      browser,
      sync: { sources: [], directAvailable: true },
      cardRefresh: new Map(),
      busy: false,
      checking: false,
      setBusy: () => {},
      agyWait: 0,
      agyNotice: '',
    })
    assert.doesNotMatch(html, /退出|未关联账号|Grok/)
    assert.match(html, /手动输入/)
    assert.match(html, /打开账单/)
    assert.doesNotMatch(html, /网页登录|重新登录|>登录</)
  }
})

test('a card shows its own manual deadline without another click or a shared-client lock', async (t) => {
  const render = await cardRenderer(t)
  const second = { ...codex, id: 'codex-' + 'd'.repeat(32), email: 'second@example.invalid' }
  const show = (elapsed, extra = {}) =>
    render({
      preferences: prefs(),
      quotas: [codex, second],
      now: now + elapsed,
      checks: { [codex.id]: now, [second.id]: now },
      sources: [{ source: 'codex', checked: now, next: now + 300, failures: 0 }],
      manualReadyAt: { [codex.id]: now + 30, [second.id]: now - 1 },
      ...extra,
    })
  const buttons = (html) => html.match(/<button[^>]*aria-label="刷新账号[^>]*>[^<]*<\/button>/g) || []
  const first = buttons(await show(0))
  assert.equal(first.length, 2)
  assert.equal(first.filter((b) => b.includes('disabled')).length, 1)
  assert.equal(first.filter((b) => b.includes('>刷新冷却 00:30</button>')).length, 1)
  assert.equal(first.filter((b) => b.includes('>刷新</button>')).length, 1)
  assert.match(await show(29), /aria-label="刷新账号 [^"]*刷新冷却 00:01"[^>]*>刷新冷却 00:01</)
  assert.ok(buttons(await show(30)).every((b) => !/disabled|冷却/.test(b)))
  const inFlight = await show(10, { refreshing: [codex.id] })
  assert.match(inFlight, />刷新中…</)
  assert.doesNotMatch(inFlight, /刷新冷却/)
  assert.doesNotMatch(await show(10, { cacheOnly: true }), /刷新冷却/)
  assert.doesNotMatch(await show(10, { manualReadyAt: undefined }), /刷新冷却/)
})

test('a wallet counts down its manual retry without confusing setup or automatic imports', async (t) => {
  const render = await cardRenderer(t)
  const card = { ...blank('api'), type: 'api', provider: 'DeepSeek' }
  const props = {
    preferences: prefs(card),
    directSync: { direct: { api: { connected: true, next: now + 65, failed: true } } },
  }
  assert.match(await render(props), /刷新失败.*>刷新冷却 01:05</s)
  assert.doesNotMatch(await render({ ...props, now: now + 65 }), /刷新冷却/)
  const browser = { available: true, enabled: ['deepseek'], sources: { deepseek: { at: now, state: 'ok' } } }
  const site = { preferences: prefs(card), browser, manualReadyAt: { api: now + 21 } }
  assert.doesNotMatch(await render(site), /刷新冷却/)
  const linked = { ...card, wallet: { source: 'deepseek', browserKey: 'verified', at: now, balances: [] } }
  assert.match(await render({ ...site, preferences: prefs(linked) }), />刷新冷却 00:21</)
})

test('a cooldown highlights only the affected account until its actual retry deadline', async (t) => {
  const render = await cardRenderer(t)
  const state = {
    id: codex.id,
    endpoint: 'refresh-account',
    tone: 'countdown',
    until: now + 27,
    message: '稍后再试',
    pending: false,
  }
  const show = (seconds) =>
    render({
      preferences: prefs(),
      quotas: [codex, grok],
      cardRefresh: new Map([[codex.id, state]]),
      now: now + seconds,
    })
  const html = await show(15)
  assert.equal(html.match(/class="refresh-warning"/g)?.length, 1)
  assert.match(html, /此账号刚检查过，.*?<strong[^>]*>12 秒<\/strong>后可重试/s)
  assert.equal(html.match(/<button[^>]*disabled[^>]*aria-label="刷新账号/g)?.length, 1)
  assert.doesNotMatch(
    await show(27),
    /refresh-warning|此账号刚检查过|<button[^>]*disabled[^>]*aria-label="刷新账号/,
  )
  state.tone = 'warning'
  assert.match(await show(0), /class="refresh-warning".*稍后再试/s)
})

test('Google refresh states keep old readings separate from pending or failed updates', async (t) => {
  const render = await cardRenderer(t)
  const wallet = {
    source: 'gemini',
    at: now - 600,
    synced: true,
    browserKey: 'a'.repeat(64),
    balances: [{ currency: 'USD', paid: 5 }],
  }
  const account = { ...blank('api'), type: 'api', provider: 'Gemini', wallet }
  const props = {
    preferences: prefs(account),
    browser: { available: true, enabled: ['gemini'], sources: { gemini: { state: 'running', at: now } } },
    directSync: { sites: { gemini: account.id } },
    quotas: [verifiedGoogle],
  }
  const pending = await render({ ...props, refreshing: [account.id, verifiedGoogle.id] })
  assert.equal(pending.match(/<\/time> · 刷新中/g)?.length, 2)
  assert.doesNotMatch(pending, /已更新/)
  props.browser.sources.gemini.state = 'skipped'
  const failed = await render({ ...props, checks: { [account.id]: now } })
  assert.match(failed, /<\/time> · 刷新失败/)
  assert.ok(failed.includes('上次更新 ' + dateTime(wallet.at)))
  props.browser.sources.gemini = { state: 'ok', at: wallet.at, sharedGoogle: true }
  props.directSync.sites.play = verifiedGoogle.id
  props.quotas = [{ ...verifiedGoogle, failed: true }]
  assert.match(await render(props), /<\/time> · 待更新/)
  props.browser.sources.gemini.sharedGoogle = false
  assert.doesNotMatch(await render(props), /<\/time> · 待更新/)
  const stale = await render({ preferences: prefs(), quotas: [{ ...verifiedGoogle, stale: true }] })
  assert.match(stale, /<\/time> · 待更新/)
})
