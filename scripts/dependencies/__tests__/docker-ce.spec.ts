/**
 * @jest-environment node
 */

import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';

import { jest } from '@jest/globals';
import * as openpgp from 'openpgp';

import { containerdMinimum, DockerCE, dockerCEReleases, parseContainerdVersion, parseInReleaseSha256, parsePackages, verifyInRelease } from '../docker-ce';
import { Nerdctl } from '../nerdctl';

const HASH_A = 'a'.repeat(64);
const HASH_B = 'b'.repeat(64);

async function sign(text: string) {
  const { privateKey, publicKey } = await openpgp.generateKey({ type: 'ecc', userIDs: [{ name: 'test' }], format: 'armored' });
  const key = await openpgp.readPrivateKey({ armoredKey: privateKey });
  const cleartextMessage = await openpgp.sign({
    message: await openpgp.createCleartextMessage({ text }), signingKeys: key,
  });
  const fingerprint = (await openpgp.readKey({ armoredKey: publicKey })).getFingerprint().toUpperCase();

  return { cleartextMessage, publicKey, fingerprint };
}

describe('verifyInRelease', () => {
  it('returns the signed text', async() => {
    const { cleartextMessage, publicKey, fingerprint } = await sign('Suite: trixie\n');

    await expect(verifyInRelease(cleartextMessage, publicKey, fingerprint)).resolves.toMatch(/^Suite: trixie\s*$/);
  });

  it('rejects text changed after signing', async() => {
    const { cleartextMessage, publicKey, fingerprint } = await sign('Suite: trixie\n');

    await expect(verifyInRelease(cleartextMessage.replace('trixie', 'forky'), publicKey, fingerprint)).rejects.toThrow();
  });

  it('rejects a key other than the pinned one', async() => {
    const { cleartextMessage, publicKey } = await sign('Suite: trixie\n');

    await expect(verifyInRelease(cleartextMessage, publicKey)).rejects.toThrow(/expected 9DC85822/);
  });
});

describe('parseInReleaseSha256', () => {
  it('reads only the sha256 section', () => {
    const text = [
      'Suite: trixie',
      'MD5Sum:',
      ` ${ 'c'.repeat(32) }   10 stable/binary-amd64/Packages`,
      'SHA256:',
      ` ${ HASH_A }   20 stable/binary-amd64/Packages`,
      ` ${ HASH_B }   30 stable/binary-arm64/Packages`,
      'SHA512:',
      ` ${ 'd'.repeat(128) }   40 stable/binary-amd64/Packages`,
    ].join('\n');

    expect(parseInReleaseSha256(text)).toEqual({
      'stable/binary-amd64/Packages': { sha256: HASH_A, size: 20 },
      'stable/binary-arm64/Packages': { sha256: HASH_B, size: 30 },
    });
  });
});

describe('dockerCEReleases', () => {
  const stanza = (pkg: string, version: string) => ({ Package: pkg, Version: version, Filename: `${ pkg }_${ version }.deb` });

  it('keeps docker-ce, one stanza per release, preferring the later revision', () => {
    const stanzas = parsePackages([
      'Package: docker-ce\nVersion: 5:29.9.3-1~debian.13~trixie\nFilename: first.deb',
      'Package: docker-ce\nVersion: 5:29.9.3-2~debian.13~trixie\nFilename: second.deb',
      'Package: docker-ce-cli\nVersion: 5:29.9.3-1~debian.13~trixie\nFilename: cli.deb',
      'Package: docker-ce\nVersion: 5:28.1.0-1~debian.13~trixie\nFilename: old.deb',
    ].join('\n\n'));
    const releases = dockerCEReleases(stanzas);

    expect([...releases.keys()].sort()).toEqual(['28.1.0', '29.9.3']);
    expect(releases.get('29.9.3')?.Filename).toBe('second.deb');
  });

  it('ignores a version that is not a release', () => {
    expect(dockerCEReleases([stanza('docker-ce', '5:29.0.0~rc1-1~debian.13~trixie')]).size).toBe(0);
  });
});

describe('parseContainerdVersion', () => {
  it('reads the first ARG, without the v prefix and digest', () => {
    const dockerfile = 'FROM scratch\nARG CONTAINERD_VERSION=v2.1.1@cb1076646aa3740577fafbf3d914198b7fe8e3f7\nARG CONTAINERD_VERSION\n';

    expect(parseContainerdVersion(dockerfile)).toBe('2.1.1');
  });

  it('keeps a prerelease, which sorts below its release', () => {
    expect(parseContainerdVersion('ARG CONTAINERD_VERSION=v2.3.0-rc.1@abc\n')).toBe('2.3.0-rc.1');
  });

  it('rejects a Dockerfile without the ARG', () => {
    expect(() => parseContainerdVersion('ARG CONTAINERD_VERSION\n')).toThrow(/CONTAINERD_VERSION/);
  });
});

describe('containerdMinimum', () => {
  const depends = (value: string) => ({ Package: 'docker-ce', Version: '5:29.6.0-1~debian.13~trixie', Depends: value });

  it('reads the >= minimum from Depends', () => {
    expect(containerdMinimum(depends('docker-ce-cli, containerd.io (>= 2.1.5), iptables (>= 1.4)'))).toBe('2.1.5');
  });

  it('ignores a Debian revision after the version', () => {
    expect(containerdMinimum(depends('containerd.io (>= 1.7.27-1)'))).toBe('1.7.27');
  });

  it('returns null when there is no minimum', () => {
    expect(containerdMinimum(depends('containerd.io, iptables'))).toBeNull();
    expect(containerdMinimum(depends('iptables'))).toBeNull();
    expect(containerdMinimum({ Package: 'docker-ce' })).toBeNull();
  });

  it('rejects a constraint that is not a minimum', () => {
    expect(() => containerdMinimum(depends('containerd.io (= 1.7.27)'))).toThrow(/not a ">=" minimum/);
    expect(() => containerdMinimum(depends('containerd.io (>= 1.7.27) | containerd'))).toThrow(/not a ">=" minimum/);
  });
});

