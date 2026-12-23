<script lang="ts" setup>
import { computed, ref, watch } from 'vue';
import type {
  DownloadedFile,
  FileImportJob,
  DownloadedFileOperation,
  DownloadedFileTrashEntry,
} from '@reelshelf/contracts';
import { FolderDown, RefreshCw, Search, Trash2 } from 'lucide-vue-next';
import { useImportJobs } from '@/composables/useImportJobs';
import { isActiveImport } from '@/lib/fileImportFormatting';
import FileImportDrawer from '@/components/fileImports/FileImportDrawer.vue';
import ImportJobList from '@/components/fileImports/ImportJobList.vue';
import ImportJobDrawer from '@/components/fileImports/ImportJobDrawer.vue';
import { useDownloadedFiles } from '@/composables/useDownloadedFiles';
import DownloadedFileList from '@/components/downloadedFiles/DownloadedFileList.vue';
import DownloadedTrashList from '@/components/downloadedFiles/DownloadedTrashList.vue';
import DownloadedOperationDrawer from '@/components/downloadedFiles/DownloadedOperationDrawer.vue';
import DownloadScanStatus from '@/components/downloadedFiles/DownloadScanStatus.vue';
import DownloadedBatchDrawer from '@/components/downloadedFiles/DownloadedBatchDrawer.vue';
import {
  batchEligible,
  batchLimit,
  type BatchAction,
  type BatchFile,
} from '@/lib/downloadedBatch';

