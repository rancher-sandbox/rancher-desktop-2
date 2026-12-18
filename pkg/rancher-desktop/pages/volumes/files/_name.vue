<!--
  - SPDX-License-Identifier: Apache-2.0
  - SPDX-FileCopyrightText: SUSE LLC
  - SPDX-FileCopyrightText: The Rancher Desktop Authors
  -->
<template>
  <div class="volume-files">
    <div class="volume-info">
      <span class="volume-name">{{ displayName }}</span>
      <badge-state
        v-if="allVolumes"
        :color="!volumeMissing ? 'bg-success' : 'bg-darker'"
        :label="!volumeMissing ? t('volumes.files.available') : t('volumes.files.notFound')"
      />
    </div>

    <div class="path-breadcrumb">
      <span
        class="breadcrumb-item"
        data-breadcrumb-path=""
        @click="navigateToPath('')"
      >
        <i class="icon icon-folder-open" />{{ t('volumes.files.root') }}</span>
      <template
        v-for="(segment, index) in pathSegments"
        :key="`path-${index}`"
      >
        <span class="breadcrumb-separator">/</span>
        <span
          class="breadcrumb-item"
          :class="{ 'is-current': index === pathSegments.length - 1 }"
          :data-breadcrumb-path="getPathUpTo(index)"
          @click="index < pathSegments.length - 1 ? navigateToPath(getPathUpTo(index)) : null"
        >
          {{ segment }}
        </span>
      </template>
    </div>

    <banner
      v-if="error"
      class="content-state"
      color="error"
    >
      <span class="icon icon-info-circle icon-lg" />
      {{ errorText }}
    </banner>

    <loading-indicator
      v-else-if="files === undefined"
      class="content-state"
    >
      {{ t('volumes.files.loading') }}
    </loading-indicator>

    <div
      v-else
      class="file-browser"
    >
      <sortable-table
        :headers="headers"
        :paging="false"
        :row-actions="false"
        :rows="files"
        :search="false"
        :table-actions="false"
        class="files-table"
        key-field="path"
        no-rows-key="volumes.files.noFiles"
      >
        <template #col:name="{ row }">
          <td>
            <span
              :class="{ 'is-directory': row.isDirectory, 'is-clickable': row.isDirectory }"
              class="file-name"
              @click="row.isDirectory ? navigateToPath(row.path) : null"
            >
              <i
                :class="getFileIcon(row)"
                class="file-icon"
              />
              {{ row.name }}
            </span>
          </td>
        </template>
        <template #col:size="{ row }">
          <td>{{ row.isDirectory ? '-' : formatSize(row.size) }}</td>
        </template>
        <template #col:modified="{ row }">
          <td>{{ formatDate(row.modified) }}</td>
        </template>
        <template #col:permissions="{ row }">
          <td class="permissions">
            {{ row.permissions }}
          </td>
        </template>
      </sortable-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useStore } from 'vuex';

import BadgeState from '@pkg/components/BadgeState.vue';
import Banner from '@pkg/components/Banner.vue';
import LoadingIndicator from '@pkg/components/LoadingIndicator.vue';
import SortableTable from '@pkg/components/SortableTable';
import { usePassthroughURL } from '@pkg/composables/passthrough';

interface fileEntry {
  name:        string;
  path:        string;
  permissions: string;
  owner:       string;
  group:       string;
  size:        number;
  modified:    string;
  isDirectory: boolean;
}

/** A translation key and its arguments, translated when shown. */
interface errorMessage {
  key:   string;
  args?: Record<string, string>;
}

defineOptions({ name: 'VolumeFiles' });

const route = useRoute();
const router = useRouter();
const store = useStore();
const t = (key: string, args?: Record<string, unknown>) => store.getters['i18n/t'](key, args);

/** The passthrough URL for the volumes API, used to list volumes. */
const passthroughURL = usePassthroughURL('volumes');

const initialQueryPath = route.query.path || route.query.initialPath;

const error = ref<errorMessage | null>(null);
const currentPath = ref(Array.isArray(initialQueryPath) ? initialQueryPath.join('/') : initialQueryPath || '');
const files = ref<(Omit<fileEntry, 'modified'> & { modified: Date })[] | undefined>();
let refreshInterval: ReturnType<typeof setInterval> | undefined;

