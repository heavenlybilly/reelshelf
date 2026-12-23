<script lang="ts" setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import type {
  DownloadedFile,
  ImportMovieSelection,
} from '@reelshelf/contracts';
import { searchImportMovies, searchImportTMDB } from '@/api/fileImports';
import { posterUrl } from '@/lib/libraryFormat';

const props = defineProps<{ file: DownloadedFile; disabled: boolean }>();
const emit = defineEmits<{ selection: [value: ImportMovieSelection | null] }>();
type Option = {
  id: number;
  title: string;
  originalTitle: string;
  year: number | null;
  posterPath: string | null;
};
const mode = ref<ImportMovieSelection['mode']>('tmdb');
const search = ref(
  props.file.movieHint?.title ?? props.file.name.replace(/\.[^.]+$/, ''),
);
const searchYear = ref<number | ''>(props.file.movieHint?.year ?? '');
const title = ref(props.file.movieHint?.title ?? '');
const year = ref<number | ''>(props.file.movieHint?.year ?? '');
const imdb = ref('');
const results = ref<Option[]>([]);
const selected = ref<Option | null>(null);
const searching = ref(false);
const searched = ref(false);
const error = ref('');
let request: AbortController | undefined;
let disposed = false;
const validYear = (value: number | '') =>
  typeof value === 'number' &&
  Number.isInteger(value) &&
  value >= 1888 &&
  value <= 3000;
const selection = computed<ImportMovieSelection | null>(() => {
  if (mode.value === 'existing') {
    return selected.value
      ? {
          mode: 'existing',
          movieId: selected.value.id,
        }
      : null;
  }

  if (!title.value.trim() || !validYear(year.value)) {
    return null;
  }

  if (mode.value === 'manual') {
    if (imdb.value && !/^tt[0-9]{7,10}$/.test(imdb.value.trim())) {
      return null;
    }
    const value: ImportMovieSelection = {
      mode: 'manual',
      originalTitle: title.value.trim(),
      releaseYear: Number(year.value),
    };

    if (imdb.value.trim()) {
      value.imdbId = imdb.value.trim();
    }

    return value;
  }

  if (!selected.value) {
    return null;
  }

  return {
    mode: 'tmdb',
    tmdbId: selected.value.id,
    originalTitle: title.value.trim(),
    releaseYear: Number(year.value),
  };
});
watch(selection, (value) => emit('selection', value), {
  immediate: true,
});
function resetSearch(): void {
  request?.abort();
  request = undefined;
  results.value = [];
  selected.value = null;
  searching.value = false;
  searched.value = false;
  error.value = '';
}
function switchMode(): void {
  resetSearch();
  title.value = props.file.movieHint?.title ?? '';
  year.value = props.file.movieHint?.year ?? '';
  imdb.value = '';
}
function select(option: Option): void {
  selected.value = option;
  title.value = option.originalTitle;
  year.value = option.year ?? '';
}
async function find(): Promise<void> {
  if (
    props.disabled ||
    mode.value === 'manual' ||
    (mode.value === 'tmdb' && !search.value.trim()) ||
    (searchYear.value !== '' && !validYear(searchYear.value))
  ) {
    return;
  }
  resetSearch();
  const current = new AbortController();
  request = current;
  searching.value = true;
  const selectedMode = mode.value;
  const query = search.value.trim();
  const filterYear = searchYear.value === '' ? undefined : searchYear.value;

  try {
    let options: Option[];

    if (selectedMode === 'tmdb') {
      const response = await searchImportTMDB(
        query,
        filterYear,
        current.signal,
      );
      options = response.candidates.map((item) => ({
        id: item.tmdbId,
        title: item.title,
        originalTitle: item.originalTitle,
        year: item.releaseYear,
        posterPath: item.posterPath,
      }));
    } else {
      const response = await searchImportMovies(
        query,
        filterYear,
        current.signal,
      );
      options = response.movies.flatMap((item) =>
        item.id === null
          ? []
          : [
              {
                id: item.id,
                title: item.localizedTitle || item.originalTitle,
                originalTitle: item.originalTitle,
                year: item.releaseYear,
                posterPath: item.posterPath,
              },
            ],
      );
    }

    if (request === current && !disposed) {
      results.value = options;
      searched.value = true;
    }
  } catch (reason) {
    if (request === current && !disposed) {
      error.value =
        reason instanceof Error ? reason.message : 'Не удалось найти фильмы.';
    }
  } finally {
    if (request === current && !disposed) {
      request = undefined;
      searching.value = false;
    }
  }
}
onBeforeUnmount(() => {
  disposed = true;
  request?.abort();
});
</script>

