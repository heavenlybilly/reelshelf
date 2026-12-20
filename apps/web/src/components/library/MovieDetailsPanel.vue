<script lang="ts" setup>
import type { MediaFile } from '@reelshelf/contracts';
import { ImageOff, Languages, Star, Timer } from 'lucide-vue-next';
import {
  formatRuntime,
  formatSize,
  posterUrl,
  structureLabel,
} from '../../lib/libraryFormat';

defineProps<{
  file: MediaFile;
}>();
</script>

<template>
  <div
    v-if="file.movie"
    class="movie-details-hero"
  >
    <div class="movie-details-poster">
      <img
        v-if="file.movie.posterPath"
        :alt="`Постер фильма ${file.displayName}`"
        :src="posterUrl(file.movie.posterPath)"
      />
      <span v-else>
        <ImageOff :size="30" />
        Постер отсутствует
      </span>
    </div>
    <div class="movie-details-copy">
      <p class="movie-details-original-title">
        {{ file.movie.localizedTitle ?? file.movie.originalTitle }}
      </p>
      <div class="movie-details-facts">
        <span>
          {{ file.movie.releaseYear }}
        </span>
        <span v-if="file.movie.runtimeMinutes">
          <Timer :size="14" />
          {{ formatRuntime(file.movie.runtimeMinutes) }}
        </span>
        <span v-if="file.movie.originalLanguage">
          <Languages :size="14" />
          {{ file.movie.originalLanguage.toUpperCase() }}
        </span>
        <span v-if="file.movie.voteAverage">
          <Star :size="14" />
          {{ file.movie.voteAverage.toFixed(1) }}
        </span>
      </div>
      <p
        v-if="file.movie.overview"
        class="movie-details-overview"
      >
        {{ file.movie.overview }}
      </p>
      <p
        v-else
        class="movie-details-overview is-muted"
      >
        Описание появится после успешного сопоставления с TMDB.
      </p>
    </div>
  </div>

  <dl class="file-properties">
    <div>
      <dt>Структура</dt>
      <dd>{{ structureLabel(file.structureStatus) }}</dd>
    </div>
    <div>
      <dt>Исходное имя</dt>
      <dd>{{ file.originalFileName }}</dd>
    </div>
    <div>
      <dt>Расширение</dt>
      <dd>{{ file.extension }}</dd>
    </div>
    <div>
      <dt>Размер</dt>
      <dd>{{ formatSize(file.sizeBytes) }}</dd>
    </div>
    <div class="file-property-wide">
      <dt>Путь</dt>
      <dd>{{ file.relativePath }}</dd>
    </div>
  </dl>
</template>