const headers = computed(() => [
  {
    name:  'name',
    label: t('volumes.files.table.header.name'),
    sort:  ['name'],
  },
  {
    name:  'size',
    label: t('volumes.files.table.header.size'),
    sort:  ['size', 'name'],
    width: 100,
  },
  {
    name:  'modified',
    label: t('volumes.files.table.header.modified'),
    sort:  ['modified', 'name'],
    width: 180,
  },
  {
    name:  'permissions',
    label: t('volumes.files.table.header.permissions'),
    sort:  ['permissions', 'name'],
    width: 120,
  },
]);
const errorText = computed(() => error.value ? t(error.value.key, error.value.args) : '');
/** The name of the volume, i.e. its .metadata.name */
const volumeName = computed(() => {
  return Array.isArray(route.params.name) ? route.params.name.join('.') : route.params.name || '';
});
const isValidVolumeName = computed(() => {
  const name = volumeName.value;

  // Volume `metadata.name` is a Kubernetes object name (RFC 1123 subdomain).
  return !!name && /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/.test(name);
});
const allVolumes = computed(() => store.state['container-engine'].volumes);
/** The `Volume` mirror object matching the current volume's object name. */
const matchedVolume = computed(() => {
  return (allVolumes.value ?? []).find(volume => volume.metadata?.name === volumeName.value);
});
const matchedVolumeUID = computed(() => matchedVolume.value?.metadata?.uid);
const volumeMissing = computed(() => allVolumes.value && !matchedVolume.value);
/** The volume's engine-side name, for display purposes; falls back to the object name. */
const displayName = computed(() => matchedVolume.value?.status?.name ?? volumeName.value);
const pathSegments = computed(() => {
  return currentPath.value
    .split('/')
    .filter(segment => !/^\.{0,2}$/.test(segment));
});

// listFilesAbort is used to cancel any ongoing file listing requests when a new
// request is made; it is also marked as aborted on successful completion.
let listFilesAbort = new AbortController();
listFilesAbort.abort(); // Mark as no pending request.
async function listFiles() {
  const currentAbort = new AbortController();
  const { signal } = currentAbort;
  const oldAbort = listFilesAbort;
  listFilesAbort = currentAbort;
  oldAbort.abort();
  if (!passthroughURL.value || !matchedVolume.value) {
    // Not ready yet; the `passthroughURL` / `matchedVolume` watchers will
    // retry once they become available.
    return;
  }

  try {
    const escapedPath = pathSegments.value.map(encodeURIComponent).join('/');
    const url = new URL(
      `${ encodeURIComponent(volumeName.value) }/files/${ escapedPath }`,
      passthroughURL.value,
    );

    const response = await fetch(url, { signal });

    if (!response.ok) {
      const text = (await response.text()).substring(0, 256);
      throw new Error(`${ response.status } ${ response.statusText }: ${ text }`);
    }

    const data: { error: string } | { items: fileEntry[] } = await response.json();
    if (signal.aborted) {
      return;
    }
    if ('error' in data) {
      error.value = {
        key:  `volumes.files.error.${ data.error }`,
        args: { name: displayName.value, ...data },
      };
      files.value = undefined;
      return;
    }

    files.value = data.items.map(entry => ({ ...entry, modified: new Date(entry.modified) }));
    error.value = null;
  } catch (ex: any) {
    if (signal.aborted) {
      return;
    }

    const errorSources = [
      ex?.message,
      typeof ex === 'string' ? ex : null,
      'Failed to list files',
    ];

    console.error('Error listing files:', ex);
    error.value = { key: 'volumes.files.listError', args: { error: errorSources.find(msg => msg) } };
  } finally {
    // Mark the fetch as completed.
    currentAbort.abort();
  }
}

function navigateToPath(path: string) {
  if (currentPath.value === path) {
    return;
  }

  // Use router to create history entry for directory navigation
  router.push({
    name:   'volumes-files-name',
    params: { name: volumeName.value },
    query:  { path },
  }).catch(err => {
    if (err.name !== 'NavigationDuplicated') {
      console.error('Navigation error:', err);
    }
  });
}

function getPathUpTo(index: number) {
  const segments = pathSegments.value.slice(0, index + 1);

  return segments.join('/');
}

function getFileIcon(file: fileEntry) {
  if (file.isDirectory) {
    return 'icon icon-folder';
  }

  return 'icon icon-file';
}