describe('DockerCE', () => {
  const sha256 = (data: string) => crypto.createHash('sha256').update(data).digest('hex');
  const debs: Record<string, string> = { amd64: 'amd64 deb', arm64: 'arm64 deb' };

  /**
   * Serves a signed repository in place of download.docker.com, after `tamper`
   * changes any of its files.  It holds one docker-ce release for each entry of
   * `depends`, which maps the release to its `Depends` line.  The pinned
   * nerdctl is 2.4.3, whose Dockerfile bundles containerd 2.4.3.
   */
  async function serveRepository(
    tamper: (files: Record<string, string>) => void = () => {},
    depends: Record<string, string> = { '29.10.1': 'containerd.io (>= 2.1.5)' },
  ) {
    const files: Record<string, string> = {};
    const sums: string[] = [];

    for (const arch of ['amd64', 'arm64']) {
      const deb = `dists/trixie/pool/stable/${ arch }/docker-ce.deb`;
      const index = `stable/binary-${ arch }/Packages`;
      const packages = Object.entries(depends).map(([version, dependency]) => {
        return `Package: docker-ce\nVersion: 5:${ version }-1~debian.13~trixie\nDepends: ${ dependency }\nFilename: ${ deb }\nSHA256: ${ sha256(debs[arch]) }\n`;
      }).join('\n');

      files[deb] = debs[arch];
      files[`dists/trixie/${ index }`] = packages;
      sums.push(` ${ sha256(packages) } ${ packages.length } ${ index }`);
    }
    const { cleartextMessage, publicKey, fingerprint } = await sign(`Suite: trixie\nSHA256:\n${ sums.join('\n') }\n`);

    files['dists/trixie/InRelease'] = cleartextMessage;
    files.gpg = publicKey;
    tamper(files);
    jest.spyOn(Nerdctl.prototype, 'currentVersion', 'get').mockResolvedValue('2.4.3');
    jest.spyOn(global, 'fetch').mockImplementation((url) => {
      const dockerfile = 'https://raw.githubusercontent.com/containerd/nerdctl/v2.4.3/Dockerfile';
      const body = String(url) === dockerfile
        ? 'ARG CONTAINERD_VERSION=v2.4.3@4c315d1b6e22360ebab31214e9e4302f503988df\n'
        : files[String(url).replace('https://download.docker.com/linux/debian/', '')];

      return Promise.resolve(body === undefined ? new Response(null, { status: 404 }) : new Response(body));
    });

    return Object.assign(new DockerCE(), { signingKeyFingerprint: fingerprint });
  }

  beforeEach(() => {
    jest.spyOn(console, 'log').mockImplementation(() => {});
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it('takes versions and assets from the verified repository', async() => {
    const dockerCE = await serveRepository();

    await expect(dockerCE.getAvailableVersions()).resolves.toEqual(['29.10.1']);
    await expect(dockerCE.getAssets('29.10.1')).resolves.toEqual([
      expect.objectContaining({ arch: 'amd64', checksum: `sha256:${ sha256(debs.amd64) }` }),
      expect.objectContaining({ arch: 'arm64', checksum: `sha256:${ sha256(debs.arm64) }` }),
    ]);
  });

  it('leaves out releases that need a newer containerd than nerdctl bundles', async() => {
    const dockerCE = await serveRepository(() => {}, {
      '29.5.0':  'containerd.io (>= 1.7.27)',
      '29.10.1': 'containerd.io (>= 2.4.3)',
      '29.11.0': 'containerd.io (>= 2.4.4)',
      '29.12.0': 'containerd.io (>= 3.0.0)',
      '29.2.0':  'iptables',
    });

    await expect(dockerCE.getAvailableVersions()).resolves.toEqual(['29.5.0', '29.10.1', '29.2.0']);
    await expect(dockerCE.latestVersion).resolves.toBe('29.10.1');
  });

  it('rejects an InRelease changed after signing', async() => {
    const dockerCE = await serveRepository((files) => {
      files['dists/trixie/InRelease'] = files['dists/trixie/InRelease'].replace('Suite: trixie', 'Suite: forky');
    });

    await expect(dockerCE.getAvailableVersions()).rejects.toThrow(/Signed digest did not match/);
  });

  it('rejects a Packages index whose sha256 InRelease does not list', async() => {
    const dockerCE = await serveRepository((files) => {
      files['dists/trixie/stable/binary-arm64/Packages'] += 'Depends: tampered\n';
    });

    await expect(dockerCE.getAvailableVersions()).rejects.toThrow(/binary-arm64\/Packages has sha256/);
  });

  it('rejects a deb whose sha256 differs from its Packages stanza', async() => {
    const dockerCE = await serveRepository((files) => {
      files['dists/trixie/pool/stable/amd64/docker-ce.deb'] = 'tampered deb';
    });

    await expect(dockerCE.getAssets('29.10.1')).rejects.toThrow(/checksum mismatch/);
    // downloadAndHash keeps the rejected bytes for inspection.
    await fs.promises.rm(path.join(os.tmpdir(), 'rddepman-mismatch-docker-ce.deb'), { force: true });
  });
});
