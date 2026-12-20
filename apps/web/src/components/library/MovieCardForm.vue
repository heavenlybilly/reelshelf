<script lang="ts" setup>
import { LoaderCircle, Pencil, Save } from 'lucide-vue-next';

const maximumReleaseYear = new Date().getUTCFullYear() + 1;
const originalTitle = defineModel<string>('originalTitle', {
  required: true,
});
const releaseYear = defineModel<number>('releaseYear', {
  required: true,
});
const tmdbId = defineModel<string>('tmdbId', {
  required: true,
});
const imdbId = defineModel<string>('imdbId', {
  required: true,
});

defineProps<{
  saving: boolean;
}>();
const emit = defineEmits<{
  submit: [];
}>();
</script>

<template>
  <form
    class="movie-form"
    @submit.prevent="emit('submit')"
  >
    <div class="movie-form-heading">
      <Pencil :size="16" />
      <div>
        <h3>Карточка фильма</h3>
        <p>Файл на диске не будет перемещён или переименован.</p>
      </div>
    </div>

    <label for="movie-title">Оригинальное название</label>
    <input
      id="movie-title"
      v-model="originalTitle"
      maxlength="200"
      required
      type="text"
    />

    <label for="movie-year">Год выпуска</label>
    <input
      id="movie-year"
      v-model.number="releaseYear"
      :max="maximumReleaseYear"
      min="1888"
      required
      type="number"
    />

    <div class="external-id-grid">
      <div>
        <label for="movie-tmdb">TMDB ID</label>
        <input
          id="movie-tmdb"
          v-model="tmdbId"
          min="1"
          placeholder="Необязательно"
          type="number"
        />
      </div>
      <div>
        <label for="movie-imdb">IMDb ID</label>
        <input
          id="movie-imdb"
          v-model="imdbId"
          pattern="tt[0-9]{7,10}"
          placeholder="tt0133093"
          type="text"
        />
      </div>
    </div>

    <button
      class="movie-save-button"
      :disabled="saving"
      type="submit"
    >
      <LoaderCircle
        v-if="saving"
        class="is-spinning"
        :size="16"
      />
      <Save
        v-else
        :size="16"
      />
      Сохранить карточку
    </button>
  </form>
</template>
