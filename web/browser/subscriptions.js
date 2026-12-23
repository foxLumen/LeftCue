// Serialized at build time for an isolated WebKit world. Keep dependencies inside
// this function and return normalized fields only, never page fragments.
export function readSubscription(page) {
  const paths = {
    grokProfile: 'https://grok.com/dashboard/my-settings',
    grokUsage: 'https://grok.com/',
    grok: 'https://grok.com/dashboard/billing',
    chatgptProfile: 'https://chatgpt.com/settings/account',
    chatgpt: 'https://chatgpt.com/settings/billing',
    play: 'https://play.google.com/store/account/subscriptions',
  }
  if (
    typeof page !== 'string' ||
    !Object.hasOwn(paths, page) ||
    location.origin + location.pathname !== paths[page]
  )
    return null

  const single = (items) => (items.length === 1 ? items[0] : null)
  const excluded =
    'script,style,template,iframe,textarea,[contenteditable],[hidden],[inert],[aria-busy="true"],[role="menu"],[role="listbox"],[data-message-author-role],[aria-label*="invoice" i],[aria-label*="payment method" i],[aria-label*="billing history" i],[aria-label*="extra credit" i],[aria-label*="product detail" i]'
  const forbidden = excluded + ',table,[role="table"]'
  let subscriptionTable
  function visible(node, backdropButton = false) {
    if (!node?.checkVisibility) return false
    // The open Settings dialog marks the entire background aria-hidden.
    // Permit that ancestor only for the rendered account-menu control.
    if (node.closest(forbidden)) {
      if (
        !subscriptionTable ||
        node.closest('table') !== subscriptionTable ||
        node.closest(excluded) ||
        subscriptionTable.parentElement.closest(forbidden)
      )
        return false
    }
    const hidden = '[aria-hidden="true"]'
    if (backdropButton === true ? node.matches(hidden) : node.closest(hidden)) return false
    if (
      !node.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })
    )
      return false
    return Array.from(node.getClientRects()).some((r) => r.width > 0 && r.height > 0)
  }
  function local(root, node) {
    if (!visible(node)) return false
    const region = node.closest('[role="region"]')
    return root === document || !region || region === root || !root.contains(region)
  }
  const find = (root, selector) => Array.from(root.querySelectorAll(selector)).filter((n) => local(root, n))
  const one = (root, selector) => single(find(root, selector))
  const text = (node) => {
    if (!node || node.childElementCount || !visible(node)) return ''
    const value = node.innerText
    return value && value.length <= 320 ? value.trim().replace(/\s+/g, ' ') : ''
  }
  const headings = 'h1,h2,h3,h4,[role="heading"]'
  // Match only allowlisted labels inside the selected region. Do not
  // materialize the page, product details or an entire card as a string.
  function markers(root, labels) {
    const predicate = labels.map((key) => "starts-with(normalize-space(.),'" + key + "')").join(' or ')
    return matching(root, predicate)
  }
  function labelIn(root, name, selector) {
    return single(
      matching(root, "normalize-space(.)='" + name + "'").filter(
        (node) => node.matches(selector) && text(node) === name,
      ),
    )
  }
  function matching(root, predicate) {
    const hits = document.evaluate(
      './/text()[' + predicate + ']',
      root,
      null,
      XPathResult.ORDERED_NODE_SNAPSHOT_TYPE,
      null,
    )
    const nodes = []
    if (hits.snapshotLength > 24) return nodes
    for (let i = 0; i < hits.snapshotLength; i++) {
      const node = hits.snapshotItem(i).parentElement
      if (local(root, node)) nodes.push(node)
    }
    return nodes
  }

  function email(value) {
    if (!value || value.length > 254) return null
    return /^[a-z0-9_+%'-]+(?:\.[a-z0-9_+%'-]+)*@(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i.test(
      value,
    )
      ? value
      : null
  }
  function clipped(node, field) {
    for (let n = node; n && n !== field.parentElement; n = n.parentElement) {
      if (n.clientWidth && n.scrollWidth > n.clientWidth + 1) return true
    }
    return false
  }
  function calendar(value) {
    const iso = /^(20\d\d)-(\d\d)-(\d\d)$/.exec(value)
    const cn = /^(20\d\d) *年 *(\d{1,2}) *月 *(\d{1,2}) *日$/.exec(value)
    const en = /^(?:([a-z]+) (\d{1,2})|(\d{1,2}) ([a-z]+)),? (20\d\d)$/i.exec(value)
    let year, month, day
    if (iso || cn) {
      const parts = iso || cn
      year = +parts[1]
      month = +parts[2]
      day = +parts[3]
    } else if (en) {
      const months =
        'january february march april may june july august september october november december'.split(' ')
      const name = (en[1] || en[4]).toLowerCase().replace(/^sept$/, 'sep')
      year = +en[5]
      month = months.findIndex((m) => name === m || name === m.slice(0, 3)) + 1
      day = +(en[2] || en[3])
    } else return null
    if (!month || month > 12 || !day || day > new Date(Date.UTC(year, month, 0)).getUTCDate()) return null
    return [year, month, day].map((v) => String(v).padStart(2, '0')).join('-')
  }

  // Only the visible date label itself can provide a machine-readable
  // timestamp. Never look for arbitrary times elsewhere in the card.
  function labelledTime(root, node) {
    if (!node || clipped(node, node)) return null
    let line = text(node)
    let time = node.matches('time[datetime]') ? node : null
    if (!line && node.childElementCount === 1 && node.children[0].matches('time')) {
      time = node.children[0]
      if (!local(root, time) || !text(time) || clipped(time, node)) return null
      line = Array.from(node.childNodes, (n) =>
        n === time ? text(time) : n.nodeType === 3 ? n.nodeValue : '',
      )
        .join('')
        .trim()
        .replace(/\s+/g, ' ')
    } else if (
      /^(?:Renews|Resets)$|(?: on|[:：]|于)$/.test(line) &&
      node.parentElement.childElementCount === 2 &&
      node.nextElementSibling?.matches('time')
    ) {
      time = node.nextElementSibling
      if (!local(root, time) || !text(time) || clipped(time, time)) return null
      line += ' ' + text(time)
    }
    return { line, raw: time?.getAttribute('datetime') }
  }

  const pad = (n) => String(n).padStart(2, '0')
  function stamp(value, raw) {
    const label =
      /^(.+?)(?:(?:,? (?:at )?|T)(\d{1,2}):([0-5]\d)(?::([0-5]\d))?(?: (AM|PM))?)?(?: ?(UTC|GMT|Z|(?:UTC|GMT)[+-]\d{1,2}(?::[0-5]\d)?|[+-]\d{2}:[0-5]\d))?$/.exec(
        value.replace(/[（(]([^()（）]+)[）)]$/, '$1'),
      )
    if (!label) return null
    const date = calendar(label[1])
    if (!date) return null
    const [, , hour, minute, second, half, zone] = label
    if (half ? +hour < 1 || +hour > 12 : +hour > 23) return null
    const h = half ? (+hour % 12) + (half === 'PM' ? 12 : 0) : +hour
    const clock = hour && pad(h) + ':' + minute + (second ? ':' + second : '')
    const signed = zone && /([+-])(\d{1,2})(?::(\d\d))?$/.exec(zone)
    let offset
    if (zone) {
      offset = signed ? (signed[1] === '-' ? -1 : 1) * (+signed[2] * 60 + +(signed[3] || 0)) : 0
      if (Math.abs(offset) > 14 * 60 || Object.is(offset, -0)) return null
    }
    let seconds, minuteStart
    if (second && zone) seconds = Date.parse(date + 'T' + clock + 'Z') / 1000 - offset * 60
    else if (clock && zone) minuteStart = Date.parse(date + 'T' + clock + 'Z') / 1000 - offset * 60
    if (raw) {
      const iso =
        /^(20\d\d-\d\d-\d\d)(?:T((?:[01]\d|2[0-3]):[0-5]\d)(?::([0-5]\d)(?:\.\d{1,9})?)?(Z|[+-](?:(?:0\d|1[0-3]):[0-5]\d|14:00))?)?$/.exec(
          raw,
        )
      if (!iso || !calendar(iso[1]) || iso[4] === '-00:00') return null
      const instant = iso[4] && Date.parse(raw)
      if (iso[4] && !Number.isFinite(instant)) return null
      // Compare in the displayed zone, or in the time element's own zone
      // when the calendar label has no explicit offset.
      const shown = zone && instant ? new Date(instant + offset * 60000).toISOString() : raw
      if (shown.slice(0, 10) !== date || (clock && iso[2] && !shown.slice(11).startsWith(clock))) return null
      if (instant && iso[3]) seconds = Math.floor(instant / 1000)
      else if (instant && seconds == null) minuteStart = instant / 1000
    }
    return { date, utc: offset === 0, seconds, minuteStart }
  }
  function localRenewal(value) {
    if (value.seconds == null) return { date: value.date }
    const localTime = new Date(value.seconds * 1000)
    return {
      date: [localTime.getFullYear(), localTime.getMonth() + 1, localTime.getDate()].map(pad).join('-'),
      clock: [localTime.getHours(), localTime.getMinutes(), localTime.getSeconds()].map(pad).join(':'),
    }
  }

  if (page === 'grokUsage') {
    if (location.href !== 'https://grok.com/?_s=usage') return null
    // The account menu button behind the dialog carries the active login.
    // Never search the underlying conversations for an address or reset.
    const menu = single(
      Array.from(
        document.querySelectorAll('button[aria-haspopup="menu"][aria-label^="Account menu"]'),
      ).filter((n) => visible(n, true)),
    )
    const identity = /^Account menu [^@\n]{0,180},\s*([^\s,]+)$/i.exec(menu?.getAttribute('aria-label') || '')
    const owner = identity && email(identity[1])
    // Even while the meter is loading, report a changed login so that
    // WebKit can pause instead of falling back to another user's card.
    return owner ? { email: owner, ...weeklyMeter() } : null
  }

  function weeklyMeter() {
    const dialog = one(document, '[role="dialog"]')
    if (!dialog || !labelIn(dialog, 'Settings', 'h2') || !labelIn(dialog, 'Usage', 'h1')) return null
    const selected = one(dialog, 'button[aria-current="true"]')
    if (!selected || !labelIn(selected, 'Usage', 'span')) return null
    const heading = labelIn(dialog, 'Weekly Premium Limit', 'h3')
    const divider = heading?.nextElementSibling
    const box = divider?.nextElementSibling
    // The separator is a zero-size structural marker. Read only the visible meter.
    if (!divider?.matches('[role="separator"]') || !visible(box) || !box.matches('div')) return null
    const bar = one(box, '[role="progressbar"]')
    if (!bar || bar.getAttribute('aria-valuemin') !== '0' || bar.getAttribute('aria-valuemax') !== '100')
      return null
    const pct = bar.getAttribute('aria-valuenow')
    if (!/^\d{1,3}(?:\.\d+)?$/.test(pct) || +pct > 100) return null
    const reset = single(markers(box, ['Resets']))
    const label = labelIn(box, 'used', 'span')?.parentElement
    if (
      !label ||
      label.childElementCount !== 2 ||
      label.nextElementSibling !== reset ||
      text(label.children[0]) !== Math.floor(+pct) + '%' ||
      text(label.children[1]) !== 'used'
    )
      return null
    const match =
      /^Resets (Sun|Mon|Tue|Wed|Thu|Fri|Sat), (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (\d{1,2}) at (1[0-2]|[1-9]):([0-5]\d)(?::([0-5]\d))? (AM|PM)$/.exec(
        text(reset),
      )
    if (!match) return null
    const [, weekday, month, day, hour, minute, second, half] = match
    const dow = 'Sun Mon Tue Wed Thu Fri Sat'.split(' ').indexOf(weekday)
    const m = 'Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec'.split(' ').indexOf(month) + 1
    const h = (+hour % 12) + (half === 'PM' ? 12 : 0)
    return {
      used: Math.floor(+pct),
      resetLocal:
        dow + '-' + pad(m) + '-' + pad(day) + 'T' + pad(h) + ':' + minute + (second ? ':' + second : ''),
    }
  }

  if (page === 'grokProfile') {
    const heading = labelIn(document, 'Profile', headings)
    const profile = heading?.closest('section')
    if (!profile) return null
    const field = single(
      find(profile, '[role="group"][aria-labelledby]').filter((group) => {
        const label = document.getElementById(group.getAttribute('aria-labelledby'))
        return label && profile.contains(label) && text(label) === 'Email'
      }),
    )
    if (!field) return null
    const value = single(
      find(field, 'span').filter((node) => !node.childElementCount && text(node).includes('@')),
    )
    if (!value || clipped(value, field)) return null
    const address = email(text(value))
    return address ? { email: address } : null
  }

  if (page === 'grok') {
    const plan = one(document, '[role="region"][aria-label="Current plan"]')
    if (!plan || text(one(plan, 'h2')) !== 'Premium') return null

    function grokTime(node, action) {
      const field = labelledTime(plan, node)
      const label = field && /^(Renews|Resets) (?:on )?([A-Z][a-z]+ \d{1,2}, 20\d\d.*)$/.exec(field.line)
      return label && label[1] === action ? stamp(label[2], field.raw) : null
    }
    const renewal = grokTime(
      single(markers(plan, ['Renews', 'Ends', 'Expires', 'Canceled', 'Cancelled'])),
      'Renews',
    )
    if (!renewal) return null
    const result = { tier: 'premium', renewal: 'auto', ...localRenewal(renewal) }
    const meter = one(plan, '[role="meter"][aria-label="Weekly included usage"]')
    if (
      !meter ||
      meter.getAttribute('aria-valuemin') !== '0' ||
      meter.getAttribute('aria-valuemax') !== '100'
    )
      return result
    const precise = meter.getAttribute('aria-valuenow')
    const displayed = /^(\d{1,3})% used$/.exec(meter.getAttribute('aria-valuetext'))
    if (
      !/^\d{1,3}(?:\.\d+)?$/.test(precise) ||
      +precise > 100 ||
      !displayed ||
      Math.floor(+precise) !== +displayed[1]
    )
      return result
    result.used = +precise
    // An unlabelled reset cannot be attributed to the weekly allowance
    // when another meter shares the same plan region.
    const caption = single(markers(plan, ['Resets']))
    if (
      caption &&
      one(plan, '[role="meter"]') === meter &&
      !caption.closest(
        '[aria-label*="monthly" i],[aria-label*="additional usage" i],[aria-label*="extra usage" i]',
      )
    ) {
      const reset = grokTime(caption, 'Resets')
      if (reset?.seconds != null) result.resetAt = reset.seconds
      else if (reset?.minuteStart != null) {
        result.resetAt = reset.minuteStart
        result.resetPrecision = 'minute'
      } else if (reset?.utc) result.resetDayUTC = reset.date
    }
    return result
  }

  if (page === 'chatgptProfile') {
    const main = one(document, 'main')
    if (!main) return null
    // Both rows must belong to the same current-workspace summary. Only
    // inspect their values after proving the label and container structure.
    function row(name) {
      const label = labelIn(main, name, 'span')
      const item = label?.parentElement?.parentElement?.parentElement?.parentElement
      if (!item?.matches('div') || item.childElementCount !== 2 || !item.children[0].contains(label))
        return null
      const value = item.children[1]
      if (!value.matches('div') || !visible(value) || clipped(value, item)) return null
      return { block: item.parentElement, value }
    }
    const account = row('Email')
    const plan = row('Plan')
    const block = account?.block
    if (
      !block?.matches('div') ||
      !main.contains(block) ||
      block !== plan?.block ||
      block.childElementCount !== 5
    )
      return null
    const workspace =
      "contains(translate(normalize-space(.),'ABCDEFGHIJKLMNOPQRSTUVWXYZ','abcdefghijklmnopqrstuvwxyz'),'current workspace')"
    if (!matching(block, workspace).length) return null
    const rowText = (node) => text(node) || (node.childElementCount === 1 ? text(node.children[0]) : '')
    const address = email(rowText(account.value))
    const tier = rowText(plan.value).toLowerCase()
    return address && ['pro', 'plus', 'go'].includes(tier) ? { email: address, tier } : null
  }

  if (page === 'chatgpt') {
    const main = one(document, 'main')
    if (!main) return null
    const title = single(markers(main, ['ChatGPT ']).filter((n) => n.matches('div') && !n.childElementCount))
    const plan = title?.parentElement?.parentElement
    if (!plan?.matches('div') || plan.childElementCount !== 2 || !main.contains(plan)) return null
    const product = /^ChatGPT (Plus|Pro 100|Pro|Go)$/.exec(text(title))
    if (!product) return null
    const status = labelledTime(
      plan,
      single(markers(plan, ['Your plan', 'Your subscription', 'Auto-renews', 'Auto renews', '您的', '你的'])),
    )
    if (!status) return null
    const en =
      /^(?:(?:your )?(?:plan|subscription) )?(auto[- ]renews|automatically renews|ends|expires) on (.+?)[.]?$/i.exec(
        status.line,
      )
    const cn = /^[您你]的(?:套餐|计划|订阅)(?:将于|于) *(.+?) *(自动续[费订]|到期|结束)。?$/.exec(status.line)
    const renewal = en || cn ? stamp(en ? en[2] : cn[1], status.raw) : null
    if (!renewal) return null
    const tier = product[1] === 'Pro 100' ? 'prolite' : product[1].toLowerCase()
    const auto = en ? /^auto/i.test(en[1]) : cn[2].startsWith('自动')
    return { tier, renewal: auto ? 'auto' : 'end', ...localRenewal(renewal) }
  }

  const query = new URLSearchParams(location.search)
  if ([...query.keys()].some((key) => !['authuser', 'hl', 'gl'].includes(key))) return null
  const auth = query.get('authuser')
  if (query.getAll('authuser').length > 1 || (auth !== null && !/^\d{1,3}$/.test(auth) && !email(auth)))
    return null
  const avatar = one(
    document,
    '[aria-label^="Google Account"],[aria-label^="Google 账号"],[aria-label^="Google 帐号"]',
  )
  if (!avatar?.matches('a,button,[role="button"]')) return null
  const label = avatar.getAttribute('aria-label')
  const account =
    /^(?:Google Account|Google 账号|Google 帐号)[:：]\s*(?:[^@()（）]{0,96}[(（]([^()（）]+)[)）]|(\S+))$/.exec(
      label,
    )
  const address = account && email(account[1] || account[2])
  if (!address || (auth?.includes('@') && auth.toLowerCase() !== address.toLowerCase())) return null
  const regions = find(document, '[role="region"][aria-label="Active"],section[aria-label="Active"]')
  if (regions.length > 1) return null
  let active = regions[0]
  if (!active) {
    // Play's live layout pairs the Active heading with a sibling table.
    // Only this table may contribute fields, and only from the same product row.
    const heading = labelIn(document, 'Active', 'h2')
    const table = heading?.nextElementSibling
    if (
      !table?.matches('table') ||
      !heading.parentElement.matches('div') ||
      heading.parentElement.childElementCount !== 2
    )
      return null
    subscriptionTable = active = table
  }
  const product = single(markers(active, ['Google AI ']))
  const type = /^Google AI (Plus|Pro|Ultra)(?: *\(\d+ (?:GB|TB)\))?$/.exec(text(product))
  const card = subscriptionTable
    ? product?.closest('a')?.closest('tr')
    : product?.closest('li,article,[role="listitem"],[data-testid="subscription-card"]')
  if (!type || !card || !active.contains(card)) return null
  const field = labelledTime(
    card,
    single(markers(card, ['Next payment', 'Expires', 'Ends', '下次付款', '到期', 'Cancel'])),
  )
  const status =
    field && /^(Next payment(?: date)?|Expires|Ends|下次付款|到期)[:：]? *(?:on )?(.+)$/i.exec(field.line)
  if (!status) return null
  const auto = /^(next|下次)/i.test(status[1])
  const renewal = stamp(
    auto
      ? status[2].replace(
          /^(?:(?:[A-Z]{1,3} *)?\p{Sc}|[A-Z]{3}) *(?:\d{1,7}|\d{1,3}(?:,\d{3}){1,2})(?:[.,]\d{1,2})?(?: *\/ *(?:month|year))? on /u,
          '',
        )
      : status[2],
    field.raw,
  )
  if (!renewal) return null
  return {
    email: address,
    tier: type[1].toLowerCase(),
    renewal: auto ? 'auto' : 'end',
    ...localRenewal(renewal),
  }
}
