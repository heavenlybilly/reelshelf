import type {
  FileRenamePreview,
  LibraryState,
  MediaFile,
  MovieInput,
  TmdbCandidate,
} from '@reelshelf/contracts';
import type { Ref } from 'vue';
import { computed, reactive, ref } from 'vue';
import {
  previewFileRename,
  renameMediaFile,
  saveFileMovie,
  searchMovieOnTmdb,
  selectTmdbCandidate,
} from '../api/library';
import { readRequestError } from '../lib/requestError';

interface LibraryDetailsDeps {
  library: Ref<LibraryState>;
  error: Ref<string>;
  fileOperationRunning: Ref<boolean>;
  replaceFile: (file: MediaFile) => void;
  replaceMovie: (movie: NonNullable<MediaFile['movie']>) => void;
}

/*
 * Выбранный файл, карточка фильма, переименование и внешнее сопоставление
 * TMDB. Действия обновляют данные библиотеки через колбэки страницы и не
 * дублируют серверное состояние.
 */
export function useLibraryDetails(deps: LibraryDetailsDeps) {
  const selectedFileId = ref<number | null>(null);
  const savingMovie = ref(false);
  const tmdbCandidates = ref<TmdbCandidate[]>([]);
  const tmdbSearching = ref(false);
  const renamePreview = ref<FileRenamePreview | null>(null);
  const movieForm = reactive({
    imdbId: '',
    originalTitle: '',
    releaseYear: new Date().getUTCFullYear(),
    tmdbId: '',
  });

  const selectedFile = computed(() => {
    return (
      deps.library.value.files.find(
        (file) => file.id === selectedFileId.value,
      ) ?? null
    );
  });

  function selectFile(file: MediaFile): void {
    selectedFileId.value = file.id;
    movieForm.originalTitle = file.movie?.originalTitle ?? '';
    movieForm.releaseYear =
      file.movie?.releaseYear ?? new Date().getUTCFullYear();
    movieForm.tmdbId = file.movie?.tmdbId?.toString() ?? '';
    movieForm.imdbId = file.movie?.imdbId ?? '';
    tmdbCandidates.value = [];
    renamePreview.value = null;
  }

  function closeDetails(): void {
    selectedFileId.value = null;
    deps.error.value = '';
  }

  async function previewRename(): Promise<void> {
    const file = selectedFile.value;

    if (!file?.movie) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';

    try {
      renamePreview.value = await previewFileRename(file.id, {
        originalTitle: movieForm.originalTitle.trim(),
        releaseYear: Number(movieForm.releaseYear),
      });
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось подготовить новое имя.',
      );
    } finally {
      deps.fileOperationRunning.value = false;
    }
  }

  async function applyRename(): Promise<void> {
    const file = selectedFile.value;

    if (!file?.movie || !renamePreview.value || renamePreview.value.conflict) {
      return;
    }

    deps.fileOperationRunning.value = true;
    deps.error.value = '';

    try {
      const renamed = await renameMediaFile(file.id, {
        originalTitle: movieForm.originalTitle.trim(),
        releaseYear: Number(movieForm.releaseYear),
      });
      deps.replaceFile(renamed);
      selectFile(renamed);
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось переименовать файл.',
      );
    } finally {
      deps.fileOperationRunning.value = false;
    }
  }

  async function submitMovie(): Promise<void> {
    const file = selectedFile.value;

    if (!file) {
      return;
    }

    const input: MovieInput = {
      originalTitle: movieForm.originalTitle.trim(),
      releaseYear: Number(movieForm.releaseYear),
      tmdbId: movieForm.tmdbId ? Number(movieForm.tmdbId) : null,
      imdbId: movieForm.imdbId.trim() || null,
    };
    savingMovie.value = true;
    deps.error.value = '';

    try {
      const saved = await saveFileMovie(file.id, input);
      deps.replaceFile(saved);
      selectFile(saved);
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось сохранить фильм.',
      );
    } finally {
      savingMovie.value = false;
    }
  }

  async function searchTmdb(): Promise<void> {
    const file = selectedFile.value;

    if (!file?.movie) {
      return;
    }

    tmdbSearching.value = true;
    deps.error.value = '';

    try {
      const result = await searchMovieOnTmdb(file.movie.id);
      tmdbCandidates.value = result.candidates;
      deps.replaceMovie(result.movie);
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось найти фильм в TMDB.',
      );
    } finally {
      tmdbSearching.value = false;
    }
  }

  async function chooseTmdbCandidate(candidate: TmdbCandidate): Promise<void> {
    const file = selectedFile.value;

    if (!file?.movie) {
      return;
    }

    tmdbSearching.value = true;
    deps.error.value = '';

    try {
      const movie = await selectTmdbCandidate(file.movie.id, candidate.tmdbId);
      deps.replaceMovie(movie);
      tmdbCandidates.value = [];
      movieForm.tmdbId = movie.tmdbId?.toString() ?? '';
      movieForm.imdbId = movie.imdbId ?? '';
    } catch (requestError) {
      deps.error.value = readRequestError(
        requestError,
        'Не удалось сохранить выбранный фильм TMDB.',
      );
    } finally {
      tmdbSearching.value = false;
    }
  }

  return {
    applyRename,
    chooseTmdbCandidate,
    closeDetails,
    movieForm,
    previewRename,
    renamePreview,
    savingMovie,
    searchTmdb,
    selectFile,
    selectedFile,
    submitMovie,
    tmdbCandidates,
    tmdbSearching,
  };
}
