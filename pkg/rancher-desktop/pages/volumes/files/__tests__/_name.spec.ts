// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

import { jest } from '@jest/globals';
import { flushPromises, shallowMount } from '@vue/test-utils';
import { computed, nextTick, ref } from 'vue';
import { createStore } from 'vuex';

import mockModules from '@pkg/utils/testUtils/mockModules';
import { switchableT, t } from '@pkg/utils/testUtils/translations';

const mockRoute = { params: {} as Record<string, string>, query: {} as Record<string, unknown> };
const mockRouter = { push: jest.fn() };
const mockVolumesURL = ref<string | undefined>(undefined);

mockModules({
  'vue-router': {
    useRoute:  () => mockRoute,
    useRouter: () => mockRouter,
  },
  '@pkg/composables/passthrough': { usePassthroughURL: () => computed(() => mockVolumesURL.value) },
});

const { default: VolumeFiles } = await import('@pkg/pages/volumes/files/_name.vue');

/** Build a store with just enough state/actions for VolumeFiles.vue to mount. */
function makeStore(translate: typeof t, volumes: { metadata: { name: string }, status: { name: string } }[] = []) {
  return createStore({
    state:   { 'container-engine': { volumes } },
    getters: {
      'i18n/t': () => translate,
    },
    actions: {
      'container-engine/watchResources':   () => Promise.resolve(),
      'container-engine/unwatchResources': () => Promise.resolve(),
      'page/setHeader':                    () => Promise.resolve(),
    },
  });
}

describe('volume files', () => {
  beforeEach(() => {
    // Ensure that we have an implementation of fetch so we can override it.
    global.fetch ??= jest.fn(() => Promise.reject(new Error('fetch not implemented')));
    jest.useFakeTimers();
  });
  afterEach(() => {
    mockVolumesURL.value = undefined;
    mockRouter.push.mockClear();
    jest.restoreAllMocks();
    jest.useRealTimers();
  });

  /** Mount the page for the given volume name, translating with the given t. */
  function mountPage(name: string, translate: typeof t, volumes: { metadata: { name: string }, status: { name: string } }[] = []) {
    mockRoute.params = { name };
    mockRoute.query = {};

    return shallowMount(VolumeFiles, {
      global: {
        plugins: [makeStore(translate, volumes)],
        stubs:   { Banner: { template: '<div class="banner"><slot /></div>' } },
      },
    });
  }

  it('shows an error instead of loading forever for an invalid volume name', async() => {
    const wrapper = mountPage('no/such volume', t);

    await flushPromises();
    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.invalidVolumeName', { name: 'no/such volume' }));
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(false);
  });

  it('shows its error in the current locale', async() => {
    const { t: tt, switchLocale } = switchableT();
    const wrapper = mountPage('no/such volume', tt);

    await switchLocale();
    expect(wrapper.text()).toContain(tt('volumes.files.invalidVolumeName', { name: 'no/such volume' }));
  });

  it('translates its headers after a locale switch', async() => {
    mockVolumesURL.value = 'http://localhost/passthrough/example/volumes/';
    jest.spyOn(global, 'fetch').mockResolvedValue({
      ok:   true,
      json: () => Promise.resolve({ items: [] }),
    } as Response);

    const { t: tt, switchLocale } = switchableT();
    const wrapper = mountPage('data', tt, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    await switchLocale();
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('headers'))
      .toContainEqual(expect.objectContaining({ label: tt('volumes.files.table.header.modified') }));
    wrapper.unmount();
  });

  it('shows an error when the volume does not exist', async() => {
    const wrapper = mountPage('data', t, []);

    await flushPromises();
    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.volumeNotFound', { name: 'data' }));
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(false);
  });

  it('shows an error when listing files fails', async() => {
    mockVolumesURL.value = 'http://localhost/passthrough/example/volumes/';
    jest.spyOn(global, 'fetch').mockResolvedValue({
      ok:         false,
      status:     500,
      statusText: 'Internal Server Error',
      text:       () => Promise.resolve('Some error text'),
    } as Response);

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    expect(wrapper.find('.banner').text())
      .toContain(t('volumes.files.listError', { error: '500 Internal Server Error: Some error text' }));
  });

  it('shows an error for a non-local volume', async() => {
    const driver = 'driver';
    mockVolumesURL.value = 'http://localhost/passthrough/example/volumes/';
    jest.spyOn(global, 'fetch').mockResolvedValue({
      ok:         true,
      status:     200,
      json:       () => Promise.resolve({ error: 'UNSUPPORTED_DRIVER', driver }),
    } as Response);

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.error.UNSUPPORTED_DRIVER', { name: 'data', driver }));
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(false);
  });

  it('shows an error for an unmounted volume', async() => {
    mockVolumesURL.value = 'http://localhost/passthrough/example/volumes/';
    jest.spyOn(global, 'fetch').mockResolvedValue({
      ok:         true,
      status:     200,
      json:       () => Promise.resolve({ error: 'NOT_MOUNTED' }),
    } as Response);

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.error.NOT_MOUNTED', { name: 'data' }));
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(false);
  });

  it('lists the files returned by the passthrough API', async() => {
    mockVolumesURL.value = 'http://localhost/passthrough/example/volumes/';
    const entries = [
      {
        name: 'some-file.txt', path: 'some-file.txt', permissions: '-rw-r--r--', owner: 'root', group: 'root', size: 1234, modified: '2024-01-02T03:04:05Z', isDirectory: false,
      },
      {
        name: 'some-dir', path: 'some-dir', permissions: 'drwxr-xr-x', owner: 'root', group: 'root', size: 4096, modified: '2024-01-02T03:04:05Z', isDirectory: true,
      },
    ];
    const response = { items: entries };

    jest.spyOn(global, 'fetch').mockImplementation((url: string | URL | Request) => {
      expect(String(url)).toBe('http://localhost/passthrough/example/volumes/data/files/');

      return Promise.resolve({ ok: true, json: () => Promise.resolve(response) } as Response);
    });

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    expect(wrapper.find('.banner').exists()).toBe(false);
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('rows')).toEqual(
      entries.map(entry => ({ ...entry, modified: new Date(entry.modified) })),
    );
  });
});
