<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { billingPages, parseBalances, walletOrigin, type Wallet, type Balance } from './apiBalance'
import { subscriptionDays } from './model'
import BalanceSummary from './BalanceSummary.vue'

const props = defineProps<{
  provider: string
  existing?: Wallet
  alias: string
  email: string
  originalEmail?: string
  now: number
}>()
const service =
  props.provider === 'Gemini'
    ? ({
        source: 'gemini',
        name: 'Google AI Studio',
        example: 'Credit balance\n$12.00\nPrepay\n$3.50 eligible GCP credits',
        note: '只填当前结算账号的预付余额和可用 GCP 赠金。多个项目共用一个结算账号时只录一次。',
      } as const)
    : props.provider === 'DeepSeek'
      ? ({
          source: 'deepseek',
          name: 'DeepSeek',
          example: '充值余额\n$0.00 USD + ¥12.00 CNY',
          note: '请注明币种。赠送账单只用于核对有效期，已过期的面额不计入剩余赠金。',
        } as const)
      : ({
          source: 'bigmodel',
          name: '智谱',
          example: '当前余额 12.50 元\n现金余额 12.00 元\n赠金余额 0.50 元\n冻结金额 0.00 元',
          note: '等余额加载完成。赠金有效期只按货币赠金说明填写，资源包和会员期限不适用。',
        } as const)

