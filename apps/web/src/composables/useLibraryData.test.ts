import { flushPromises, mount } from '@vue/test-utils';
import { defineComponent } from 'vue';
import { afterEach, expect, it, vi } from 'vitest';
import { useLibraryData } from './useLibraryData';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('does not schedule polling when a pending refresh resolves after unmount', async () => {
  vi.useFakeTimers();
  let resolveLibraryResponse: (response: unknown) => void = () => {};
  const libraryResponse = new Promise((resolve) => {
    resolveLibraryResponse = resolve;
  });
  const fetchMock = vi.fn().mockReturnValueOnce(libraryResponse);
  vi.stubGlobal('fetch', fetchMock);

  const holder: {
    data: ReturnType<typeof useLibraryData> | null;
  } = {
    data: null,
  };
  const wrapper = mount(
    defineComponent({
      setup() {
        holder.data = useLibraryData();

        return () => null;
      },
    }),
  );
  const data = holder.data;

  if (!data) {
    throw new Error('useLibraryData was not initialized.');
  }

  const refresh = data.refreshLibrary();
  await flushPromises();
  expect(fetchMock).toHaveBeenCalledTimes(1);

  wrapper.unmount();
  resolveLibraryResponse({
    json: async () => ({
      files: [],
      mediaConfigured: true,
      scan: {
        addedFiles: 0,
        changedFiles: 0,
        completedAt: null,
        discoveredFiles: 0,
        errorCount: 0,
        errorMessage: null,
        errors: [],
        id: 1,
        removedFiles: 0,
        startedAt: '2026-12-20T10:00:00.000Z',
        status: 'running',
        trigger: 'manual',
      },
      tmdbConfigured: false,
    }),
    ok: true,
  });
  await refresh;
  await flushPromises();
  await vi.advanceTimersByTimeAsync(2000);
  await flushPromises();

  expect(fetchMock).toHaveBeenCalledTimes(1);
});
