<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

defineProps<{ title: string; confirm: string; disabled?: boolean; danger?: boolean }>()
const emit = defineEmits<{ cancel: []; accept: [] }>()
const review = ref<HTMLDialogElement>()
onMounted(() => review.value?.showModal())
onBeforeUnmount(() => review.value?.close())
</script>
<template>
  <dialog ref="review" :aria-label="title" class="review" @cancel.stop.prevent="emit('cancel')">
    <h3>{{ title }}</h3>
    <div class="message"><slot /></div>
    <div class="buttons">
      <button autofocus type="button" @click="emit('cancel')">取消</button>
      <button
        type="button"
        :disabled="disabled"
        :class="danger ? 'danger' : 'accept'"
        @click="emit('accept')"
      >
        {{ confirm }}
      </button>
    </div>
  </dialog>
</template>
<style scoped>
.review {
  box-sizing: border-box;
  width: min(378px, calc(100vw - 32px));
  padding: 20px;
  background: var(--paper);
  color: var(--text);
  border: 1px solid var(--frame);
  border-radius: 15px;
  box-shadow: 0 16px 55px #081d1833;
  line-height: 1.65;
  overflow-wrap: anywhere;
}
.review::backdrop {
  background: #07191859;
}
.review h3 {
  font-size: 16px;
  margin: 0 0 8px;
  line-height: 1.45;
}
.message {
  color: var(--sub);
  font-size: 13px;
}
.buttons {
  display: flex;
  gap: 10px;
  justify-content: flex-end;
  margin-top: 20px;
}
#leftcue .review .buttons button {
  padding: 6px 14px;
  font: inherit;
  font-size: 13px;
  min-height: 34px;
  border: 1px solid var(--line);
  border-radius: 8px;
  color: var(--text);
  background: var(--paper);
}
#leftcue .review .buttons .accept {
  background: var(--brand);
  color: var(--paper);
  border-color: transparent;
}
#leftcue .review .buttons .danger {
  background: #ad352e;
  color: white;
  border-color: transparent;
}
</style>
