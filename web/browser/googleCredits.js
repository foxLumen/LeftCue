// This function runs after two matching account and balance observations.
// Open only the read-only credits breakdown. Hidden tabs include expired grants.
export async function googleCredits(bill, parseGrant) {
  const url = location.href
  const rendered = (el) =>
    el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && el.getClientRects().length
  const shown = (el) => rendered(el) && !el.closest('[hidden],[inert],[aria-hidden="true"]')
  const buttons = [...document.querySelectorAll('ms-billing-credits button')].filter(shown)
  const button = buttons[0]
  if (
    buttons.length !== 1 ||
    !/eligible GCP credits|可用 GCP 赠金/i.test(button.innerText) ||
    button.closest('form') ||
    button.hasAttribute('form') ||
    !bill.balances[0].grant
  )
    return bill
  const selector = button.closest('ms-billing-account-selector')
  const clean = (s) => s.normalize('NFKC').replace(/\s+/g, ' ').trim()
  function identity(visible) {
    const ids = [...(selector?.querySelectorAll('button span') || [])].filter(
      (n) => visible(n) && /^ID:/i.test(clean(n.textContent)),
    )
    // The copy button can put the ID directly beside its icon. Count
    // both layouts together and track the exact text node across waits.
    for (const control of selector?.querySelectorAll('button') || []) {
      if (!visible(control)) continue
      for (const n of control.childNodes) {
        if (n.nodeType === 3 && /^ID:/i.test(clean(n.nodeValue))) ids.push(n)
      }
    }
    const avatars = [
      ...document.querySelectorAll(
        '[aria-label^="Google Account" i],[aria-label^="Google 帐号"],[aria-label^="Google 账号"]',
      ),
    ].filter(visible)
    if (ids.length !== 1 || avatars.length !== 1) return null
    const id = ids[0]
    const avatar = avatars[0]
    const label = clean(avatar.getAttribute('aria-label'))
    const address = /^Google (?:Account|帐号|账号): *(?:[^@()]*\()?([^\s()]+@[^\s()]+)\)?$/i.exec(label)
    if (!address || address[1].toLowerCase() !== bill.email.toLowerCase()) return null
    const direct = id.nodeType === 3
    const inline = clean(direct ? id.nodeValue : id.textContent).replace(/^ID: */i, '')
    if (direct && !inline) return null
    const value = direct ? id.parentElement : inline ? id : id.nextElementSibling
    if (!value || !visible(value)) return null
    const account = (inline || clean(value.textContent)).toUpperCase()
    if (!/^[A-F0-9]{6}-[A-F0-9]{6}-[A-F0-9]{6}$/.test(account)) return null
    return { id, value, avatar, label, account, text: button.textContent }
  }
  const before = identity(shown)
  if (!before) return null
  // This function runs in isolation. Match readBalance's Gemini owner key.
  const input = new TextEncoder().encode('leftcue:gemini:' + before.account)
  const digest = await crypto.subtle.digest('SHA-256', input)
  const key = [...new Uint8Array(digest)].map((n) => n.toString(16).padStart(2, '0')).join('')
  function unchanged(visible) {
    if (
      location.href !== url ||
      ![button, before.id, before.avatar, before.value].every((el) => el.isConnected) ||
      !visible(button)
    )
      return false
    const current = identity(visible)
    return current && Object.keys(before).every((field) => current[field] === before[field])
  }
  if (key !== bill.ownerKey || !unchanged(shown) || button.closest('form') || button.hasAttribute('form'))
    return null
  button.click()
  let prior
  for (let i = 0; i < 14; i++) {
    await new Promise((resolve) => setTimeout(resolve, 250))
    // The modal can mark the still-rendered account selector aria-hidden.
    if (!unchanged(rendered)) return null
    const rows = [...document.querySelectorAll('mat-dialog-content ms-credits-table tbody tr')].filter(shown)
    if (!rows.length) {
      prior = undefined
      continue
    }
    if (rows.length !== 1) return bill
    const cells = rows[0].querySelectorAll('td')
    if (cells.length !== 3) return bill
    const date = cells[1].innerText.trim().replace(/\s+/g, ' ')
    const amount = cells[2].innerText.trim().replace(/\s+/g, ' ')
    if (prior !== date + amount) {
      prior = date + amount
      continue
    }
    const parsed = parseGrant(date, amount)
    if (parsed && (!bill.balances[0].grantUntil || bill.balances[0].grantUntil === parsed.grantUntil))
      Object.assign(bill.balances[0], parsed)
    return bill
  }
  return bill
}
export function parseGrant(date, amount) {
  const m = /^Expires: (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (\d{1,2}), (20\d\d)$/.exec(date)
  const money = /^\$([\d]+(?:\.\d{1,6})?) of \$([\d]+(?:\.\d{1,6})?) available$/i.exec(amount)
  if (!m || !money || +money[1] <= 0 || +money[1] > +money[2] || +money[2] >= 1e9) return
  const month = 'JanFebMarAprMayJunJulAugSepOctNovDec'.indexOf(m[1]) / 3
  const d = new Date(Date.UTC(+m[3], month, +m[2]))
  if (d.getUTCMonth() !== month || d.getUTCFullYear() !== +m[3]) return
  return { grantUntil: d.toISOString().slice(0, 10), detailGrant: +money[1] }
}

// Payments navigates the same named child frame. Never open purchase controls.
export function prepaySummary(open, parseDate) {
  if (
    location.origin !== 'https://payments.google.com' ||
    window.top === window ||
    window.parent !== window.top ||
    window.name !== 'payments-widget-containerIframe'
  )
    return null
  const visible = (el) =>
    el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) &&
    el.getClientRects().length &&
    !el.closest('[hidden],[inert],[aria-hidden="true"]')
  if (open) {
    if (!/^\/payments\/(?:u\/\d{1,3}\/)?embedded_landing_page$/.test(location.pathname)) return null
    const links = [...document.querySelectorAll('a')].filter(
      (el) =>
        visible(el) &&
        /^(View credit summary|查看赠金摘要|查看预付费摘要)$/i.test(el.innerText.trim()) &&
        !el.closest('form') &&
        !el.target,
    )
    if (links.length !== 1) return null
    links[0].click()
    return true
  }
  const route = /^\/gp\/w\/u\/(\d{1,3})\/embedded\/prepaycredits$/.exec(location.pathname)
  if (!route) return null
  const grids = [...document.querySelectorAll('table[role="grid"]')].filter(visible)
  if (grids.length !== 1) return null
  const columns = [...grids[0].querySelectorAll('thead th')].map((c) => c.innerText.trim().split(/\s/)[0])
  if (columns.join('|') !== 'Purchased|Amount|Expires') return null
  const rows = [...grids[0].querySelectorAll('tbody tr')].filter(visible)
  if (rows.length !== 1) return null
  const cells = rows[0].querySelectorAll('td')
  if (cells.length !== 3 || ![...cells].every(visible)) return null
  const amount = /^\$([0-9]+(?:\.\d{1,6})?)$/.exec(cells[1].innerText.trim())
  const paidUntil = parseDate(cells[2].innerText.trim())
  if (!amount || !paidUntil) return null
  for (let index = 0; index < Math.min(window.parent.length, 64); index++) {
    if (window.parent[index] === window) return { paidUntil, index, user: route[1], paid: +amount[1] }
  }
  return null
}
export function googleDate(text) {
  const m = /^(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (\d{1,2}), (20\d\d)$/.exec(text)
  if (!m) return
  const month = 'JanFebMarAprMayJunJulAugSepOctNovDec'.indexOf(m[1]) / 3
  const d = new Date(Date.UTC(+m[3], month, +m[2]))
  if (d.getUTCMonth() !== month || d.getUTCFullYear() !== +m[3]) return
  return d.toISOString().slice(0, 10)
}
