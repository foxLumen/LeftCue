// WebKit serializes this function into the isolated world. Keep all helpers
// local, read the rendered fields only and never send page content back.
export async function readBalance(page, payment) {
  const routes = {
    deepseek: 'https://platform.deepseek.com/usage',
    deepseekProfile: 'https://platform.deepseek.com/usage',
    gemini: 'https://aistudio.google.com/billing',
    bigmodel: 'https://bigmodel.cn/finance-center/finance/overview',
    bigmodelProfile: 'https://bigmodel.cn/usercenter/settings/account',
  }
  const correctPage = () => {
    if (page === 'gemini')
      return (
        location.origin === 'https://aistudio.google.com' &&
        /^\/(?:u\/\d{1,3}\/)?billing$/.test(location.pathname)
      )
    if (page === 'prepay')
      return (
        location.origin === 'https://payments.google.com' &&
        /^\/payments\/(?:u\/\d{1,3}\/)?embedded_landing_page$/.test(location.pathname)
      )
    return Object.hasOwn(routes, page) && location.origin + location.pathname === routes[page]
  }
  if (!correctPage()) return null
  const fail = () => {
    throw new Error()
  }
  const clean = (s) => s.normalize('NFKC').replace(/\s+/g, ' ').trim()
  const forbidden =
    'input,textarea,script,style,noscript,template,pre,code,svg,iframe,table,[role="table"],[role="menu"],[role="listbox"],[hidden],[inert],[aria-hidden="true"],[aria-busy="true"],[contenteditable],[aria-label*="payment method" i],[aria-label*="invoice" i],[aria-label*="credit details" i],[aria-label*="welcome credit" i]'
  const visible = (el) =>
    !!el &&
    !el.closest(forbidden) &&
    el.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true }) &&
    [...el.getClientRects()].some((r) => r.width > 0 && r.height > 0)

  // XPath restricts the nodes crossing into JS to known labels. In
  // particular we never use body.innerText or the text of a whole card.
  function markers(labels, root = document) {
    const lower = "translate(normalize-space(.),'ABCDEFGHIJKLMNOPQRSTUVWXYZ','abcdefghijklmnopqrstuvwxyz')"
    const predicate = labels.map((s) => 'starts-with(' + lower + ",'" + s.toLowerCase() + "')").join(' or ')
    return select('.//text()[' + predicate + ']', root)
  }
  function select(selector, root) {
    const result = document.evaluate(selector, root, null, XPathResult.ORDERED_NODE_SNAPSHOT_TYPE, null)
    if (result.snapshotLength > 32) fail()
    const nodes = []
    for (let i = 0; i < result.snapshotLength; i++) {
      const node = result.snapshotItem(i)
      if (
        visible(node.parentElement) &&
        (root !== document || !node.parentElement.closest('[role="dialog"],dialog,aside,nav'))
      )
        nodes.push(node)
    }
    return nodes
  }

  // A value may be inline, split into currency and decimal spans or in
  // the next compact element. Stop at the first field, not the next number.
  function neighbor(node) {
    for (let level = 0; node && level < 3; level++, node = node.parentElement) {
      if (node.parentElement?.matches('body,main,[role="main"],[role="dialog"],dialog')) break
      for (let next = node.nextSibling; next; next = next.nextSibling) {
        let count = 0
        const parts = []
        function visit(n) {
          if (++count > 24) fail()
          if (n.nodeType === 3) {
            if (n.length > 128) fail()
            const part = clean(n.nodeValue)
            if (part) parts.push(part)
          } else if (n.nodeType === 1 && visible(n)) {
            if (n.matches('form,table,section,dialog,iframe,[role="dialog"]')) fail()
            for (const child of n.childNodes) visit(child)
          }
        }
        visit(next)
        if (parts.length) return parts.join(' ')
      }
    }
    return ''
  }

  function field(labels, root = document, optional = false) {
    const values = new Set()
    for (const node of markers(labels, root)) {
      if (node.length > 200) fail()
      const line = clean(node.nodeValue)
      const label = labels.find((s) => line.toLowerCase().startsWith(s.toLowerCase()))
      if (!label) continue
      const suffix = line.slice(label.length)
      if (suffix && !/^[ :($¥0-9]/.test(suffix)) continue
      let value = suffix.replace(/^ *:? */, '')
      if (!value || /^(?:\(元\)|¥|\$)$/.test(value)) value = (value + ' ' + neighbor(node)).trim()
      if (!value) fail()
      values.add(value)
    }
    if (values.size > 1 || (!optional && !values.size)) fail()
    return [...values][0]
  }
  function money(value, expected) {
    const match =
      /^(?:(CNY|USD|US\$|¥|\$) *)?((?:0|[1-9]\d{0,8}|[1-9]\d{0,2}(?:,\d{3}){1,2})(?:\.\d{1,6})?) *(CNY|USD|元|美元)?$/i.exec(
        value.replace(/^\(元\) */, '¥').replace(/ *\. */g, '.'),
      )
    if (!match) fail()
    const units = [match[1], match[3]].filter(Boolean).map((s) => (/^(?:CNY|¥|元)$/i.test(s) ? 'CNY' : 'USD'))
    const currency = expected || units[0]
    if (!currency || units.some((unit) => unit !== currency)) fail()
    return { currency, amount: Number(match[2].replaceAll(',', '')) }
  }
  function mail(value, masked = false) {
    const address = /^([a-z0-9_+.*%-]+)@([a-z0-9-]+(?:\.[a-z0-9-]+)+)$/i.exec(value)
    if (!address || value.length > 254 || masked !== address[1].includes('*')) fail()
    return value.toLowerCase()
  }
  async function ownerKey(kind, id) {
    const input = new TextEncoder().encode('leftcue:' + kind + ':' + id)
    const digest = await crypto.subtle.digest('SHA-256', input)
    return [...new Uint8Array(digest)].map((n) => n.toString(16).padStart(2, '0')).join('')
  }
  function deepseekEntries() {
    const titles = markers(['充值余额']).filter((n) => clean(n.nodeValue) === '充值余额')
    if (titles.length > 1) fail()
    const title = titles[0]?.parentElement
    // The timestamp lives beside the title. The actual amounts occupy
    // the following div, with each currency symbol paired with its code.
    const section =
      title?.matches('span') && title.parentElement?.matches('div')
        ? title.parentElement.nextElementSibling
        : null
    if (section?.matches('div') && visible(section)) {
      const tokens = [...section.querySelectorAll('span')].filter(
        (el) => !el.childElementCount && visible(el),
      )
      if (tokens.length > 8) fail()
      const parts = tokens
        .map((el) => {
          const part = el.firstChild
          if (!part) return ''
          if (part.nodeType !== 3 || part.length > 32) fail()
          return clean(part.nodeValue)
        })
        .filter((s) => s && !/^[|·/,、;+]$/.test(s))
      if (parts.some((s) => /^(USD|CNY)$/i.test(s))) {
        if (parts.length !== 2 && parts.length !== 4) fail()
        const entries = []
        for (let i = 0; i < parts.length; i += 2) {
          if (!/^[¥$]/.test(parts[i]) || !/^(USD|CNY)$/i.test(parts[i + 1])) fail()
          entries.push(parts[i] + ' ' + parts[i + 1])
        }
        return entries
      }
    }
    return field(['充值余额']).split(/(?: *[|·\/、;+] *| +)(?=US\$|[¥$]|(?:CNY|USD) *\d)/i)
  }
  // The payment widget has a separate origin. WebKit invokes this branch
  // in that frame only. Never send a page message containing an amount.
  function readPrepay() {
    if (
      window.top === window ||
      window.parent !== window.top ||
      window.name !== 'payments-widget-containerIframe'
    )
      return null
    if (!markers(['Prepay', '预付费']).some((n) => /^(Prepay|预付费)$/i.test(clean(n.nodeValue)))) return null
    const labels = ['Credit balance', '预付余额', '预付费余额']
    const titles = markers(labels)
    if (titles.length !== 1) return null
    // Payments puts the amount in the first leaf of a sibling column.
    const title = titles[0].parentElement
    const column = title.parentElement?.parentElement?.parentElement
    const amount = column?.nextElementSibling?.firstElementChild
    const nested =
      title.matches('span') &&
      labels.includes(clean(titles[0].nodeValue)) &&
      column?.parentElement?.childElementCount === 2 &&
      column.childElementCount === 1 &&
      title.parentElement.childElementCount === 1 &&
      title.parentElement.parentElement.childElementCount === 1 &&
      amount?.matches('div') &&
      !amount.childElementCount &&
      visible(amount)
    const value = money(nested ? clean(amount.firstChild.nodeValue) : field(labels))
    if (value.currency !== 'USD') return null
    for (let index = 0; index < Math.min(64, window.parent.length); index++) {
      if (window.parent[index] === window)
        return { index, paid: value.amount, user: location.pathname.match(/\/u\/(\d+)\//)?.[1] || '0' }
    }
    return null
  }
  function widgetBalance() {
    const frames = document.querySelectorAll('iframe[name="payments-widget-containerIframe"]')
    const frame = frames[0]
    if (
      frames.length !== 1 ||
      !frame.checkVisibility({ opacityProperty: true, visibilityProperty: true }) ||
      !frame.getClientRects().length ||
      !Number.isInteger(payment.index) ||
      !frame.contentWindow ||
      frame.contentWindow !== window.frames[payment.index]
    )
      fail()
    const user =
      location.pathname.match(/\/u\/(\d+)\//)?.[1] ||
      new URLSearchParams(location.search).get('authuser') ||
      '0'
    if (payment.user !== user || !Number.isFinite(payment.paid) || payment.paid < 0 || payment.paid >= 1e9)
      fail()
    return payment.paid
  }
  // Accept only dates explicitly attached to one class of credit.
  // Subscription dates, invoices and individual credit details are unrelated.
  function expiry(labels) {
    try {
      const value = field(labels, document, true)
      if (!/^20[0-9]{2}-[0-9]{2}-[0-9]{2}$/.test(value)) return
      if (new Date(value + 'T00:00:00Z').toISOString().slice(0, 10) === value) return value
    } catch {
      /* Ambiguity leaves the amount usable. */
    }
  }
  function geminiFields() {
    if (!payment)
      return {
        account: field(['Billing account ID', 'Billing account', '结算账号 ID', '结算账号']),
        paid: money(field(['Prepay balance', '预付余额', '预付费余额']), 'USD').amount,
        grant: money(field(['Eligible GCP credits', '可用 GCP 赠金']), 'USD').amount,
      }
    // AI Studio shows a display name in the selector, the billing ID in a
    // copy button and the credit amount before its label.
    const ids = markers(['ID:']).filter((n) => n.parentElement.closest('button,[role="button"]'))
    if (ids.length !== 1) fail()
    if (ids[0].length > 64) fail()
    const account = clean(ids[0].nodeValue).replace(/^ID: */i, '') || neighbor(ids[0])
    const credits = select(
      './/text()[contains(translate(.,"ABCDEFGHIJKLMNOPQRSTUVWXYZ","abcdefghijklmnopqrstuvwxyz"),"eligible gcp credits") or contains(.,"可用 GCP 赠金")]',
      document,
    ).filter((n) => n.parentElement.closest('button,[role="button"]'))
    if (credits.length !== 1 || credits[0].length > 128) fail()
    const grant = clean(credits[0].nodeValue).match(/^(.+?) (?:eligible GCP credits|可用 GCP 赠金)$/i)
    if (!grant) fail()
    return { account, paid: widgetBalance(), grant: money(grant[1], 'USD').amount }
  }
  try {
    if (page === 'prepay') return readPrepay()
    if (page === 'gemini') {
      const accounts = [
        ...document.querySelectorAll(
          '[aria-label^="Google Account" i],[aria-label^="Google 帐号"],[aria-label^="Google 账号"]',
        ),
      ].filter(visible)
      if (accounts.length !== 1) return null
      const label = clean(accounts[0].getAttribute('aria-label'))
      const address = /^Google (?:Account|帐号|账号): *(?:[^@()]*\()?([^\s()]+@[^\s()]+)\)?$/i.exec(label)
      if (!address) return null
      const email = mail(address[1])
      const { account, paid, grant } = geminiFields()
      if (!/^[A-F0-9]{6}-[A-F0-9]{6}-[A-F0-9]{6}$/i.test(account)) return null
      const key = await ownerKey('gemini', account.toUpperCase())
      const balance = { currency: 'USD', paid, grant }
      const paidUntil = expiry([
        'Prepay expiration date',
        'Prepay expiry date',
        '预付余额到期日',
        '预付费余额到期日',
      ])
      const grantUntil = expiry(['GCP credit expiration date', 'GCP credits expiry date', 'GCP 赠金到期日'])
      if (paid > 0 && paidUntil) balance.paidUntil = paidUntil
      if (grant > 0 && grantUntil) balance.grantUntil = grantUntil
      return correctPage() ? { email, ownerKey: key, balances: [balance] } : null
    }
    if (page === 'bigmodelProfile') {
      const contact = field(['联系邮箱'])
      const identity = /^未设置(?: *绑定邮箱)?$/.test(contact) ? { unbound: true } : { email: mail(contact) }
      const id = field(['用户账号 ID', '用户账号ID', '用户 ID', '用户ID', '账号 ID', '账号ID'])
      if (!/^\d{5,32}$/.test(id) || /^1[3-9]\d{9}$/.test(id)) return null
      const key = await ownerKey('bigmodel', id)
      return correctPage() ? { ...identity, ownerKey: key } : null
    }
    if (page === 'bigmodel') {
      const cny = (label) => money(field([label]), 'CNY').amount
      const total = cny('当前余额'),
        paid = cny('现金余额'),
        grant = cny('赠金余额'),
        frozen = cny('冻结金额')
      if (!(total || paid || grant || frozen)) return null
      return { balances: [{ currency: 'CNY', total, paid, grant, frozen }] }
    }
    if (page === 'deepseekProfile') {
      const dialogs = [...document.querySelectorAll('[role="dialog"]')].filter(visible)
      if (dialogs.length !== 1) return null
      const dialog = dialogs[0]
      if (
        !markers(['账号管理', '账户管理'], dialog).some((node) =>
          /^(?:账号|账户)管理$/.test(clean(node.nodeValue)),
        )
      )
        return null
      // The account dialog renders the masked email as an unlabeled leaf.
      const addresses = select('.//div[not(*)]/text()[contains(.,"@") and contains(.,"*")]', dialog)
      if (addresses.length !== 1 || addresses[0].length > 254) return null
      const email = mail(clean(addresses[0].nodeValue), true)
      const name = field(['用户名'], dialog, true)
      if (!name) return { email }
      if (!/^[\p{L}\p{N}_.-]{2,64}$/u.test(name) || /^\d+$/.test(name)) return null
      const key = await ownerKey('deepseek', name)
      return correctPage() ? { email, ownerKey: key } : null
    }
    const paid = new Map()
    for (const entry of deepseekEntries()) {
      const parsed = money(entry)
      if (paid.has(parsed.currency)) return null
      paid.set(parsed.currency, parsed.amount)
    }
    return { balances: [...paid].map(([currency, amount]) => ({ currency, paid: amount })) }
  } catch {
    return null
  }
}
