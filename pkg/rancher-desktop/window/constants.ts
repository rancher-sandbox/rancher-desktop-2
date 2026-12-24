export interface MainRoute {
  route:         string;
  label:         string;
  experimental?: boolean;
}

export const mainRoutes = [
  { route: '/General', label: 'general.navLabel' },
  { route: '/Containers', label: 'containers.title', experimental: true },
  { route: '/Volumes', label: 'volumes.title', experimental: true },
  // TODO: https://github.com/rancher-sandbox/rancher-desktop-2/issues/421
  // { route: '/PortForwarding', label: 'portForwarding.title' },
  { route: '/Images', label: 'images.title' },
  // TODO: https://github.com/rancher-sandbox/rancher-desktop-2/issues/422
  // { route: '/Snapshots', label: 'snapshots.title' },
  // TODO: https://github.com/rancher-sandbox/rancher-desktop-2/issues/423
  // { route: '/Troubleshooting', label: 'troubleshooting.title' },
  // TODO: https://github.com/rancher-sandbox/rancher-desktop-2/issues/424
  // { route: '/Diagnostics', label: 'diagnostics.title' },
  // TODO: https://github.com/rancher-sandbox/rancher-desktop-2/issues/425
  // { route: '/Extensions', label: 'marketplace.title' },
] as const satisfies readonly MainRoute[];
