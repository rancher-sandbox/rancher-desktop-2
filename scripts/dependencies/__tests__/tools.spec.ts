/**
 * @jest-environment node
 */

import { jest } from '@jest/globals';

import mockModules from '@/pkg/rancher-desktop/utils/testUtils/mockModules';
import { DependencyManifest, DownloadContext, parseSha256Checksum } from '@/scripts/lib/dependencies';

const modules = mockModules({
  '@/scripts/lib/download': {
    download:      jest.fn((_: DownloadContext) => Promise.reject(new Error('download should not be triggered'))),
    downloadTarGZ: jest.fn(() => Promise.reject(new Error('downloadTarGZ should not be triggered'))),
  },
});

const { DockerProvidedCredHelper } = await import('../tools');

const sha = (hex: string) => parseSha256Checksum(`sha256:${ hex.padEnd(64, '0') }`);

/** A context for a linux/amd64 install, where two credential helpers are expected. */
function contextFor(manifest: DependencyManifest): DownloadContext {
  return {
    dependencies:       manifest,
    manifestPath:       'dependencies.yaml',
    dependencyPlatform: 'linux',
    platform:           'linux',
    arch:               'x64',
    goPlatform:         'linux',
    goArch:             'amd64',
    resourcesDir:       '/nonexistent/resources',
    binDir:             '/nonexistent/bin',
    dockerPluginsDir:   '/nonexistent/docker-plugins',
    hostDir:            '/nonexistent/host',
  };
}

describe('DockerProvidedCredHelper.download', () => {
  it('does nothing when context does not match any assets', async() => {
    const context = contextFor({
      thing: { version: '0.9.7', assets: [] },
    });

    await expect(new DockerProvidedCredHelper('thing').download(context)).resolves.toBeUndefined();
    expect(modules['@/scripts/lib/download'].download).not.toHaveBeenCalled();
  });

  it('throws when context does not match any assets, but platform does', async() => {
    const context = contextFor({
      thing: {
        version: '0.9.7',
        assets:  [
          { platform: 'linux', arch: 'arm64', filename: 'f', url: 'https://example.com', checksum: sha('1') }],
      },
    });

    await expect(new DockerProvidedCredHelper('thing').download(context)).rejects.toThrow(/No matching assets/);
  });
});