function formatSize(bytes: number) {
  // TODO: Localization
  if (bytes === 0) return '0 B';
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(1024));

  return Math.round(bytes / Math.pow(1024, i) * 100) / 100 + ' ' + sizes[i];
}

function formatDate(date: Date) {
  return date.toLocaleString();
}

watch([isValidVolumeName, volumeMissing, matchedVolumeUID], ([valid, missing, volumeUID]) => {
  if (!valid || missing) {
    const key = `volumes.files.${ !valid ? 'invalidVolumeName' : 'volumeNotFound' }`;
    error.value = { key, args: { name: volumeName.value } };
    listFilesAbort.abort();
  } else if (volumeUID) {
    files.value = undefined;
    error.value = null;
    listFiles();
  }
}, { immediate: true });

watch(displayName, (name) => {
  if (!isValidVolumeName.value) {
    return;
  }
  store.dispatch('page/setHeader', {
    titleKey:    'volumes.files.title',
    description: name,
  });
}, { immediate: true });

watch(passthroughURL, (url) => {
  if (url && matchedVolume.value) {
    listFiles();
  }
});

watch(() => route.query.path, async(newPath) => {
  const path = Array.isArray(newPath) ? newPath.join('/') : newPath || '';

  if (currentPath.value !== path) {
    currentPath.value = path;
    if (matchedVolume.value) {
      files.value = undefined;
      error.value = null;
      try {
        await listFiles();
      } catch (ex) {
        console.error('Error in path watcher:', ex);
      }
    }
  }
});

onMounted(() => {
  store.dispatch('container-engine/watchResources', ['volumes']).catch((ex: Error) => {
    console.error('Error watching volumes:', ex);
  });

  refreshInterval = setInterval(() => {
    if (matchedVolume.value && listFilesAbort.signal.aborted) {
      listFiles();
    }
  }, 30_000);
});

onBeforeUnmount(() => {
  clearInterval(refreshInterval);
  listFilesAbort.abort();
  store.dispatch('container-engine/unwatchResources', ['volumes']).catch((ex: Error) => {
    console.error('Error unwatching volumes:', ex);
  });
});
</script>

<style lang="scss" scoped>
.volume-files {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 1rem;
  padding: 1.25rem;
  overflow: hidden;
  min-height: 0;
  height: 100%;
}

.volume-info {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  padding-left: 0.625rem;

  .volume-name {
    font-family: monospace;
    font-weight: bold;
    color: var(--primary);
  }
}

.path-breadcrumb {
  display: flex;
  align-items: center;
  gap: 0.25rem;
  padding: 0.5rem 0.625rem;
  background: var(--nav-bg);
  border: 1px solid var(--border);
  border-radius: var(--border-radius);
  font-family: monospace;
  font-size: 0.875rem;
  overflow-x: auto;

  .breadcrumb-item {
    color: var(--link);
    cursor: pointer;
    white-space: nowrap;

    &:hover:not(.is-current) {
      color: var(--link-hover);
      text-decoration: underline;
    }

    &.is-current {
      color: var(--body-text);
      cursor: default;
      font-weight: 500;
    }

    .icon {
      margin-right: 0.25rem;
    }
  }

  .breadcrumb-separator {
    color: var(--muted);
    user-select: none;
  }
}

.content-state {
  display: flex;
  justify-content: center;
  align-items: center;
  padding: 2.5rem;
  flex: 1;
}

.file-browser {
  flex: 1;
  overflow: auto;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.file-name {
  display: flex;
  align-items: center;
  gap: 0.5rem;

  &.is-directory {
    color: var(--link);
    font-weight: 500;
  }

  &.is-clickable {
    cursor: pointer;

    &:hover {
      color: var(--link-hover);
      text-decoration: underline;
    }
  }
}

.file-icon {
  font-size: 1rem;
  color: var(--muted);

  .is-directory & {
    color: var(--warning);
  }
}

.permissions {
  font-family: monospace;
  font-size: 0.875rem;
  color: var(--muted);
}

.files-table {
  flex: 1;
  overflow: auto;
  min-height: 0;
}

.files-table::v-deep .sortable-table-header {
  position: sticky;
  top: 0;
  background: var(--body-bg);
  z-index: 1;
}

.files-table::v-deep tbody {
  overflow-y: auto;
}
</style>
