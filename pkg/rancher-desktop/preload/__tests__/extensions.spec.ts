/**
 * @jest-environment-options {"url": "x-rd-extension://000000000000/ui/index.html"}
 */

import { jest } from '@jest/globals';

import mockModules from '@pkg/utils/testUtils/mockModules';

mockModules({
  electron:                 undefined,
  '@pkg/utils/ipcRenderer': {
    ipcRenderer: { on: jest.fn(), send: jest.fn(), invoke: jest.fn() },
  },
});

/** A minimal fake WebSocket implementation for testing purposes. */
class MockWebSocket {
  static instances: MockWebSocket[] = [];
  url:              string;
  sent:             string[] = [];
  listeners:        Record<string, ((event: any) => void)[]> = {};

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  addEventListener(type: string, listener: (event: any) => void) {
    (this.listeners[type] ??= []).push(listener);
  }

  send(data: string) {
    this.sent.push(data);
  }

  close() {
    this.dispatch('close', {});
  }

  dispatch(type: string, event: any) {
    for (const listener of this.listeners[type] ?? []) {
      listener(event);
    }
  }
}

(globalThis as any).WebSocket = MockWebSocket;

// `extensions.ts` caches the resolved `/exec` URL in module-level state, so
// the module must be re-imported for each test to get a fresh cache.
let RDXClient: typeof import('../extensions').RDXClient;

beforeEach(async() => {
  jest.useFakeTimers();
  MockWebSocket.instances = [];
  jest.resetAllMocks();
  jest.resetModules();
  // jsdom does not define `fetch`, which jest.spyOn() needs in order to wrap it.
  global.fetch ??= jest.fn(() => Promise.reject('fetch not defined'));
  ({ RDXClient } = await import('../extensions'));
});

afterEach(() => {
  jest.useRealTimers();
});

