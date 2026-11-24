import { EventEmitter } from 'node:events';
import os from 'node:os';
import path from 'node:path';

import { jest } from '@jest/globals';

import mockModules from '@pkg/utils/testUtils/mockModules';

class FakeWindow extends EventEmitter {
  static last: FakeWindow;
  id = 1;
  loadURL = jest.fn();
  visible = false;
  minimized = false;
  show = jest.fn(() => {
    if (!this.visible) {
      this.visible = true;
      this.emit('show');
    }
  });

  restore = jest.fn(() => {
    this.minimized = false;
  });

  minimize = () => {
    this.minimized = true;
  };

  isVisible = () => this.visible && !this.minimized;
  isFocused = () => false;
  isMinimized = () => this.minimized;
  webContents = Object.assign(new EventEmitter(), { setWindowOpenHandler: jest.fn(), send: jest.fn() });

  constructor() {
    super();
    FakeWindow.last = this;
  }
}

const closeSplash = jest.fn();
const hideSplash = jest.fn();
const raiseSplash = jest.fn();
const markStartup = jest.fn();
const showErrorBox = jest.fn();
const quit = jest.fn();
const logDir = path.join(os.homedir(), 'Library', 'Logs', 'rancher-desktop');

mockModules({
  electron: {
    app:             { quit },
    ipcMain:         {},
    BrowserWindow:   Object.assign(FakeWindow, { fromId: () => FakeWindow.last ?? null }),
    shell:           {},
    nativeTheme:     {},
    screen:          {},
    WebContentsView: class {},
    dialog:          { showErrorBox },
  },
  '@pkg/utils/logging':       { default: new Proxy({}, { get: () => ({ debug: jest.fn(), info: jest.fn(), log: jest.fn(), error: jest.fn() }) }) },
  '@pkg/window/splash':       {
    closeSplash, hideSplash, raiseSplash, themeBackgroundColor: () => '#FFFFFF',
  },
  '@pkg/utils/startupTiming': { markStartup, reportStartup: jest.fn() },
  '@pkg/utils/paths':         { default: { log_dir: logDir, resources: '/resources' } },
});

/** Create the first window in a fresh copy of the module. */
async function createFirstWindow(options: { show?: boolean }) {
  jest.resetModules();
  const { createWindow } = await import('@pkg/window');

  createWindow('main', 'app://./index.html', options);

  return FakeWindow.last;
}

describe('createWindow', () => {
  beforeEach(() => {
    closeSplash.mockClear();
    hideSplash.mockClear();
    markStartup.mockClear();
    showErrorBox.mockClear();
    quit.mockClear();
  });

  it('closes the splash when a hidden first window shows', async() => {
    const window = await createFirstWindow({ show: false });

    window.webContents.emit('did-finish-load');
    expect(closeSplash).not.toHaveBeenCalled();
    window.emit('show');
    expect(closeSplash).toHaveBeenCalled();
    expect(markStartup).toHaveBeenLastCalledWith('first-window-shown');
  });

  it('closes the splash when a visible first window loads', async() => {
    const window = await createFirstWindow({});

    window.webContents.emit('did-finish-load');
    expect(closeSplash).toHaveBeenCalled();
    expect(markStartup).toHaveBeenLastCalledWith('first-window-loaded');
  });

  it('closes the splash when the first window closes before loading', async() => {
    const window = await createFirstWindow({});

    window.emit('closed');
    expect(closeSplash).toHaveBeenCalled();
    expect(markStartup).toHaveBeenLastCalledWith('first-window-closed');
  });

  it.each([
    { kind: 'visible', options: {} },
    { kind: 'hidden', options: { show: false } },
  ])('shows an error box and quits when a $kind first window fails to load', async({ options }) => {
    const window = await createFirstWindow(options);

    window.webContents.emit('did-fail-load', {}, -9, 'ERR_UNEXPECTED', 'app://./index.html', true);
    expect(hideSplash).toHaveBeenCalled();
    expect(showErrorBox).toHaveBeenCalledTimes(1);
    expect(showErrorBox).toHaveBeenCalledWith(expect.stringContaining('Fatal Error'), expect.stringContaining('(ERR_UNEXPECTED)'));
    const shownLogDir = process.platform === 'win32' ? logDir : path.join('~', 'Library', 'Logs', 'rancher-desktop');

    expect((showErrorBox.mock.calls[0][1] as string).split('\n').pop()).toBe(shownLogDir);
    expect(quit).toHaveBeenCalled();
    expect(hideSplash.mock.invocationCallOrder[0]).toBeLessThan(showErrorBox.mock.invocationCallOrder[0]);
    expect(showErrorBox.mock.invocationCallOrder[0]).toBeLessThan(quit.mock.invocationCallOrder[0]);
    expect(markStartup).toHaveBeenLastCalledWith('first-window-failed');
  });

  it('closes the splash when a visible first window crashes while loading', async() => {
    const window = await createFirstWindow({});

    window.webContents.emit('render-process-gone', {}, { reason: 'crashed', exitCode: 1 });
    expect(closeSplash).toHaveBeenCalled();
    expect(markStartup).toHaveBeenLastCalledWith('first-window-crashed');
  });

  it('keeps the splash when a sub-frame fails to load', async() => {
    const window = await createFirstWindow({});

    window.webContents.emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', 'app://./frame.html', false);
    expect(closeSplash).not.toHaveBeenCalled();
    expect(showErrorBox).not.toHaveBeenCalled();
    expect(quit).not.toHaveBeenCalled();
  });

  it('ignores an aborted first page load', async() => {
    const window = await createFirstWindow({});

    window.webContents.emit('did-fail-load', {}, -3, '', 'app://./index.html', true);
    expect(showErrorBox).not.toHaveBeenCalled();
    expect(quit).not.toHaveBeenCalled();
  });

  it('ignores a failed load after the first window has loaded', async() => {
    const window = await createFirstWindow({});

    window.webContents.emit('did-finish-load');
    window.webContents.emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', 'app://./index.html', true);
    expect(showErrorBox).not.toHaveBeenCalled();
    expect(quit).not.toHaveBeenCalled();
  });

  describe('a hidden first window whose page never reports ready', () => {
    beforeEach(() => jest.useFakeTimers());
    afterEach(() => jest.useRealTimers());

    it('shows after 30 seconds', async() => {
      const window = await createFirstWindow({ show: false });

      jest.advanceTimersByTime(29_999);
      expect(window.show).not.toHaveBeenCalled();
      jest.advanceTimersByTime(1);
      expect(window.show).toHaveBeenCalledTimes(1);
    });

    it('does not show again once it has shown', async() => {
      const window = await createFirstWindow({ show: false });

      window.emit('show');
      jest.advanceTimersByTime(30_000);
      window.webContents.emit('render-process-gone', {}, { reason: 'crashed', exitCode: 1 });
      expect(window.show).not.toHaveBeenCalled();
    });

    it('does not show once it has closed', async() => {
      const window = await createFirstWindow({ show: false });

      window.emit('closed');
      jest.advanceTimersByTime(30_000);
      expect(window.show).not.toHaveBeenCalled();
    });

    it('does not show once its page has failed to load', async() => {
      const window = await createFirstWindow({ show: false });

      window.webContents.emit('did-fail-load', {}, -9, 'ERR_UNEXPECTED', 'app://./index.html', true);
      jest.advanceTimersByTime(30_000);
      window.webContents.emit('render-process-gone', {}, { reason: 'crashed', exitCode: 1 });
      expect(window.show).not.toHaveBeenCalled();
    });

    it('records the crash and shows at once when its renderer crashes', async() => {
      const window = await createFirstWindow({ show: false });

      window.webContents.emit('render-process-gone', {}, { reason: 'crashed', exitCode: 1 });
      expect(window.show).toHaveBeenCalledTimes(1);
      // Other modules record startup marks when they load, so keep only the first window's marks.
      const windowMarks = markStartup.mock.calls.filter(([mark]) => String(mark).startsWith('first-window-'));

      expect(windowMarks).toEqual([['first-window-created'], ['first-window-crashed'], ['first-window-shown']]);
    });
  });
});

