<script setup lang="ts">
import { computed, ref, shallowRef, nextTick, watch, onBeforeUnmount, useSlots, type VNodeRef } from 'vue'
import {
  accountDraft,
  api,
  blank,
  identified,
  linkChoices,
  type Account,
  cursorAuthorizationTarget,
  subscriptionTarget,
  type AccountView,
  type Preferences,
  type Quota,
} from './model'
import {
  accountRowKey,
  serviceName,
  sharedLogin,
  loadSelectedServices,
  saveSelectedServices,
  type AccountChange,
  type SettingsTarget,
} from './accountSections'
import {
  walletSetup,
  directCard,
  matchesGrant,
  walletEndpoint,
  cursorReadyAt,
  needsCursorAccess,
  type CardRefresh,
  type DirectSync,
  type ClientSource,
  type RefreshAction,
} from './refresh'
import AccountEditor from './AccountEditor.vue'
import Multi from './Multi.vue'
import StoredKeys from './StoredKeys.vue'
import { hideEmails } from './emailPrivacy'
import RefreshWarning from './RefreshWarning.vue'
import PrivateEmail from './PrivateEmail.vue'
import BrowserSync from './BrowserSync.vue'
import WalletKeys from './WalletKeys.vue'

const props = withDefaults(
  defineProps<{
    open?: boolean
    cacheOnly?: boolean
    loading?: boolean
    loadError?: string
    accounts: AccountView[]
    quotas: Quota[]
    preferences: Preferences
    sync?: DirectSync & { sources: ClientSource[]; sites?: Record<string, string>; refreshing?: string[] }
    browser?: InstanceType<typeof BrowserSync>['$props']['browser']
    target?: SettingsTarget
    limitNow?: number
    now: number
    busy: boolean
    checking: boolean
    setBusy: (value: boolean) => void
    cardRefresh: Map<string, CardRefresh>
    agyWait: number
    agyNotice: string
  }>(),
  { open: true },
)
const emit = defineEmits<{
  close: []
  retry: []
  saved: [value: Preferences, change: AccountChange]
  refresh: [action: RefreshAction]
}>()
const dialog = ref<HTMLDialogElement>()
const ready = computed(() => props.open && !props.cacheOnly && !props.loadError && !props.loading)
const selection = ref(loadSelectedServices())
const expanded = ref(new Set<string>())
const focus = ref('')
const chosen = ref('')
// A normal template ref inside v-for would be an array, unlike the toolbar editor.
let editor: InstanceType<typeof AccountEditor> | null
const setEditor: VNodeRef = (el) => {
  editor = el as typeof editor
}
type Row = (typeof rows.value)[number]
const editingRow = shallowRef<Row>()
const editing = computed(() => editingRow.value?.account)
const current = ref<Account>()
const focusTag = ref(false)
const saving = ref(false)
const error = ref('')
const choices = computed(() => linkChoices(props.preferences, props.quotas, current.value?.id ?? ''))
let revision = 0
let fromCard = false
let originalRecord: Account | undefined
let returnTo: HTMLElement | undefined
function edit(row?: Row, event?: Event, tag = false) {
  if (!ready.value || current.value || saving.value) return
  fromCard = !event
  returnTo = event?.currentTarget as HTMLElement | undefined
  hideEmails()
  error.value = ''
  focusTag.value = tag
  editingRow.value = row
  if (row) expanded.value.add(row.rowKey)
  const account = row?.account
  current.value = account
    ? accountDraft(account, crypto.randomUUID())
    : { ...blank(crypto.randomUUID()), provider: '' }
  originalRecord = account?.saved && props.preferences.accounts.find((row) => row.id === account.id)
  revision = props.preferences.revision
}
function closeEditor() {
  current.value = undefined
  editingRow.value = undefined
  error.value = ''
  void nextTick(() => {
    if (!props.open) return
    const back =
      returnTo?.getClientRects().length && !returnTo.matches(':disabled')
        ? returnTo
        : dialog.value?.querySelector<HTMLElement>('.chosen summary')
    const destination = back ?? dialog.value?.querySelector<HTMLElement>('.close')
    destination?.focus()
  })
}
function cancel() {
  if (current.value) editor?.cancel()
  else emit('close')
}
async function persist(account?: Account) {
  if (!current.value || saving.value || !ready.value) return
  const original = current.value
  const before = editing.value
  const rows = [...props.preferences.accounts]
  const index = rows.findIndex((a) => a.id === original.id)
  const after = account ? { ...account, tag: account.tag.trim() || '开发账号' } : undefined
  // Rebase a live refresh of a *different* card only.
  if (
    props.preferences.revision !== revision &&
    JSON.stringify(originalRecord) !== JSON.stringify(rows[index])
  ) {
    error.value = '此账号已更新，请取消后重新编辑。'
    return
  }
  if (after) {
    if (index < 0) rows.push(after)
    else rows[index] = after
  } else if (index >= 0) rows.splice(index, 1)
  else return
  saving.value = true
  try {
    const value = await api<Preferences>('accounts', 'PUT', {
      revision: props.preferences.revision,
      accounts: rows,
    })
    emit('saved', value, { before, after, fromCard })
    if (current.value === original) {
      if (after) {
        chosen.value = accountRowKey(after)
        focus.value = serviceName(after.linkedId && before ? before.brand : after.provider)
      }
      closeEditor()
    }
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    saving.value = false
  }
}
function changeFilter(names: string[]) {
  selection.value = names
  saveSelectedServices(names)
  focus.value = ''
  hideEmails()
}
function expand(id: string, event: Event) {
  if ((event.target as HTMLDetailsElement).open) expanded.value.add(id)
  else expanded.value.delete(id)
}
function reveal(row: Row) {
  chosen.value = row.rowKey
  expanded.value.add(row.rowKey)
  void nextTick(() =>
    dialog.value?.querySelector<HTMLElement>('.chosen')?.scrollIntoView({ block: 'nearest' }),
  )
}
const wallets = new Map<string, InstanceType<typeof WalletKeys>>()
async function manage(name: string, version: string, action: 'replace' | 'disconnect') {
  const row = rows.value.find(
    (r) => serviceName(r.profile.brand) === name && r.direct?.keySavedItem && matchesGrant(r.direct, version),
  )
  if (!ready.value || !row || row.pending) return
  reveal(row)
  await nextTick()
  const wallet = wallets.get(row.rowKey)
  if (wallet?.$props.grantVersion === version && wallet.$props.visible) wallet.manage(action)
}
function setup(target: SettingsTarget) {
  const id = 'edit' in target ? target.edit : target.id
  const row = rows.value.find((row) =>
    'edit' in target
      ? row.rowKey === id
      : row.account.type === 'api' &&
        row.account.id === id &&
        walletSetup(row.account, props.browser, props.sync)?.source === target.source,
  )
  if (id && !row) return
  if (row) {
    // Only a shortcut may extend the filter. Managing another visible key must not hide a draft.
    focus.value = serviceName(row.profile.brand)
    reveal(row)
  }
  if ('edit' in target) edit(row, undefined, target.tag)
}
watch(
  [dialog, () => props.open],
  ([el, open]) => {
    if (!el) return
    if (!open) {
      el.close()
      current.value = undefined
      editingRow.value = undefined
      focus.value = ''
      chosen.value = ''
      expanded.value.clear()
      el.querySelectorAll<HTMLDetailsElement>('.usage-option[open]').forEach((item) => (item.open = false))
      return
    }
    el.showModal()
    const scroller = el.querySelector<HTMLElement>('.settings-scroll')
    if (scroller) scroller.scrollTop = 0
  },
  { flush: 'post' },
)
onBeforeUnmount(() => dialog.value?.close())
const agy = computed(() => props.sync?.sources.find((s) => s.source === 'agy' && s.manualOnly))
const siteNames: Record<string, string> = {
  chatgpt: 'ChatGPT',
  play: 'Google',
  grok: 'Grok',
  deepseek: 'DeepSeek',
  gemini: 'Gemini',
  bigmodel: '智谱',
}
// A former billing link can be rechecked against Play even when the CLI
// quota has aged out. Keep this exception out of grouping and form prefills.
function canRestoreGemini(a: AccountView, play?: string) {
  const email = a.email?.trim().toLowerCase()
  if (
    !play ||
    a.wallet?.source !== 'gemini' ||
    !a.wallet.browserKey ||
    a.wallet.emailState ||
    !email ||
    !/^[^*@\s]+@[^*@\s]+$/.test(email)
  )
    return false
  const matches = props.quotas.filter((q) => q.source === 'agy' && q.email?.trim().toLowerCase() === email)
  const q = matches[0]
  return (
    matches.length === 1 &&
    q.id === play &&
    identified(q) &&
    q.stale &&
    !q.inactive &&
    !q.failed &&
    !q.previous?.includes('email')
  )
}
const rows = computed(() => {
  const cursor = props.sync?.sources.find((s) => s.source === 'cursor' && s.canAuthorize)
  const owners = props.sync?.sites ?? {}
  return props.accounts.map((a) => {
    const profile = sharedLogin(a, props.accounts) ?? a
    const id = a.quota?.id || a.id
    const target = subscriptionTarget(a.quota, props.quotas, props.now)
    const owned = Object.keys(owners).find((key) => owners[key] === id)
    const site =
      owned || (target && !target.blocked ? target.source : walletSetup(a, props.browser, props.sync)?.source)
    const state = site ? props.browser?.sources[site]?.state : undefined
    const managingLogin = !!state && ['running', 'confirm', 'clear_failed'].includes(state)
    // A site can have a single session. Never put its sign-out action on another account.
    const selected = site && props.browser?.sources[site]?.forAccount
    const reserved =
      (!!site && !owned && props.browser?.enabled.includes(site)) || (!!selected && selected !== id)
    const reuseGoogle =
      site === 'gemini' &&
      !owned &&
      (!state || ['skipped', 'expired', 'login_timeout', 'paused'].includes(state)) &&
      !!props.browser?.available &&
      ['ok', 'skipped'].includes(props.browser.sources.play?.state || '') &&
      ((!!profile.quota?.id && owners.play === profile.quota.id) || canRestoreGemini(a, owners.play))
    const grant = directCard(a, props.sync)
    const direct = grant?.connected || (!owned && !managingLogin && !a.wallet?.browserKey) ? grant : undefined
    const authorize =
      needsCursorAccess(cursor, id, owners) &&
      cursorAuthorizationTarget(a.quota, props.quotas, props.now) === id
    const notice = props.cardRefresh.get(id)
    const ready =
      direct && !direct.connected ? direct.next : authorize && cursor ? cursorReadyAt(cursor, id) : 0
    const login =
      (props.browser?.available || (a.type === 'api' && !props.cacheOnly)) && !reserved && !direct?.connected
        ? site
        : undefined
    const kind = a.type === 'api' ? 'API' : '订阅'
    const title = a.brand + ' ' + kind
    const alias = a.alias && ![a.brand, title, profile.displayName].includes(a.alias) ? a.alias : ''
    return {
      id,
      profile,
      account: a,
      rowKey: accountRowKey(a),
      title: a.brand === serviceName(profile.brand) ? kind : title,
      alias,
      login,
      reuseGoogle,
      geminiNotice:
        site === 'gemini' &&
        a.wallet?.browserKey &&
        !owned &&
        props.browser?.available &&
        props.browser.enabled.includes(site)
          ? owners.gemini
            ? '当前登录已关联其他 Gemini API 账号。'
            : '请先清理下方「未关联账号」中的 Gemini 登录。'
          : '',
      direct,
      authorize,
      wait: Math.max(0, (ready || 0) - props.now),
      pending: !!(notice?.pending || props.sync?.refreshing?.includes(id)),
      warning: notice?.tone,
      message:
        notice && notice.endpoint !== 'refresh-account' && (notice.pending || notice.until > props.now)
          ? notice.message
          : '',
    }
  })
})
const unavailable = computed(() => {
  if (!ready.value)
    return props.cacheOnly ? '当前仅可查看缓存' : props.loading ? '正在读取账号' : '未能更新账号信息'
  if (editingRow.value && !rows.value.some((row) => row.rowKey === editingRow.value?.rowKey))
    return '此账号已更新'
})
const groups = computed(() => {
  const groups = new Map<string, Row[]>()
  // Keep the draft mounted under its original identity across reloads, including transient errors.
  const anchor = editingRow.value
  const listed = ready.value ? rows.value : []
  for (const row of anchor && unavailable.value ? [...listed, anchor] : listed) {
    const profile = row.rowKey === anchor?.rowKey ? anchor.profile : row.profile
    const key = accountRowKey(profile)
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push({ ...row, profile })
  }
  return Array.from(groups, ([key, rows]) => ({ key, rows, profile: rows[0].profile }))
})
// A removed or switched account may still have a session requiring cleanup.
const orphaned = computed(() =>
  props.browser?.available
    ? Object.keys(siteNames).filter(
        (site) =>
          !rows.value.some((row) => row.login === site) &&
          (props.browser?.enabled.includes(site) ||
            ['confirm', 'clear_failed'].includes(props.browser?.sources[site]?.state ?? '')),
      )
    : [],
)
const discover = computed(
  () => agy.value && !props.quotas.some((q) => q.source === 'agy' && !q.inactive && !q.unidentified),
)
const slots = useSlots()
function keySource(name: string): 'gemini' | 'deepseek' | 'bigmodel' | undefined {
  if (name === 'Google' && (props.sync?.directAvailable || props.sync?.bigModelAvailable)) return 'gemini'
  if (name === 'DeepSeek' && props.sync?.directAvailable) return 'deepseek'
  if (name === '智谱' && props.sync?.bigModelAvailable) return 'bigmodel'
}
const keyPanels = new Map<string, InstanceType<typeof StoredKeys>>()
const keyVersion = ref(0)
const services = computed(() => {
  // The Grok history controls remain mounted across account loads, errors and closes.
  const result = new Map<
    string,
    { name: string; profiles: typeof groups.value; sites: string[]; discover: boolean }
  >()
  function provider(name: string) {
    if (!result.has(name)) result.set(name, { name, profiles: [], sites: [], discover: false })
    return result.get(name)!
  }
  for (const group of groups.value) provider(serviceName(group.profile.brand)).profiles.push(group)
  if (ready.value) {
    for (const site of orphaned.value) provider(serviceName(siteNames[site])).sites.push(site)
    if (discover.value) provider('Google').discover = true
    if (props.sync?.directAvailable && props.sync?.bigModelAvailable) {
      for (const name of ['Google', 'DeepSeek', '智谱']) provider(name)
    }
  }
  if (slots.grok) provider('Grok')
  return [...result.values()].map((service) => ({
    ...service,
    source: ready.value ? keySource(service.name) : undefined,
  }))
})
const options = computed(() =>
  services.value.map(({ name, profiles }) => ({
    name,
    key: name,
    search: profiles.flatMap((g) => g.rows.map((r) => r.title)).join(' '),
  })),
)
const selected = computed(() => selection.value.filter((name) => services.value.some((s) => s.name === name)))
const providers = computed(() =>
  services.value.map((service) => ({
    ...service,
    visible:
      !ready.value ||
      service.name === focus.value ||
      !selected.value.length ||
      selected.value.includes(service.name),
  })),
)
// Only one draft exists. New accounts go below the toolbar and existing ones stay with their row.
const form = computed(() => {
  const account = current.value
  if (!account) return
  return {
    ref: setEditor,
    account,
    brand: editing.value?.brand,
    focusTag: focusTag.value,
    balanceConnected: !!directCard(account, props.sync)?.connected || !!account.wallet?.browserKey,
    fresh: !editing.value?.saved,
    choices: choices.value,
    profiles: props.accounts,
    unidentified: !!editing.value?.quota && !identified(editing.value.quota) && !editing.value.saved,
    now: props.now,
    limitNow: props.limitNow ?? props.now,
    busy: saving.value,
    error: error.value,
    unavailable: unavailable.value,
    onRetry: () => emit('retry'),
    onSave: persist,
    onCancel: () => {
      if (fromCard) chosen.value = editingRow.value?.rowKey ?? ''
      closeEditor()
    },
    onRemove: () => persist(),
  }
})
let pendingTarget: SettingsTarget | undefined
watch(
  [() => props.open, ready],
  ([open, loaded], [wasOpen]) => {
    if (!open) pendingTarget = undefined
    else if (!wasOpen) pendingTarget = props.target
    if (loaded && pendingTarget) {
      setup(pendingTarget)
      pendingTarget = undefined
    }
  },
  { immediate: true },
)
</script>
<template>
  <dialog ref="dialog" aria-labelledby="settings-title" @cancel.prevent="cancel">
    <div class="settings-view">
      <header>
        <h2 id="settings-title">账号设置</h2>
        <button class="close" aria-label="关闭账号设置" :disabled="saving" @click="emit('close')">×</button>
      </header>
      <div class="settings-scroll">
        <div v-if="ready" class="toolbar">
          <Multi
            v-if="open && providers.length"
            :disabled="!!editing"
            label="服务商"
            :model-value="selected"
            :values="options"
            @update:model-value="changeFilter"
          />
          <button
            class="add"
            :disabled="!!current"
            title="手动添加订阅或 API 账号"
            @click="edit(undefined, $event)"
          >
            ＋ 手动添加
          </button>
        </div>
        <AccountEditor v-if="form && !editing" v-bind="form" />
        <p v-if="cacheOnly">仅查看缓存，账号连接已停用。</p>
        <p v-else-if="loadError" role="alert">
          无法读取本机账号资料。<button class="edit-link" @click="emit('retry')">重试</button>
        </p>
        <p v-else-if="loading" role="status">正在读取账号…</p>
        <section
          v-for="service in providers"
          :key="service.name"
          class="service"
          :aria-label="service.name"
          v-show="service.visible"
        >
          <div class="service-heading">
            <h3>{{ service.name }}</h3>
            <StoredKeys
              v-if="service.source"
              :visible="service.visible && open"
              :source="service.source"
              :name="service.name"
              :ref="
                (el) => {
                  if (el) keyPanels.set(service.name, el as InstanceType<typeof StoredKeys>)
                  else keyPanels.delete(service.name)
                }
              "
              :version="keyVersion"
              :bindings="sync?.direct"
              @manage="(version, action) => manage(service.name, version, action)"
              @changed="keyVersion++"
            />
          </div>
          <div class="service-body">
            <div v-for="group in service.profiles" :key="group.key" class="profile">
              <div class="identity">
                <span v-if="group.profile.displayName">{{ group.profile.displayName }}</span>
                <PrivateEmail v-if="group.profile.email" :email="group.profile.email" />
              </div>
              <div class="products">
                <div
                  v-for="item in group.rows"
                  :key="item.rowKey"
                  class="product-row"
                  :class="{ chosen: item.rowKey === chosen }"
                >
                  <details
                    class="account-more"
                    :open="expanded.has(item.rowKey)"
                    @toggle="expand(item.rowKey, $event)"
                  >
                    <summary class="product-summary">
                      <span class="product-name">{{ item.title }}</span>
                      <span class="alias" v-if="item.alias">{{ item.alias }}</span>
                      <span v-if="item.account.quota?.inactive">非当前账号</span>
                      <span v-else-if="item.direct?.keyMask" class="preview">{{ item.direct.keyMask }}</span>
                      <span v-else-if="item.account.tier" class="tier">{{ item.account.tier }}</span>
                      <span v-if="item.account.tag" class="tag">{{ item.account.tag }}</span>
                    </summary>
                    <div v-if="ready && !(unavailable && item.rowKey === editingRow?.rowKey)" class="product">
                      <button
                        class="edit-account"
                        :disabled="item.pending || !!current"
                        @click="edit(item, $event)"
                      >
                        {{ item.account.type === 'api' ? '修改账号资料' : '修改订阅资料' }}
                      </button>
                      <button
                        v-if="item.authorize"
                        :disabled="item.pending || !!item.wait"
                        title="只读取当前 Cursor 账号的周额度。系统若提供「始终允许」，选择后可自动刷新。"
                        @click="emit('refresh', { endpoint: 'authorize-cursor', id: item.id })"
                      >
                        设置周额度权限
                      </button>
                      <WalletKeys
                        v-if="item.direct"
                        :ref="
                          (el) => {
                            if (el) wallets.set(item.rowKey, el as InstanceType<typeof WalletKeys>)
                            else wallets.delete(item.rowKey)
                          }
                        "
                        :id="item.id"
                        :provider="item.account.provider"
                        :alias="item.alias"
                        :pending="item.pending"
                        :wait="item.wait"
                        :connected="item.direct.connected"
                        :mask="item.direct.keyMask"
                        :stored="item.direct.keySavedItem"
                        :grant-version="item.direct.grantVersion"
                        :visible="expanded.has(item.rowKey) && service.visible"
                        :version="keyVersion"
                        :path="item.direct.keyPath"
                        @manual="keyPanels.get(service.name)?.add()"
                        @changed="keyVersion++"
                        @bind="
                          (candidate, grantVersion) =>
                            emit('refresh', {
                              endpoint: walletEndpoint(item.account.provider, false),
                              id: item.id,
                              candidate,
                              grantVersion,
                            })
                        "
                        @disconnect="
                          (grantVersion) =>
                            emit('refresh', {
                              endpoint: walletEndpoint(item.account.provider, true),
                              id: item.id,
                              grantVersion,
                            })
                        "
                      />
                      <BrowserSync
                        v-if="item.login && !item.direct"
                        :browser="browser"
                        :source="item.login"
                        :reuse-google="item.reuseGoogle"
                        :account="item.account"
                        :checking="checking || item.pending"
                        :now="now"
                        :set-busy="setBusy"
                        :revision="preferences.revision"
                      />
                      <small v-if="item.geminiNotice">{{ item.geminiNotice }}</small>
                      <small v-if="item.authorize && !item.message"
                        >如需自动刷新，可在系统提示中选「始终允许」{{
                          item.login ? '，或登录 Grok 一次' : ''
                        }}。</small
                      >
                      <small v-if="item.direct?.locked">钥匙串暂不可用，稍后自动重试。</small>
                      <small v-else-if="item.direct?.connected && !item.direct.saved && !item.message"
                        >钥匙串未保存，当前服务重启后需重新连接。</small
                      >
                      <RefreshWarning v-if="item.message && item.warning">{{ item.message }}</RefreshWarning>
                      <small role="status" v-else-if="item.message">{{ item.message }}</small>
                      <RefreshWarning v-else-if="item.wait" :seconds="item.wait" />
                    </div>
                  </details>
                  <AccountEditor v-if="form && item.rowKey === editingRow?.rowKey" v-bind="form" />
                </div>
              </div>
            </div>
            <div class="profile" v-for="source in service.sites" :key="source">
              <b>{{ siteNames[source] }}</b>
              <div class="product">
                <span class="product-name">未关联账号</span>
                <BrowserSync
                  :source="source"
                  :browser="browser"
                  :now="now"
                  :set-busy="setBusy"
                  :checking="checking"
                  :revision="preferences.revision"
                />
              </div>
            </div>
            <div v-if="service.discover" class="profile">
              <span></span>
              <div class="product">
                <span class="product-name">订阅</span>
                <button
                  :disabled="busy || !!agyWait"
                  @click="emit('refresh', { endpoint: 'refresh-antigravity' })"
                >
                  识别账号
                </button>
                <small v-if="agyNotice" role="status">{{ agyNotice }}</small>
                <RefreshWarning v-else-if="agyWait" :seconds="agyWait" />
              </div>
            </div>
            <slot v-if="service.name === 'Grok'" name="grok" />
          </div>
        </section>
        <p v-if="ready && !providers.length && !current" class="empty">暂无账号。</p>
      </div>
    </div>
  </dialog>
