import test from 'node:test'
import assert from 'node:assert/strict'
import { directoryHints } from '../src/directoryHints.ts'
import { grouped } from '../src/statistics.ts'

const paths = {
  'A/app': '/work/A/app',
  'B/app': '/work/B/app',
  'ChatGPT/读书': '/sync/id-17',
  'a × b': '/work/"<a>&b"/a × b',
}

test('directory filters keep selection order and skip labels without a verified path', () => {
  const hints = directoryHints(paths)
  assert.equal(
    hints.selection('dir', ['B/app', 'Grok 自动开发', 'ChatGPT/读书', 'A/app']),
    '/work/B/app\n/sync/id-17\n/work/A/app',
  )
  assert.equal(hints.selection('dir', ['Grok 自动开发', 'app', 'constructor']), '')
  assert.equal(hints.selection('agent', ['A/app']), '')
  assert.equal(directoryHints({ app: 'relative/app' }).path('dir', 'app'), '')
  assert.equal(directoryHints().path('dir', 'A/app'), '')
})

test('pair hints follow the directory axis without parsing display names or matching other dimensions', () => {
  const hints = directoryHints(paths)
  const rows = ['A/app', 'B/app', 'a × b'].map((dir) => ({
    dir,
    model: 'A/app',
    agent: 'B/app',
    total: 1,
  }))
  for (const [row, col] of [
    ['dir', 'model'],
    ['agent', 'dir'],
  ]) {
    const pairs = grouped(rows, row, col, 'total')
    assert.equal(pairs.length, 3)
    for (const p of pairs) assert.equal(hints.pair({ row, col }, p), paths[row === 'dir' ? p.x : p.y])
  }
  const [pair] = grouped(rows, 'agent', 'model', 'total')
  assert.equal(hints.pair({ row: 'agent', col: 'model' }, pair), '')
})

test('refresh follows renamed projects and adds or removes parents as directory names collide', () => {
  const renamed = directoryHints({ app: paths['A/app'], 文学: paths['ChatGPT/读书'] })
  const original = directoryHints(paths)
  const restore = renamed.remap(original)
  assert.equal(restore('ChatGPT/读书'), '文学')
  assert.equal(restore('A/app'), 'app')
  assert.equal(restore('B/app'), undefined)
  assert.equal(original.remap(renamed)('app'), 'A/app')
})

test('swapped project names keep the same underlying directory for single and multiple choices', () => {
  const previous = directoryHints({ 工具: '/sync/one', 技术: '/sync/two' })
  const current = directoryHints({ 工具: '/sync/two', 技术: '/sync/one' })
  const restore = current.remap(previous)
  assert.equal(restore('工具'), '技术')
  assert.deepEqual(['工具', 'Grok 自动开发', '技术'].map(restore), ['技术', 'Grok 自动开发', '工具'])
})

test('a reused label or missing snapshot cannot assign a stale selection to a different path', () => {
  const previous = directoryHints({ app: '/old/app' })
  const current = directoryHints({ app: '/new/app' })
  assert.equal(current.remap(previous)('app'), undefined)
  assert.equal(current.remap(directoryHints())('app'), undefined)
  assert.equal(directoryHints().remap(previous)('app'), undefined)
  assert.equal(directoryHints().remap(directoryHints())('app'), undefined)
  assert.equal(current.remap()('app'), undefined)
  assert.equal(current.remap()('已删除'), undefined)
  for (const key of ['默认本地工作目录', '已删除', 'Grok 自动开发'])
    assert.equal(current.remap(previous)(key), key)
})

test('deleted rows share totals without transferring directory selections on deletion or recovery', () => {
  const live = directoryHints({ app: '/work/app' })
  const deleted = directoryHints({})
  const rows = [3, 7].map((total) => ({ dir: '已删除', model: 'x', total, calls: 1 }))
  const pairs = grouped(rows, 'dir', 'model', 'total')
  assert.deepEqual(
    pairs.map(({ x, total, calls }) => [x, total, calls]),
    [['已删除', 10, 2]],
  )
  assert.equal(deleted.pair({ row: 'dir', col: 'model' }, pairs[0]), '')
  assert.equal(deleted.remap(live)('app'), undefined)
  assert.equal(live.remap(deleted)('app'), undefined)
  assert.equal(live.remap(deleted)('已删除'), '已删除')
})
