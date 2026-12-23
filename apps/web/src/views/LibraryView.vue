<script lang="ts" setup>
import {
  AlertTriangle,
  CheckCircle2,
  FileQuestion,
  FolderOpen,
  Grid2X2,
  List,
  LoaderCircle,
  RefreshCw,
  Trash2,
} from 'lucide-vue-next';
import { onMounted, ref } from 'vue';
import { RouterLink } from 'vue-router';
import FileRenamePanel from '../components/library/FileRenamePanel.vue';
import LibraryBulkBar from '../components/library/LibraryBulkBar.vue';
import LibraryCollection from '../components/library/LibraryCollection.vue';
import LibraryDetailsDrawer from '../components/library/LibraryDetailsDrawer.vue';
import LibraryFilters from '../components/library/LibraryFilters.vue';
import LibraryTrashDrawer from '../components/library/LibraryTrashDrawer.vue';
import MovieCardForm from '../components/library/MovieCardForm.vue';
import TmdbPanel from '../components/library/TmdbPanel.vue';
import { useLibraryCollection } from '../composables/useLibraryCollection';
import { useLibraryData } from '../composables/useLibraryData';
import { useLibraryDetails } from '../composables/useLibraryDetails';
import { useLibraryTrash } from '../composables/useLibraryTrash';
import { formatDate } from '../lib/libraryFormat';

const fileOperationRunning = ref(false);
const {
  error,
  library,
  loading,
  replaceFile,
  replaceMovie,
  refreshLibrary,
  refreshTrash,
  scanLibrary,
  scanRunning,
  startingScan,
  statusText,
  trash,
} = useLibraryData();
const collection = useLibraryCollection(library);
const {
  closeLibrarySelection,
  filteredFiles,
  hasMoreFiles,
  librarySelectionMode,
  loadMoreSentinel,
  query,
  selectedLibraryCount,
  selectedLibraryIds,
  setViewMode,
  sort,
  statusFilter,
  toggleAllFilteredFiles,
  toggleLibrarySelection,
  viewMode,
  visibleCount,
  visibleFiles,
} = collection;
const {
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
} = useLibraryDetails({
  error,
  fileOperationRunning,
  library,
  replaceFile,
  replaceMovie,
});
const {
  deleteSelectedTrashItems,
  deleteTrashItem,
  moveSelectedFileToTrash,
  moveSelectedFilesToTrash,
  restoreTrashItem,
  selectedTrashCount,
  selectedTrashIds,
  toggleAllTrashItems,
  toggleTrashSelection,
  trashOpen,
} = useLibraryTrash({
  closeDetails,
  closeLibrarySelection,
  error,
  fileOperationRunning,
  library,
  refreshLibrary,
  refreshTrash,
  selectedFile,
  selectedLibraryIds,
  trash,
});

onMounted(() => {
  void refreshLibrary();
  void refreshTrash();
});
</script>

