<script lang="ts" setup>
import type { MediaFile, TmdbCandidate } from '@reelshelf/contracts';
import { ImageOff, LoaderCircle, Search } from 'lucide-vue-next';
import { metadataStatusLabel, posterUrl } from '../../lib/libraryFormat';

defineProps<{
  candidates: TmdbCandidate[];
  configured: boolean;
  movie: MediaFile['movie'];
  searching: boolean;
}>();
const emit = defineEmits<{
  search: [];
  select: [candidate: TmdbCandidate];
}>();
</script>

<template>
  <section
    v-if="movie"
    class="tmdb-panel"
  >
    <div class="tmdb-panel-heading">
      <div>
        <span>TMDB</span>
        <h3>Внешнее сопоставление</h3>
        <p>{{ metadataStatusLabel(movie) }}</p>
      </div>
      <button
        :disabled="!configured || searching"
        :title="
          configured
            ? 'Повторить поиск в TMDB'
            : 'Добавьте TMDB_API_TOKEN в .env'
        "
        type="button"
        @click="emit('search')"
      >
        <LoaderCircle
          v-if="searching"
          class="is-spinning"
          :size="15"
        />
        <Search
          v-else
          :size="15"
        />
        Найти
      </button>
    </div>

    <p
      v-if="!configured"
      class="tmdb-disabled"
    >
      Автоматический поиск отключён. Добавьте `TMDB_API_TOKEN` в `.env`.
    </p>

    <div
      v-if="movie.tmdbId"
      class="tmdb-linked"
    >
      <span>TMDB {{ movie.tmdbId }}</span>
      <span v-if="movie.imdbId">IMDb {{ movie.imdbId }}</span>
    </div>

    <div
      v-if="candidates.length"
      class="tmdb-candidates"
    >
      <p>Выберите подходящий результат:</p>
      <button
        v-for="candidate in candidates"
        :key="candidate.tmdbId"
        type="button"
        @click="emit('select', candidate)"
      >
        <span class="tmdb-candidate-poster">
          <img
            v-if="candidate.posterPath"
            alt=""
            :src="posterUrl(candidate.posterPath, 'w342')"
          />
          <ImageOff
            v-else
            :size="18"
          />
        </span>
        <span>
          <strong>{{ candidate.originalTitle }}</strong>
          <small v-if="candidate.title !== candidate.originalTitle">
            {{ candidate.title }}
          </small>
        </span>
        <span>
          {{ candidate.releaseYear ?? 'Год неизвестен' }} ·
          {{ candidate.originalLanguage.toUpperCase() }}
        </span>
      </button>
    </div>
  </section>
</template>
