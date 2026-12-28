import test from 'node:test'
import assert from 'node:assert/strict'
import { saveDeviceName } from '../src/model.ts'

test('renaming the device sends a trimmed name and only an explicit reset sends an empty value', async (t) => {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(path, '/api/device')
    assert.equal(options.method, 'PUT')
    assert.equal(options.mode, 'same-origin')
    assert.equal(options.headers['X-LeftCue'], '1')
    const data = JSON.parse(options.body)
    calls.push(data)
    return Response.json({ name: data.name || 'Laptop', custom: !!data.name })
  })
  for (const value of ['', '   ', 'one\ntwo', 'x'.repeat(65)]) {
    await assert.rejects(saveDeviceName(value))
  }
  assert.deepEqual(await saveDeviceName('  办公电脑  '), { name: '办公电脑', custom: true })
  assert.deepEqual(await saveDeviceName(null), { name: 'Laptop', custom: false })
  assert.deepEqual(calls, [{ name: '办公电脑' }, { name: '' }])
})
