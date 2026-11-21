import { mount, RouterLinkStub } from '@vue/test-utils';
import { expect, it } from 'vitest';
import LibraryView from './LibraryView.vue';

it('clearly communicates the unconfigured library', () => {
  expect(
    mount(LibraryView, {
      global: {
        stubs: {
          RouterLink: RouterLinkStub,
        },
      },
    }).text(),
  ).toContain('Библиотека ещё не подключена');
});
