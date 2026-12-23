import assert from 'node:assert/strict'
import test from 'node:test'
import { parseBalances } from '../src/apiBalance.ts'

test('DeepSeek keeps paid currencies separate and de-duplicates equal observations', () => {
  assert.deepEqual(
    parseBalances(
      'deepseek',
      [
        '充值余额 USD 5.67',
        '充值余额 CNY 12.34',
        'Recharge balance: US$5.6700',
        '充值余额（人民币）：￥12.34',
        '无有效赠金',
        'No valid grants',
      ].join('\r\n'),
    ),
    [
      { currency: 'CNY', paid: 12.34, noGrants: true },
      { currency: 'USD', paid: 5.67, noGrants: true },
    ],
  )
  assert.deepEqual(parseBalances('deepseek', '充值余额：12.34 元\n赠金余额：0 CNY'), [
    { currency: 'CNY', paid: 12.34, grant: 0 },
  ])
  assert.deepEqual(parseBalances('deepseek', 'Top-up balance (USD): $0.000001'), [
    { currency: 'USD', paid: 0.000001 },
  ])
})

test('BigModel keeps zero, missing, cash, grant, total and frozen amounts distinct', () => {
  assert.deepEqual(
    parseBalances('bigmodel', '当前余额 ¥12.34\n现金余额 ¥10.00\n赠金余额 ¥2.34\n冻结金额 ¥0.00'),
    [{ currency: 'CNY', total: 12.34, paid: 10, grant: 2.34, frozen: 0 }],
  )
  assert.deepEqual(parseBalances('bigmodel', '当前余额：0.00'), [{ currency: 'CNY', total: 0 }])
  assert.deepEqual(
    parseBalances('bigmodel', 'current balance: 0\ncash balance: 0\ngrant balance: 0\nfrozen amount: 0'),
    [{ currency: 'CNY', total: 0, paid: 0, grant: 0, frozen: 0 }],
  )
})

test('Gemini prepaid, eligible credits and credit details are separate observations, never summed', () => {
  assert.deepEqual(
    parseBalances('gemini', 'Prepay balance: $10.00\nEligible GCP credits: $2.50\nCredit details: $2.00'),
    [{ currency: 'USD', paid: 10, grant: 2.5, detailGrant: 2 }],
  )
  assert.deepEqual(
    parseBalances(
      'gemini',
      'Prepay: USD 1,234.56\n预付费余额：$1234.56\n可用 GCP 赠金：0 美元\n赠金明细: 0.10',
    ),
    [{ currency: 'USD', paid: 1234.56, grant: 0, detailGrant: 0.1 }],
  )
})

test('only explicit valid expiry dates for the corresponding balance are retained', () => {
  const dates = 'Prepay $100 valid until 2099-01-02\nEligible GCP credits: $5 expires on 2098-07-01'
  assert.deepEqual(parseBalances('gemini', dates), [
    { currency: 'USD', paid: 100, paidUntil: '2099-01-02', grant: 5, grantUntil: '2098-07-01' },
  ])
  assert.deepEqual(parseBalances('deepseek', '充值余额 ￥20\n赠金余额 ￥8，有效期至 2099-01-01'), [
    { currency: 'CNY', paid: 20, grant: 8, grantUntil: '2099-01-01' },
  ])
  for (const text of [
    dates + '\nPrepay $100 expires 2099-03-03',
    'Prepay $100 2099-03-01',
    'Prepay $100 expires 2099-02-29',
    'Prepay $100 expires 2001-01-01',
    'Prepay $100\nCredit details: $20 expires 2099-01-01',
  ])
    assert.equal(parseBalances('gemini', text), null)
  assert.equal(parseBalances('deepseek', '充值余额 ￥20 到期日 2099-01-01'), null)
})

