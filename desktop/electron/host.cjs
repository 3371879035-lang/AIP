const { spawn } = require('node:child_process');
const { createInterface } = require('node:readline');

// This is an IPC correlation table, not a second task/session registry.
function startHost(executable, emit, launch = spawn) {
  const child = launch(executable, ['--host'], { stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true });
  let sequence = 0, failure;
  const pending = new Map();
  const fail = error => {
    failure = error;
    for (const item of pending.values()) item.reject(error);
    pending.clear();
  };
  child.on('error', fail);
  child.stdin.on('error', fail);
  child.stdout.on('error', fail);
  const exited = new Promise(resolve => child.once('close', code => {
    fail(new Error(`AIP backend stopped (${code ?? 'signal'})`));
    resolve();
  }));
  const lines = createInterface({ input: child.stdout });
  lines.on('line', line => {
    try {
      const message = JSON.parse(line);
      if (typeof message.event === 'string') { emit(message.event, message.payload); return; }
      const item = pending.get(message.id);
      if (!item) throw new Error('Unmatched AIP backend response');
      pending.delete(message.id);
      if (message.error) item.reject(new Error(message.error));
      else item.resolve(message.result);
    } catch (error) { fail(error); child.stdin.end(); }
  });
  return {
    invoke(method, args) {
      if (failure) return Promise.reject(failure);
      const id = ++sequence;
      return new Promise((resolve, reject) => {
        pending.set(id, { resolve, reject });
        child.stdin.write(JSON.stringify({ id, method, args }) + '\n', error => {
          if (error) { pending.delete(id); reject(error); }
        });
      });
    },
    async stop() {
      child.stdin.end();
      const timer = setTimeout(() => child.kill(), 5000);
      try { await exited; } finally { clearTimeout(timer); lines.close(); }
    },
  };
}

module.exports = { startHost };
