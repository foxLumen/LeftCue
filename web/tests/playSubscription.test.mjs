import test from 'node:test'
import assert from 'node:assert/strict'
import {
  parseChatGPTSubscription,
  parseGrokSubscription,
  parsePlaySubscription,
} from '../src/playSubscription.ts'

const product = 'Google One\nGoogle AI Ultra (20 TB)'
const card = (value) => `Active\n${product}\nNext payment: ${value}`
const auto = { tier: 'ultra', renewal: 'auto', date: '2031-06-16' }

test('a single active Play card keeps just the verified tier, renewal and calendar date', () => {
  for (const value of [
    'Jun 16, 2031',
    'on 16 June 2031',
    'US$12.34 on Jun 16, 2031',
    '€12,34 on 16 Jun 2031',
    '$1,234.56/month on June 16, 2031',
    'USD 12.34 on Jun. 16, 2031',
    '2031-06-16',
    '2031/6/16',
    '2031.06.16',
    '06/16/2031',
    '16/06/2031',
  ]) {
    assert.deepEqual(parsePlaySubscription(card(value), 'ultra'), auto)
  }
  assert.deepEqual(
    parsePlaySubscription(
      'Google One / Google AI Ultra (20 TB) Active\r\nNext payment date:\nJun 16, 2031\nManage',
      'Ultra',
    ),
    auto,
  )
  assert.deepEqual(parsePlaySubscription('Google AI Pro (2 TB)\nactive\nNext payment: Feb 29, 2032', 'pro'), {
    tier: 'pro',
    renewal: 'auto',
    date: '2032-02-29',
  })
  assert.deepEqual(
    parsePlaySubscription('Google One\nGoogle AI Plus (200 GB) Active Next payment: Sept. 9, 2031', 'plus'),
    { tier: 'plus', renewal: 'auto', date: '2031-09-09' },
  )
})

test('localized active cards tolerate card layout, full-width punctuation and optional price', () => {
  for (const text of [
    '有效\nGoogle One\nGoogle AI Ultra（20\u00a0TB）\n下次付款：2031 年 6 月 16 日\n管理订阅',
    'Google AI Ultra 生效中 下次付款日期：2031年6月16日',
    'Google AI Ultra 有效 下次扣款：￥99.00，2031年6月16日',
    'Google AI Ultra 有效 下一次付費：2031年6月16日，US$12.34',
  ])
    assert.deepEqual(parsePlaySubscription(text, 'ultra'), auto)
})

test('an explicit expiry is required for non-renewing cards', () => {
  for (const status of [
    'Canceled\nExpires on Jun 16, 2031',
    'Cancelled\nEnds: 16 Jun 2031',
    'Expires Jun 16, 2031',
    '已取消订阅\n到期日期：2031年6月16日',
    '已取消 将于 2031年6月16日 到期',
    '有效期至 2031-06-16',
  ])
    assert.deepEqual(parsePlaySubscription(`${product}\n${status}`, 'ultra'), { ...auto, renewal: 'end' })
  for (const status of [
    'Canceled',
    'Canceled Jun 16, 2031',
    '已取消 2031-06-16',
    '将于2031年6月16日续费',
    'Ends',
  ]) {
    assert.equal(parsePlaySubscription(`${product}\n${status}`, 'ultra'), null)
  }
})

test('tier, active status and the specific subscription must all be explicit', () => {
  for (const tier of ['', 'free', 'pro', 'plus', 'unknown']) {
    assert.equal(parsePlaySubscription(card('Jun 16, 2031'), tier), null)
  }
  for (const head of [
    '',
    'Active',
    'Google One Active',
    'Google One (20 TB) Active',
    'Google Pro Active',
    'Google AI Ultra',
    'Google AI Ultra Inactive',
    'Google AI Ultra 已取消',
    'Google AI Ultra Canceled',
    'Google AI Ultra Free trial Active',
    'Google AI Ultra Active Canceled',
    'Google AI Ultra Active Google AI Pro',
    'YouTube Premium Active',
    'Google AI Ultra Active Google One Google One',
  ])
    assert.equal(parsePlaySubscription(`${head}\nNext payment: Jun 16, 2031`, 'ultra'), null)
})

