const { contextBridge, ipcRenderer } = require('electron');

const methods = 'Version CreateSession UpdateSession Submit Continue QueueInput History Inspect PendingApprovals AnswerApproval Stop Cancel ApplyDelivery RevealResult ExportBackups Models ModelSettings SaveModelSettings ChooseWorkspace ChooseInputs'.split(' ');
contextBridge.exposeInMainWorld('aip', {
  ...Object.fromEntries(methods.map(method => [method, (...args) => ipcRenderer.invoke('aip:invoke', method, args)])),
  onEvent(name, listener) {
    const handler = (_event, eventName, payload) => { if (eventName === name) listener(payload); };
    ipcRenderer.on('aip:host-event', handler);
    return () => ipcRenderer.removeListener('aip:host-event', handler);
  },
});