<template>
  <section>
    <div class="page-heading library-heading">
      <div>
        <h1>Библиотека</h1>
      </div>
      <RouterLink
        v-if="!library.mediaConfigured"
        class="scan-button"
        to="/settings"
      >
        <FolderOpen :size="17" />
        Настроить медиатеку
      </RouterLink>
      <button
        v-else
        class="scan-button"
        :disabled="scanRunning || startingScan"
        type="button"
        @click="scanLibrary"
      >
        <LoaderCircle
          v-if="scanRunning || startingScan"
          class="is-spinning"
          :size="17"
        />
        <RefreshCw
          v-else
          :size="17"
        />
        {{ scanRunning ? 'Сканирование…' : 'Сканировать' }}
      </button>
    </div>

    <div class="library-summary">
      <div>
        <strong>{{ statusText }}</strong>
        <span v-if="library.scan?.completedAt">
          Последнее сканирование {{ formatDate(library.scan.completedAt) }}
        </span>
      </div>
      <CheckCircle2
        v-if="library.scan?.status === 'completed'"
        class="library-summary-status status-ok"
        :size="22"
      />
      <AlertTriangle
        v-else-if="
          library.scan?.status === 'failed' ||
          library.scan?.status === 'completed_with_errors'
        "
        class="library-summary-status status-error"
        :size="22"
      />
    </div>

    <div
      v-if="error"
      class="library-alert"
      role="alert"
    >
      <AlertTriangle :size="18" />
      {{ error }}
    </div>

    <div
      v-if="library.scan?.errors.length"
      class="scan-errors"
    >
      <strong>Не удалось прочитать некоторые пути</strong>
      <ul>
        <li
          v-for="scanError in library.scan.errors"
          :key="`${scanError.relativePath}:${scanError.code}`"
        >
          <code>{{ scanError.relativePath }}</code>
          <span>{{ scanError.message }}</span>
        </li>
      </ul>
    </div>

    <LibraryFilters
      v-model:query="query"
      v-model:sort="sort"
      v-model:status-filter="statusFilter"
    />

    <div class="section-heading">
      <div>
        <h2>Ваша коллекция</h2>
        <span>{{ filteredFiles.length }} из {{ library.files.length }}</span>
      </div>
      <button
        class="trash-open-button"
        type="button"
        @click="trashOpen = true"
      >
        <Trash2 :size="15" />
        Корзина
        <span>{{ trash.files.length }}</span>
      </button>
      <button
        class="library-select-button"
        :aria-pressed="librarySelectionMode"
        type="button"
        @click="
          librarySelectionMode
            ? closeLibrarySelection()
            : (librarySelectionMode = true)
        "
      >
        <CheckCircle2 :size="15" />
        {{ librarySelectionMode ? 'Отменить выбор' : 'Выбрать фильмы' }}
      </button>
      <div
        aria-label="Вид библиотеки"
        class="view-switcher"
        role="group"
      >
        <button
          aria-label="Показывать карточками"
          :aria-pressed="viewMode === 'cards'"
          class="view-switcher-button"
          :class="{ 'is-active': viewMode === 'cards' }"
          type="button"
          @click="setViewMode('cards')"
        >
          <Grid2X2 :size="16" />
          Карточки
        </button>
        <button
          aria-label="Показывать таблицей"
          :aria-pressed="viewMode === 'table'"
          class="view-switcher-button"
          :class="{ 'is-active': viewMode === 'table' }"
          type="button"
          @click="setViewMode('table')"
        >
          <List :size="17" />
          Таблица
        </button>
      </div>
    </div>

    <LibraryBulkBar
      v-if="librarySelectionMode"
      :operation-running="fileOperationRunning"
      :selected-count="selectedLibraryCount"
      @move-to-trash="moveSelectedFilesToTrash"
      @toggle-all="toggleAllFilteredFiles"
    />

    <div
      v-if="loading"
      class="empty-state"
    >
      <LoaderCircle
        class="is-spinning empty-loader"
        :size="28"
      />
      <h3>Загружаем библиотеку</h3>
    </div>

    <div
      v-else-if="!library.mediaConfigured"
      class="empty-state"
    >
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Каталог медиатеки не настроен</h3>
      <p>Укажите доступный каталог, прежде чем запускать сканирование.</p>
      <RouterLink
        class="secondary-link"
        to="/settings"
      >
        Перейти в настройки
      </RouterLink>
    </div>

    <div
      v-else-if="library.files.length === 0"
      class="empty-state"
    >
      <div class="empty-icon">
        <FolderOpen :size="27" />
      </div>
      <h3>Видеофайлы пока не найдены</h3>
      <p>
        Разместите фильм как
        <code>Original Title (Year)/Original Title (Year).ext</code>
        и запустите сканирование.
      </p>
    </div>

    <div
      v-else-if="filteredFiles.length === 0"
      class="empty-state"
    >
      <div class="empty-icon">
        <FileQuestion :size="27" />
      </div>
      <h3>Ничего не найдено</h3>
      <p>Измените запрос или выбранный фильтр.</p>
    </div>

    <LibraryCollection
      v-else
      :files="visibleFiles"
      :selected-ids="selectedLibraryIds"
      :selection-mode="librarySelectionMode"
      :view-mode="viewMode"
      @select="selectFile"
      @toggle-selection="toggleLibrarySelection"
    />

    <div
      v-if="hasMoreFiles"
      :key="visibleCount"
      ref="loadMoreSentinel"
      aria-live="polite"
      class="library-load-sentinel"
    >
      <LoaderCircle
        class="is-spinning"
        :size="18"
      />
      <span>
        Показано {{ visibleFiles.length }} из {{ filteredFiles.length }}
      </span>
    </div>

    <LibraryDetailsDrawer
      v-if="selectedFile"
      :file="selectedFile"
      @close="closeDetails"
    >
      <template #default="{ file }">
        <MovieCardForm
          v-model:imdb-id="movieForm.imdbId"
          v-model:original-title="movieForm.originalTitle"
          v-model:release-year="movieForm.releaseYear"
          v-model:tmdb-id="movieForm.tmdbId"
          :saving="savingMovie"
          @submit="submitMovie"
        />

        <FileRenamePanel
          v-if="file.movie"
          :operation-running="fileOperationRunning"
          :preview="renamePreview"
          @apply="applyRename"
          @move-to-trash="moveSelectedFileToTrash"
          @preview="previewRename"
        />

        <TmdbPanel
          :candidates="tmdbCandidates"
          :configured="library.tmdbConfigured"
          :movie="file.movie"
          :searching="tmdbSearching"
          @search="searchTmdb"
          @select="chooseTmdbCandidate"
        />
      </template>
    </LibraryDetailsDrawer>

    <LibraryTrashDrawer
      v-if="trashOpen"
      :operation-running="fileOperationRunning"
      :selected-count="selectedTrashCount"
      :selected-ids="selectedTrashIds"
      :trash="trash"
      @close="trashOpen = false"
      @delete="deleteTrashItem"
      @delete-selected="deleteSelectedTrashItems"
      @restore="restoreTrashItem"
      @toggle-all="toggleAllTrashItems"
      @toggle-selection="toggleTrashSelection"
    />
  </section>
</template>