test('impossible, incomplete, ambiguous or multiple calendar dates never pass', () => {
  for (const value of [
    '',
    'Feb 29, 2031',
    'Jun 31, 2031',
    'Jun 0, 2031',
    '2031年13月16日',
    '2031-00-16',
    '2031-06/16',
    '2031/06/16 09:00',
    '6/7/2031',
    'Jun 16',
    'Jun 16, 31',
    '2031',
    'tomorrow',
    'Jun 16, 2031 Jun 17, 2031',
    '2031-06-16 on Jun 17, 2031',
    'Jun 16, 2031\nEnds Jun 17, 2031',
    '2031年6月16日，2031年6月16日',
    'Jun 16, 2031\nNext payment: Jun 16, 2031',
  ])
    assert.equal(parsePlaySubscription(card(value), 'ultra'), null)
})

test('reject multi-subscription copies, extra personal fields, promotions and oversized pastes', () => {
  const one = card('Jun 16, 2031')
  for (const text of [
    `${one}\n${one}`,
    `${one}\nGoogle AI Plus\nActive`,
    `YouTube Premium\n${one}`,
    `Switch to\n${one}`,
    `${one} Save 20%`,
    card('Try free today on Jun 16, 2031'),
    `示例优惠\n${one}`,
    `example@example.invalid\n${one}`,
    `${one}\nexample@example.invalid`,
    ' '.repeat(1024) + one,
    '',
    '\n\t ',
    null,
    undefined,
  ])
    assert.equal(parsePlaySubscription(text, 'ultra'), null)
})

const chat = 'ChatGPT Pro 100\nYour plan auto-renews on Feb 2, 2031'

test('ChatGPT Pro 100 matches the signed-in CLI tier while preserving its exact spelling', () => {
  for (const tier of ['prolite', 'pro', 'ProLite', 'PRO']) {
    assert.deepEqual(parseChatGPTSubscription(chat, tier), { tier, renewal: 'auto', date: '2031-02-02' })
  }
  for (const tier of ['go', 'plus', 'team', 'pro 100', 'business', '', 'ultra']) {
    assert.equal(parseChatGPTSubscription(chat, tier), null)
  }
  assert.equal(parseChatGPTSubscription(chat.replace('Pro 100', 'Pro'), 'prolite'), null)
  assert.equal(parseChatGPTSubscription(chat.replace('Pro 100', 'Pro 200'), 'prolite'), null)
})

test('ChatGPT accepts explicit auto-renewal and end dates in English and Chinese', () => {
  for (const [plan, line, renewal] of [
    ['Plus', 'Your plan auto-renews on Feb 2, 2031.', 'auto'],
    ['Plus', 'Your subscription automatically renews on 2 February 2031', 'auto'],
    ['Go', 'Your plan ends on Feb 2, 2031', 'end'],
    ['Pro', 'Your subscription expires on 2031-02-02', 'end'],
    ['Plus', '你的套餐将于 2031 年 2 月 2 日自动续费。', 'auto'],
    ['Go', '您的计划将于2031年2月2日自动续订', 'auto'],
    ['Plus', '下次自动续费日期：2031年2月2日', 'auto'],
    ['Pro', '您的订阅将于 2031年2月2日 到期', 'end'],
    ['Plus', '您的方案將於 2031年2月2日 結束', 'end'],
  ]) {
    const tier = plan.toLowerCase()
    assert.deepEqual(parseChatGPTSubscription(`ChatGPT ${plan}\n${line}`, tier), {
      tier,
      renewal,
      date: '2031-02-02',
    })
  }
})

