// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

import { jest } from '@jest/globals';
import { shallowMount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { createMemoryHistory, createRouter, Router } from 'vue-router';
import { createStore, Store } from 'vuex';

import { switchableT, t } from '@pkg/utils/testUtils/translations';

const { default: VolumeFiles } = await import('@pkg/pages/volumes/files/_name.vue');

describe('volume files', () => {
  /**
   * Build a store with just enough of `container-engine` and `i18n` for the
   * component to mount.  `existingVolumes` lists the volume names that
   * `container-engine/currentNamespace`-less `volumes` state should report
   * as existing.
   */
  function makeStore(translate: typeof t, existingVolumes: string[] = []): Store<any> {
    return createStore({
      modules: {
        'container-engine': {
          namespaced: true,
          state:      () => ({ volumes: existingVolumes.map(name => ({ status: { name } })) }),
          getters:    { currentNamespace: () => undefined },
          actions:    {
            watchResources:   jest.fn(() => Promise.resolve()),
            unwatchResources: jest.fn(),
          },
        },
        page: {
          namespaced: true,
          actions:    { setHeader: jest.fn() },
        },
      },
      getters: { 'i18n/t': () => translate },
    });
  }

  /** Build a router with the single route the component needs. */
  function makeRouter(): Router {
    return createRouter({
      history: createMemoryHistory(),
      routes:  [
        { path: '/volumes/files/:name', component: VolumeFiles, name: 'volumes-files-name' },
      ],
    });
  }

  /** Mount the page for the given volume name, translating with the given t. */
  async function mountPage(name: string, translate: typeof t, existingVolumes: string[] = []) {
    const store = makeStore(translate, existingVolumes);
    const router = makeRouter();

    await router.push({ name: 'volumes-files-name', params: { name } });

    return shallowMount(VolumeFiles, {
      global: {
        plugins: [store, router],
        stubs:   { Banner: { template: '<div class="banner"><slot /></div>' } },
      },
    });
  }

  it('shows an error instead of loading forever for an invalid volume name', async() => {
    const wrapper = await mountPage('no/such volume', t);

    await nextTick();
    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.invalidVolumeName', { name: 'no/such volume' }));
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(false);
  });

  it('shows its error in the current locale', async() => {
    const { t: tt, switchLocale } = switchableT();
    const wrapper = await mountPage('no/such volume', tt);

    await switchLocale();
    expect(wrapper.text()).toContain(tt('volumes.files.invalidVolumeName', { name: 'no/such volume' }));
  });

  it('translates its headers after a locale switch', async() => {
    const { t: tt, switchLocale } = switchableT();
    // An existing volume with no `window.ddClient` available clears the
    // loading/error state without attempting to list files, so the file
    // table is shown instead of the loading indicator.
    const wrapper = await mountPage('data', tt, ['data']);

    await nextTick();
    await switchLocale();
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('headers'))
      .toContainEqual(expect.objectContaining({ label: tt('volumes.files.table.header.modified') }));
    wrapper.unmount();
  });
});