const {
  tab,
  state,
  trash,
  filters,
  appliedQuery,
  loading,
  refreshing,
  scanStarting,
  error,
  scanError,
  refresh,
  applyFilters,
  selectTab,
  changePage,
  scan,
} = useDownloadedFiles();
const imports = useImportJobs();
const checkedIds = ref<number[]>([]);
const batch = ref<{ action: BatchAction; files: BatchFile[] } | null>(null);
const batchCurrent = computed<BatchFile[]>(
  () => (tab.value === 'files' ? state.value?.files : trash.value?.files) ?? [],
);
const checkedFiles = computed(() =>
  batchCurrent.value.filter((file) => checkedIds.value.includes(file.id)),
);
const eligibleIds = computed(() =>
  batchCurrent.value
    .filter((file) =>
      (['import', 'trash', 'delete'] as const).some((action) =>
        batchEligible(file, action, imports.activeBySource.value),
      ),
    )
    .map((file) => file.id),
);
function toggleChecked(id: number): void {
  if (checkedIds.value.includes(id)) {
    checkedIds.value = checkedIds.value.filter((value) => value !== id);
  } else if (
    checkedIds.value.length < batchLimit &&
    eligibleIds.value.includes(id) &&
    !error.value
  ) {
    checkedIds.value = [...checkedIds.value, id];
  }
}
function canBatch(action: BatchAction): boolean {
  return (
    !error.value &&
    !loading.value &&
    checkedFiles.value.length > 0 &&
    checkedFiles.value.length === checkedIds.value.length &&
    checkedFiles.value.every((file) =>
      batchEligible(file, action, imports.activeBySource.value),
    )
  );
}
function openBatch(action: BatchAction): void {
  if (canBatch(action)) {
    batch.value = {
      action,
      files: checkedFiles.value.map((file) => ({
        ...file,
      })),
    };
  }
}
function batchFinished(ids: number[]): void {
  checkedIds.value = checkedIds.value.filter((id) => !ids.includes(id));
}
watch(
  [
    tab,
    appliedQuery,
    () => filters.fileType,
    () => filters.completeness,
    () => filters.sort,
    () => state.value?.offset,
  ],
  () => {
    checkedIds.value = [];
  },
);
watch(eligibleIds, (ids) => {
  checkedIds.value = checkedIds.value.filter((id) => ids.includes(id));
});
const importFile = ref<DownloadedFile | null>(null);
const importJobId = ref<number | null>(null);
const currentImportFile = computed(() =>
  state.value?.files.find((file) => file.id === importFile.value?.id),
);
const importFileChanged = computed(() =>
  Boolean(
    importFile.value &&
    currentImportFile.value &&
    (importFile.value.version !== currentImportFile.value.version ||
      importFile.value.relativePath !== currentImportFile.value.relativePath ||
      importFile.value.sizeBytes !== currentImportFile.value.sizeBytes ||
      importFile.value.completeness !== currentImportFile.value.completeness),
  ),
);
const visibleImports = computed(() => [
  ...imports.jobs.value.filter(isActiveImport),
  ...imports.jobs.value.filter((job) => !isActiveImport(job)).slice(0, 2),
]);
watch(imports.jobs, (jobs, previous) => {
  if (
    jobs.some(
      (job) =>
        job.state === 'completed' &&
        previous.some((old) => old.id === job.id && old.state !== 'completed'),
    )
  ) {
    void refresh(true);
  }
});
function openImport(file: DownloadedFile): void {
  feedback.value = '';
  actionError.value = '';
  importFile.value = file;
}
function importQueued(job: FileImportJob): void {
  importFile.value = null;
  feedback.value = 'Импорт поставлен в очередь.';
  actionError.value = '';
  imports.update(job);
  void refresh(true);
}
function importFailed(message: string): void {
  actionError.value = message;
  void imports.refresh(true);
  void refresh(true);
}
function importChanged(job: FileImportJob): void {
  imports.update(job);
  void refresh(true);
}
const selection = ref<{
  id: number;
  operation: DownloadedFileOperation;
} | null>(null);
const selectedFile = computed(() => {
  const files = tab.value === 'files' ? state.value?.files : trash.value?.files;

  return files?.find((file) => file.id === selection.value?.id);
});
watch(selectedFile, (file) => {
  if (!file) {
    selection.value = null;
  }
});
const feedback = ref('');
const actionError = ref('');
const hasFilters = computed(() =>
  Boolean(appliedQuery.value || filters.fileType || filters.completeness),
);
function openOperation(
  file: DownloadedFile | DownloadedFileTrashEntry,
  operation: DownloadedFileOperation,
): void {
  feedback.value = '';
  actionError.value = '';
  selection.value = {
    id: file.id,
    operation,
  };
}
function completed(): void {
  const labels: Record<DownloadedFileOperation, string> = {
    rename: 'Файл переименован.',
    trash: 'Файл перемещён в корзину.',
    restore: 'Файл восстановлен.',
    delete: 'Файл удалён.',
  };

  if (selection.value) {
    feedback.value = labels[selection.value.operation];
  }
  actionError.value = '';
  selection.value = null;
  void refresh(true);
}
function failed(message: string): void {
  actionError.value = message;
  void refresh(true);
}
function clearFilters(): void {
  filters.query = '';
  filters.fileType = '';
  filters.completeness = '';
  filters.sort = 'name';
  applyFilters();
}
</script>

