import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, expect, it, vi } from 'vitest';
import LibraryView from './LibraryView.vue';

afterEach(() => {
  vi.unstubAllGlobals();
});

it('shows an empty library and offers manual scanning', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      json: async () => ({
        files: [],
        scan: null,
      }),
      ok: true,
    }),
  );
  const wrapper = mount(LibraryView);
  await flushPromises();

  expect(wrapper.text()).toContain('Видеофайлы пока не найдены');
  expect(wrapper.get('button').text()).toContain('Сканировать');
});

it('renders real media returned by the library API', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      json: async () => ({
        files: [
          {
            displayName: 'Example Film',
            id: 1,
            modifiedAt: '2026-11-21T10:00:00.000Z',
            relativePath: 'Movies/Example Film.mkv',
            sizeBytes: 2048,
          },
        ],
        scan: null,
      }),
      ok: true,
    }),
  );
  const wrapper = mount(LibraryView);
  await flushPromises();

  expect(wrapper.text()).toContain('Example Film');
  expect(wrapper.text()).toContain('Movies/Example Film.mkv');
  expect(wrapper.text()).toContain('2.0 КБ');
});
