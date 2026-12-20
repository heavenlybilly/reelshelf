<script lang="ts" setup>
import { Search } from 'lucide-vue-next';
import type {
  LibraryFilter,
  LibrarySort,
} from '../../composables/useLibraryCollection';

const query = defineModel<string>('query', {
  required: true,
});
const statusFilter = defineModel<LibraryFilter>('statusFilter', {
  required: true,
});
const sort = defineModel<LibrarySort>('sort', {
  required: true,
});
</script>

<template>
  <div class="library-toolbar">
    <label class="library-search">
      <Search :size="16" />
      <span class="visually-hidden">Поиск по библиотеке</span>
      <input
        v-model="query"
        placeholder="Название или имя файла"
        type="search"
      />
    </label>
    <label>
      <span>Состояние</span>
      <select v-model="statusFilter">
        <option value="all">Все файлы</option>
        <option value="valid">Корректная структура</option>
        <option value="needs_organization">Требуют организации</option>
        <option value="matched">Есть карточка фильма</option>
        <option value="unmatched">Без карточки фильма</option>
      </select>
    </label>
    <label>
      <span>Сортировка</span>
      <select v-model="sort">
        <option value="title">По названию</option>
        <option value="size">По размеру</option>
        <option value="modified">По дате изменения</option>
      </select>
    </label>
  </div>
</template>
