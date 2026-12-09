<template>
  <div class="volume-files">
    <div class="volume-info">
      <span class="volume-name">{{ volumeName }}</span>
      <badge-state
        :color="volumeExists ? 'bg-success' : 'bg-darker'"
        :label="volumeExists ? t('volumes.files.available') : t('volumes.files.notFound')"
      />
    </div>

    <div class="path-breadcrumb">
      <span
        class="breadcrumb-item"
        @click="navigateToPath('/')"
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
      v-else-if="isLoading"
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
import { ExecProcess } from '@docker/extension-api-client-types/dist/v1';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useStore } from 'vuex';

import BadgeState from '@pkg/components/BadgeState.vue';
import Banner from '@pkg/components/Banner.vue';
import LoadingIndicator from '@pkg/components/LoadingIndicator.vue';
import SortableTable from '@pkg/components/SortableTable';
import { ContainerEngine } from '@pkg/config/settings';
import { ipcRenderer } from '@pkg/utils/ipcRenderer';
import Latch from '@pkg/utils/latch';

interface fileEntry {
  name:        string;
  path:        string;
  permissions: string;
  owner:       string;
  group:       string;
  size:        number;
  modified:    Date;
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

const queryPath = route.query.path || route.query.initialPath;

const ddClient = ref<typeof window.ddClient | null>(null);
const isLoading = ref(true);
const error = ref<errorMessage | null>(null);
const volumeExists = ref(false);
const currentPath = ref(Array.isArray(queryPath) ? queryPath.join('/') : queryPath || '/');
const files = ref<fileEntry[]>([]);
let refreshInterval: ReturnType<typeof setInterval> | null = null;
let process: ExecProcess | undefined;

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
const settings = computed(() => store.state.preferences.initialPreferences);
const errorText = computed(() => error.value ? t(error.value.key, error.value.args) : '');
const volumeName = computed(() => {
  return Array.isArray(route.params.name) ? route.params.name.join('.') : route.params.name || '';
});
const isValidVolumeName = computed(() => {
  const name = volumeName.value;

  return !!name && /^[a-zA-Z0-9._-]+$/.test(name);
});
const selectedNamespace = computed<string | undefined>(() => {
  if (settings.value.containerEngine.name === ContainerEngine.CONTAINERD) {
    return settings.value.containers.namespace;
  }
  return undefined;
});
const pathSegments = computed(() => {
  return currentPath.value
    .split('/')
    .filter(segment => segment !== '');
});

async function checkVolumeExists() {
  try {
    const volumes = await ddClient.value?.docker.rdListVolumes({ namespace: selectedNamespace.value });

    volumeExists.value = volumes?.some(v => v.Name === volumeName.value) || false;

    if (!volumeExists.value) {
      error.value = { key: 'volumes.files.volumeNotFound', args: { name: volumeName.value } };
    }
  } catch (ex) {
    console.error('Error checking volume:', ex);
    volumeExists.value = false;
    error.value = { key: 'volumes.files.checkError' };
  }
}

function parseLsOutput(output: string): fileEntry[] {
  const lines = output.trim().split('\n').filter(line => line.trim());
  const result = [];

  for (const line of lines) {
    // Skip the "total" line
    if (line.startsWith('total ')) {
      continue;
    }
    const match = /^(?<permissions>[drwxst-]+)\s+(?<links>\d+)\s+(?<owner>\S+)\s+(?<group>\S+)\s+(?<size>\d+)\s+(?<date>\d{4}-\d{2}-\d{2})\s+(?<time>\d{2}:\d{2}:\d{2})\s+(?<timezone>[+-]\d{4})\s+(?<name>.+)$/.exec(line);

    if (match?.groups) {
      const { permissions, owner, group, size, date, time, name } = match.groups;

      if (name === '.' || name === '..') {
        continue;
      }

      const isDirectory = permissions.startsWith('d');
      const path = currentPath.value === '/'
        ? `/${ name }`
        : `${ currentPath.value }/${ name }`;

      const modified = new Date(`${ date }T${ time }`);

      result.push({
        name,
        path,
        permissions,
        owner,
        group,
        size: parseInt(size, 10),
        modified,
        isDirectory,
      });
    }
  }

  return result;
}

async function listFiles() {
  try {
    error.value = null;
    if (!ddClient.value) {
      throw new Error('Client not configured');
    }

    const containerPath = `/volume${ currentPath.value }`;
    const lsCommand = [
      'run', '--rm', '--quiet',
      '-v', `${ volumeName.value }:/volume:ro`,
      'busybox',
      'ls', '-la', '--full-time', '--group-directories-first',
      containerPath,
    ];

    let stdout = ''; let stderr = '';
    const latch = Latch();

    process = ddClient.value.docker.cli.exec(
      lsCommand[0],
      lsCommand.slice(1),
      {
        cwd:       '/',
        namespace: selectedNamespace.value,
        stream:    {
          onOutput(data: { stdout?: string, stderr?: string }) {
            stdout += data.stdout ?? '';
            stderr += data.stderr ?? '';
          },
          onClose(exitCode: number) {
            if (exitCode) {
              latch.reject(exitCode);
            } else {
              latch.resolve();
            }
          },
          onError(ex: any) {
            latch.reject(ex);
          },
        },
      },
    );

    try {
      await latch;
      if (stderr && !stderr.includes('level=warning')) {
        throw new Error(stderr);
      }

      files.value = parseLsOutput(stdout);
      isLoading.value = false;
    } finally {
      try {
        process?.close();
      } catch (ex) {
        console.debug(`Failed to stop volume list process:`, ex);
      }
    }
  } catch (ex: any) {
    const errorSources = [
      ex?.message,
      ex?.stderr,
      ex?.error,
      typeof ex === 'string' ? ex : null,
      'Failed to list files',
    ];

    console.error('Error listing files:', ex);
    error.value = { key: 'volumes.files.listError', args: { error: errorSources.find(msg => msg) } };
    isLoading.value = false;
  }
}

async function initializeFileBrowser() {
  if (window.ddClient && settings.value) {
    ddClient.value = window.ddClient;
    await checkVolumeExists();
    if (volumeExists.value) {
      await listFiles();
    }
  }
}

async function onSettingsRead() {
  await initializeFileBrowser();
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

  return '/' + segments.join('/');
}

function getFileIcon(file: fileEntry) {
  if (file.isDirectory) {
    return 'icon icon-folder';
  }

  return 'icon icon-file';
}

function formatSize(bytes: number) {
  if (bytes === 0) return '0 B';
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(1024));

