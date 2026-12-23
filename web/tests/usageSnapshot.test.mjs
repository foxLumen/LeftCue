import test from 'node:test'
import assert from 'node:assert/strict'
import { readUsageSnapshot } from '../src/model.ts'

function serve(t, ...responses) {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(options.method, 'GET')
    calls.push(path)
    assert.ok(responses.length)
    return Response.json(responses.shift())
  })
  return calls
}
const base = { usageVersion: 'one', rows: [1, 2, 3], now: 1 }
const patch = { base: 'one', baseCount: 3, start: 1, remove: 1, rows: [7, 8] }
const update = { usageVersion: 'two', rowsDelta: patch, now: 2 }

test('usage snapshot replaces only the changed range and preserves the prior view', async (t) => {
  const calls = serve(t, base, update)
  const first = await readUsageSnapshot()
  const next = await readUsageSnapshot(first)
  assert.deepEqual(next, { usageVersion: 'two', rows: [1, 7, 8, 3], now: 2 })
  assert.deepEqual(first, base)
  assert.deepEqual(calls, ['/api/state', '/api/state?since=one'])
})

test('unchanged usage can reuse rows while metadata advances, old servers can still send full data', async (t) => {
  const calls = serve(t, { ...update, rowsDelta: { ...patch, remove: 0, rows: [] } }, { rows: [], now: 3 })
  const next = await readUsageSnapshot(base)
  assert.equal(next.rows, base.rows)
  assert.equal(next.now, 2)
  assert.deepEqual(await readUsageSnapshot(next), { rows: [], now: 3 })
  assert.deepEqual(calls, ['/api/state?since=one', '/api/state?since=two'])
})

test('invalid or mismatched deltas trigger exactly one unconditional read', async (t) => {
  const bad = [
    { base: 'wrong' },
    { baseCount: 2 },
    { start: -1 },
    { start: 1.1 },
    { remove: 5 },
    { rows: null },
  ]
  const calls = serve(
    t,
    ...bad.flatMap((value) => [{ ...update, rowsDelta: { ...patch, ...value } }, base]),
    update,
    update,
  )
  for (const _ of bad) assert.deepEqual(await readUsageSnapshot(base), base)
  await assert.rejects(readUsageSnapshot({ ...base, usageVersion: 'old' }), /缺少完整数据/)
  assert.equal(calls.length, 2 * (bad.length + 1))
  assert.ok(calls.every((path, i) => i % 2 === 0 || path === '/api/state'))
})