<template>
  <section>
    <div class="page-heading downloads-heading">
      <h1>Скачанные файлы</h1>
      <div class="downloads-heading-actions downloaded-heading-actions">
        <button
          class="downloads-refresh"
          type="button"
          aria-label="Обновить список файлов"
          :disabled="refreshing"
          @click="refresh(true)"
        >
          <RefreshCw
            :size="17"
            :class="{ 'is-spinning': refreshing }"
          />
        </button>
        <button
          v-if="tab === 'files'"
          class="scan-button"
          type="button"
          :disabled="
            !state?.downloadsConfigured ||
            scanStarting ||
            state.scan?.status === 'running'
          "
          @click="scan"
        >
          <Search :size="17" />
          {{
            scanStarting || state?.scan?.status === 'running'
              ? 'Сканирование…'
              : 'Сканировать'
          }}
        </button>
      </div>
    </div>
    <div
      class="downloaded-tabs"
      aria-label="Файловый каталог"
    >
      <button
        type="button"
        :aria-pressed="tab === 'files'"
        :class="{ 'is-active': tab === 'files' }"
        @click="selectTab('files')"
      >
        <FolderDown :size="17" />
        Файлы
      </button>
      <button
        type="button"
        :aria-pressed="tab === 'trash'"
        :class="{ 'is-active': tab === 'trash' }"
        @click="selectTab('trash')"
      >
        <Trash2 :size="17" />
        Корзина
        <span v-if="tab === 'trash' && trash">{{ trash.files.length }}</span>
      </button>
    </div>
    <p
      v-if="actionError"
      class="form-message form-message--error"
      role="alert"
    >
      {{ actionError }}
    </p>
    <p
      v-else-if="feedback"
      class="torrent-feedback"
      role="status"
    >
      {{ feedback }}
    </p>
    <p
      v-if="error"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }}
      <span v-if="state || trash">
        Показано последнее полученное состояние.
      </span>
    </p>
    <div
      v-if="checkedIds.length"
      class="downloaded-batch-toolbar"
      aria-label="Пакетные действия"
    >
      <span>Выбрано {{ checkedIds.length }} из {{ batchLimit }}</span>
      <button
        v-if="tab === 'files'"
        type="button"
        class="secondary-button"
        :disabled="!canBatch('import')"
        @click="openBatch('import')"
      >
        Импортировать выбранные
      </button>
      <button
        v-if="tab === 'files'"
        type="button"
        class="secondary-button"
        :disabled="!canBatch('trash')"
        @click="openBatch('trash')"
      >
        В корзину выбранные
      </button>
      <button
        v-if="tab === 'trash'"
        type="button"
        class="torrent-danger-button"
        :disabled="!canBatch('delete')"
        @click="openBatch('delete')"
      >
        Удалить выбранные навсегда
      </button>
      <button
        type="button"
        class="secondary-button"
        @click="checkedIds = []"
      >
        Снять выбор
      </button>
    </div>
    <template v-if="tab === 'files'">
      <p
        v-if="scanError"
        class="form-message form-message--error"
        role="alert"
      >
        {{ scanError }}
      </p>
      <DownloadScanStatus
        v-if="state?.scan"
        :scan="state.scan"
      />
      <ImportJobList
        :jobs="visibleImports"
        :error="imports.error.value"
        :history-link="true"
        @details="importJobId = $event"
      />
      <form
        class="downloaded-filters"
        @submit.prevent="applyFilters"
      >
        <label class="downloaded-filter-search">
          <span>Поиск</span>
          <input
            v-model="filters.query"
            type="search"
            maxlength="200"
            placeholder="Имя, путь или комментарий"
          />
        </label>
        <button
          type="submit"
          class="secondary-button"
        >
          <Search :size="16" />
          Найти
        </button>
        <label>
          <span>Тип файла</span>
          <select
            v-model="filters.fileType"
            @change="applyFilters"
          >
            <option value="">Все типы</option>
            <option value="video">Видео</option>
            <option value="other">Другие файлы</option>
            <option value="directory">Каталоги</option>
          </select>
        </label>
        <label>
          <span>Полнота</span>
          <select
            v-model="filters.completeness"
            @change="applyFilters"
          >
            <option value="">Все состояния</option>
            <option value="confirmed_complete">Скачан полностью</option>
            <option value="known_partial">Неполный</option>
            <option value="unverified">Не подтверждён</option>
          </select>
        </label>
        <label>
          <span>Сортировка</span>
          <select
            v-model="filters.sort"
            @change="applyFilters"
          >
            <option value="name">По пути (А–Я)</option>
            <option value="name_desc">По пути (Я–А)</option>
            <option value="size_desc">Сначала большие</option>
            <option value="size_asc">Сначала маленькие</option>
            <option value="modified_desc">Сначала новые</option>
            <option value="modified_asc">Сначала старые</option>
          </select>
        </label>
        <button
          v-if="hasFilters || filters.sort !== 'name'"
          class="secondary-button"
          type="button"
          @click="clearFilters"
        >
          Сбросить
        </button>
      </form>
      <div
        v-if="loading"
        class="empty-state"
        role="status"
      >
        Получаем файлы…
      </div>
      <div
        v-else-if="!state"
        class="empty-state"
      >
        <h3>Не удалось получить файлы</h3>
        <button
          class="secondary-button"
          type="button"
          @click="refresh(true)"
        >
          Повторить
        </button>
      </div>
      <div
        v-else-if="!state.downloadsConfigured"
        class="empty-state"
      >
        <h3>Каталог загрузок не настроен</h3>
        <RouterLink
          class="secondary-button"
          to="/settings"
        >
          Настройки
        </RouterLink>
      </div>
      <div
        v-else-if="!state.files.length"
        class="empty-state"
      >
        <FolderDown :size="28" />
        <h3>
          {{ hasFilters ? 'Ничего не найдено' : 'Скачанных файлов пока нет' }}
        </h3>
        <button
          v-if="hasFilters"
          type="button"
          class="secondary-button"
          @click="clearFilters"
        >
          Сбросить фильтры
        </button>
      </div>
      <template v-else>
        <DownloadedFileList
          :files="state.files"
          :imports="imports.activeBySource.value"
          :checked-ids="checkedIds"
          :eligible-ids="eligibleIds"
          :stale="Boolean(error)"
          @toggle="toggleChecked"
          @operation="openOperation"
          @import="openImport"
          @import-details="importJobId = $event"
        />
        <div class="torrent-page-controls">
          <button
            class="secondary-button"
            type="button"
            :disabled="loading || state.offset === 0"
            @click="changePage(-1)"
          >
            Назад
          </button>
          <span>
            {{ state.offset + 1 }}–{{ state.offset + state.files.length }} из
            {{ state.total }}
          </span>
          <button
            class="secondary-button"
            type="button"
            :disabled="loading || !state.hasMore"
            @click="changePage(1)"
          >
            Далее
          </button>
        </div>
      </template>
    </template>
    <template v-else>
      <div
        v-if="loading"
        class="empty-state"
        role="status"
      >
        Получаем корзину…
      </div>
      <div
        v-else-if="!trash"
        class="empty-state"
      >
        <h3>Не удалось получить корзину</h3>
        <button
          class="secondary-button"
          type="button"
          @click="refresh(true)"
        >
          Повторить
        </button>
      </div>
      <div
        v-else-if="!trash.files.length"
        class="empty-state"
      >
        <Trash2 :size="28" />
        <h3>Корзина пуста</h3>
      </div>
      <DownloadedTrashList
        v-else
        :files="trash.files"
        :checked-ids="checkedIds"
        :eligible-ids="eligibleIds"
        :stale="Boolean(error)"
        @toggle="toggleChecked"
        @operation="openOperation"
      />
    </template>
    <DownloadedBatchDrawer
      v-if="batch"
      :action="batch.action"
      :files="batch.files"
      :current="batchCurrent"
      :imports="imports.activeBySource.value"
      :stale="Boolean(error)"
      @close="batch = null"
      @queued="imports.update($event)"
      @finished="batchFinished"
      @changed="
        refresh(true);
        imports.refresh(true);
      "
    />
    <FileImportDrawer
      v-if="importFile"
      :key="importFile.id"
      :file="currentImportFile || importFile"
      :stale="
        Boolean(error) ||
        !currentImportFile ||
        importFileChanged ||
        imports.activeBySource.value.has(importFile.id)
      "
      @close="importFile = null"
      @queued="importQueued"
      @changed="refresh(true)"
      @failed="importFailed"
    />
    <ImportJobDrawer
      v-if="importJobId !== null"
      :id="importJobId"
      :key="importJobId"
      @close="importJobId = null"
      @changed="importChanged"
    />
    <DownloadedOperationDrawer
      v-if="selection && selectedFile"
      :key="`${selection.id}-${selection.operation}`"
      :file="selectedFile"
      :operation="selection.operation"
      :stale="Boolean(error)"
      @close="selection = null"
      @completed="completed"
      @changed="refresh(true)"
      @failed="failed"
    />
  </section>
</template>