  return Math.round(bytes / Math.pow(1024, i) * 100) / 100 + ' ' + sizes[i];
}

function formatDate(date: Date) {
  return date.toLocaleString();
}

watch(() => route.query.path, async(newPath) => {
  const path = newPath || '/';

  if (currentPath.value !== path) {
    currentPath.value = path as string;
    if (ddClient.value && volumeExists.value) {
      isLoading.value = true;
      error.value = null;
      try {
        await listFiles();
      } catch (ex) {
        console.error('Error in path watcher:', ex);
      }
    }
  }
}, { immediate: false });

onMounted(() => {
  if (!isValidVolumeName.value) {
    error.value = { key: 'volumes.files.invalidVolumeName', args: { name: volumeName.value } };
    return;
  }

  store.dispatch('page/setHeader', {
    titleKey:    'volumes.files.title',
    description: volumeName.value,
  });

  ipcRenderer.on('settings-read', onSettingsRead);
  ipcRenderer.send('settings-read');

  refreshInterval = setInterval(() => {
    if (!isLoading.value && volumeExists.value) {
      listFiles();
    }
  }, 30000);
});

onBeforeUnmount(() => {
  ipcRenderer.removeListener('settings-read', onSettingsRead);
  if (refreshInterval) {
    clearInterval(refreshInterval);
  }
  process?.close();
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
