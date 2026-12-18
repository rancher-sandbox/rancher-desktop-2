// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

import { jest } from '@jest/globals';
import { enableAutoUnmount, flushPromises, shallowMount } from '@vue/test-utils';
import _ from 'lodash';
import { computed, nextTick, reactive, ref } from 'vue';
import { createStore } from 'vuex';

import mockModules from '@pkg/utils/testUtils/mockModules';
import { switchableT, t } from '@pkg/utils/testUtils/translations';

// Reactive, so that changing `query.path` fires the page's path watcher.
const mockRoute = reactive<{ params: Record<string, string>, query: Record<string, unknown> }>({ params: {}, query: {} });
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
    state:   { 'container-engine': { volumes: volumes.map(v => _.defaultsDeep(v, { metadata: { uid: v.metadata.name } })) } },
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

/** A successful listing response containing one file per given name. */
function listing(...names: string[]) {
  const items = names.map(name => ({
    name, path: name, permissions: '-rw-r--r--', owner: 'root', group: 'root', size: 1, modified: '2024-01-02T03:04:05Z', isDirectory: false,
  }));

  return { ok: true, json: () => Promise.resolve({ items }) } as Response;
}

// Every mounted page also reacts to `mockVolumesURL`, so unmount between tests.
enableAutoUnmount(afterEach);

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
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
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
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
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
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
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
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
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
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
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
      expect(String(url)).toBe('http://test.invalid/passthrough/example/volumes/data/files/');

      return Promise.resolve({ ok: true, json: () => Promise.resolve(response) } as Response);
    });

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    expect(wrapper.find('.banner').exists()).toBe(false);
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('rows')).toEqual(
      entries.map(entry => ({ ...entry, modified: new Date(entry.modified) })),
    );
  });

  it('ignores a stale response after a newer request completes', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/a/volumes/';
    const pending: ((r: Response) => void)[] = [];
    jest.spyOn(global, 'fetch').mockImplementation(() => new Promise(resolve => pending.push(resolve)));

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await nextTick();
    // A new passthrough URL starts a second listing while the first is pending.
    mockVolumesURL.value = 'http://test.invalid/passthrough/b/volumes/';
    await nextTick();
    expect(pending).toHaveLength(2);

    pending[1](listing('new.txt'));
    await flushPromises();
    pending[0](listing('old.txt'));
    await flushPromises();

    expect(wrapper.getComponent({ name: 'SortableTable' }).props('rows'))
      .toEqual([expect.objectContaining({ name: 'new.txt' })]);
  });

  it('ignores a stale failure after a newer request succeeded', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/a/volumes/';
    const pending: { resolve: (r: Response) => void, reject: (e: Error) => void }[] = [];
    jest.spyOn(global, 'fetch').mockImplementation(() => new Promise((resolve, reject) => pending.push({ resolve, reject })));
    jest.spyOn(console, 'error').mockImplementation(() => {});

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await nextTick();
    mockVolumesURL.value = 'http://test.invalid/passthrough/b/volumes/';
    await nextTick();
    expect(pending).toHaveLength(2);

    pending[1].resolve(listing('new.txt'));
    await flushPromises();
    pending[0].reject(new Error('aborted'));
    await flushPromises();

    expect(wrapper.find('.banner').exists()).toBe(false);
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('rows'))
      .toEqual([expect.objectContaining({ name: 'new.txt' })]);
  });

  it('discards a listing that finishes after the volume disappeared', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
    let finish: (r: Response) => void = () => {};
    jest.spyOn(global, 'fetch').mockImplementation(() => new Promise(resolve => {
      finish = resolve;
    }));

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await flushPromises();

    (wrapper.vm).$store.state['container-engine'].volumes.splice(0);
    await flushPromises();
    finish(listing('late.txt'));
    await flushPromises();

    expect(wrapper.find('.banner').text()).toContain(t('volumes.files.volumeNotFound', { name: 'data' }));
  });

  it('clears an earlier error when the path changes', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
    const fetchSpy = jest.spyOn(global, 'fetch');
    fetchSpy.mockClear();
    fetchSpy
      .mockResolvedValueOnce({
        ok: false, status: 500, statusText: 'Internal Server Error', text: () => Promise.resolve('boom'),
      } as Response)
      .mockReturnValue(new Promise(() => {}));
    jest.spyOn(console, 'error').mockImplementation(() => {});

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await flushPromises();
    expect(wrapper.find('.banner').exists()).toBe(true);

    mockRoute.query = { path: 'sub' };
    await flushPromises();

    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(String(fetchSpy.mock.calls[1][0])).toBe('http://test.invalid/passthrough/example/volumes/data/files/sub');
    expect(wrapper.find('.banner').exists()).toBe(false);
    expect(wrapper.findComponent({ name: 'LoadingIndicator' }).exists()).toBe(true);
  });

  it('clears an earlier error after a refresh succeeds', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/a/volumes/';
    jest.spyOn(global, 'fetch')
      .mockResolvedValueOnce({
        ok: false, status: 500, statusText: 'Internal Server Error', text: () => Promise.resolve('boom'),
      } as Response)
      .mockResolvedValue(listing('x.txt'));

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await flushPromises();
    expect(wrapper.find('.banner').exists()).toBe(true);

    // The 30 second interval refreshes the listing.
    jest.advanceTimersByTime(30_000);
    await flushPromises();
    expect(wrapper.find('.banner').exists()).toBe(false);
    expect(wrapper.getComponent({ name: 'SortableTable' }).props('rows')).toHaveLength(1);
  });

  it('cuts a long error text to 256 characters', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
    jest.spyOn(global, 'fetch').mockResolvedValue({
      ok:         false,
      status:     500,
      statusText: 'Internal Server Error',
      text:       () => Promise.resolve('x'.repeat(300)),
    } as Response);

    const wrapper = mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);

    await flushPromises();
    const text = wrapper.find('.banner').text();

    expect(text).toContain(t('volumes.files.listError', { error: `500 Internal Server Error: ${ 'x'.repeat(256) }` }));
    expect(text).not.toContain('x'.repeat(257));
  });

  it('does not start a refresh while a listing is still running', async() => {
    mockVolumesURL.value = 'http://test.invalid/passthrough/example/volumes/';
    const fetchSpy = jest.spyOn(global, 'fetch');

    fetchSpy.mockClear();
    fetchSpy.mockResolvedValueOnce(listing('x.txt')).mockReturnValue(new Promise(() => {}));
    mountPage('data', t, [{ metadata: { name: 'data' }, status: { name: 'data' } }]);
    await flushPromises();
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    // The first refresh never completes, so the second tick must not fetch.
    jest.advanceTimersByTime(30_000);
    jest.advanceTimersByTime(30_000);
    await flushPromises();
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });
});
