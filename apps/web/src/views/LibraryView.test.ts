import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, expect, it, vi } from 'vitest';
import LibraryView from './LibraryView.vue';

function mountLibrary() {
  return mount(LibraryView, {
    global: {
      stubs: {
        RouterLink: {
          template: '<a><slot /></a>',
        },
      },
    },
  });
}

afterEach(() => {
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

it('shows an empty library and offers manual scanning', async () => {
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValueOnce({
        json: async () => ({
          files: [],
          mediaConfigured: true,
          scan: null,
          tmdbConfigured: false,
        }),
        ok: true,
      })
      .mockResolvedValueOnce({
        json: async () => ({
          files: [],
        }),
        ok: true,
      }),
  );
  const wrapper = mountLibrary();
  await flushPromises();

  expect(wrapper.text()).toContain('Видеофайлы пока не найдены');
  expect(wrapper.get('button').text()).toContain('Сканировать');
});

it('renders real media returned by the library API', async () => {
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValueOnce({
        json: async () => ({
          files: [
            {
              displayName: 'Example Film',
              extension: '.mkv',
              id: 1,
              modifiedAt: '2026-11-21T10:00:00.000Z',
              movie: {
                backdropPath: null,
                id: 1,
                imdbId: null,
                localizedTitle: 'Пример фильма',
                metadataCheckedAt: null,
                metadataError: null,
                metadataMatchLocked: false,
                metadataMatchStatus: 'not_requested',
                originalLanguage: 'en',
                originalTitle: 'Example Film',
                overview: 'Описание фильма.',
                posterPath: '/example.jpg',
                releaseYear: 2024,
                runtimeMinutes: 122,
                tmdbId: null,
                voteAverage: 7.5,
              },
              originalFileName: 'Example Film (2024).mkv',
              relativePath: 'Movies/Example Film.mkv',
              sizeBytes: 2048,
              structureStatus: 'valid',
            },
          ],
          mediaConfigured: true,
          scan: null,
          tmdbConfigured: false,
        }),
        ok: true,
      })
      .mockResolvedValueOnce({
        json: async () => ({
          files: [],
        }),
        ok: true,
      }),
  );
  const wrapper = mountLibrary();
  await flushPromises();

  expect(wrapper.text()).toContain('Пример фильма');
  expect(
    wrapper.get<HTMLImageElement>('.movie-card img').attributes('src'),
  ).toBe('https://image.tmdb.org/t/p/w342/example.jpg');
  await wrapper.get('[aria-label="Показывать таблицей"]').trigger('click');
  expect(wrapper.get('.media-row').text()).toContain('Пример фильма');
  expect(wrapper.get('.media-row').text()).toContain('Example Film');
  expect(wrapper.get('.media-row').text()).toContain('2024');
  expect(wrapper.get('.media-row').text()).toContain('2 ч 2 мин');
  expect(wrapper.get('.media-row').text()).toContain('7.5');
  expect(wrapper.get('.media-row').text()).not.toContain(
    'Movies/Example Film.mkv',
  );
  await wrapper.get('.media-row').trigger('click');
  expect(wrapper.text()).toContain('Карточка фильма');
  expect(wrapper.get<HTMLInputElement>('#movie-title').element.value).toBe(
    'Example Film',
  );
});