</template>
<style scoped>
dialog {
  width: min(728px, calc(100vw - 24px));
  max-width: none;
  max-height: calc(100dvh - 40px);
  overflow: hidden;
  border: 1px solid var(--frame);
  border-radius: 16px;
  padding: 0;
  background: var(--paper);
  color: var(--sub);
  font: inherit;
  line-height: 1.55;
  box-shadow: 0 18px 75px #081d1833;
  overflow-wrap: anywhere;
}
dialog::backdrop {
  background: #0c1f1d61;
  backdrop-filter: blur(3px);
}
.settings-view {
  display: flex;
  flex-direction: column;
  max-height: calc(100dvh - 44px);
}
header,
.toolbar,
.identity,
.product,
.product-summary,
.service-heading {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 12px;
}
header {
  padding: 16px 22px;
  border-bottom: 1px solid var(--line);
}
header h2 {
  color: var(--text);
  margin-right: auto;
}
#leftcue .settings-view header h2 {
  margin-right: auto;
}
#leftcue .settings-view header .close {
  font: 23px/1 system-ui;
  padding: 4px 6px;
}
.settings-scroll {
  padding: 0 22px 14px;
  overflow: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  font-size: 12.5px;
}
.toolbar {
  padding: 14px 0 10px;
}
.settings-scroll:has(.ua-picker[aria-expanded='true']) {
  min-height: min(395px, calc(100dvh - 120px));
}
.toolbar .multi-wrap {
  width: min(45%, 150px);
}
#leftcue .toolbar .add {
  margin-left: auto;
}
#leftcue .settings-view .close:hover {
  background: var(--faint);
  color: var(--brand);
}
.service {
  padding: 12px 0;
}
.service + .service {
  border-top: 1px solid var(--line);
}
.service-heading {
  margin-bottom: 4px;
  gap: 0 8px;
}
#leftcue .service h3 {
  margin: 0;
  line-height: 28px;
  font-weight: 600;
  font-size: 15px;
  color: var(--text);
}
#leftcue .service-body :deep(.usage-option) {
  border: 0;
  padding: 0;
}
.profile + .profile {
  border-top: 1px dashed var(--line);
  margin-top: 5px;
  padding-top: 5px;
}
.identity {
  color: var(--text);
  padding: 3px 0;
  gap: 4px 12px;
}
.identity:empty {
  display: none;
}
.profile:has(.identity:not(:empty)):not(:has(.account-editor)) {
  display: grid;
  grid-template-columns: minmax(125px, 32%) minmax(0, 1fr);
  align-items: start;
  gap: 5px 14px;
}
.profile:has(.identity:not(:empty)) .identity {
  padding-top: 8px;
}
.product-row {
  position: relative;
  min-width: 0;
}
.product-summary {
  padding: 6px 10px;
  min-height: 36px;
  gap: 4px 10px;
}
.product-name {
  color: var(--text);
  font-weight: 550;
}
.product-summary .alias {
  color: var(--text);
}
.product-summary .preview {
  font-family: ui-monospace, monospace;
}
.tier,
.tag {
  font-size: 12px;
  color: var(--sub);
}
.account-more > summary {
  list-style: none;
  cursor: pointer;
  border-radius: 8px;
}
.account-more > summary:hover,
.account-more[open] > summary {
  background: var(--faint);
}
.account-more[open] > summary {
  border-radius: 8px 8px 0 0;
}
.account-more > summary::-webkit-details-marker {
  display: none;
}
.account-more > summary::after {
  content: '';
  display: inline-block;
  width: 5px;
  height: 5px;
  transform: rotate(45deg);
  border-right: 1.5px solid currentColor;
  border-bottom: 1.5px solid currentColor;
  vertical-align: 3px;
  margin-left: auto;
  margin-right: 4px;
}
.account-more[open] > summary::after {
  transform: rotate(225deg);
  vertical-align: 0;
}
.chosen {
  outline: 1px solid var(--frame);
  outline-offset: 3px;
  border-radius: 6px;
}
.product {
  padding: 6px 0;
}
.account-more .product {
  margin: 0 0 8px;
  padding: 4px 10px 10px;
  border-radius: 0 0 8px 8px;
  background: var(--faint);
  gap: 6px 10px;
}
.product .tag {
  margin-right: auto;
}
.product .refresh-warning {
  margin-left: auto;
}
.product small {
  flex-basis: 100%;
  text-align: right;
}
#leftcue .product :deep(button:not(.review button, .private-email button)) {
  color: var(--brand);
  font: inherit;
  font-weight: 550;
  cursor: pointer;
  background: var(--paper);
  border: 1px solid var(--frame);
  padding: 3px 8px;
}
#leftcue .product :deep(button:enabled:hover) {
  border-color: var(--brand);
}
.empty {
  margin: 20px 0 34px;
  text-align: center;
}
@media (max-width: 600px) {
  header {
    padding: 12px 14px;
  }
  .settings-scroll {
    padding-inline: 14px;
  }
  .profile:has(.identity:not(:empty)) {
    grid-template-columns: minmax(0, 1fr);
    gap: 0;
  }
  .profile:has(.identity:not(:empty)) .identity {
    padding-top: 3px;
  }
  .product-summary {
    gap: 4px 8px;
  }
  .service {
    padding: 9px 0;
  }
  #leftcue .settings-scroll :deep(.ua-popup) {
    width: min(245px, calc(100vw - 56px));
  }
}
</style>