describe('RDXClient', () => {
  describe('docker.listContainers', () => {
    it('restores the leading slash that the Docker Engine API puts on container names', async() => {
      const client = new RDXClient();
      const lsResult = {
        code:           0,
        parseJsonLines: () => [{
          ID:        'abcdef123456',
          Names:     'web', // The CLI strips the leading slash that the Engine API includes.
          Image:     'nginx',
          Command:   '"nginx -g daemon off;"',
          Status:    'Up 5 minutes',
          CreatedAt: '2024-01-01T00:00:00Z',
        }],
      };
      const inspectResult = {
        code:           0,
        parseJsonLines: () => [{
          Id:              'abcdef1234567890',
          Name:            '/web',
          Image:           'nginx',
          ImageID:         'sha256:deadbeef',
          NetworkSettings: { Ports: {} },
          Mounts:          [],
          HostConfig:      {},
          SizeRootFs:      0,
          SizeRw:          0,
          Config:          { Labels: {} },
          State:           { Status: 'running', State: 'running', StartedAt: '2024-01-01T00:00:00Z' },
        }],
      };

      client.docker.cli.exec = jest.fn(() => Promise.resolve<any>(undefined))
        .mockResolvedValueOnce(lsResult)
        .mockResolvedValueOnce(inspectResult) as any;

      const [container] = await client.docker.listContainers();

      expect(container.Names).toEqual(['/web']);
    });
  });

  describe('exec', () => {
    function mockFetchOnce(body: string, ok = true) {
      jest.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
        ok,
        text: () => Promise.resolve(body),
      } as Response);
    }

    it('caches the resolved /exec passthrough URL across calls', async() => {
      mockFetchOnce('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec');

      const client = new RDXClient();
      const resultPromise = client.docker.cli.exec('echo', ['hi']);

      await jest.runAllTimersAsync();
      expect(MockWebSocket.instances).toHaveLength(1);
      expect(MockWebSocket.instances[0].url).toBe('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec');

      MockWebSocket.instances[0].dispatch('open', {});
      MockWebSocket.instances[0].dispatch('message', { data: JSON.stringify({ type: 'close', result: 0 }) });
      await resultPromise;

      // A second call should not fetch the endpoint URL again.
      const secondResultPromise = client.docker.cli.exec('echo', ['again']);

      await jest.runAllTimersAsync();
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      expect(MockWebSocket.instances).toHaveLength(2);

      MockWebSocket.instances[1].dispatch('open', {});
      MockWebSocket.instances[1].dispatch('message', { data: JSON.stringify({ type: 'close', result: 0 }) });
      await secondResultPromise;
    });

    it('invalidates the cached URL so a failed resolution can be retried', async() => {
      jest.spyOn(globalThis, 'fetch')
        .mockRejectedValueOnce(new Error('discovery failed'))
        .mockResolvedValueOnce({
          ok:   true,
          text: () => Promise.resolve('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec'),
        } as Response);

      const client = new RDXClient();

      await expect(client.docker.cli.exec('echo', ['hi'])).rejects.toThrow('discovery failed');
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);

      const resultPromise = client.docker.cli.exec('echo', ['hi']);

      await jest.runAllTimersAsync();
      expect(globalThis.fetch).toHaveBeenCalledTimes(2);
      expect(MockWebSocket.instances).toHaveLength(1);

      MockWebSocket.instances[0].dispatch('open', {});
      MockWebSocket.instances[0].dispatch('message', { data: JSON.stringify({ type: 'close', result: 0 }) });
      await resultPromise;
    });

    it('collects stdout/stderr and resolves with the result code on close', async() => {
      mockFetchOnce('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec');

      const client = new RDXClient();
      const resultPromise = client.docker.cli.exec('echo', ['hi']);

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      expect(socket.sent).toHaveLength(1);
      expect(JSON.parse(socket.sent[0])).toMatchObject({ command: ['echo', 'hi'], scope: 'docker-cli' });

      socket.dispatch('message', { data: JSON.stringify({ type: 'stdout', stdout: 'hello ' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'stdout', stdout: 'world\n' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'stderr', stderr: 'warn\n' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'close', result: 0, cmd: 'echo hi' }) });

      const result = await resultPromise;

      expect(result.stdout).toBe('hello world\n');
      expect(result.stderr).toBe('warn\n');
      expect(result.code).toBe(0);
      expect(result.cmd).toBe('echo hi');
    });

    it('rejects when the server sends an error event', async() => {
      mockFetchOnce('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec');

      const client = new RDXClient();
      const resultPromise = client.docker.cli.exec('echo', ['hi']);

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      socket.dispatch('message', { data: JSON.stringify({ type: 'error', error: 'boom' }) });

      await expect(resultPromise).rejects.toBe('boom');
    });

    it('rejects when the websocket closes unexpectedly without a close event', async() => {
      mockFetchOnce('http://127.0.0.1:1234/passthrough/mock/extensions/test/exec');

      const client = new RDXClient();
      const resultPromise = client.docker.cli.exec('echo', ['hi']);

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      socket.dispatch('close', {});

      await expect(resultPromise).rejects.toThrow('Exec websocket closed unexpectedly');
    });
  });

  describe('streaming exec', () => {
    const execURL = 'http://127.0.0.1:1234/passthrough/mock/extensions/test/exec';

    function startStream(options: { splitOutputLines?: boolean } = {}) {
      const stream = {
        onOutput: jest.fn(),
        onError:  jest.fn(),
        onClose:  jest.fn(),
        ...options,
      };
      const client = new RDXClient();
      const proc = client.docker.cli.exec('echo', ['hi'], { stream });

      return { stream, proc };
    }

    it('calls onClose once and does not call onError after a close message', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream } = startStream();

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      socket.dispatch('message', { data: JSON.stringify({ type: 'close', result: 3 }) });

      expect(stream.onClose).toHaveBeenCalledTimes(1);
      expect(stream.onClose).toHaveBeenCalledWith(3);
      expect(stream.onError).not.toHaveBeenCalled();
    });

    it('calls onError once after an error message', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream } = startStream();

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      socket.dispatch('message', { data: JSON.stringify({ type: 'error', error: 'boom' }) });

      expect(stream.onError).toHaveBeenCalledTimes(1);
      expect(stream.onError).toHaveBeenCalledWith('boom');
      expect(stream.onClose).not.toHaveBeenCalled();
    });

    it('calls onError when the websocket closes without a close message', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream } = startStream();

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('open', {});
      socket.dispatch('close', {});

      expect(stream.onError).toHaveBeenCalledTimes(1);
      expect(stream.onError.mock.calls[0][0]).toEqual(new Error('Exec websocket closed unexpectedly'));
      expect(stream.onClose).not.toHaveBeenCalled();
    });

    it('does not call onError when the caller closes the process', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream, proc } = startStream();

      await jest.runAllTimersAsync();
      MockWebSocket.instances[0].dispatch('open', {});
      proc.close();

      expect(stream.onError).not.toHaveBeenCalled();
      expect(stream.onClose).not.toHaveBeenCalled();
    });

    it('does not create a websocket when closed before the /exec URL resolves', async() => {
      let resolveText: (value: string) => void = () => {};

      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => new Promise<string>((resolve) => {
          resolveText = resolve;
        }),
      } as Response);
      const { stream, proc } = startStream();

      await jest.runAllTimersAsync();
      proc.close();
      resolveText(execURL);
      await jest.runAllTimersAsync();

      expect(MockWebSocket.instances).toHaveLength(0);
      expect(stream.onError).not.toHaveBeenCalled();
    });

    it('calls onError when the /exec URL cannot be resolved', async() => {
      jest.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('discovery failed'));
      const { stream } = startStream();

      await jest.runAllTimersAsync();

      expect(MockWebSocket.instances).toHaveLength(0);
      expect(stream.onError).toHaveBeenCalledWith(new Error('discovery failed'));
    });

    it('passes output chunks through unchanged by default', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream } = startStream();

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('message', { data: JSON.stringify({ type: 'stdout', stdout: 'par' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'stderr', stderr: 'tial\n' }) });

      expect(stream.onOutput.mock.calls).toEqual([[{ stdout: 'par' }], [{ stderr: 'tial\n' }]]);
    });

    it('emits one onOutput call per complete line when splitting output lines', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        ok:   true,
        text: () => Promise.resolve(execURL),
      } as Response);
      const { stream } = startStream({ splitOutputLines: true });

      await jest.runAllTimersAsync();
      const socket = MockWebSocket.instances[0];

      socket.dispatch('message', { data: JSON.stringify({ type: 'stdout', stdout: 'one\ntw' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'stdout', stdout: 'o\r\nthree' }) });
      socket.dispatch('message', { data: JSON.stringify({ type: 'stderr', stderr: 'err\n' }) });

      expect(stream.onOutput.mock.calls).toEqual([
        [{ stdout: 'one' }],
        [{ stdout: 'two' }],
        [{ stderr: 'err' }],
      ]);
    });
  });

  describe('extension.vm.service.request', () => {
    it('resolves relative URLs against the extension socket endpoint', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        status: 200,
        text:   () => Promise.resolve('{"ok":true}'),
      } as Response);

      const client = new RDXClient();
      const result = await client.extension.vm!.service!.get('/foo/bar');

      expect(result).toEqual({ ok: true });
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const [calledUrl] = (globalThis.fetch as jest.Mock).mock.calls[0] as [string, unknown];

      expect(calledUrl).toBe('x-rd-extension://000000000000/socket/foo/bar');
    });

    it('fetches absolute URLs directly, bypassing the extension socket endpoint', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        status: 200,
        text:   () => Promise.resolve('"pong"'),
      } as Response);

      const client = new RDXClient();
      const result = await client.extension.vm!.service!.get('https://example.com/ping');

      expect(result).toBe('pong');
      expect(globalThis.fetch).toHaveBeenCalledTimes(1);
      const [calledUrl] = (globalThis.fetch as jest.Mock).mock.calls[0] as [string, unknown];

      expect(calledUrl).toBe('https://example.com/ping');
    });

    it('rejects with the status code and message on a non-2xx response', async() => {
      jest.spyOn(globalThis, 'fetch').mockResolvedValue({
        status: 404,
        text:   () => Promise.resolve('not found'),
      } as Response);

      const client = new RDXClient();

      await expect(client.extension.vm!.service!.get('/missing')).rejects.toEqual({
        statusCode: 404,
        message:    'not found',
      });
    });
  });
});
