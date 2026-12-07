/**
 * This is the preload script that is exposed to extension frontends.
 * It implements the "ddClient" API.
 */

import Electron from 'electron';

import { extensionThemes } from './extension-themes';

import type { SpawnOptions } from '@pkg/main/extensions/types';
import { ipcRenderer } from '@pkg/utils/ipcRenderer';

import type { v1 } from '@docker/extension-api-client-types';

// We use a bunch of symbols for names of properties we do not want to reflect
// over.
const stream = Symbol('stream');
const stdout = Symbol('stdout');
const stderr = Symbol('stderr');
const id = Symbol('id');

/**
 * DockerListContainersOptions describes the arguments for
 * ddClient.docker.listContainers()
 */
interface DockerListContainersOptions {
  all?:       boolean;
  limit?:     number;
  size?:      boolean;
  filters?:   string;
  namespace?: string;
}

/**
 * DockerListImagesOptions describes the arguments for
 * ddClient.docker.listImages()
 */
interface DockerListImagesOptions {
  all?:       boolean;
  filters?:   string;
  digests?:   boolean;
  namespace?: string;
}

/** execProcess holds the state associated with a v1.ExecProcess. */
interface execProcess {
  /** The identifier for this process. */
  [id]:     string;
  [stdout]: string;
  [stderr]: string;
  [stream]: v1.ExecStreamOptions;
}

interface RDXExecOptions extends v1.ExecOptions {
  namespace?: string;
}

interface RDXSpawnOptions extends v1.SpawnOptions {
  namespace?: string;
}

type ExecEndpointEvent = {
  type:   'stdout';
  stdout: string;
} | {
  type:   'stderr';
  stderr: string;
} | {
  type:  'error';
  error: unknown;
} | {
  type:   'close';
  cmd?:   string;
  result: number | NodeJS.Signals;
};

/**
 * The identifier for the extension (the name of the image).
 */
const extensionId = location.protocol === 'x-rd-extension:' ? decodeURIComponent(location.hostname.replace(/(..)/g, '%$1')) : '';

/**
 * Context passed from the main process via additionalArguments.
 */
const extensionContext: { arch?: string, hostname?: string, extensionVersion?: string } = (() => {
  try {
    return JSON.parse(process.argv.slice(-1).pop() ?? '{}');
  } catch {
    return {};
  }
})();

/**
 * The processes that are waiting to complete, keyed by the process ID.
 * For compatibility reasons, we need a strong reference here.
 */
const outstandingProcesses: Record<string, execProcess> = {};

/**
 * pageLoadId is a random string that differs on each page load, to ensure that
 * we don't end up reusing processes from previous loads.
 */
const pageLoadId = Array.from(window.crypto.getRandomValues(new Uint8Array(16))).map(v => `00${ v.toString(16) }`.slice(-2)).join('');

/**
 * Cached resolution of the real `/exec` passthrough URL.  `WebSocket` only
 * accepts `http:`/`https:` (which it upgrades to `ws:`/`wss:` itself) or
 * `ws:`/`wss:` URLs, so we can't connect directly to `x-rd-extension://`; we
 * fetch the real passthrough URL from the extension protocol handler (which
 * proxies the request without requiring Electron IPC) and cache the result.
 */
let execEndpointURLPromise: Promise<string> | undefined;

/**
 * Resolve the real (http/https) passthrough URL for the `/exec` endpoint.
 */
async function getExecEndpointURL(): Promise<string> {
  execEndpointURLPromise ??= (async() => {
    return (await (await fetch(new URL('/exec', document.location.href))).text()).trim();
  })().catch((ex) => {
    execEndpointURLPromise = undefined;
    throw ex;
  });

  return execEndpointURLPromise;
}

/**
 * Construct a TypeError message that is similar to what the browser would
 * have constructed.
 * @param name The name of the argument.
 * @param expectedType: The name of the type that was expected.
 * @param object The actual object that was passed in (of the incorrect type).
 */
function getTypeErrorMessage(name: string, expectedType: string, object: any) {
  let message = `[ERROR_INVALID_ARG_TYPE]: The "${ name }" argument must be of type ${ expectedType }.`;

  if (typeof object === 'object' && 'constructor' in object && 'name' in object.constructor) {
    message += ` Received an instance of ${ object.constructor.name }`;
  } else {
    message += ` Received ${ typeof object }`;
  }

  return message;
}

