import { googleCredits, parseGrant, googleDate, prepaySummary } from './googleCredits.js'
import { combine, pages, sources } from './sites.js'
import { readBalance } from './balances.js'
import { readSubscription } from './subscriptions.js'
import { currentWeek } from './grokCredits.js'

// Only navigate the profile controls in a dedicated DeepSeek view. Each
// action can happen at most once per document, even while the DOM is loading.
function revealProfile(state) {
  if (
    location.origin + location.pathname !== 'https://platform.deepseek.com/usage' ||
    ++state.attempts > 24 ||
    state.step >= 3
  )
    return
  const blocked =
    'form,a,[role="link"],[disabled],[aria-disabled="true"],[hidden],[inert],[aria-hidden="true"],[aria-busy="true"],[contenteditable]'
  const visible = (n) =>
    n &&
    !n.closest(blocked) &&
    n.checkVisibility({ visibilityProperty: true, opacityProperty: true, contentVisibilityAuto: true }) &&
    Array.from(n.getClientRects()).some((r) => r.width > 0 && r.height > 0)
  const find = (root, selector) => Array.from(root.querySelectorAll(selector)).filter(visible)
  const named = (node, accepts) =>
    ['aria-label', 'title'].every((attr) => {
      const label = node.getAttribute(attr)
      return !label || accepts(label.trim())
    })
  function action(root, labels) {
    const expr = labels.map((label) => "normalize-space(.)='" + label + "'").join(' or ')
    const hits = document.evaluate(
      './/text()[' + expr + ']',
      root,
      null,
      XPathResult.ORDERED_NODE_SNAPSHOT_TYPE,
      null,
    )
    if (hits.snapshotLength > 12) return null
    const found = []
    for (let i = 0; i < hits.snapshotLength; i++) {
      const leaf = hits.snapshotItem(i).parentElement
      if (
        !visible(leaf) ||
        leaf.childElementCount ||
        !leaf.matches('button,div,span,[role="tab"],[role="menuitem"]')
      )
        continue
      const button = leaf.closest('button,[role="button"],[role="tab"],[role="menuitem"]') || leaf
      if (!visible(button) || !root.contains(button) || !labels.includes(button.innerText.trim())) continue
      if (!named(button, (name) => labels.includes(name))) continue
      found.push(button)
    }
    return found.length === 1 ? found[0] : null
  }
  const dialogs = find(document, '[role="dialog"],dialog[open]')
  if (dialogs.length > 1) return
  let target, next
  if (dialogs.length === 1) {
    target = action(dialogs[0], ['账号管理', '账户管理'])
    if (target?.matches('[aria-selected="true"],[aria-current="page"],[data-state="active"]')) return
    next = 3
  } else if (state.step === 1) {
    target = action(document, ['设置'])
    next = 2
  } else if (state.step === 0) {
    const profile = (s) =>
      /^(?:用户头像|头像|个人头像|用户菜单|个人中心|账号菜单|账户菜单|头像菜单|avatar|profile|user menu|account menu)$/i.test(
        s,
      )
    const avatars = find(document, 'button:has(img)').filter((button) => {
      const rect = button.getBoundingClientRect()
      if (
        rect.x < 0 ||
        rect.x >= 250 ||
        rect.top < innerHeight / 2 ||
        rect.top >= innerHeight ||
        button.closest('dialog,[role="dialog"]') ||
        !named(button, profile)
      )
        return false
      const caption = button.innerText.trim()
      if (caption && !profile(caption)) return false
      const images = find(button, 'img')
      if (images.length !== 1 || !named(images[0], profile)) return false
      const alt = images[0].getAttribute('alt')
      if (alt && !profile(alt.trim())) return false
      return !!(
        alt ||
        caption ||
        button.getAttribute('aria-label') ||
        button.getAttribute('title') ||
        (button.getAttribute('aria-haspopup') === 'menu' && rect.width <= 80 && rect.height <= 80)
      )
    })
    if (avatars.length !== 1) return
    target = avatars[0]
    if (target.getAttribute('aria-expanded') === 'true') {
      state.step = 1
      return
    }
    next = 1
  }
  if (!target || next <= state.step) return
  state.step = next
  target.click()
}

// WebKit calls this expression repeatedly in the same isolated content
// world. Keep only navigation counters and a monotonic start time in memory.
async function observe(page, url, read, reveal) {
  if (page === 'gemini') return read(page, typeof payment === 'undefined' ? null : payment)
  if ((page === 'grokUsage' ? location.href : location.origin + location.pathname) !== url) return null
  try {
    if (page !== 'grok' && page !== 'deepseekProfile') return await read(page)
    const states = (globalThis[Symbol.for('leftcue.observation')] ??= new WeakMap())
    if (!states.has(document)) states.set(document, { since: performance.now(), step: 0, attempts: 0 })
    const state = states.get(document)
    const item = await read(page)
    if (location.origin + location.pathname !== url) return null
    if (!item && reveal) reveal(state)
    if (page === 'deepseekProfile' && !item?.ownerKey) return null
    if (page === 'grok' && item?.used == null && performance.now() - state.since < 7000) return null
    return item
  } catch {
    return null
  }
}

function plan(source) {
  const single = source === 'play' || source === 'gemini'
  const profile = source + 'Profile'
  const path = single ? [source] : [profile, source, profile]
  // The first three observations already form an independently verified
  // billing card. Only a date-only weekly reset needs the last page.
  if (source === 'grok') path.push('grokUsage')
  const reader = ['grok', 'chatgpt', 'play'].includes(source) ? readSubscription : readBalance
  const steps = path.map((page) => {
    const url = pages[page]
    const action = page === 'deepseekProfile' ? revealProfile.toString() : 'null'
    return {
      url,
      credits:
        page === 'gemini'
          ? 'bill=>(' + googleCredits.toString() + ')(bill,' + parseGrant.toString() + ')'
          : undefined,
      summary:
        page === 'gemini'
          ? 'open=>(' + prepaySummary.toString() + ')(open,' + googleDate.toString() + ')'
          : undefined,
      prepay: page === 'gemini' ? '(' + readBalance.toString() + ')("prepay")' : undefined,
      weekly: page === 'grok' ? currentWeek.toString() : undefined,
      script:
        '(' +
        observe.toString() +
        ')(' +
        JSON.stringify(page) +
        ',' +
        JSON.stringify(url) +
        ',' +
        reader.toString() +
        ',' +
        action +
        ')',
    }
  })
  const args = single
    ? 'null,values[0],null'
    : 'values[0],values[1],values[2]' + (source === 'grok' ? ',values[3]' : '')
  const length = source === 'grok' ? '[3,4].includes(values.length)' : 'values.length===' + steps.length
  return {
    steps,
    combine:
      '(values)=>Array.isArray(values)&&' +
      length +
      '?(' +
      combine.toString() +
      ')(' +
      JSON.stringify(source) +
      ',' +
      args +
      '):null',
  }
}

process.stdout.write(JSON.stringify(Object.fromEntries(Object.keys(sources).map((key) => [key, plan(key)]))))
