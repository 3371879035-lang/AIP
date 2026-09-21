const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { JSDOM } = require(require.resolve('jsdom', { paths: [path.resolve(__dirname, '../../../frontend/node_modules')] }));
const flush = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; };

async function shell(t, overrides = {}, saved = {}) {
  const dir = path.join(__dirname, 'dist');
  const dom = new JSDOM(fs.readFileSync(path.join(dir, 'index.html'), 'utf8'), { url: 'http://aip.test/', runScripts: 'outside-only' });
  t.after(() => dom.window.close());
  const w = dom.window, submissions = [], stops = [], applies = [], listeners = {};
  const pending = { a: deferred(), b: deferred() };
  w.go = { main: { App: {
    Version: async () => 'fixture', Models: async () => [], History: async () => [], CreateSession: async s => s,
    Submit: (id, request) => { submissions.push({ id, request }); return pending[id].promise; },
    Stop: async (...args) => stops.push(args),
    ApplyDelivery: async (...args) => { applies.push(args); return { ...receipt(args[0]), delivery: 'delivered' }; },
    ...overrides,
  } } };
  w.runtime = { EventsOn: (name, listener) => { listeners[name] = listener; } };
  w.localStorage.setItem('aip.desktop.shell.v1', JSON.stringify({ activeId: 'a', sessions: ['a', 'b'].map(id => ({
    session_id: id, conversation_id: `c${id}`, title: `Task ${id}`, workspace: `fixture-${id}`,
  })), ...saved }));
  await new Promise(resolve => w.document.addEventListener('DOMContentLoaded', resolve, { once: true }));
  vm.runInContext(fs.readFileSync(path.join(dir, 'app.js'), 'utf8'), dom.getInternalVMContext());
  await w.start();
  const get = id => w.document.getElementById(id);
  const activate = id => w.document.querySelectorAll('#sessionList button')[id === 'a' ? 0 : 1].onclick();
  return { w, get, activate, pending, submissions, stops, applies, listeners };
}
function receipt(id) {
  return { conversation_id: `c${id}`, run_id: `run-${id}`, delivery_id: `delivery-${id}`, run_status: 'completed', delivery: 'candidate', message: `${id} result` };
}

test('independent conversations submit concurrently and retain their own receipts and delivery targets', async t => {
  const s = await shell(t);
  s.get('prompt').value = 'task a';
  const a = s.w.submit(); await flush();
  await s.activate('b');
  assert.equal(s.get('sendButton').disabled, false);
  s.get('prompt').value = 'task b';
  const b = s.w.submit(); await flush();
  assert.deepEqual(s.submissions.map(x => x.id), ['a', 'b']);
  s.pending.a.resolve(receipt('a')); await a;
  assert.doesNotMatch(s.get('summaryText').textContent, /a result/);
  await s.w.applyDelivery();
  assert.equal(s.applies.length, 0);
  s.pending.b.resolve(receipt('b')); await b;
  await s.w.applyDelivery();
  assert.equal(s.applies[0][0], 'b');
  assert.equal(s.applies[0][1].run_id, 'run-b');
  await s.activate('a');
  assert.equal(s.get('summaryText').textContent, 'a result');
  await s.w.applyDelivery();
  assert.equal(s.applies[1][0], 'a');
  assert.equal(s.applies[1][1].delivery_id, 'delivery-a');
});

test('stop reaches the submitting session before a Run receipt exists', async t => {
  const s = await shell(t);
  s.get('prompt').value = 'task a'; const a = s.w.submit(); await flush();
  await s.w.stopRun();
  assert.deepEqual(s.stops, [['a', '']]);
  s.pending.a.resolve(receipt('a')); await a;
});

test('drafts, explicit attachments and corrections stay with their conversation', async t => {
  const chosen = deferred();
  const s = await shell(t, { ChooseInputs: () => chosen.promise });
  s.get('prompt').value = 'draft a';
  s.w.acceptReceipt({ conversation_id: 'ca', turn_id: 'turn-a', understanding_id: 'understanding-a', message: 'Confirm a' });
  s.w.beginCorrection();
  const picking = s.w.addAttachments();
  await s.activate('b');
  s.get('prompt').value = 'draft b';
  chosen.resolve([{ path: 'a.docx' }]); await picking;
  assert.equal(s.get('attachments').children.length, 0);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
  await s.activate('a');
  assert.equal(s.get('prompt').value, 'draft a');
  assert.equal(s.get('attachments').children.length, 1);
  const a = s.w.submit(); await flush();
  assert.equal(s.submissions[0].request.reply_to_turn_id, 'turn-a');
  assert.equal(s.submissions[0].request.inputs[0].path, 'a.docx');
  s.pending.a.resolve(receipt('a')); await a;
  await s.activate('b');
  assert.equal(s.get('prompt').value, 'draft b');
});

