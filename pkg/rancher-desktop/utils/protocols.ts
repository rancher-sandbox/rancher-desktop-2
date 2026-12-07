import path from 'path';
import { URL, pathToFileURL } from 'url';

import Electron from 'electron';

import mainEvents from '@pkg/main/mainEvents';
import { isDevBuild } from '@pkg/utils/environment';
import Latch from '@pkg/utils/latch';
import Logging from '@pkg/utils/logging';
import { KubeConfig } from '@rdd-client';

const console = Logging['protocol-handler'];

/**
 * Subset of controller-manager discovery data used for passthrough routing.
 */
interface ControllerManagerInfo {
  enabledPassthroughs?: Record<string, string[]>;
}

/**
 * Cached resolution of the extensions passthrough base URL.
 */
let extensionPassthroughBaseURLPromise: Promise<URL> | undefined;

/**
 * Create a URL that consists of a base combined with the provided path
 * @param relPath The destination path for the requested resource
 * @returns A URL that consists of the combined base (http://localhost:8888)
 * and provided path
 */
function redirectedUrl(relPath: string) {
  if (isDevBuild) {
    return `http://localhost:8888${ relPath }`;
  }
  if (Electron.app.isPackaged) {
    return path.join(Electron.app.getAppPath(), 'dist', 'app', relPath);
  }

  // Unpackaged non-dev build; this normally means E2E tests, where
  // `app.getAppPath()` is `.../dist/app.
  return path.join(process.cwd(), 'dist', 'app', relPath);
}

// Latch that is set when the app:// protocol handler has been registered.
// This is used to ensure that we don't attempt to open the window before we've
// done that, when the user attempts to open a second instance of the window.
export const protocolsRegistered = Latch();

/**
 * Set up protocol handler for app://
 * This is needed because in packaged builds we'll not be allowed to access
 * file:// URLs for our resources. Use the same app:// protocol for both dev and
 * production environments.
 */
function setupAppProtocolHandler() {
  Electron.protocol.handle(
    'app',
    (request) => {
      const relPath = new URL(request.url).pathname;
      const redirectUrl = redirectedUrl(relPath);

      if (isDevBuild) {
        return Electron.net.fetch(redirectUrl);
      }

      return Electron.net.fetch(pathToFileURL(redirectUrl).toString());
    });
}

/**
 * Set up protocol handler for x-rd-extension://
 *
 * This handler is used for extensions; the format is:
 * x-rd-extension://<extension id>/...
 * Where the extension id is the extension image id, hex encoded (to avoid
 * issues with slashes).  Base64 was not available in Vue.
 * @param partition The Electron session partition name; if unset, set it up for
 *                  the default session.
 */
function setupExtensionProtocolHandler(partition?: string): Promise<void> {
  const scheme = 'x-rd-extension';
  const session = partition ? Electron.session.fromPartition(partition) : Electron.session.defaultSession;

  if (!session.protocol.isProtocolHandled(scheme)) {
    session.protocol.handle(
      scheme,
      async(request) => {
        const url = new URL(request.url);
        const extensionName = decodeURIComponent(url.hostname.replace(/(..)/g, '%$1'));
        const passthroughBaseURL = await getExtensionPassthroughBaseURL();
        const targetPath = getExtensionTargetPath(url.pathname, url.search, extensionName);
        const targetURL = new URL(targetPath, passthroughBaseURL);

        if (url.pathname === '/exec') {
          // `/exec` is a WebSocket endpoint; it can't be proxied through this
          // handler (custom protocol handlers only support HTTP-style
          // request/response), and the WebSocket constructor rejects custom
          // URL schemes outright.  Instead, hand back the real http(s)
          // passthrough URL as plain text so the caller can connect to it
          // directly; the WebSocket constructor will upgrade http(s) to
          // ws(s) itself.
          return new Response(targetURL.toString());
        }

        return Electron.net.fetch(new Request(targetURL, request));
      });
  }

  return Promise.resolve();
}

/**
 * Discover the passthrough base URL for extension endpoints.
 * Reads controller-manager discovery data and selects the controller that
 * advertises the `extensions` passthrough endpoint.
 */
async function getExtensionPassthroughBaseURL(): Promise<URL> {
  extensionPassthroughBaseURLPromise ??= (async() => {
    const kubeConfig = new KubeConfig();
    const kubeConfigStr = await mainEvents.invoke('rdd/kube-config');

    kubeConfig.loadFromString(kubeConfigStr);
    const server = kubeConfig.getCurrentCluster()?.server;
    if (!server) {
      throw new Error('No current Kubernetes API server URL in kube config');
    }

    const discoveryURL = new URL('/api/v1/namespaces/rdd-system/configmaps/rdd-controller-manager', server);
    const response = await Electron.net.fetch(discoveryURL.toString());

    if (!response.ok) {
      throw new Error(`Failed to load controller-manager discovery ConfigMap: ${ response.status } ${ response.statusText }`);
    }

    const configMap = await response.json() as { data?: Record<string, string> };
    const infos = Object.values(configMap.data ?? {}).map((entry) => {
      try {
        return JSON.parse(entry) as ControllerManagerInfo;
      } catch {
        return undefined;
      }
    });
    const controllers = new Set(
      infos.flatMap(info => Object.entries(info?.enabledPassthroughs ?? {})
        .filter(([_, endpoints]) => endpoints.includes('extensions'))
        .map(([controllerName]) => controllerName)));
    const controllerName = controllers.has('mock') ? 'mock' : controllers.values().next().value;

    if (!controllerName) {
      throw new Error('No passthrough controller found for extensions endpoint');
    }

    return new URL(`/passthrough/${ controllerName }/`, server);
  })().catch((ex) => {
    extensionPassthroughBaseURLPromise = undefined;
    throw ex;
  });

  return extensionPassthroughBaseURLPromise;
}

/**
 * Translate an x-rd-extension URL path into an extensions passthrough path.
 * @param pathname Request pathname from x-rd-extension:// URL.
 * @param search Request query string, including leading `?` when present.
 * @param extensionName Decoded extension resource name.
 */
function getExtensionTargetPath(pathname: string, search: string, extensionName: string): string {
  const prefix = `extensions/${ encodeURIComponent(extensionName) }`;

  return `${ prefix }${ pathname }${ search }`;
}

export function setupProtocolHandlers() {
  try {
    setupAppProtocolHandler();
    setupExtensionProtocolHandler();
    mainEvents.handle('extensions/register-protocol', setupExtensionProtocolHandler);

    protocolsRegistered.resolve();
  } catch (ex) {
    console.error('Error registering protocol handlers:', ex);
  }
}