const existing = props.existing
const noContact = ref(existing?.emailState === 'unbound')
const input = ref('')
const owner = ref(existing?.owner || '')
const projects = ref(existing?.projects?.join('、') || '')
const confirmed = ref(false)
const zero = ref(false)
const remove = ref(false)
const raw = computed(() => input.value.trim())
const parsed = computed(() => (raw.value ? parseBalances(service.source, raw.value) : null))
const balances = ref<Balance[]>([])
watch(
  raw,
  () => {
    const value = parsed.value
    balances.value = (value ?? (raw.value ? [] : existing?.balances) ?? []).map((b) => ({ ...b }))
    confirmed.value = false
    zero.value = false
  },
  { immediate: true },
)
watch(
  () => [props.email, owner.value.trim() || props.alias, projects.value],
  () => {
    confirmed.value = false
    zero.value = false
  },
)
const allZero = computed(
  () =>
    service.source === 'bigmodel' &&
    !!parsed.value &&
    balances.value.every((b) => [b.total, b.paid, b.grant, b.frozen].every((n) => n == null || n === 0)),
)
const allowedDate = (date: string | undefined) => !date || (subscriptionDays(date, props.now) ?? -1) >= 0
const listedProjects = computed(() =>
  Array.from(
    new Set(
      projects.value
        .split(/[、,，\n]/)
        .map((p) => p.trim())
        .filter(Boolean),
    ),
  ),
)
const snapshot = computed<Wallet>(() => ({
  source: service.source,
  browserKey: existing?.browserKey,
  emailState: noContact.value ? 'unbound' : undefined,
  ...walletOrigin(existing, !!raw.value, balances.value),
  owner: owner.value.trim() || props.alias.trim() || props.provider + ' API',
  at: parsed.value ? props.now : existing?.at || props.now,
  balances: balances.value.map((b) => ({
    ...b,
    grantUntil: b.grantUntil || undefined,
    paidUntil: b.paidUntil || undefined,
  })),
  ...(service.source === 'gemini' && listedProjects.value.length ? { projects: listedProjects.value } : {}),
  ...((parsed.value ? allZero.value && zero.value : existing?.confirmedZero) ? { confirmedZero: true } : {}),
}))
const invalid = computed(() => !!raw.value && !parsed.value)
function read(): Wallet | string | undefined {
  if (remove.value) return undefined
  if (!raw.value && !existing) return undefined
  if (invalid.value) return '请只粘贴本账号的当前余额摘要。'
  if (
    existing &&
    props.originalEmail &&
    props.email.trim().toLowerCase() !== props.originalEmail.trim().toLowerCase()
  )
    return '邮箱已变化，请先清除旧余额，再核对新账号。'
  if (raw.value && !confirmed.value) return '请核对登录账号和余额预览。'
  if (allZero.value && !zero.value) return '请等待页面加载完成，再确认余额确实全为零。'
  for (const b of balances.value) {
    const saved = existing?.balances.find((old) => old.currency === b.currency)
    for (const key of ['grantUntil', 'paidUntil'] as const) {
      if (!allowedDate(b[key]) && (raw.value || b[key] !== saved?.[key]))
        return '已过期的批次不能作为当前余额导入。'
    }
  }
  return snapshot.value
}
defineExpose({ read })
</script>
<template>
  <details class="wallet-editor">
    <summary>{{ existing ? '更新或清除余额' : '从账单导入余额' }}</summary>
    <div class="body">
      <template v-if="!remove">
        <div>
          <a :href="billingPages[service.source]" target="_blank" rel="noreferrer noopener"
            >打开 {{ service.name }} 账单 ↗</a
          >
          <a
            v-if="service.source === 'deepseek'"
            href="https://platform.deepseek.com/transactions"
            target="_blank"
            rel="noreferrer noopener"
            >查看赠送账单 ↗</a
          >
        </div>
        <p>{{ service.note }}</p>
        <label v-if="service.source === 'bigmodel' && !existing" class="agree">
          <input type="checkbox" v-model="noContact" />官网联系邮箱未设置
        </label>
        <label v-if="!existing"
          >结算账号简称
          <input v-model="owner" maxlength="64" :placeholder="alias || provider + ' API'" />
        </label>
        <label v-if="service.source === 'gemini'"
          >关联项目（顿号分隔）
          <input v-model="projects" placeholder="可选，只填项目简称" maxlength="1024" />
        </label>
        <label
          >{{ existing ? '更新余额摘要（留空保留原值）' : '当前余额摘要' }}
          <textarea
            rows="4"
            v-model="input"
            maxlength="2048"
            :placeholder="service.example"
            spellcheck="false"
            autocomplete="off"
          ></textarea>
        </label>
        <p>可直接粘贴官网的余额摘要。请勿输入密钥、账号编号或完整账单。仅保存核对后的金额和日期。</p>
        <p v-if="invalid" class="problem" role="alert">无法识别，请按示例核对币种、项目及金额。</p>
        <template v-if="balances.length && !invalid">
          <BalanceSummary :wallet="snapshot" :spent="null" :now="now" currency="USD" />
          <div class="dates" v-for="b in balances" :key="b.currency">
            <label v-if="service.source === 'gemini' && b.paid != null"
              >预付余额有效期
              <input type="date" v-model="b.paidUntil" />
            </label>
            <label v-if="b.grant != null"
              >{{ b.currency }} 赠金有效期
              <input type="date" v-model="b.grantUntil" />
            </label>
          </div>
          <label v-if="raw" class="agree"
            ><input type="checkbox" v-model="confirmed" /> 已核对平台登录账号、结算账号及金额</label
          >
          <label v-if="allZero" class="agree"
            ><input type="checkbox" v-model="zero" /> 已加载完成，所有金额确实为零</label
          >
        </template>
        <button type="button" v-if="existing" class="clear" @click="remove = true">清除导入余额</button>
      </template>
      <template v-else>
        <p>保存后清除本机的导入余额，原手填金额仍保留。</p>
        <button type="button" @click="remove = false">撤销清除</button>
      </template>
    </div>
  </details>
</template>
<style scoped>
.wallet-editor {
  margin-top: 14px;
  padding-top: 10px;
  border-top: 1px solid var(--line);
  font-size: 12px;
}
summary,
a,
button {
  color: var(--brand);
  cursor: pointer;
}
summary {
  font-weight: 600;
}
a + a {
  margin-left: 14px;
}
.body {
  display: grid;
  gap: 9px;
  margin-top: 10px;
}
.body p {
  line-height: 1.55;
  color: var(--sub);
  margin: 0;
}
.body label {
  display: grid;
  gap: 4px;
  min-width: 0;
  color: var(--sub);
}
input,
textarea {
  min-width: 0;
  box-sizing: border-box;
  width: 100%;
  border: 1px solid var(--line);
  border-radius: 7px;
  padding: 8px;
  background: var(--paper);
  color: var(--text);
  font: inherit;
  line-height: 1.5;
}
textarea {
  resize: vertical;
}
.dates {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(145px, 1fr));
  gap: 8px;
}
.dates:empty {
  display: none;
}
.body .agree {
  display: flex;
  align-items: center;
  gap: 6px;
}
.agree input {
  width: auto;
  accent-color: var(--brand);
}
.body .problem,
.body .clear {
  color: var(--warn);
}
.body button {
  justify-self: start;
}
</style>
