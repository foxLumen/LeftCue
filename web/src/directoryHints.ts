import type { Snapshot } from './model'

// Reserved by the server, so real folders cannot take over these labels.
const groups = new Set(['默认本地工作目录', '已删除', 'Grok 自动开发'])

// Use the exact snapshot key. A displayed name may include parents or be a project alias.
export function directoryHints(paths: Snapshot['directoryPaths']) {
  function path(dim: string, key?: string) {
    if (dim !== 'dir' || !key || !paths || !Object.hasOwn(paths, key)) return ''
    const value = paths[key]
    return typeof value === 'string' && value.startsWith('/') ? value : ''
  }

  function pair({ row, col }: { row: string; col: string }, { x, y }: { x: string; y: string }) {
    return path(row, x) || path(col, y)
  }

  function selection(dim: string, keys: string[]) {
    return keys
      .map((key) => path(dim, key))
      .filter(Boolean)
      .join('\n')
  }

  function remap(previous?: { path: typeof path }) {
    const labels = new Map<string, string>()
    for (const key of Object.keys(paths ?? {})) {
      const value = path('dir', key)
      if (value) labels.set(value, key)
    }
    return (key?: string) => {
      // Saved view preferences have no previous snapshot to establish identity.
      if (!previous || !key) return
      const before = previous.path('dir', key)
      if (before) return labels.get(before)
      if (groups.has(key) && !path('dir', key)) return key
    }
  }

  return { path, pair, selection, remap }
}
