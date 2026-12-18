/**
 * @jest-environment node
 */

import { jest } from '@jest/globals';

import mockModules from '@pkg/utils/testUtils/mockModules';

type Handler = (request: Request) => Promise<Response>;

const kubeServer = 'http://kubernetes.invalid';
const discoveryURL = `${ kubeServer }/api/v1/namespaces/rdd-system/configmaps/rdd-controller-manager`;

const modules = mockModules({
  electron: {
    app:      { isPackaged: false, getAppPath: () => '.' },
    protocol: { handle: jest.fn() },
    session:  {
      defaultSession: {
        protocol: {
          isProtocolHandled: jest.fn(() => false),
          handle:            jest.fn(),
        },
      },
      fromPartition: jest.fn(),
    },
    net: { fetch: jest.fn<typeof fetch>() },
  },
  '@pkg/main/mainEvents': {
    default: {
      handle: jest.fn(),
      invoke: jest.fn(() => Promise.resolve('kube config')),
    },
  },
  '@pkg/utils/environment': { isDevBuild: false },
  '@rdd-client':            {
    KubeConfig: class {
      loadFromString() {}
      getCurrentCluster() {
        return { server: kubeServer };
      }
    },
  },
});

const { net } = modules.electron;
const { handle } = modules.electron.session.defaultSession.protocol;
const fetchMock = net.fetch as jest.MockedFunction<typeof fetch>;

/** Hex-encode an extension name the way the app does for the host name. */
function hexEncode(name: string) {
  return Buffer.from(name).toString('hex');
}

/** Build a controller-manager discovery ConfigMap response. */
function discoveryResponse(passthroughs: Record<string, string[]>[]) {
  const data = Object.fromEntries(passthroughs.map((enabledPassthroughs, i) => {
    return [`group${ i }`, JSON.stringify({ enabledPassthroughs })];
  }));

  return new Response(JSON.stringify({ data }));
}

describe('x-rd-extension protocol handler', () => {
  let setupProtocolHandlers: typeof import('@pkg/utils/protocols').setupProtocolHandlers;
  let extensionHandler: Handler;

  // Respond to discovery with the given passthroughs; everything else is
  // answered with a marker response so the target URL can be examined.
  function mockDiscovery(...passthroughs: Record<string, string[]>[]) {
    fetchMock.mockImplementation((input) => {
      if (String(input) === discoveryURL) {
        return Promise.resolve(discoveryResponse(passthroughs));
      }

      return Promise.resolve(new Response('proxied'));
    });
  }

  beforeEach(async() => {
    jest.resetModules();
    fetchMock.mockReset();
    handle.mockReset();
    ({ setupProtocolHandlers } = await import('@pkg/utils/protocols'));
    setupProtocolHandlers();
    const call = handle.mock.calls.find(([scheme]) => scheme === 'x-rd-extension');

    extensionHandler = call?.[1] as Handler;
  });

  it('registers a handler for the scheme', () => {
    expect(extensionHandler).toBeInstanceOf(Function);
  });

  it('maps the hex-encoded host name to the extension target path', async() => {
    mockDiscovery({ mock: ['extensions'] });

    await extensionHandler(new Request(`x-rd-extension://${ hexEncode('foo/bar:1.0') }/ui/index.html?a=b`));

    const target = (fetchMock.mock.calls.at(-1)?.[0] as unknown as Request).url;

    expect(target).toBe(`${ kubeServer }/passthrough/mock/extensions/${ encodeURIComponent('foo/bar:1.0') }/ui/index.html?a=b`);
  });

  it('keeps the method and body of proxied requests', async() => {
    mockDiscovery({ mock: ['extensions'] });

    await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/socket/api`, {
      method:  'POST',
      headers: { 'Content-Type': 'application/json' },
      body:    '{"key":"value"}',
    }));

    const request = fetchMock.mock.calls.at(-1)?.[0] as unknown as Request;

    expect(request.url).toBe(`${ kubeServer }/passthrough/mock/extensions/ext/socket/api`);
    expect(request.method).toBe('POST');
    expect(request.headers.get('Content-Type')).toBe('application/json');
    expect(await request.text()).toBe('{"key":"value"}');
  });

  it('returns the real URL as text for /exec', async() => {
    mockDiscovery({ mock: ['extensions'] });

    const response = await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));

    expect(await response.text()).toBe(`${ kubeServer }/passthrough/mock/extensions/ext/exec`);
    expect(fetchMock.mock.calls.map(([url]) => String(url))).toEqual([discoveryURL]);
  });

  it('prefers the mock controller over others', async() => {
    mockDiscovery({ lima: ['extensions'] }, { mock: ['extensions'] });

    const response = await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));

    expect(await response.text()).toContain('/passthrough/mock/');
  });

  it('uses another controller when mock is absent', async() => {
    mockDiscovery({ lima: ['extensions'] }, { other: ['serial'] });

    const response = await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));

    expect(await response.text()).toContain('/passthrough/lima/');
  });

  it('does not cache a failed discovery', async() => {
    fetchMock.mockResolvedValueOnce(new Response('', { status: 500, statusText: 'Broken' }));

    await expect(extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`)))
      .rejects.toThrow('500 Broken');

    mockDiscovery({ mock: ['extensions'] });
    const response = await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));

    expect(await response.text()).toContain('/passthrough/mock/');
  });

  it('caches a successful discovery', async() => {
    mockDiscovery({ mock: ['extensions'] });

    await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));
    await extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`));

    const discoveryCalls = fetchMock.mock.calls.filter(([url]) => String(url) === discoveryURL);

    expect(discoveryCalls).toHaveLength(1);
  });

  it('fails when no controller provides extensions', async() => {
    mockDiscovery({ lima: ['serial'] });

    await expect(extensionHandler(new Request(`x-rd-extension://${ hexEncode('ext') }/exec`)))
      .rejects.toThrow('No passthrough controller found');
  });
});
