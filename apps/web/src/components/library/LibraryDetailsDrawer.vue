<script lang="ts" setup>
import type { MediaFile } from '@reelshelf/contracts';
import { X } from 'lucide-vue-next';
import MovieDetailsPanel from './MovieDetailsPanel.vue';

defineProps<{
  file: MediaFile;
}>();
const emit = defineEmits<{
  close: [];
}>();
defineSlots<{
  default(props: { file: MediaFile }): unknown;
}>();
</script>

<template>
  <div
    class="details-backdrop"
    @click.self="emit('close')"
  >
    <aside
      aria-label="Сведения о файле"
      class="file-details"
    >
      <div class="file-details-heading">
        <div>
          <h2>{{ file.displayName }}</h2>
        </div>
        <button
          aria-label="Закрыть сведения"
          type="button"
          @click="emit('close')"
        >
          <X :size="19" />
        </button>
      </div>

      <MovieDetailsPanel :file="file" />

      <slot :file="file" />
    </aside>
  </div>
</template>
