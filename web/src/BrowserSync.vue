<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, dateTime, type AccountView } from './model'
import { siteReadyAt } from './refresh'
import PrivateEmail from './PrivateEmail.vue'
import AccountConfirmation from './AccountConfirmation.vue'
import { billingPages, type Wallet } from './apiBalance'

type Attempt = {
  at: number
  state: string
  ticket?: string
  email?: string
  sharedGoogle?: boolean
  forAccount?: string
}
const props = defineProps<{
  source: string
  account?: AccountView
  reuseGoogle?: boolean
  revision: number
  browser?: {
    available: boolean
    running: boolean
    enabled: string[]
    sources: Record<string, Attempt>
    nextRefresh?: Record<string, number>
  }
  checking: boolean
  setBusy: (active: boolean) => void
  now: number
}>()
function compatible(source: string, seen?: string, saved?: string) {
  if (!seen) return source === 'bigmodel'
  if (!saved || saved.toLowerCase() === seen.toLowerCase()) return true
  const mask = /^([^*@]*)\*+([^*@]*)@([^*@]+)$/.exec(seen.toLowerCase())
  if (source !== 'deepseek' || !mask || saved.includes('*')) return false
  const [local, host] = saved.toLowerCase().split('@')
  return (
    host === mask[3] &&
    local.startsWith(mask[1]) &&
    local.endsWith(mask[2]) &&
    local.length > mask[1].length + mask[2].length
  )
}
const billingPage = computed(() =>
  props.account?.type === 'api' && Object.hasOwn(billingPages, props.source)
    ? billingPages[props.source as Wallet['source']]
    : undefined,
)
const item = computed(() => props.browser?.sources[props.source])
const connected = computed(() => !!props.browser?.enabled.includes(props.source))
const pending = computed(() => item.value?.state === 'confirm' && !!item.value.ticket)
const mayBind = computed(() => {
  const a = props.account
  return (
    pending.value &&
    a?.type === 'api' &&
    !a.wallet?.browserKey &&
    compatible(props.source, item.value?.email, a.email)
  )
})
const retryAt = computed(() => siteReadyAt(props.browser, props.source))
const leaving = ref(false)
const siteTitle = computed(
  () =>
    props.account?.brand ||
    (
      {
        play: 'Google',
        grok: 'Grok',
        chatgpt: 'ChatGPT',
        deepseek: 'DeepSeek',
        gemini: 'Gemini',
        bigmodel: '智谱',
      } as Record<string, string>
    )[props.source] ||
    '此账号',
)
watch([connected, () => item.value?.sharedGoogle, () => props.source, () => props.account?.id], () => {
  leaving.value = false
})
const verified = ref(false)
const busy = ref(false)
const error = ref('')
watch([() => item.value?.ticket, () => props.source, () => props.revision, () => props.account?.id], () => {
  verified.value = false
  error.value = ''
})
const retry = computed(() => ['paused', 'expired', 'login_timeout'].includes(item.value?.state ?? ''))
const disabled = computed(() => props.checking || busy.value || props.browser?.running)
function approveExit() {
  if (!leaving.value) return
  leaving.value = false
  void update('disconnect')
}
async function update(action: 'connect' | 'disconnect' | 'bind' | 'reuse-google') {
  if (disabled.value || document.hidden || !props.browser?.available) return
  if (action === 'connect' && props.account?.type === 'api') return
  if (action === 'bind' && (!mayBind.value || !verified.value)) return
  busy.value = true
  props.setBusy(true)
  error.value = ''
  try {
    const source = props.source
    await api(
      'browser',
      'POST',
      action === 'bind'
        ? { action, source, id: props.account?.id, ticket: item.value?.ticket }
        : action === 'reuse-google'
          ? { action, source, id: props.account?.id }
          : { action, source },
    )
  } catch {
    error.value = action === 'bind' ? '关联未完成，请核对账号。' : '操作未完成，请稍后重试。'
  } finally {
    busy.value = false
    props.setBusy(false)
  }
}
</script>
<template>
  <div class="login">
    <template v-if="pending && account">
      <template v-if="mayBind">
        <PrivateEmail v-if="item?.email" :email="item.email" />
        <span v-else>未设置联系邮箱</span>
        <label><input type="checkbox" v-model="verified" :disabled="disabled" /> 已核对结算账号</label>
        <button :disabled="disabled || !verified" @click="update('bind')">确认关联</button>
      </template>
      <span v-else>账号不匹配</span>
    </template>
    <span v-if="item?.state === 'running'">处理中…</span>
    <template v-else>
      <a
        v-if="billingPage && !pending && (!connected || retry) && !item?.sharedGoogle"
        :href="billingPage"
        target="_blank"
        rel="noopener noreferrer"
        title="用当前浏览器核对余额。打开网页不会更改卡片的更新时间"
        >打开账单</a
      >
      <button
        v-if="
          account &&
          (account.type !== 'api' || reuseGoogle) &&
          !pending &&
          (!connected || retry) &&
          (!item?.sharedGoogle || (reuseGoogle && !connected)) &&
          item?.state !== 'clear_failed'
        "
        :disabled="disabled || retryAt > now"
        :title="
          retryAt > now
            ? dateTime(retryAt) + ' 后可再试'
            : reuseGoogle
              ? '使用已连接的 Google 登录核对 AI Studio 结算账号'
              : '登录此账号的账单页面，不切换原应用账号'
        "
        @click="update(reuseGoogle ? 'reuse-google' : 'connect')"
      >
        {{ reuseGoogle ? '复用 Google 登录' : retry ? '重新登录' : source === 'grok' ? '登录 Grok' : '登录' }}
      </button>
      <button
        v-if="connected || pending || item?.state === 'clear_failed'"
        :disabled="disabled"
        :title="
          item?.sharedGoogle
            ? '仅取消 Gemini API 的关联，保留 Google 登录'
            : source === 'play' && browser?.sources.gemini?.sharedGoogle
              ? '退出 Google 并同时取消 Gemini API 关联'
              : '仅清除 LeftCue 保存的登录，不影响原应用'
        "
        @click="pending ? update('disconnect') : (leaving = true)"
      >
        {{
          item?.state === 'clear_failed'
            ? '重试退出'
            : pending
              ? '取消'
              : item?.sharedGoogle
                ? '取消关联'
                : '退出'
        }}
      </button>
    </template>
    <AccountConfirmation
      v-if="leaving"
      :title="item?.sharedGoogle ? '取消关联？' : '退出 ' + siteTitle + '？'"
      :confirm="item?.sharedGoogle ? '确认取消关联' : '确认退出'"
      :disabled="disabled"
      danger
      @cancel="leaving = false"
      @accept="approveExit"
    >
      {{
        item?.sharedGoogle
          ? '将停止 Gemini API 的同步，保留 Google 登录。'
          : source === 'play' && browser?.sources.gemini?.sharedGoogle
            ? '退出 Google 时将同时解除 Gemini API 的关联。'
            : '仅移除 LeftCue 的登录授权，不影响原应用。'
      }}上次记录会保留。
    </AccountConfirmation>
    <small v-if="item?.sharedGoogle && retry">请核对 Google 登录后重新关联。</small>
    <small v-if="error" role="alert">{{ error }}</small>
  </div>
</template>
<style scoped>
a {
  color: var(--brand);
  text-decoration: none;
}
a:hover {
  text-decoration: underline;
}

.login,
label {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
</style>
