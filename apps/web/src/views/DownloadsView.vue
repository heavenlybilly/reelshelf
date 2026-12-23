<script lang="ts" setup>
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue';
import type { TorrentTask } from '@reelshelf/contracts';
import { useRoute } from 'vue-router';
import { Download, Plus, RefreshCw } from 'lucide-vue-next';
import { controlTorrentTask, type TorrentControl } from '@/api/torrents';
import { useTorrentTasks } from '@/composables/useTorrentTasks';
import TorrentAddDrawer from '@/components/torrents/TorrentAddDrawer.vue';
import TorrentTaskDrawer from '@/components/torrents/TorrentTaskDrawer.vue';
import TorrentTaskList from '@/components/torrents/TorrentTaskList.vue';

const { tasks, configured, loading, refreshing, error, refresh } =
  useTorrentTasks();
const pending = reactive(new Set<number>());
const actionError = ref('');
const feedback = ref('');
const addOpen = ref(false);
const selectedId = ref<number | null>(null);
const initialMode = ref<'details' | 'remove'>('details');
let disposed = false;
const selectedTask = computed(() =>
  tasks.value.find((task) => task.id === selectedId.value),
);

function openTask(task: TorrentTask, mode: 'details' | 'remove'): void {
  selectedId.value = task.id;
  initialMode.value = mode;
}

const route = useRoute();
const linkedTaskId = ref<number | null>(null);
watch(
  () => route.query.task,
  (value) => {
    const id = typeof value === 'string' ? Number(value) : 0;
    linkedTaskId.value = Number.isSafeInteger(id) && id > 0 ? id : null;
  },
  {
    immediate: true,
  },
);
watch(
  [linkedTaskId, tasks, loading, error, configured],
  () => {
    if (
      linkedTaskId.value === null ||
      loading.value ||
      error.value ||
      configured.value === null
    ) {
      return;
    }
    const task = tasks.value.find((item) => item.id === linkedTaskId.value);
    linkedTaskId.value = null;

    if (task) {
      openTask(task, 'details');
    } else {
      feedback.value =
        'Связанная задача отсутствует в списке текущих загрузок.';
    }
  },
  {
    immediate: true,
  },
);

async function control(
  task: TorrentTask,
  action: TorrentControl,
): Promise<void> {
  if (pending.has(task.id)) {
    return;
  }
  pending.add(task.id);
  actionError.value = '';
  feedback.value = '';

  try {
    await controlTorrentTask(task.id, task.revision, action);

    if (!disposed) {
      feedback.value = 'Команда принята.';
    }
  } catch (reason) {
    if (!disposed) {
      actionError.value =
        reason instanceof Error
          ? reason.message
          : 'Не удалось выполнить действие.';
    }
  } finally {
    pending.delete(task.id);

    if (!disposed) {
      await refresh(true);
    }
  }
}

function added(): void {
  addOpen.value = false;
  feedback.value = 'Загрузка добавлена.';
  void refresh(true);
}
function removed(): void {
  selectedId.value = null;
  feedback.value = 'Задача удалена.';
  void refresh(true);
}
onBeforeUnmount(() => {
  disposed = true;
});
</script>

<template>
  <section>
    <div class="page-heading downloads-heading">
      <div>
        <h1>Загрузки</h1>
        <RouterLink
          class="legacy-download-link"
          to="/downloads/legacy"
        >
          Прежние загрузки
        </RouterLink>
      </div>
      <div class="downloads-heading-actions">
        <button
          type="button"
          class="downloads-refresh"
          aria-label="Обновить список загрузок"
          :disabled="refreshing"
          @click="refresh(true)"
        >
          <RefreshCw
            :size="17"
            :class="{ 'is-spinning': refreshing }"
          />
        </button>
        <button
          type="button"
          class="scan-button downloads-add-button"
          :disabled="configured !== true || Boolean(error)"
          @click="addOpen = true"
        >
          <Plus :size="17" />
          Добавить загрузку
        </button>
      </div>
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
      v-if="error && tasks.length"
      class="form-message form-message--error"
      role="alert"
    >
      {{ error }} Показано последнее полученное состояние.
    </p>
    <div
      v-if="loading"
      class="empty-state download-empty"
      role="status"
    >
      <RefreshCw
        class="is-spinning"
        :size="26"
      />
      <h3>Получаем список загрузок</h3>
    </div>
    <div
      v-else-if="error && !tasks.length"
      class="empty-state download-empty"
      role="alert"
    >
      <h3>Не удалось получить загрузки</h3>
      <p>{{ error }}</p>
      <button
        class="secondary-button"
        type="button"
        @click="refresh(true)"
      >
        Повторить
      </button>
    </div>
    <div
      v-else-if="configured === false"
      class="empty-state download-empty"
    >
      <h3>Transmission не настроен</h3>
      <p>Настройте подключение для управления загрузками.</p>
      <RouterLink
        class="secondary-button"
        to="/settings"
      >
        Настройки
      </RouterLink>
    </div>
    <div
      v-else-if="!tasks.length"
      class="empty-state download-empty"
    >
      <div class="empty-icon"><Download :size="28" /></div>
      <h3>Очередь пуста</h3>
      <button
        class="secondary-button"
        type="button"
        @click="addOpen = true"
      >
        <Plus :size="16" />
        Добавить загрузку
      </button>
    </div>
    <TorrentTaskList
      v-else
      :tasks="tasks"
      :pending="pending"
      :stale="Boolean(error)"
      @control="control"
      @details="openTask($event, 'details')"
      @remove="openTask($event, 'remove')"
    />
    <RouterLink
      class="legacy-download-link torrent-files-link"
      to="/downloaded-files"
    >
      Перейти к скачанным файлам
    </RouterLink>
    <TorrentAddDrawer
      v-if="addOpen"
      @close="addOpen = false"
      @added="added"
      @changed="refresh(true)"
    />
    <TorrentTaskDrawer
      v-if="selectedTask"
      :key="selectedTask.id"
      :task="selectedTask"
      :initial-mode="initialMode"
      @close="selectedId = null"
      @changed="refresh(true)"
      @removed="removed"
    />
  </section>
</template>
