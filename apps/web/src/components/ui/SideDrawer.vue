<script lang="ts" setup>
import { X } from 'lucide-vue-next';
import { onBeforeUnmount, onMounted, ref, useId } from 'vue';

const props = defineProps<{
  title: string;
  busy?: boolean;
}>();
const emit = defineEmits<{
  close: [];
}>();
const dialog = ref<HTMLDialogElement>();
const titleId = useId();
function close(): void {
  if (!props.busy) {
    emit('close');
  }
}
onMounted(() => dialog.value?.showModal());
onBeforeUnmount(() => dialog.value?.close());
</script>

<template>
  <dialog
    ref="dialog"
    :aria-labelledby="titleId"
    class="torrent-task-drawer"
    @cancel.prevent="close"
  >
    <header class="downloads-drawer-header">
      <h2 :id="titleId">{{ title }}</h2>
      <button
        type="button"
        aria-label="Закрыть"
        :disabled="busy"
        @click="close"
      >
        <X :size="19" />
      </button>
    </header>
    <div class="torrent-task-drawer-content">
      <slot />
    </div>
  </dialog>
</template>