test('contradictions, mixed currencies, malformed values and unsupported providers fail closed', () => {
  for (const text of [
    '充值余额 CNY 1\n充值余额 ¥2',
    '充值余额 CNY 2\n赠金余额 CNY 1\n无有效赠金',
    '无有效赠金',
    '充值余额 100',
    '充值余额 USD 4 CNY',
    '充值余额 (USD) ¥4',
    '充值余额 EUR 20',
    '充值余额 CNY 1 + USD 1',
    '充值余额：¥0.0000001',
    '充值余额 USD 1234567890',
    '充值余额 USD -1',
    '充值余额 USD +1',
    '充值余额 USD 1e6',
    '充值余额 $NaN',
    '充值余额 $1,23.45',
    '充值余额 USD 2.00 / $5',
    '充值余额 $20\n赠金余额 $1\n赠金余额 $2',
    '充值余额\n¥100',
    '',
    '  ',
    null,
    ' '.repeat(2049) + '充值余额 USD 1',
  ])
    assert.equal(parseBalances('deepseek', text), null)
  assert.equal(parseBalances('bigmodel', '当前余额 USD 0'), null)
  assert.equal(parseBalances('gemini', 'Prepay ¥10'), null)
  assert.equal(parseBalances('gemini', 'Credit details: USD 20'), null)
  assert.equal(parseBalances('gemini', 'Prepay USD 10\nCredit details: USD 0'), null)
  assert.equal(parseBalances('other', 'Prepay $10'), null)
  assert.equal(parseBalances('__proto__', 'Prepay $10'), null)
})

test('one unrecognized or sensitive line rejects the entire paste, including otherwise valid balances', () => {
  for (const extra of [
    'Payment history',
    'Invoice amount: $10',
    '账单总额：$10',
    '发票：$15',
    'Monthly spending limit: $30',
    '项目：测试',
    '每日额度上限 $20',
    '过期原额：$40',
    'Expired credits $12',
    'Original grant amount: $10',
    'Email: example@example.invalid',
    'API key: synthetic-only',
    'Bearer fake-key',
    'sk-test-only',
    'BigModel 充值余额 $100',
    'Prepay balance: $100 due next month',
  ])
    assert.equal(parseBalances('gemini', 'Prepay: $100\n' + extra), null)
})

test('editing a fallback date cannot promote manual amounts into direct snapshots', async () => {
  const { walletOrigin } = await import('../src/apiBalance.ts')
  const balances = [{ currency: 'CNY', total: 2, paid: 1, grant: 1 }]
  const direct = { source: 'deepseek', direct: true, balances }
  const dated = [{ ...balances[0], grantUntil: '2030-01-05' }]
  assert.deepEqual(walletOrigin(direct, false, dated), { direct: true })
  assert.deepEqual(walletOrigin(direct, true, balances), {})
  assert.deepEqual(walletOrigin(direct, false, [{ ...balances[0], grant: 0 }]), {})
  assert.deepEqual(walletOrigin(undefined, false, balances), {})
  const synced = { source: 'deepseek', synced: true, balances }
  assert.deepEqual(walletOrigin(synced, false, balances), { synced: true })
  assert.deepEqual(walletOrigin(synced, true, balances), {})
  assert.deepEqual(walletOrigin(synced, false, dated), {})
})

test('accept only the selected Chrome balance rows, never tier caps, warnings or usage totals', () => {
  const ds = '充值余额\n$0.00 USD + ￥12.34 CNY'
  const bm = '当前余额\n12.34 元 现金余额 12.00 元 赠金余额 0.34 元 冻结金额 0.00 元'
  const ai = '$2.15 eligible GCP credits\nCredit balance\n$8.00\nPrepay'
  assert.deepEqual(parseBalances('deepseek', ds), [
    { currency: 'CNY', paid: 12.34 },
    { currency: 'USD', paid: 0 },
  ])
  assert.deepEqual(parseBalances('bigmodel', bm), [
    { currency: 'CNY', total: 12.34, paid: 12, grant: 0.34, frozen: 0 },
  ])
  assert.deepEqual(parseBalances('gemini', ai), [{ currency: 'USD', grant: 2.15, paid: 8 }])
  assert.equal(parseBalances('gemini', ai.replace('Prepay', 'Postpay')), null)
  assert.equal(parseBalances('gemini', ai + '\nPaid 1 · $250 Billing Account Tier Cap'), null)
  assert.equal(parseBalances('gemini', ai + '\n$1.00 added on Nov 25'), null)
  assert.equal(parseBalances('bigmodel', bm + '\n充值金额 300 元'), null)
  assert.equal(parseBalances('deepseek', ds.replace('充值余额', '累计消费金额')), null)
  assert.equal(parseBalances('deepseek', ds.replace('USD', 'CNY')), null)
})
