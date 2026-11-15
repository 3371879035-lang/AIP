const test = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const { PassThrough } = require('node:stream');
const { readFileSync } = require('node:fs');
const vm = require('node:vm');
const { startHost } = require('./host.cjs');

function fixture() {
  const child = new EventEmitter();
  child.stdin = new PassThrough(); child.stdout = new PassThrough();
  child.kill = () => child.emit('close', null);
  child.stdin.on('finish', () => child.emit('close', 0));
  const sent = [], events = [];
  child.stdin.on('data', data => sent.push(JSON.parse(data.toString())));
  const host = startHost('AIP.exe', (...args) => events.push(args), (file, args, options) => {
    assert.equal(file, 'AIP.exe'); assert.deepEqual(args, ['--host']); assert.equal(options.windowsHide, true);
    return child;
  });
  return { child, host, sent, events, reply: value => child.stdout.write(JSON.stringify(value) + '\n') };
}

test('independent requests are correlated out of order; events do not become results', async () => {
  const f = fixture();
  const first = f.host.invoke('Submit', ['a', { text: 'first' }]);
  const second = f.host.invoke('Submit', ['b', { text: 'second' }]);
  assert.equal(f.sent.length, 2);
  f.reply({ event: 'aip:event', payload: { run_id: 'run-b' } });
  f.reply({ id: 2, result: { run_id: 'run-b' } });
  f.reply({ id: 1, result: { run_id: 'run-a' } });
  assert.deepEqual(await second, { run_id: 'run-b' });
  assert.deepEqual(await first, { run_id: 'run-a' });
  assert.deepEqual(f.events, [['aip:event', { run_id: 'run-b' }]]);
  await f.host.stop();
});

test('backend loss rejects outstanding work without retrying or inventing completion', async () => {
  const f = fixture();
  const pending = assert.rejects(f.host.invoke('Submit', ['a', {}]), /backend stopped/);
  f.child.emit('close', 1);
  await pending;
  await assert.rejects(f.host.invoke('Continue', ['a', {}]), /backend stopped/);
  assert.equal(f.sent.length, 1);
  await f.host.stop();
});

test('invalid frames and stream errors fail the connection, not silently approve work', async () => {
  const f = fixture();
  const pending = assert.rejects(f.host.invoke('Submit', ['a', {}]), /Unmatched/);
  f.reply({ id: 999, result: 'done' });
  await pending; await f.host.stop();
  const g = fixture();
  const broken = assert.rejects(g.host.invoke('Version', []), /broken pipe/);
  g.child.stdin.emit('error', new Error('broken pipe'));
  await broken; await g.host.stop();
});

test('preload exposes only the App contract and strips the Electron event object', async () => {
  let api;
  const renderer = new EventEmitter();
  const calls = [];
  renderer.invoke = (...args) => { calls.push(args); return Promise.resolve('ok'); };
  vm.runInNewContext(readFileSync(require.resolve('./preload.cjs'), 'utf8'), {
    require(name) { assert.equal(name, 'electron'); return {
      contextBridge: { exposeInMainWorld(name, value) { assert.equal(name, 'aip'); api = value; } },
      ipcRenderer: renderer,
    }; },
  });
  assert.equal(api.invoke, undefined);
  await api.Submit('a', { text: 'hello' });
  assert.equal(calls[0][0], 'aip:invoke'); assert.equal(calls[0][1], 'Submit');
  assert.equal(calls[0][2][0], 'a');
  const observed = [];
  const unsubscribe = api.onEvent('aip:event', payload => observed.push(payload));
  renderer.emit('aip:host-event', { privileged: true }, 'other', { wrong: true });
  renderer.emit('aip:host-event', { privileged: true }, 'aip:event', { run_id: 'run' });
  assert.deepEqual(observed, [{ run_id: 'run' }]);
  unsubscribe(); assert.equal(renderer.listenerCount('aip:host-event'), 0);
});