<template>
  <div class="import-picker">
    <fieldset
      class="import-mode"
      :disabled="disabled"
    >
      <legend>Карточка фильма</legend>
      <label>
        <input
          v-model="mode"
          type="radio"
          value="tmdb"
          @change="switchMode"
        />
        TMDB
      </label>
      <label>
        <input
          v-model="mode"
          type="radio"
          value="manual"
          @change="switchMode"
        />
        Ручной ввод
      </label>
      <label>
        <input
          v-model="mode"
          type="radio"
          value="existing"
          @change="switchMode"
        />
        Из медиатеки
      </label>
    </fieldset>
    <form
      v-if="mode !== 'manual'"
      class="import-search"
      @submit.prevent="find"
    >
      <label class="torrent-field">
        <span>Название для поиска</span>
        <input
          v-model="search"
          type="text"
          maxlength="200"
          :disabled="disabled"
          @input="resetSearch"
        />
      </label>
      <label class="torrent-field">
        <span>Год (необязательно)</span>
        <input
          v-model.number="searchYear"
          type="number"
          min="1888"
          max="3000"
          :disabled="disabled"
          @input="resetSearch"
        />
      </label>
      <button
        type="submit"
        class="import-secondary"
        :disabled="disabled || searching || (mode === 'tmdb' && !search.trim())"
      >
        {{ searching ? 'Ищем…' : 'Найти фильм' }}
      </button>
    </form>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
    </p>
    <p v-if="searched && !results.length">Фильмы не найдены.</p>
    <div
      v-if="results.length"
      class="import-candidates"
    >
      <button
        v-for="candidate in results"
        :key="candidate.id"
        type="button"
        class="import-candidate"
        :class="{ 'is-selected': selected?.id === candidate.id }"
        :aria-pressed="selected?.id === candidate.id"
        :disabled="disabled"
        @click="select(candidate)"
      >
        <img
          v-if="candidate.posterPath"
          :src="posterUrl(candidate.posterPath, 'w342')"
          alt=""
          loading="lazy"
        />
        <span>
          <strong>{{ candidate.title }}</strong>
          <small>
            <template v-if="candidate.originalTitle !== candidate.title">
              {{ candidate.originalTitle }} ·
            </template>
            {{ candidate.year ?? 'Год неизвестен' }}
          </small>
        </span>
      </button>
    </div>
    <div
      v-if="mode === 'manual' || (mode === 'tmdb' && selected)"
      class="import-title-fields"
    >
      <label class="torrent-field">
        <span>Оригинальное название</span>
        <input
          v-model="title"
          type="text"
          maxlength="200"
          :disabled="disabled"
        />
      </label>
      <label class="torrent-field">
        <span>Год выпуска</span>
        <input
          v-model.number="year"
          type="number"
          min="1888"
          max="3000"
          :disabled="disabled"
        />
      </label>
      <label
        v-if="mode === 'manual'"
        class="torrent-field"
      >
        <span>IMDb ID (необязательно)</span>
        <input
          v-model="imdb"
          type="text"
          maxlength="12"
          placeholder="tt1234567"
          :disabled="disabled"
        />
      </label>
    </div>
  </div>
</template>