/**
 * Given an options object passed to exec(), check if it's a v1.SpawnOptions.
 */
function isSpawnOptions(options: RDXExecOptions | RDXSpawnOptions): options is RDXSpawnOptions {
  return 'stream' in options;
}

/**
 * Parse a JSON event from the `/exec` WebSocket stream.
 * @param input Raw JSON event payload.
 */
function parseExecEvent(input: string): ExecEndpointEvent | undefined {
  try {
    const parsed = JSON.parse(input) as ExecEndpointEvent;

    return parsed;
  } catch (ex) {
    console.error('Failed to parse /exec event:', ex, input);
  }
}

/**
 * Forward `/exec` output events into the caller's stream callbacks.
 * @param process Active exec process state.
 * @param event Output chunk payload from the `/exec` stream.
 */
function handleExecOutput(process: execProcess, event: { type: 'stdout', stdout: string } | { type: 'stderr', stderr: string }) {
  const streamOpts = process[stream];
  const { type: key } = event;
  const input = event.type === 'stdout' ? event.stdout : event.stderr;

  if (!streamOpts.onOutput) {
    return;
  }

  if (!streamOpts.splitOutputLines) {
    try {
      streamOpts.onOutput({ [key]: input } as { stdout: string } | { stderr: string });
    } catch (ex) {
      console.error(ex);
    }

    return;
  }

  const keySym = { stdout, stderr }[key] as typeof stdout | typeof stderr;

  process[keySym] += input;
  while (true) {
    const [_match, line, rest] = /^(.*?)\r?\n(.*)$/s.exec(process[keySym]) ?? [];

    if (typeof line === 'undefined') {
      break;
    }
    try {
      process[stream].onOutput?.({ [key]: line } as { stdout: string } | { stderr: string });
    } catch (ex) {
      console.error(ex);
    }
    process[keySym] = rest;
  }
}

/**
 * Start a streamed exec session over the extension `/exec` WebSocket endpoint.
 * @param execId Unique process identifier scoped to the current page load.
 * @param safeOptions Validated execution request payload.
 * @param streamOptions Stream callbacks from the caller.
 */
function startStreamingExec(execId: string, safeOptions: SpawnOptions, streamOptions: v1.ExecStreamOptions): v1.ExecProcess {
  // The WebSocket connection is created asynchronously below (once we know
  // the real passthrough URL), but close() may be called before that
  // finishes; closeRequested lets us cancel the connection in that case.
  let socket: WebSocket | undefined;
  let closeRequested = false;
  let finished = false;

  // Build the object to return to the caller.  We manually define
  // properties with symbol keys so they can't be enumerated (to avoid
  // people accidentally clobbering our stuff).
  const proc = Object.defineProperties({}, {
    [id]: {
      enumerable: false, value: execId, writable: false,
    },
    [stdout]: {
      enumerable: false, value: '', writable: true,
    },
    [stderr]: {
      enumerable: false, value: '', writable: true,
    },
    [stream]: {
      enumerable: false, value: streamOptions, writable: false,
    },
    close: {
      enumerable: true,
      value() {
        closeRequested = true;
        socket?.close();
        delete outstandingProcesses[execId];
      },
    },
  }) as execProcess & v1.ExecProcess;

  outstandingProcesses[execId] = proc;

  getExecEndpointURL().then((url) => {
    if (closeRequested) {
      return;
    }

    socket = new WebSocket(url);
    socket.addEventListener('open', () => {
      socket?.send(JSON.stringify(safeOptions));
    });
    socket.addEventListener('message', (message) => {
      if (typeof message.data !== 'string') {
        return;
      }
      const event = parseExecEvent(message.data);

      if (!event) {
        return;
      }
      switch (event.type) {
      case 'stdout':
      case 'stderr':
        handleExecOutput(proc, event);
        break;
      case 'error':
        finished = true;
        try {
          proc[stream].onError?.(event.error);
        } catch (ex) {
          console.error(ex);
        }
        socket?.close();
        delete outstandingProcesses[execId];
        break;
      case 'close':
        finished = true;
        try {
          proc[stream].onClose?.(typeof event.result === 'number' ? event.result : -1);
        } catch (ex) {
          console.error(ex);
        }
        socket?.close();
        delete outstandingProcesses[execId];
        break;
      }
    });
    socket.addEventListener('error', (event) => {
      finished = true;
      try {
        proc[stream].onError?.(event);
      } catch (ex) {
        console.error(ex);
      }
    });
    socket.addEventListener('close', () => {
      delete outstandingProcesses[execId];
      if (!finished && !closeRequested) {
        try {
          proc[stream].onError?.(new Error('Exec websocket closed unexpectedly'));
        } catch (ex) {
          console.error(ex);
        }
      }
      finished = true;
    });
  }).catch((ex) => {
    try {
      proc[stream].onError?.(ex);
    } catch (err) {
      console.error(err);
    }
    delete outstandingProcesses[execId];
  });

  return proc;
}

