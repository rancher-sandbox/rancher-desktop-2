<template>
  <nav>
    <ul>
      <li
        v-for="item in items"
        :key="item.route"
        :item="item.route"
      >
        <RouterLink
          :class="{ 'rd-link-active': isRouteActive(item.route) }"
          :to="item.route"
        >
          {{ t(item.label) }}
          <badge-state
            v-if="item.error"
            color="bg-error"
            class="nav-badge"
            :label="item.error.toString()"
          />
          <i
            v-if="item.experimental"
            v-tooltip="{
              content: t('prefs.experimental'),
              placement: 'right',
            }"
            :class="`icon icon-flask`"
          />
        </RouterLink>
      </li>
    </ul>
    <hr v-if="extensionsWithUI.length">
    <div class="nav-extensions">
      <RouterLink
        v-for="extension in extensionsWithUI"
        :key="extension.id"
        :data-test="`extension-nav-${extension.metadata.ui['dashboard-tab'].title.toLowerCase()}`"
        :to="extensionRoute(extension)"
      >
        <nav-item :id="`extension:${extension.id}`">
          <template #before>
            <nav-icon-extension :extension-id="extension.id" />
          </template>
          {{ extension.metadata.ui['dashboard-tab'].title }}
        </nav-item>
      </RouterLink>
    </div>
    <div class="nav-button-container">
      <dashboard-button
        v-if="preferences?.kubernetes?.enabled"
        data-testid="dashboard-button"
        class="nav-button"
        @open-dashboard="openDashboard"
      />
      <preferences-button
        v-if="Object.keys(preferences).length > 0"
        data-testid="preferences-button"
        class="nav-button"
        @open-preferences="openPreferences"
      />
    </div>
  </nav>
</template>

<script setup lang="ts">
import { computed, PropType } from 'vue';
import { RouteRecordNormalized, useRoute } from 'vue-router';
import { useStore } from 'vuex';

import NavIconExtension from './NavIconExtension.vue';
import NavItem from './NavItem.vue';

import BadgeState from '@pkg/components/BadgeState.vue';
import DashboardButton from '@pkg/components/DashboardOpen.vue';
import PreferencesButton from '@pkg/components/Preferences/ButtonOpen.vue';
import defaultRouter from '@pkg/entry/router';
import type { ExtensionState } from '@pkg/store/extensions';
import { hexEncode } from '@pkg/utils/string-encode';
import type { MainRoute } from '@pkg/window/constants';
import { mainRoutes } from '@pkg/window/constants';

type ExtensionWithUI = ExtensionState & {
  metadata: { ui: { 'dashboard-tab': { title: string } } };
};

type RouteType = MainRoute & { route: (typeof mainRoutes)[number]['route']; error?: number };

defineOptions({ name: 'Nav' });

const emit = defineEmits<{
  'open-preferences': [],
  'open-dashboard':   [],
}>();

const { extensions } = defineProps({
  items: {
    type:      Array as PropType<RouteType[]>,
    required:  true,
    validator: (value: RouteType[]) => {
      const routes = defaultRouter.getRoutes().reduce((paths: Record<string, RouteRecordNormalized>, route) => {
        paths[route.path] = route;

        return paths;
      }, {});

      return value && (value.length > 0) && value.every(({ route }) => {
        const result = route in routes;

        if (!result) {
          console.error(`<Nav> error: path ${ JSON.stringify(route) } not found in routes ${ JSON.stringify(Object.keys(routes)) }`);
        }

        return result;
      });
    },
  },
  extensions: {
    type:     Array as PropType<ExtensionState[]>,
    required: true,
  },
});

const store = useStore();
const t = (key: string, args?: Record<string, unknown>) => store.getters['i18n/t'](key, args);
const preferences = computed(() => store.getters['preferences/preferences']);

const currentRoute = useRoute();

function hasUI(ext: ExtensionState): ext is ExtensionWithUI {
  return !!ext.metadata.ui?.['dashboard-tab']?.title;
}

const extensionsWithUI = computed<ExtensionWithUI[]>(() => {
  return extensions.filter<ExtensionWithUI>(hasUI);
});

function extensionRoute({ id, metadata }: { id: string, metadata: any }) {
  const { ui: { 'dashboard-tab': { root, src } } } = metadata;

  return {
    name:   'rdx-root-src-id',
    params: {
      root,
      src,
      id: hexEncode(id),
    },
  };
}

function isRouteActive(targetRoute: string): boolean {
  // It is needed e.g. for sub-route /images/add not matching /Images
  // Prevents the parent item "Extensions" to be shown as active if an extension child (e.g. Epinio, Logs Explorer,
  // ...) is selected.
  if (currentRoute.name === 'rdx-root-src-id') {
    return false;
  }

  return currentRoute.path.toLowerCase().startsWith(targetRoute.toLowerCase());
}

function openPreferences(): void {
  emit('open-preferences');
}

function openDashboard(): void {
  emit('open-dashboard');
}
</script>

<!-- Add "scoped" attribute to limit CSS to this component only -->
<style scoped lang="scss">
nav {
    background-color: var(--nav-bg);
    padding: 0;
    margin: 0;
    padding: 20px 0;
    display: flex;
    flex-direction: column;

    a {
      text-decoration: none;
    }

    .nav-extensions {
      overflow: auto;
      flex-grow: 1
    }
}

ul {
    margin: 0;
    padding: 0;
    list-style-type: none;

    li {
        padding: 0;

        a {
            display: flex;
            align-items: center;
            gap: 0.25rem;
            color: var(--body-text);
            text-decoration: none;
            font-size: 1.125rem;
            line-height: 1.75rem;
            padding: 0.5rem 0.75rem;
            outline: none;
        }

        // Solid highlight by default; pre-release builds override --nav-active-bg
        // (see BODY.prerelease in _prerelease.scss).
        a:is(.router-link-active, .rd-link-active) {
            background: var(--nav-active-bg, var(--nav-active));
        }
    }
}

a {
  &:hover {
    text-decoration: none;
  }

  &:is(.router-link-active, .rd-link-active) :deep(div) {
    background: var(--nav-active-bg, var(--nav-active));
  }
}

.nav-badge {
  line-height: initial;
  letter-spacing: initial;
  font-size: 0.75rem;
}

.nav-button-container {
  display: flex;
  flex-direction: column;
  justify-content: center;

  .nav-button {
    flex: 1;
    margin: 5px 10px 0px 10px;
    justify-content: center;
  }
}

</style>
