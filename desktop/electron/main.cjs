// Window lifecycle and isolation settings adapted from DeepSeek Harness
// apps/desktop/src/main.ts and single-instance.ts at b2e3b2a0125854567a4a5fcba75782e42fe84901 (MIT).
const { app, BrowserWindow, dialog, ipcMain, Menu, shell } = require('electron');
const { mkdirSync } = require('node:fs');
const { join, basename } = require('node:path');
const { pathToFileURL } = require('node:url');
const { homedir } = require('node:os');
const { startHost } = require('./host.cjs');

const home = process.env.AIP_HOME || (process.platform === 'win32' ? join(process.env.APPDATA, 'AIP') : join(homedir(), '.aip'));
mkdirSync(join(home, 'desktop'), { recursive: true });
app.setPath('userData', join(home, 'desktop'));
const page = pathToFileURL(join(__dirname, 'frontend', 'index.html')).href;
let window, host, stopping = false;

function createWindow() {
  const result = new BrowserWindow({
    title: 'AIP', width: 1380, height: 860, minWidth: 880, minHeight: 620, show: false,
    webPreferences: { preload: join(__dirname, 'preload.cjs'), nodeIntegration: false, contextIsolation: true, sandbox: true, webSecurity: true },
  });
  result.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  result.webContents.on('will-navigate', (event, url) => { if (url !== page) event.preventDefault(); });
  result.once('ready-to-show', () => { if (!result.isDestroyed()) result.show(); });
  result.once('closed', () => { if (window === result) window = undefined; });
  void result.loadURL(page);
  return result;
}

function startPrimary() {
  app.whenReady().then(() => {
    Menu.setApplicationMenu(null);
    if (!process.env.AIP_DESKTOP_HOST) throw new Error('AIP backend executable is missing');
    host = startHost(process.env.AIP_DESKTOP_HOST, (name, payload) => {
      if (window && !window.isDestroyed()) window.webContents.send('aip:host-event', name, payload);
    });
    ipcMain.handle('aip:invoke', async (event, method, args) => {
      if (!window || event.sender !== window.webContents || event.senderFrame?.url !== page) throw new Error('Unowned desktop sender');
      if (method === 'ChooseWorkspace' || method === 'ChooseInputs') {
        const directory = method === 'ChooseWorkspace';
        const result = await dialog.showOpenDialog(window, {
          title: directory ? 'Select AIP workspace' : 'Select task inputs',
          properties: directory ? ['openDirectory'] : ['openFile', 'multiSelections'],
        });
        if (directory) return result.canceled ? '' : result.filePaths[0];
        return result.canceled ? [] : result.filePaths.map(path => ({ path, display_name: basename(path) }));
      }
      if (method === 'ExportBackups') {
        const result = await dialog.showOpenDialog(window, {
          title: '选择保存位置（会新建文件夹，不覆盖现有文件）',
          properties: ['openDirectory', 'createDirectory'],
        });
        if (result.canceled) return;
        const [session, run, delivery] = args;
        const folder = await host.invoke(method, [session, run, delivery, result.filePaths[0]]);
        const error = await shell.openPath(folder);
        if (error) throw new Error('原件已导出到 ' + folder + '，但无法自动打开文件夹。');
        return;
      }
      if (method === 'RevealResult') {
        const receipt = await host.invoke('Inspect', args);
        if (!receipt.view?.candidate) throw new Error('当前没有可查看的成果文件。');
        const error = await shell.openPath(receipt.view.candidate);
        if (error) throw new Error(error);
        return;
      }
      return host.invoke(method, args);
    });
    window = createWindow();
    const focusWindow = () => {
      if (!window) window = createWindow();
      else { if (window.isMinimized()) window.restore(); window.show(); window.focus(); }
    };
    app.on('activate', focusWindow);
    app.on('second-instance', focusWindow);
  }).catch(error => { console.error(error); app.quit(); });

  app.on('window-all-closed', () => { if (process.platform !== 'darwin') app.quit(); });
  app.on('before-quit', event => {
    if (!host || stopping) return;
    event.preventDefault(); stopping = true;
    void host.stop().finally(() => app.quit());
  });
}

if (app.requestSingleInstanceLock()) startPrimary();
else app.quit();