test('ChatGPT rejects invoices, historical dates, unknown products, competing plans and unrelated accounts', () => {
  for (const text of [
    'ChatGPT Plus Your plan auto-renews on Feb 2, 2031',
    'ChatGPT Pro 100 Your plan auto-renews on',
    'ChatGPT Pro 100 Your plan auto-renews on Feb 29, 2031',
    'ChatGPT Pro 100 Your plan expired on Feb 2, 2031',
    'ChatGPT Pro 100 Last invoice on Feb 2, 2031',
    'ChatGPT Pro 100 Payment history: Feb 2, 2031',
    'ChatGPT Pro 100 订阅已于2031年2月2日到期',
    'ChatGPT Pro 100 Your plan does not auto-renew on Feb 2, 2031',
    'ChatGPT Pro 100 你的套餐将于2031年2月2日取消自动续费',
    'ChatGPT Pro 100 Your plan renews on Feb 2, 2031',
    'ChatGPT Pro 100 Next payment: Feb 2, 2031',
    'Your plan auto-renews on Feb 2, 2031',
    `Invoice\n${chat}`,
    `${chat}\nYour plan ends on Feb 2, 2031`,
    `${chat}\n${chat}`,
    `${chat}\nChatGPT Plus`,
    `example@example.invalid\n${chat}`,
    card('Feb 2, 2031'),
    '',
    ' '.repeat(1024) + chat,
  ])
    assert.equal(parseChatGPTSubscription(text, 'prolite'), null)
})

const grok = 'Current plan\nPremium\nRenews Oct 25, 2031'

test('Grok requires the current Premium plan and retains the verified tier spelling', () => {
  for (const tier of ['premium', 'Premium', 'PREMIUM']) {
    for (const text of [
      grok,
      'Current plan Premium Renews Oct 25, 2031',
      'Current plan:\r\nPREMIUM\nRenews on\n25 October 2031',
      '当前套餐 Premium 下次续费日期：2031年10月25日',
      '当前计划：Premium\n续订于 2031-10-25',
      '当前方案 Premium 将于 2031 年 10 月 25 日自动续费',
      '目前方案 Premium 下次續訂日期：2031年10月25日',
    ])
      assert.deepEqual(parseGrokSubscription(text, tier), { tier, renewal: 'auto', date: '2031-10-25' })
  }
  for (const tier of ['', 'unknown', 'free', 'plus', 'pro', 'premium+', 'supergrok', null]) {
    assert.equal(parseGrokSubscription(grok, tier), null)
  }
})

test('Grok accepts a complete end date only in the context of a cancellation or a named plan', () => {
  for (const text of [
    'Current plan Premium Canceled\nEnds Oct 25, 2031',
    'Current plan Premium Cancelled, subscription expires on Oct 25, 2031',
    'Current plan Premium Plan ends on 2031-10-25',
    'Current plan Premium Your plan expires Oct 25, 2031',
    '当前套餐 Premium 已取消订阅\n将于 2031 年 10 月 25 日到期',
    '当前套餐 Premium 套餐结束日期：2031年10月25日',
  ])
    assert.deepEqual(parseGrokSubscription(text, 'premium'), {
      tier: 'premium',
      renewal: 'end',
      date: '2031-10-25',
    })
})

test('Grok ignores payment cards, past bills, limits, cross-account text, unsupported tiers and mixed cards', () => {
  for (const text of [
    'Premium Renews Oct 25, 2031',
    'Current plan Renews Oct 25, 2031',
    'Current plan Free Renews Oct 25, 2031',
    'Current plan Premium+ Renews Oct 25, 2031',
    'Current plan Premium Canceled',
    'Current plan Premium Canceled Renews Oct 25, 2031',
    'Current plan Premium Canceled Expires 10/31',
    'Current plan Premium Plan expires 10/2031',
    'Current plan Premium Expires Oct 25, 2031',
    'Current plan Premium Credit card expires Oct 25, 2031',
    'Current plan Premium Canceled Payment method Expires Oct 25, 2031',
    'Current plan Premium Renews',
    'Current plan Premium Renews Feb 29, 2031',
    'Current plan Premium Renewed on Oct 25, 2031',
    'Current plan Premium Invoice Oct 25, 2031',
    'Current plan Premium Weekly limit resets Oct 25, 2031',
    '当前套餐 Premium 额度重置时间：2031年10月25日',
    '当前套餐 Premium 已取消 将于2031年10月25日自动续费',
    `${grok}\nPayment method Expires 12/32`,
    `Billing history\n${grok}`,
    `${grok}\nPlan ends Oct 25, 2031`,
    `${grok}\n${grok}`,
    `Upgrade to\n${grok}`,
    `${grok}\nexample@example.invalid`,
    chat,
    card('Oct 25, 2031'),
    ' '.repeat(1024) + grok,
    '',
  ])
    assert.equal(parseGrokSubscription(text, 'premium'), null)
})
