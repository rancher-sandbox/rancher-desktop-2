<script setup lang="ts">
import { computed, ref } from 'vue';
import { useStore } from 'vuex';

import MarketplaceCard from '@pkg/components/MarketplaceCard.vue';
import type { ExtensionState, MarketplaceData } from '@pkg/store/extensions';
import { IoRancherdesktopAppV1alpha1AppSpecContainerEngineNameEnum as ContainerEngine } from '@rdd-client';

type ExtensionData = MarketplaceData;

defineOptions({ name: 'marketplace-catalog' });

const store = useStore();
const t = (key: string, args?: Record<string, unknown>) => store.getters['i18n/t'](key, args);

const searchValue = ref('');

const preferences = computed(() => store.getters['preferences/preferences']);
const containerEngine = computed(() => preferences.value.containerEngine.name);
const isMobyActive = computed(() => containerEngine.value === ContainerEngine.Moby);
const allowedListEnabled = computed(() => !!preferences.value.application.extensions.allowed.enabled);
const allowedExtensions = computed(() => preferences.value.application.extensions.allowed.list ?? []);

const installedExtensions = computed<ExtensionState[]>(() => store.getters['extensions/installedExtensions'] ?? []);
const marketData = computed<MarketplaceData[]>(() => store.getters['extensions/marketData'] ?? []);

function isAllowed(slug: string): boolean {
  return !allowedListEnabled.value || allowedExtensions.value.includes(slug);
}

function installedExtension(slug: string): ExtensionState | undefined {
  return installedExtensions.value.find(item => item.id === slug);
}

const filteredExtensions = computed<ExtensionData[]>(() => {
  let tempExtensions = marketData.value.filter((item) => {
    return isAllowed(item.slug);
  });

  if (searchValue.value) {
    tempExtensions = tempExtensions.filter((item) => {
      return item.title
        .toLowerCase()
        .includes(searchValue.value.toLowerCase());
    });
  }

  const filtered = tempExtensions.filter(item => isMobyActive.value || item.containerd_compatible);
  const collator = new Intl.Collator('en', { sensitivity: 'base' });

  return filtered.sort((s1, s2) => {
    return collator.compare(s1.title, s2.title);
  });
});
</script>

<template>
  <div>
    <input
      v-model="searchValue"
      type="text"
      :placeholder="t('generic.search')"
    >
    <div
      v-if="filteredExtensions.length === 0"
      class="extensions-content-missing"
    >
      {{ t('marketplace.noResults') }}
    </div>
    <div
      class="extensions-content"
    >
      <div
        v-for="item in filteredExtensions"
        :key="item.slug"
        :v-if="filteredExtensions"
      >
        <MarketplaceCard
          :extension="item"
          :installed="installedExtension(item.slug)"
          :data-test="`extension-card-${item.title.toLowerCase()}`"
        />
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.extensions-content {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 20px;
  margin-top: 20px;
}
</style>
