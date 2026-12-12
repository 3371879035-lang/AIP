const test = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const { readFileSync } = require('node:fs');
const vm = require('node:vm');

test('native picker cancellation preserves backend state; renderer receives no extra authority', async () => {
  const app = new EventEmitter();
  let quits = 0, stops = 0, restores = 0, focuses = 0, releaseStop;
  app.setPath = () => {}; app.whenReady = () => Promise.resolve(); app.quit = () => { quits++; };
  app.requestSingleInstanceLock = () => true;
  let handler, window, options, page;
  const backendCalls = [];
  let inspected = {view:{candidate:'C:\\AIP-results\\review'}}, openError = '';
  const opened = [];
  const host = { invoke: async (...args) => { backendCalls.push(args); return args[0] === 'Inspect' ? inspected : 'backend-result'; },
    stop: () => { stops++; return new Promise(resolve => { releaseStop = resolve; }); } };
  class Window extends EventEmitter {
    constructor(value) { super(); options = value; window = this; this.webContents = new EventEmitter();
      this.webContents.setWindowOpenHandler = value => { this.open = value; }; this.webContents.send = () => {}; }
    loadURL(value) { page = value; return Promise.resolve(); }
    isMinimized() { return true; }
    restore() { restores++; }
    show() {}
    focus() { focuses++; }
  }
  const dialogs = [];
  let result = { canceled: true, filePaths: [] };
  vm.runInNewContext(readFileSync(require.resolve('./main.cjs'), 'utf8'), {
    __dirname, console, process: { env: { AIP_HOME: 'fixture-home', AIP_DESKTOP_HOST: 'fixture-host' }, platform: 'win32' },
    require(name) {
      if (name === 'electron') return { app, BrowserWindow: Window, Menu: { setApplicationMenu() {} },
        shell: {openPath:async path=>{opened.push(path);return openError;}},
        ipcMain: { handle(channel, fn) { assert.equal(channel, 'aip:invoke'); handler = fn; } },
        dialog: { showOpenDialog: async (owner, settings) => { assert.equal(owner, window); dialogs.push(settings); return result; } } };
      if (name === './host.cjs') return { startHost: () => host };
      if (name === 'node:fs') return { mkdirSync() {} };
      return require(name);
    },
  });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(options.webPreferences.nodeIntegration, false);
  assert.equal(options.webPreferences.contextIsolation, true);
  assert.equal(options.webPreferences.sandbox, true);
  assert.equal(window.open().action, 'deny');
  app.emit('second-instance');
  assert.equal(restores, 1, 'a later launch must restore the existing window');
  assert.equal(focuses, 1);
  const owned = { sender: window.webContents, senderFrame: { url: page } };
  assert.equal(await handler(owned, 'ChooseWorkspace', []), '');
  assert.equal((await handler(owned, 'ChooseInputs', [])).length, 0);
  await handler(owned, 'ExportBackups', ['a','run','delivery']);
  assert.equal(backendCalls.length, 0);
  assert.equal(dialogs[0].properties[0], 'openDirectory');
  result = { canceled: false, filePaths: ['C:\\notes.docx'] };
  const inputs = await handler(owned, 'ChooseInputs', []);
  assert.equal(inputs[0].path, result.filePaths[0]); assert.equal(inputs[0].display_name, 'notes.docx');
  assert.equal(await handler(owned, 'Version', []), 'backend-result');
  await assert.rejects(handler({ sender: {}, senderFrame: { url: page } }, 'Submit', []), /Unowned/);
  await assert.rejects(handler({ sender: window.webContents, senderFrame: { url: 'https://example.invalid' } }, 'Submit', []), /Unowned/);
  assert.equal(backendCalls.length, 1);
  await handler(owned, 'RevealResult', ['session-a','run-a']);
  assert.deepEqual(backendCalls.at(-1), ['Inspect',['session-a','run-a']]);
  assert.deepEqual(opened, ['C:\\AIP-results\\review']);
  inspected = {view:{}};
  await assert.rejects(handler(owned, 'RevealResult', ['session-a','run-a']), /没有可查看/);
  assert.equal(opened.length,1);
  inspected = {view:{candidate:'C:\\AIP-results\\review'}};openError='File manager failed';
  await assert.rejects(handler(owned, 'RevealResult', ['session-a','run-a']), /File manager failed/);
  openError = '';
  result = {canceled:false, filePaths:['chosen-directory']};
  await handler(owned, 'ExportBackups', ['a','run','delivery','renderer-supplied-path']);
  assert.deepEqual(Array.from(backendCalls.at(-1)[1]), ['a','run','delivery','chosen-directory']);
  assert.equal(opened.at(-1),'backend-result');
  let prevented = 0;
  app.emit('before-quit', { preventDefault() { prevented++; } });
  assert.equal(prevented, 1); assert.equal(stops, 1); assert.equal(quits, 0);
  releaseStop();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(quits, 1);
  app.emit('before-quit', { preventDefault() { prevented++; } });
  assert.equal(prevented, 1); assert.equal(stops, 1);
});

test('a secondary launch exits before opening another window, host or profile lifecycle', () => {
  const app = new EventEmitter();
  let quits = 0;
  app.setPath = () => {};
  app.requestSingleInstanceLock = () => false;
  app.quit = () => { quits++; };
  app.whenReady = () => { throw new Error('secondary process reached desktop startup'); };
  vm.runInNewContext(readFileSync(require.resolve('./main.cjs'), 'utf8'), {
    __dirname, console, process: { env: { AIP_HOME: 'fixture-home' }, platform: 'win32' },
    require(name) {
      if (name === 'electron') return { app };
      if (name === './host.cjs') return { startHost() { throw new Error('secondary process started a host'); } };
      if (name === 'node:fs') return { mkdirSync() {} };
      return require(name);
    },
  });
  assert.equal(quits, 1);
  assert.equal(app.listenerCount('before-quit'), 0);
});
