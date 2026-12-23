<script setup lang="ts">
import { computed } from 'vue'
import ExpiryLine from './ExpiryLine.vue'
import type { Wallet } from './apiBalance'
import { expiryWarning, subscriptionDays } from './model'

const props = defineProps<{ wallet: Wallet; now: number; spent: number | null; currency: string }>()

const fields = {
  deepseek: [
    ['total', '当前余额'],
    ['paid', '充值余额'],
    ['grant', '赠金余额'],
  ],
  bigmodel: [
    ['total', '当前余额'],
    ['available', '可用余额'],
    ['paid', '现金余额'],
    ['grant', '赠金余额'],
    ['frozen', '冻结金额'],
    ['rechargeTotal', '累计充值'],
    ['giftTotal', '累计赠送'],
    ['spendTotal', '累计消费'],
  ],
  gemini: [
    ['paid', '预付余额'],
    ['grant', '可用 GCP 赠金'],
  ],
} as const

function money(value: number, currency: string) {
  return new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency,
    maximumFractionDigits: 6,
  }).format(value)
}

function expiry(date?: string) {
  if (!date) return
  const left = subscriptionDays(date, props.now)
  if (left == null) return
  return {
    date,
    left,
    label: left < 0 ? '已过期' : left === 0 ? '今天' : '剩余 ' + left + ' 天',
  }
}

const rows = computed(() => {
  const { source, balances, confirmedZero } = props.wallet
  const visible = fields[source].filter(([key]) => {
    if (source === 'bigmodel') {
      if (key === 'available' || key === 'rechargeTotal' || key === 'giftTotal' || key === 'spendTotal')
        return balances.some((b) => b[key] != null)
      if (props.wallet.direct && (key === 'paid' || key === 'grant')) return false
    }
    return source !== 'deepseek' || key !== 'total' || balances.some((b) => b.total != null)
  })
  return visible.map(([key, label]) => {
    const cells = balances.map((b) => {
      const amount = b[key]
      const noGrants = source === 'deepseek' && key === 'grant' && amount == null && b.noGrants
      const detail =
        source === 'gemini' &&
        key === 'grant' &&
        amount != null &&
        b.detailGrant != null &&
        b.detailGrant !== amount
          ? money(b.detailGrant, b.currency)
          : undefined
      const showValidity = key === 'grant' || (source === 'gemini' && key === 'paid')
      return {
        currency: b.currency,
        value: amount != null ? money(amount, b.currency) : undefined,
        noGrants,
        confirmed: key === 'total' && amount === 0 && confirmedZero,
        until: expiry(key === 'paid' ? b.paidUntil : key === 'grant' && !noGrants ? b.grantUntil : undefined),
        showValidity: showValidity && amount != null && amount > 0,
        detail,
      }
    })
    const validity = cells.filter((cell) => cell.until || cell.showValidity)
    return { key, label, cells, validity, noGrants: cells.every((c) => c.noGrants) }
  })
})
const headline = computed(() => {
  const { source } = props.wallet
  if (source === 'gemini') return
  const main =
    rows.value.find((r) => r.key === 'available') ??
    rows.value.find((r) => r.key === 'total') ??
    rows.value.find((r) => r.key === 'paid')
  if (!main?.cells.some((cell) => cell.value)) return
  const label = source === 'deepseek' && main.key === 'total' ? '可用余额' : main.label
  return { ...main, label }
})
const detailRows = computed(() =>
  rows.value.filter((row) => row.key !== headline.value?.key || row.validity.length > 0),
)
</script>

<template>
  <div class="wallet">
    <div v-if="headline" class="headline">
      <span>{{ headline.label }}</span>
      <div class="totals">
        <span v-for="cell of headline.cells" :key="cell.currency">
          <small v-if="cell.confirmed">已确认</small>
          <strong>{{ cell.value ?? '未提供' }}</strong>
          <small v-if="headline.cells.length > 1">{{ cell.currency }}</small>
        </span>
      </div>
    </div>
    <component :is="headline ? 'details' : 'div'" v-if="wallet.balances.length">
      <summary v-if="headline">余额明细</summary>
      <table aria-label="API 余额明细">
        <thead v-if="wallet.balances.length > 1">
          <tr>
            <th scope="col">币种</th>
            <th v-for="b in wallet.balances" :key="b.currency" scope="col">{{ b.currency }}</th>
          </tr>
        </thead>
        <tbody v-for="row in detailRows" :key="row.key">
          <tr>
            <th scope="row">{{ row.label }}</th>
            <td v-if="row.noGrants" :colspan="row.cells.length">无有效赠金</td>
            <template v-else>
              <td v-for="cell in row.cells" :key="cell.currency">
                <template v-if="cell.value">
                  <small v-if="cell.confirmed">已确认</small>
                  <strong class="acc-amount" :class="{ expired: cell.until && cell.until.left < 0 }">{{
                    cell.value
                  }}</strong>
                </template>
                <template v-else>{{ cell.noGrants ? '无有效赠金' : '未提供' }}</template>
                <span v-if="cell.detail" class="difference warning">赠金明细为 {{ cell.detail }}</span>
              </td>
            </template>
          </tr>
          <tr v-for="cell in row.validity" :key="cell.currency">
            <td :colspan="row.cells.length + 1" class="validity">
              <ExpiryLine
                :now="now"
                :date="cell.until?.date"
                :soon="cell.until && expiryWarning(cell.until.left)"
                :remaining="cell.until?.label || '有效期'"
              >
                <template #prefix>{{ row.cells.length > 1 ? cell.currency + ' · ' : '' }}</template>
                <template #missing>—</template>
                到期
              </ExpiryLine>
            </td>
          </tr>
        </tbody>
      </table>

      <div v-if="spent != null" class="acc-line spent">
        <span>本月已用</span><b>{{ money(spent, currency) }}</b>
      </div>
    </component>
    <span v-else>余额未提供</span>
    <div v-if="wallet.projects?.length" class="projects">关联 {{ wallet.projects.length }} 个项目</div>
  </div>
</template>

<style scoped>
.headline,
.totals {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 6px 12px;
  flex-wrap: wrap;
}
.headline {
  padding: 6px 0;
}
.totals {
  justify-content: flex-end;
  margin-left: auto;
}
.totals strong {
  font-size: 18px;
  color: var(--text);
  overflow-wrap: anywhere;
  line-height: 1.4;
}
.totals small {
  margin: 0 0 0 4px;
}
summary {
  cursor: pointer;
  color: var(--brand);
  padding: 4px 0;
}

.wallet {
  border-top: 1px solid var(--line);
  margin-top: 12px;
  padding: 8px 0 10px;
  font-size: 12px;
  color: var(--sub);
  font-variant-numeric: tabular-nums;
}
table {
  border-collapse: collapse;
  width: 100%;
  text-align: right;
  table-layout: fixed;
}
th,
td {
  padding: 4px 0 4px 6px;
  vertical-align: baseline;
  overflow-wrap: anywhere;
}
th {
  font-weight: 400;
}
th:first-child {
  text-align: left;
  width: 7em;
  padding-left: 0;
}
thead,
.projects,
.difference {
  font-size: 11.5px;
}
:is(#leftcue, body) .wallet strong.expired {
  color: var(--sub);
  text-decoration: line-through;
}
small {
  margin-right: 6px;
  font-size: 11.5px;
}
.validity {
  padding: 0 0 5px;
}
.warning {
  color: var(--warn);
}
.difference {
  display: block;
}
.projects {
  margin-top: 4px;
}
.spent {
  border-top: 1px solid var(--line);
  margin-top: 5px;
  padding-top: 8px;
}
</style>