describe('openFirstRunDialog', () => {
  it('shows the window only when the page is ready', async() => {
    jest.resetModules();
    const { openFirstRunDialog } = await import('@pkg/window');

    openFirstRunDialog();
    const window = FakeWindow.last;

    window.webContents.emit('ipc-message', {}, 'dialog/load');
    expect(window.webContents.send).not.toHaveBeenCalled();
    expect(window.show).not.toHaveBeenCalled();
    window.webContents.emit('ipc-message', {}, 'dialog/ready');
    expect(window.show).toHaveBeenCalled();
  });

  describe('after the startup timeout has shown the window', () => {
    beforeEach(() => jest.useFakeTimers());
    afterEach(() => jest.useRealTimers());

    it('does not show it again when the page reports ready', async() => {
      jest.resetModules();
      const { openFirstRunDialog } = await import('@pkg/window');

      openFirstRunDialog();
      const window = FakeWindow.last;

      jest.advanceTimersByTime(30_000);
      expect(window.show).toHaveBeenCalledTimes(1);
      window.webContents.emit('ipc-message', {}, 'dialog/ready');
      expect(window.show).toHaveBeenCalledTimes(1);
    });

    it('leaves it minimized when the page reports ready', async() => {
      jest.resetModules();
      const { openFirstRunDialog } = await import('@pkg/window');

      openFirstRunDialog();
      const window = FakeWindow.last;

      jest.advanceTimersByTime(30_000);
      window.minimize();
      window.webContents.emit('ipc-message', {}, 'dialog/ready');
      expect(window.show).toHaveBeenCalledTimes(1);
    });
  });
});

describe('focusFirstRunDialog', () => {
  async function load() {
    jest.resetModules();

    return await import('@pkg/window');
  }

  it('raises the splash until the first-run dialog has shown, then restores the dialog', async() => {
    const { openFirstRunDialog, focusFirstRunDialog } = await load();

    openFirstRunDialog();
    const window = FakeWindow.last;

    raiseSplash.mockClear();
    expect(focusFirstRunDialog()).toBe(true);
    expect(raiseSplash).toHaveBeenCalledTimes(1);
    expect(window.show).not.toHaveBeenCalled();
    expect(window.restore).not.toHaveBeenCalled();

    window.emit('show');
    window.minimize();
    raiseSplash.mockClear();
    expect(focusFirstRunDialog()).toBe(true);
    expect(raiseSplash).not.toHaveBeenCalled();
    expect(window.restore).toHaveBeenCalled();
    expect(window.show).toHaveBeenCalled();
  });

  it('reports a missing first-run dialog', async() => {
    const { focusFirstRunDialog } = await load();

    expect(focusFirstRunDialog()).toBe(false);
  });
});