/**
 * Run an exec request over `/exec` and wait for completion.
 * @param safeOptions Validated execution request payload.
 * @returns Exec result compatible with the blocking `ddClient.*.cli.exec()` API.
 */
async function runBlockingExec(safeOptions: SpawnOptions): Promise<v1.ExecResult> {
  const execEndpointURL = await getExecEndpointURL();
  const response = await new Promise<{
    cmd?:   string;
    result: number | NodeJS.Signals;
    stdout: string;
    stderr: string;
  }>((resolve, reject) => {
    const socket = new WebSocket(execEndpointURL);
    let stdout = '';
    let stderr = '';
    let closed = false;

    socket.addEventListener('open', () => {
      socket.send(JSON.stringify(safeOptions));
    });
    socket.addEventListener('message', (message) => {
      if (typeof message.data !== 'string') {
        return;
      }
      const event = parseExecEvent(message.data);

      if (!event) {
        return;
      }
      switch (event.type) {
      case 'stdout':
        stdout += event.stdout;
        break;
      case 'stderr':
        stderr += event.stderr;
        break;
      case 'error':
        closed = true;
        socket.close();
        reject(event.error);
        break;
      case 'close':
        closed = true;
        socket.close();
        resolve({
          cmd:    event.cmd,
          result: event.result,
          stdout,
          stderr,
        });
        break;
      }
    });
    socket.addEventListener('error', (event) => {
      if (closed) {
        return;
      }
      closed = true;
      reject(event);
    });
    socket.addEventListener('close', () => {
      if (closed) {
        return;
      }
      closed = true;
      reject(new Error('Exec websocket closed unexpectedly'));
    });
  });

  const result = {
    cmd:    response.cmd ?? safeOptions.command.join(' '),
    signal: typeof response.result === 'string' ? response.result : undefined,
    code:   typeof response.result === 'number' ? response.result : undefined,
    stdout: response.stdout,
    stderr: response.stderr,
    lines() {
      return response.stdout.split(/\r?\n/);
    },
    parseJsonLines() {
      return response.stdout.split(/\r?\n/).filter(line => line).map(line => JSON.parse(line));
    },
    parseJsonObject() {
      return JSON.parse(response.stdout);
    },
  };

  if (result.signal || result.code) {
    throw result;
  }

  return result;
}

/**
 * Return an exec function for the given scope.
 * @param scope The scope to run the execution in.
 */
