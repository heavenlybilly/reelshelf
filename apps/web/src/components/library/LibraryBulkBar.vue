<script lang="ts" setup>
import { LoaderCircle, Trash2 } from 'lucide-vue-next';

defineProps<{
  operationRunning: boolean;
  selectedCount: number;
}>();
const emit = defineEmits<{
  moveToTrash: [];
  toggleAll: [];
}>();
</script>

<template>
  <div class="library-bulk-bar">
    <strong>Выбрано: {{ selectedCount }}</strong>
    <button
      type="button"
      @click="emit('toggleAll')"
    >
      Выбрать все найденные
    </button>
    <button
      class="library-bulk-danger"
      :disabled="selectedCount === 0 || operationRunning"
      type="button"
      @click="emit('moveToTrash')"
    >
      <LoaderCircle
        v-if="operationRunning"
        class="is-spinning"
        :size="15"
      />
      <Trash2
        v-else
        :size="15"
      />
      Переместить в корзину
    </button>
  </div>
</template>
