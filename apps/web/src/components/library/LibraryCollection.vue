<script lang="ts" setup>
import type { MediaFile } from '@reelshelf/contracts';
import { CheckCircle2, FileVideo2, ImageOff, Star } from 'lucide-vue-next';
import type { LibraryViewMode } from '../../composables/useLibraryCollection';
import { formatRuntime, posterUrl } from '../../lib/libraryFormat';

const props = defineProps<{
  files: MediaFile[];
  selectionMode: boolean;
  selectedIds: Set<number>;
  viewMode: LibraryViewMode;
}>();
const emit = defineEmits<{
  select: [file: MediaFile];
  toggleSelection: [fileId: number];
}>();

function selectFile(file: MediaFile): void {
  if (props.selectionMode) {
    emit('toggleSelection', file.id);
  } else {
    emit('select', file);
  }
}
</script>

<template>
  <div
    v-if="viewMode === 'cards'"
    class="movie-grid"
  >
    <button
      v-for="file in files"
      :key="file.id"
      class="movie-card"
      :class="{ 'is-selected': selectedIds.has(file.id) }"
      type="button"
      @click="selectFile(file)"
    >
      <span
        v-if="selectionMode"
        class="library-selection-indicator"
      >
        <CheckCircle2 :size="17" />
      </span>
      <span class="movie-card-poster">
        <img
          v-if="file.movie?.posterPath"
          :alt="`Постер фильма ${file.displayName}`"
          decoding="async"
          loading="lazy"
          :src="posterUrl(file.movie.posterPath, 'w342')"
        />
        <span
          v-else
          class="movie-card-placeholder"
        >
          <ImageOff :size="30" />
        </span>
        <span
          v-if="file.movie?.voteAverage"
          class="movie-card-rating"
        >
          <Star :size="12" />
          {{ file.movie.voteAverage.toFixed(1) }}
        </span>
        <span class="movie-card-copy">
          <strong>
            {{ file.movie?.localizedTitle ?? file.displayName }}
          </strong>
          <span>
            {{ file.movie?.releaseYear ?? 'Год не указан' }}
            <template v-if="file.movie?.runtimeMinutes">
              · {{ formatRuntime(file.movie.runtimeMinutes) }}
            </template>
          </span>
        </span>
      </span>
    </button>
  </div>

  <div
    v-else
    class="media-list"
  >
    <button
      v-for="file in files"
      :key="file.id"
      class="media-row"
      :class="{ 'is-selected': selectedIds.has(file.id) }"
      type="button"
      @click="selectFile(file)"
    >
      <span
        v-if="selectionMode"
        class="library-selection-indicator"
      >
        <CheckCircle2 :size="17" />
      </span>
      <span class="media-file-thumbnail">
        <img
          v-if="file.movie?.posterPath"
          :alt="`Постер фильма ${file.displayName}`"
          decoding="async"
          loading="lazy"
          :src="posterUrl(file.movie.posterPath, 'w342')"
        />
        <FileVideo2
          v-else
          :size="22"
        />
      </span>
      <span class="media-file-copy">
        <strong>{{ file.movie?.localizedTitle ?? file.displayName }}</strong>
        <span
          v-if="
            file.movie?.localizedTitle &&
            file.movie.localizedTitle !== file.movie.originalTitle
          "
        >
          {{ file.movie.originalTitle }}
        </span>
      </span>
      <span class="media-table-facts">
        <strong>{{ file.movie?.releaseYear ?? 'Год не указан' }}</strong>
        <small v-if="file.movie?.runtimeMinutes">
          {{ formatRuntime(file.movie.runtimeMinutes) }}
        </small>
      </span>
      <span
        v-if="file.movie?.voteAverage"
        class="media-table-rating"
      >
        <Star :size="14" />
        {{ file.movie.voteAverage.toFixed(1) }}
      </span>
      <span
        v-else
        class="media-table-rating is-empty"
      >
        Нет рейтинга
      </span>
    </button>
  </div>
</template>