test('late history cannot replace the active conversation', async t => {
  const oldHistory = deferred(); let delay = false;
  const s = await shell(t, { History: async id => id === 'a' && delay ? oldHistory.promise : [{ message: `${id} history` }] });
  delay = true;
  const old = s.w.loadHistory(); await flush();
  await s.activate('b');
  oldHistory.resolve([{ message: 'a stale history' }]); await old;
  assert.match(s.get('transcript').textContent, /b history/);
  assert.doesNotMatch(s.get('transcript').textContent, /a stale/);
});

test('background events are retained without appearing in another conversation', async t => {
  const s = await shell(t);
  await s.activate('b');
  s.listeners['aip:event']({ conversation_id: 'ca', kind: 'progress', public: 'a progress' });
  assert.doesNotMatch(s.get('transcript').textContent, /a progress/);
  await s.activate('a');
  assert.match(s.get('technicalDetail').textContent, /a progress/);
  assert.match(s.get('transcript').textContent, /a progress/);
});

test('a duplicate click does not dispatch twice while session setup is pending', async t => {
  const setup = deferred(); let delay = false;
  const s = await shell(t, { CreateSession: async session => delay ? setup.promise : session });
  delay = true;
  s.get('prompt').value = 'task a';
  const a = s.w.submit();
  s.get('prompt').value = 'duplicate';
  await s.w.submit();
  await s.w.stopRun();
  setup.resolve({ session_id: 'a', conversation_id: 'ca' }); await a;
  assert.equal(s.submissions.length, 0);
  assert.equal(s.get('sendButton').disabled, false);
});

test('creating the first conversation preserves the composed request', async t => {
  const s = await shell(t);
  s.w.localStorage.clear(); s.w.loadShellState(); s.w.render();
  s.get('prompt').value = 'my first request';
  await s.w.createSession('fixture-new');
  assert.equal(s.get('prompt').value, 'my first request');
});

test('restart loads current delivery from Host instead of treating saved chat as task state', async t => {
  const inspected = [];
  const s = await shell(t, { Inspect: async (id, run) => {
    inspected.push([id, run]);
    return { ...receipt('a'), delivery: 'delivered', verification: 'partially_verified' };
  } }, { activeId: 'a', sessions: [{ session_id: 'a', conversation_id: 'ca', workspace: 'fixture-a', run_id: 'run-a' }] });
  assert.deepEqual(inspected, [['a', 'run-a']]);
  assert.equal(s.get('deliveryState').textContent, 'delivered');
  assert.equal(s.get('verificationState').textContent, 'partially_verified');
  assert.equal(s.get('runActions').children.length, 0);
});

test('run events persist only a lookup ID before a final receipt exists', async t => {
  const s = await shell(t);
  s.listeners['aip:event']({ conversation_id: 'ca', run_id: 'run-live', kind: 'progress', public: 'working' });
  const saved = JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1'));
  assert.equal(saved.sessions[0].run_id, 'run-live');
  assert.equal(saved.sessions[0].verification, undefined);
  s.w.acceptReceipt({ ...receipt('a'), delivery: 'delivered' });
  assert.equal(JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions[0].run_id, 'run-a');
});

test('late inspection cannot roll back a newer delivery receipt', async t => {
  const old = deferred();
  const s = await shell(t, { Inspect: () => old.promise });
  s.w.acceptReceipt(receipt('a'));
  const loading = s.w.loadHistory(); await flush();
  await s.w.applyDelivery();
  old.resolve(receipt('a')); await loading;
  assert.equal(s.get('deliveryState').textContent, 'delivered');
});

test('old Run inspection cannot dismiss a newer clarification', async t => {
  let calls = 0;
  const s = await shell(t, { Inspect: async () => { calls++; return receipt('a'); } });
  s.w.acceptReceipt(receipt('a'));
  s.w.acceptReceipt({ disposition: 'clarify', turn_id: 'new-turn', understanding_id: 'new-question', message: 'Confirm new scope' });
  await s.activate('b'); await s.activate('a');
  assert.equal(calls, 0);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
});

test('restart restores a newer clarification from validated conversation history', async t => {
  let calls = 0;
  const s = await shell(t, {
    History: async () => [{ disposition: 'clarify', turn_id: 'new-turn', understanding_id: 'new-question', message: 'Confirm new scope' }],
    Inspect: async () => { calls++; return receipt('a'); },
  }, { activeId: 'a', sessions: [{ session_id: 'a', conversation_id: 'ca', workspace: 'fixture-a', run_id: 'run-a' }] });
  assert.equal(calls, 0);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
});