function getExec(scope: SpawnOptions['scope']): v1.Exec {
  let nextId = 0;

  function exec(cmd: string, args: string[], options?: RDXExecOptions): Promise<v1.ExecResult>;
  function exec(cmd: string, args: string[], options: RDXSpawnOptions): v1.ExecProcess;
  function exec(cmd: string, args: string[], options?: RDXExecOptions | RDXSpawnOptions): Promise<v1.ExecResult> | v1.ExecProcess {
    // Do some minimal parameter validation, since passing these to the backend
    // directly can end up with confusing messages otherwise.
    if (typeof cmd !== 'string') {
      throw new TypeError(getTypeErrorMessage('cmd', 'string', cmd));
    }
    if (!Array.isArray(args)) {
      throw new TypeError(getTypeErrorMessage('args', 'array', args));
    }
    for (const [i, arg] of Object.entries(args)) {
      if (typeof arg !== 'string') {
        throw new TypeError(getTypeErrorMessage(`args[${ i }]`, 'string', arg));
      }
    }
    if (!['undefined', 'string'].includes(typeof options?.cwd)) {
      throw new TypeError(getTypeErrorMessage('options.cwd', 'string', options?.cwd));
    }
    if (typeof options?.env !== 'undefined') {
      if (typeof options.env !== 'object') {
        throw new TypeError(getTypeErrorMessage('options.env', 'object', options.env));
      }
      for (const [k, v] of Object.entries(options.env)) {
        if (!['undefined', 'string'].includes(typeof v)) {
          throw new TypeError(getTypeErrorMessage(`options.env.${ k }`, 'string', v));
        }
      }
    }
    if ('namespace' in (options ?? {})) {
      if (!['string', 'undefined'].includes(typeof options?.namespace)) {
        throw new TypeError(getTypeErrorMessage('options.namespace', 'string', options?.namespace));
      }
    }

    const execId = `${ pageLoadId }-${ scope }-${ nextId++ }`;
    // Build options to pass to the /exec endpoint, while not trusting the input
    // too much.

    if (options?.namespace) {
      args.unshift(`--namespace=${ options.namespace }`);
    }

    const safeOptions: SpawnOptions = {
      command: [`${ cmd }`].concat(Array.from(args).map((arg) => {
        return `${ arg }`.replace(/^(["'])(.*)\1$/, '$2');
      })),
      execId,
      scope,
      ...options?.cwd ? { cwd: options.cwd } : {},
      ...options?.env ? { env: options.env } : {},
    };

    if (options && isSpawnOptions(options)) {
      return startStreamingExec(execId, safeOptions, options.stream);
    }

    return runBlockingExec(safeOptions);
  }

  return exec;
}

// During the nuxt removal, import/namespace started failing

export class RDXClient implements v1.DockerDesktopClient {
  constructor(info?: { arch: string, hostname: string }) {
    if (info) {
      Object.assign(this.host, info);
    }
  }

  /**
   * makeRequest is a helper for ddClient.extension.vm.service.<HTTP method>
   * that wraps ddClient.extension.vm.service.request().
   */
  protected makeRequest(method: string, url: string, data?: any): Promise<unknown> {
    const headers: Record<string, string> = {};

    if (typeof data === 'object') {
      // For objects, pass the value as JSON.
      headers['Content-Type'] = 'application/json';
      data = JSON.stringify(data);
    }

    return this.request({
      method, url, data, headers,
    });
  }

  /**
   * Perform an extension service HTTP request.
   *
   * `config.url` supports either:
   * - Relative URLs (for example `/foo/...`), which are resolved against the
   *   current extension socket endpoint (`x-rd-extension://<id>/socket`).
   * - Absolute URLs (for example `http://...`), which are fetched directly.
   *   Because extension pages already have CORS disabled, it is recommended
   *   that callers use `fetch` directly instead.
   */
  protected async request(config: v1.RequestConfig): Promise<unknown> {
    // `BodyInit` types that `fetch` already knows how to serialize on its
    // own; only plain objects need to be turned into a JSON string here.
    function isFetchBodyInit(value: unknown): boolean {
      if (ArrayBuffer.isView(value)) {
        return true;
      }
      return [Blob, FormData, URLSearchParams, ArrayBuffer].some(c => value instanceof c);
    }

    // Extension pages run under x-rd-extension://<id>/ui/...; the VM service
    // endpoint is available at x-rd-extension://<id>/socket.
    const socketEndpoint = new URL('/socket', document.location.href);
    let url = config.url;
    let body = config.data;

    if (body && typeof body === 'object' && !isFetchBodyInit(body)) {
      body = JSON.stringify(body);
    }

    if (!URL.canParse(url)) {
      url = new URL(url.replace(/^\//, ''), `${ socketEndpoint.href }/`).href;
    }

    const response = await fetch(url, {
      method:  config.method,
      headers: config.headers,
      body,
    });
    const responseText = await response.text();
    let message: unknown = responseText;

    try {
      if (responseText) {
        message = JSON.parse(responseText);
      }
    } catch {
      // Body is not JSON, return it as-is.
    }

    if (response.status >= 200 && response.status < 300) {
      return message;
    }

    return Promise.reject({
      statusCode: response.status,
      message:    typeof message === 'string' ? message : JSON.stringify(message),
    });
  }

  extension: v1.Extension & { id?: string, version?: string } = {
    vm: {
      cli:     { exec: getExec('container') },
      service: {
        request: (config: v1.RequestConfig) => this.request(config),
        get:     (url: string) => this.makeRequest('GET', url),
        post:    (url: string, data: any) => this.makeRequest('POST', url, data),
        put:     (url: string, data: any) => this.makeRequest('PUT', url, data),
        patch:   (url: string, data: any) => this.makeRequest('PATCH', url, data),
        delete:  (url: string) => this.makeRequest('DELETE', url),
        head:    (url: string) => this.makeRequest('HEAD', url),
      },
    },
    host:    { cli: { exec: getExec('host') } },
    image:   extensionContext.extensionVersion ? `${ extensionId }:${ extensionContext.extensionVersion }` : extensionId,
    id:      extensionId,
    version: extensionContext.extensionVersion ?? '',
  };

  desktopUI = {
    dialog: {
      showOpenDialog(options: Electron.OpenDialogOptions): Promise<v1.OpenDialogResult> {
        // Use structuredClone() to ensure we only pass cloned data structures to
        // the main process.
        return ipcRenderer.invoke('extensions/ui/show-open', structuredClone(options ?? {}));
      },
    },
    navigate: {} as v1.NavigationIntents,
    toast:    {
      success(msg: string) {
        ipcRenderer.send('extensions/ui/toast', 'success', `${ msg }`);
      },
      warning(msg: string) {
        ipcRenderer.send('extensions/ui/toast', 'warning', `${ msg }`);
      },
      error(msg: string) {
        ipcRenderer.send('extensions/ui/toast', 'error', `${ msg }`);
      },
    },
  };

  host: v1.Host = {
    openExternal: (url: string) => {
      ipcRenderer.send('extensions/open-external', url);
    },
    platform: process.platform,
    arch:     extensionContext.arch ?? '<unknown>',
    hostname: extensionContext.hostname ?? '<unknown>',
  };

  docker = {
    cli:            { exec: getExec('docker-cli') },
    listNamespaces: async() => {
      const results = await this.docker.cli.exec('namespace', ['list', '--quiet']);

      if (results.code || results.signal) {
        throw new Error(`failed to inspect namespaces: ${ results.stderr }`);
      }

      return results.lines().map(n => n.trim()).filter(n => n);
    },
    listContainers: async(options: DockerListContainersOptions = {}) => {
      // Unfortunately, there's no command line option to just make an API call,
      // and `container ls` by itself doesn't provide all the info.
      const lsArgs = ['ls', '--format={{json .}}', '--no-trunc'];

      lsArgs.push(`--all=${ options.all ?? false }`);
      if ((options.limit ?? -1) > -1) {
        lsArgs.push(`--last=${ options.limit }`);
      }
      if (options.filters !== undefined) {
        lsArgs.push(`--filter=${ options.filters }`);
      }
      if (options.namespace) {
        lsArgs.unshift(`--namespace=${ options.namespace }`);
      }

      const lsResult = await this.docker.cli.exec('container', lsArgs);

      if (lsResult.code || lsResult.signal) {
        throw new Error(`failed to list containers: ${ lsResult.stderr }`);
      }

      const lsContainers = lsResult.parseJsonLines();

      if (lsContainers.length === 0) {
        return [];
      }

      // We need to run `container inspect` to add more info.
      const inspectArgs = [
        '--format={{json .}}',
        options.size ? ['--size=true'] : [],
        lsContainers.map(c => c.ID),
        options.namespace ? [`--namespace=${ options.namespace }`] : [],
      ].flat();

      const inspectResults = await this.docker.cli.exec('inspect', inspectArgs);

      if (inspectResults.code || inspectResults.signal) {
        throw new Error(`failed to inspect containers: ${ inspectResults.stderr }`);
      }

      const inspectContainers = inspectResults.parseJsonLines().flat();

      return lsContainers.map((c) => {
        const details = inspectContainers.find(i => i.Id.startsWith(c.ID));

        function pick<K extends string | readonly [string, string]>(object: any, ...prop: K[])
          : { [key in K as key extends string ? key : key[1]]: any } {
          const result: Record<string, any> = {};

          for (const p of prop) {
            const [key, newKey] = (Array.isArray(p) ? p : [p, p]) as [string, string];

            if (key in (object ?? {})) {
              result[newKey] = object[key];
            }
          }

          return result as any;
        }

        // The Docker Engine API prefixes container names with '/'; the CLI
        // output we parse strips it, so restore it to match the Engine API.
        const names = (typeof c.Names === 'string' ? c.Names.split(/\s+/g) : Array.from(c.Names))
          .map((name: string) => (name.startsWith('/') ? name : `/${ name }`));

        return {
          ...pick(c, 'Image', 'Command', 'Status'),
          ...pick(details, 'Id', 'NetworkSettings', 'Mounts'),
          ...pick(details, ['Image', 'ImageID'] as const),
          HostConfig: details.HostConfig ?? {},
          SizeRootFs: details.SizeRootFs ?? -1,
          SizeRw:     details.SizeRw ?? -1,
          Ports:      details.NetworkSettings?.Ports ?? {},
          ...pick(details.Config, 'Labels'),
          ...pick(details.State, ['Status', 'State'] as const),
          Names:      names,
          Created:    Date.parse(c.CreatedAt).valueOf(),
          Started:    Date.parse(details.State.StartedAt).valueOf(),
        };
      });
    },
    listImages: async(options: DockerListImagesOptions = {}) => {
      const lsArgs = ['ls', '--format={{json .}}', '--no-trunc'];

      lsArgs.push(`--all=${ options.all ?? false }`);
      if (options.filters !== undefined) {
        lsArgs.push(`--filter=${ options.filters }`);
      }
      lsArgs.push(`--digests=${ options.digests ?? false }`);
      if (options.namespace) {
        lsArgs.unshift(`--namespace=${ options.namespace }`);
      }

      const lsResult = await this.docker.cli.exec('image', lsArgs);

      if (lsResult.code || lsResult.signal) {
        throw new Error(`failed to list images: ${ lsResult.stderr }`);
      }

      const lsImages = lsResult.parseJsonLines();

      if (lsImages.length === 0) {
        return [];
      }

      const inspectArgs = [
        options.namespace ? [`--namespace=${ options.namespace }`] : [],
        ['--format', 'json'],
        lsImages.map(i => i.ID),
      ].flat();
      const inspectResults = await this.docker.cli.exec('inspect', inspectArgs);

      if (inspectResults.code || inspectResults.signal) {
        throw new Error(`failed to inspect images: ${ inspectResults.stderr }`);
      }

      // When doing JSON format, docker CLI returns an array, but nerdctl
      // returns JSON lines.  ParseJsonLines + flat() deals with the difference.
      const inspectImages = inspectResults.parseJsonLines().flat();
      const mergedImages = lsImages.map((image) => {
        let inspected = inspectImages.find(i => i.Id === image.ID);

        // nerdctl uses the config digest for inspectImages[*].Id (or at least
        // a different value than image.ID); we need to try to match it up to
        // the desired inspect result via digests instead.
        inspected ||= inspectImages.find(i => (i.RepoDigests as any[]).some(d => d.endsWith(image.Digest)));

        return { ...image, ...inspected ?? {} };
      });

      return mergedImages.map((i) => {
        const containers = parseInt(i.Containers, 10);

        return {
          Id:          i.Id,
          ParentId:    i.Parent ?? '',
          RepoTags:    i.RepoTags,
          Created:     Date.parse(i.Created).valueOf(),
          Size:        i.Size,
          SharedSize:  -1,
          VirtualSize: i.VirtualSize ?? i.Size,
          Labels:      i.Config?.Labels ?? {},
          Containers:  isNaN(containers) ? -1 : containers,
        };
      });
    },
  };
}

export default function initExtensions(): void {
  if (document.location.protocol !== 'x-rd-extension:') {
    console.debug(`Not adding extension API to ${ document.location.protocol }`);

    return;
  }

  Electron.contextBridge.exposeInMainWorld('ddClient', new RDXClient());
  // Assigning from inside the main world keeps these writable.  Some
  // extensions ship their own themes and assign over ours, which a
  // contextBridge exposure would break.
  Electron.contextBridge.executeInMainWorld({
    func: (themes: unknown) => {
      (globalThis as any).__ddMuiV5Themes = themes;
      (globalThis as any).__ddMuiV6Themes = themes;
    },
    args: [extensionThemes],
  });

  window.addEventListener('unload', () => {
    function canClose(proc: execProcess): proc is execProcess & v1.ExecProcess {
      return 'close' in proc;
    }

    for (const [id, proc] of Object.entries(outstandingProcesses)) {
      if (canClose(proc)) {
        try {
          proc.close();
        } catch (ex) {
          console.debug(`failed to close process ${ id }:`, ex);
        }
      }
    }
  });
}
