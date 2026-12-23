<script setup lang="ts">
import { ref } from 'vue'
const props = defineProps<{ visible: boolean; onImported: () => void }>()
const cursorCSV = ref<HTMLInputElement>()
const grokCSV = ref<HTMLInputElement>()
type CSVSource = 'cursor' | 'grok'
const importing = ref<CSVSource>()
const importNotice = ref('')
const importError = ref(false)
async function importCSV(event: Event, source: CSVSource) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (!files.length || importing.value) return
  importing.value = source
  importError.value = false
  const limit = source === 'grok' ? 64 : 8
  let records = 0,
    added = 0,
    deferred = 0,
    failed = 0,
    firstError = ''
  try {
    for (const [index, file] of files.entries()) {
      importNotice.value = '正在导入 ' + (index + 1) + ' / ' + files.length
      try {
        if (file.size > limit * 1024 * 1024) throw new Error('单个文件不能超过 ' + limit + ' MiB')
        const response = await fetch('/api/import/' + source, {
          method: 'POST',
          mode: 'same-origin',
          redirect: 'error',
          headers: { 'Content-Type': 'text/csv', 'X-LeftCue': '1' },
          body: file,
        })
        if (!response.ok) throw new Error((await response.text()).trim() || '导入失败')
        const result = await response.json()
        added += result.added
        deferred += result.deferred ?? 0
        records += result.records
      } catch (e) {
        failed++
        if (!firstError) firstError = '第 ' + (index + 1) + ' 个文件未导入，' + (e as Error).message
      }
    }
    const counts =
      deferred && !records
        ? '原件已保存在本机。'
        : '识别 ' + records.toLocaleString() + ' 笔，新增 ' + added.toLocaleString() + ' 笔。'
    importError.value = failed > 0
    importNotice.value =
      (files.length > 1 ? '成功 ' + (files.length - failed) + ' / ' + files.length + ' 个文件。' : '') +
      (failed < files.length ? counts : '') +
      (deferred ? deferred.toLocaleString() + ' 行在当前采集范围外，查看对应日期时自动解析。' : '') +
      firstError
    if (failed < files.length) {
      props.onImported()
    }
  } finally {
    importing.value = undefined
  }
}
</script>
<template>
  <details v-if="visible" class="usage-option">
    <summary>导入用量账单<span v-if="importing"> · 正在导入</span></summary>
    <p id="csv-help">
      Grok 账单可多选，每份最多 64 MiB。原件保存在本机，查看更早日期时自动补齐用量。 旧版 Cursor
      账单每次限一份，最多 8 MiB。
    </p>
    <div class="choices">
      <input
        ref="cursorCSV"
        type="file"
        accept=".csv,text/csv"
        hidden
        @change="importCSV($event, 'cursor')"
      />
      <input
        ref="grokCSV"
        type="file"
        accept=".csv,text/csv"
        multiple
        hidden
        @change="importCSV($event, 'grok')"
      />
      <button type="button" :disabled="!!importing" aria-describedby="csv-help" @click="grokCSV?.click()">
        {{ importing === 'grok' ? '正在导入 Grok…' : '导入 Grok 用量 CSV' }}
      </button>
      <button type="button" :disabled="!!importing" aria-describedby="csv-help" @click="cursorCSV?.click()">
        {{ importing === 'cursor' ? '正在导入 Cursor…' : '导入 Cursor 用量 CSV' }}
      </button>
    </div>
    <p v-if="importNotice" :role="importError ? 'alert' : 'status'">{{ importNotice }}</p>
  </details>
</template>
<style scoped>
.choices {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
p {
  margin: 6px 0 10px;
}
#leftcue .choices button {
  border: 1px solid var(--frame);
  color: var(--brand);
  padding: 6px 10px;
}
#leftcue .choices button:not(:disabled):hover {
  background: var(--faint);
  border-color: var(--brand);
}
</style>
