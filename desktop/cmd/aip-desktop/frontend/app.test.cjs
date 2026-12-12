const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { JSDOM } = require(require.resolve('jsdom', { paths: [path.resolve(__dirname, '../../../frontend/node_modules')] }));
const flush = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; };

async function shell(t, overrides = {}, saved = {}, dir = path.join(__dirname, 'dist')) {
  const dom = new JSDOM(fs.readFileSync(path.join(dir, 'index.html'), 'utf8'), { url: 'http://aip.test/', runScripts: 'outside-only' });
  t.after(() => dom.window.close());
  const w = dom.window, submissions = [], stops = [], applies = [], listeners = {};
  const pending = { a: deferred(), b: deferred() };
  w.aip = {
    Version: async () => 'fixture', Models: async () => [], History: async () => [], CreateSession: async s => s,
    PendingApprovals: async () => [],
    Submit: (id, request) => { submissions.push({ id, request }); return pending[id].promise; },
    Stop: async (...args) => stops.push(args),
    ApplyDelivery: async (...args) => { applies.push(args); return { ...receipt(args[0]), delivery: 'delivered' }; },
    ...overrides,
    onEvent: (name, listener) => { listeners[name] = listener; },
  };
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

test('workspace permissions are user choices, isolated by conversation, and not reset by model changes', async t => {
  const updates = [];
  const s = await shell(t, { UpdateSession: async (id, request) => {
    updates.push([id, JSON.parse(JSON.stringify(request))]);
    return request;
  }});
  const mode=s.get('authoritySelect'), dialog=s.get('permissionsDialog');
  dialog.showModal=()=>{ dialog.open=true; };
  dialog.close=()=>{ dialog.open=false; };
  mode.value='custom'; await mode.onchange();
  assert.equal(dialog.open,true);
  assert.equal(updates.length,0);
  s.get('askChanges').checked=true;
  s.get('allowCommands').checked=false;
  s.get('autoApply').checked=false;
  await s.get('savePermissions').onclick();
  const options={ask:true,commands:false,apply:false};
  assert.deepEqual(updates[0][1].workspace_options,options);
  assert.equal(updates[0][1].authority,'custom');
  await s.activate('b'); assert.equal(mode.value,'auto');
  await s.activate('a'); assert.equal(mode.value,'custom');
  await s.get('modelSelect').onchange();
  assert.deepEqual(updates.at(-1)[1].workspace_options,options);
  mode.value='auto'; await mode.onchange();
  assert.ok(!updates.at(-1)[1].workspace_options);
  assert.equal(s.submissions.length,0);
});

test('independent review is an explicit same-Run action, not another worker submission', async t => {
  const reviews=[];
  const lesson='Compare the final file with the <source> before blaming the importer.';
  const s=await shell(t,{Continue:async(id,request)=>{reviews.push({id,request});return {...receipt(id),verification:'verified',delivery:'delivered',view:{candidate:'result',lesson}};}});
  s.w.acceptReceipt({...receipt('a'),verification:'unverified',delivery:'delivered',view:{candidate:'result'}});
  assert.equal(reviews.length,0);
  const button=Array.from(s.get('runActions').children).find(b=>b.textContent==='独立复核成果');
  assert.ok(button);
  await button.onclick();
  assert.equal(reviews.length,1);
  assert.equal(reviews[0].request.run_id,'run-a');
  assert.equal(reviews[0].request.verification_only,true);
  assert.equal(s.submissions.length,0);
  assert.equal(s.applies.length,0);
  assert.equal(s.w.sessionState().receipt.verification,'verified');
  const details=s.get('runActions').querySelector('details');
  assert.equal(details.open,false);
  assert.equal(details.querySelector('p').textContent,lesson);
  await s.activate('b');
  assert.equal(s.get('runActions').querySelector('details'),null);
  await s.activate('a');
  s.w.acceptReceipt({...receipt('a'),verification:'unverified',view:{lesson}});
  assert.equal(s.get('runActions').querySelector('details'),null);
  assert.equal(s.submissions.length,0);
});

test('result review opens the Host result without applying it or calling the model', async t => {
  const opened=[];
  const s=await shell(t,{RevealResult:async(...args)=>opened.push(args)});
  for(const delivery of ['candidate','delivered']){
    s.w.acceptReceipt({...receipt('a'),delivery,verification:'unverified',view:{candidate:'display-only-path'}});
    const button=Array.from(s.get('runActions').children).find(b=>b.textContent==='查看成果文件');
    assert.ok(button,'a useful result needs a direct review action');
    await button.onclick();
    assert.deepEqual(opened.at(-1),['a','run-a'],'only task identities go to the native shell, never a renderer-selected path');
    assert.equal(s.applies.length,0);assert.equal(s.submissions.length,0);
    assert.equal(s.w.sessionState().receipt.verification,'unverified');
  }
  await s.activate('b');
  assert.doesNotMatch(s.get('runActions').textContent,/查看成果文件/);
});

test('file manager errors preserve the candidate and do not trigger work', async t=>{
  const s=await shell(t,{RevealResult:async()=>{throw new Error('File manager failed');}});
  s.w.acceptReceipt({...receipt('a'),view:{candidate:'result'}});
  const button=Array.from(s.get('runActions').children).find(b=>b.textContent==='查看成果文件');
  assert.ok(button);
  await button.onclick();
  assert.match(s.get('transcript').textContent,/File manager failed/);
  assert.equal(s.w.sessionState().receipt.delivery,'candidate');
  assert.equal(s.applies.length,0);assert.equal(s.submissions.length,0);
});

test('cancelling paused work uses its existing Run without another model turn', async t => {
  const cancelled = [];
  const s = await shell(t, {
    Cancel: async (...args) => { cancelled.push(args); return {...receipt('a'),run_status:'cancelled',delivery:'none'}; },
  });
  s.w.acceptReceipt({...receipt('a'),run_status:'blocked',delivery:'none'});
  const cancel = Array.from(s.get('runActions').children).find(button=>button.textContent==='取消任务');
  assert.ok(cancel);
  await cancel.onclick();
  assert.deepEqual(cancelled, [['a','run-a','用户取消任务。']]);
  assert.equal(s.submissions.length, 0);
  assert.equal(s.get('runState').textContent, '已取消');
  assert.equal(s.get('runActions').textContent, '');
});

test('model settings save without reading secrets and refresh the same conversation', async t => {
  const saved = [], updated = [];
  const s = await shell(t, {
    ModelSettings: async () => ({kinds:['openai','anthropic'],providers:[{name:'existing',kind:'openai',base_url:'https://fixture.invalid',models:['model-a'],has_key:true,default:true}]}),
    SaveModelSettings: async value => saved.push(value),
    UpdateSession: async (id, request) => { updated.push(id); return {...request,session_id:id}; },
  });
  s.get('settingsDialog').showModal = () => s.get('settingsDialog').setAttribute('open','');
  s.get('settingsDialog').close = () => s.get('settingsDialog').removeAttribute('open');
  await s.get('settingsButton').onclick();
  assert.equal(s.get('providerKey').value, '');
  assert.equal(s.get('providerKey').placeholder, '已保存，留空不更改');
  s.get('providerModels').value = 'model-a\nmodel-b';
  s.get('providerKey').value = 'fictional-key';
  await s.get('settingsForm').onsubmit({preventDefault(){}});
  assert.deepEqual(Array.from(saved[0].models), ['model-a','model-b']);
  assert.equal(saved[0].api_key, 'fictional-key');
  assert.equal(s.get('providerKey').value, '');
  assert.equal(s.get('settingsDialog').open, false);
  assert.deepEqual(updated, ['a']);
  assert.equal(s.w.activeSession().conversation_id, 'ca');
  await s.activate('b');
  assert.deepEqual(updated, ['a','b']);
});

test('failed settings save keeps the form open and does not recompose tasks', async t => {
  let recomposed = 0;
  const s = await shell(t, {
    SaveModelSettings: async () => { throw new Error('Could not save model configuration.'); },
    UpdateSession: async () => { recomposed++; },
  });
  s.get('settingsDialog').setAttribute('open','');
  await s.get('settingsForm').onsubmit({preventDefault(){}});
  assert.equal(recomposed, 0);
  assert.equal(s.get('settingsDialog').open, true);
  assert.match(s.get('settingsError').textContent, /Could not save/);
  assert.equal(s.get('saveSettingsButton').disabled, false);
});

test('first chat and attachment do not require a workspace picker', async t => {
  let workspacePicks = 0;
  const created = [], submitted = [];
  const s = await shell(t, {
    ChooseWorkspace: async () => { workspacePicks++; return 'unrequested-workspace'; },
    CreateSession: async request => { created.push({...request}); return {...request, conversation_id: 'idea'}; },
    Submit: async (id, request) => { submitted.push({id, request}); return {disposition:'chat',message:'Let us explore your idea.'}; },
    History: async () => submitted.map(({request}) => ({disposition:'chat',user_input:request.text,message:'Let us explore your idea.'})),
    ChooseInputs: async () => [{path:'C:/fixture/idea.docx',display_name:'Idea'}],
  }, {sessions:[],activeId:''});
  s.get('prompt').value = 'I have an idea but no project yet.';
  await s.w.submit();
  assert.equal(workspacePicks, 0);
  assert.equal(created[0].workspace, '');
  assert.equal(submitted.length, 1);
  assert.equal(submitted[0].request.text, 'I have an idea but no project yet.');
  assert.match(s.get('transcript').textContent, /explore your idea/);
  await s.get('newSessionButton').onclick();
  await s.w.addAttachments();
  assert.equal(workspacePicks, 0);
  assert.equal(s.w.activeSession().workspace, '');
  assert.equal(s.w.sessionState().attachments[0].display_name, 'Idea');
});

test('choosing the first workspace preserves conversation, draft and inputs', async t => {
  const updated = [], created = [];
  const s = await shell(t, {
    ChooseWorkspace: async () => 'chosen-project',
    CreateSession: async request => { created.push({...request}); return request; },
    UpdateSession: async (id, request) => { updated.push({id,request}); return {...request,session_id:id,conversation_id:'ca'}; },
    History: async () => [{disposition:'chat',message:'Previously discussed idea.'}],
  }, {sessions:[{session_id:'a',conversation_id:'ca',workspace:'',authority:'auto',network:false}],activeId:'a'});
  s.get('prompt').value = 'Continue with the agreed idea.';
  s.w.sessionState().attachments.push({path:'C:/fixture/idea.docx',display_name:'Idea'});
  const existingCreates = created.length;
  await s.get('workspaceButton').onclick();
  assert.equal(updated.length, 1);
  assert.equal(updated[0].id, 'a');
  assert.equal(updated[0].request.workspace, 'chosen-project');
  assert.equal(created.length, existingCreates);
  assert.equal(s.w.activeSession().conversation_id, 'ca');
  assert.equal(s.w.activeSession().workspace, 'chosen-project');
  assert.equal(s.get('sessionList').children.length, 1);
  assert.equal(s.get('prompt').value, 'Continue with the agreed idea.');
  assert.equal(s.w.sessionState().attachments[0].display_name, 'Idea');
  assert.match(s.get('transcript').textContent, /Previously discussed idea/);
});

test('workspace picker cancellation or a later busy turn cannot rebind work', async t => {
  const picker = deferred(), updated = [];
  const s = await shell(t, {
    ChooseWorkspace: () => picker.promise,
    UpdateSession: async (...args) => { updated.push(args); return {}; },
  }, {sessions:[{session_id:'a',conversation_id:'ca',workspace:''}],activeId:'a'});
  const choosing = s.get('workspaceButton').onclick();
  await flush();
  s.w.sessionState().busy = true;
  s.w.render();
  assert.equal(s.get('workspaceButton').disabled, true);
  picker.resolve('chosen-project');
  await choosing;
  assert.equal(updated.length, 0);
  assert.equal(s.w.activeSession().workspace, '');
  assert.equal(s.get('sessionList').children.length, 1);
  s.w.sessionState().busy = false;
  s.w.aip.ChooseWorkspace = async () => '';
  await s.get('workspaceButton').onclick();
  assert.equal(updated.length, 0);
});

test('choosing another project does not silently move an existing Run', async t => {
  const updated = [];
  const s = await shell(t, {
    ChooseWorkspace: async () => 'different-project',
    UpdateSession: async (...args) => { updated.push(args); return {}; },
  });
  s.w.activeSession().run_id = 'original-run';
  await s.get('workspaceButton').onclick();
  assert.equal(updated.length, 0);
  assert.equal(s.w.activeSession().workspace, 'different-project');
  const previous = JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions.find(session => session.session_id === 'a');
  assert.equal(previous.workspace, 'fixture-a');
  assert.equal(previous.run_id, 'original-run');
});

test('switching conversations while selecting a workspace does not rebind either', async t => {
  const picker = deferred(), updated = [];
  const s = await shell(t, {
    ChooseWorkspace: () => picker.promise,
    UpdateSession: async (...args) => { updated.push(args); return {}; },
  });
  const choosing = s.get('workspaceButton').onclick();
  await flush();
  await s.activate('b');
  picker.resolve('different-project');
  await choosing;
  assert.equal(updated.length, 0);
  assert.equal(s.get('sessionList').children.length, 2);
  assert.equal(s.w.activeSession().workspace, 'fixture-b');
});

test('pending chat does not claim a running Run before Host starts execution', async t => {
  const s = await shell(t);
  s.get('prompt').value = 'Explain this setting.';
  const submitting = s.w.submit(); await flush();
  try {
    assert.equal(s.get('runState').textContent, '未开始');
    s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'execution_started',public:'Work started.'});
    assert.equal(s.get('runState').textContent, '运行中');
    s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'execution_callback_finished',public:'Worker returned.'});
    assert.equal(s.get('runState').textContent, '状态更新中');
  } finally { s.pending.a.resolve(receipt('a')); await submitting; }
  assert.equal(s.get('runState').textContent, '工作已结束');
});

test('applying delivery does not restart a completed Run in the presentation', async t => {
  const gate = deferred();
  const s = await shell(t, {ApplyDelivery: () => gate.promise});
  s.w.acceptReceipt({...receipt('a'),verification:'partially_verified'});
  const applying = s.w.applyDelivery(); await flush();
  try {
    assert.equal(s.get('runState').textContent, '工作已结束');
    assert.equal(s.get('verificationState').textContent, '部分验证');
    assert.equal(s.get('deliveryState').textContent, '待应用的结果');
  } finally { gate.resolve({...receipt('a'),delivery:'delivered',verification:'partially_verified'}); await applying; }
  assert.equal(s.get('deliveryState').textContent, '已交付');
});

test('user history labels do not expose internal turn classifications', async t => {
  const s = await shell(t);
  s.w.renderHistory(['chat','explore','clarify','run','continue'].map(disposition => ({user_input:'User request.',disposition})));
  assert.deepEqual(Array.from(s.get('transcript').querySelectorAll('.message.user .meta'),node=>node.textContent), ['你','你','你','你','你']);
  s.w.renderHistory([{user_input:'Supplement.',pending_input:true,disposition:'run'}]);
  assert.equal(s.get('transcript').querySelector('.meta').textContent, '已保存，待继续');
});

test('overview does not duplicate model answers or replace a genuine clarification', async t => {
  const s = await shell(t);
  const message = 'Explain the observed configuration. '.repeat(30);
  for (const disposition of ['chat', 'explore', 'clarify']) {
    s.w.acceptReceipt({disposition,message,turn_id:'turn-current',
      ...(disposition === 'clarify' ? {understanding_id:'current-question',understanding:{unresolved_decisions:['Which result?']}} : {})});
    s.w.renderHistory([{disposition,message}]);
    assert.ok(s.get('transcript').textContent.includes(message));
    assert.ok(!s.get('summaryText').textContent.includes(message));
    assert.ok(s.get('summaryText').textContent.length < 100);
    if (disposition === 'clarify') {
      assert.equal(s.get('decisionText').textContent, message);
      assert.equal(s.get('confirmButton').classList.contains('hidden'), true);
    }
    assert.equal(s.get('runState').textContent, '未开始');
    assert.equal(s.get('deliveryState').textContent, '暂无交付');
  }
});

test('technical events remain available without becoming default chat messages', async t => {
  const s = await shell(t);
  const events = [
    {kind:'usage_updated',public:'Usage updated.'},
    {kind:'tool_started',public:'read_file started.'},
    {kind:'worker_reported',public:'Model report (not verification): implementation explanation'},
  ];
  for (const event of events) s.listeners['aip:event']({conversation_id:'ca',...event});
  for (const event of events) {
    assert.ok(s.get('technicalDetail').textContent.includes(event.public));
    assert.ok(!s.get('transcript').textContent.includes(event.public));
  }
  s.w.renderHistory([{message:'The model explains its understanding.'}]);
  assert.match(s.get('transcript').textContent, /explains its understanding/);
  assert.doesNotMatch(s.get('transcript').textContent, /Usage updated|read_file started|implementation explanation/);
});

test('busy overview cannot present a previous completion as the current reply', async t => {
  const s = await shell(t);
  s.w.acceptReceipt({...receipt('a'),view:{summary:'Previous work completed.',required_next:'Review the previous result.'}});
  s.get('prompt').value = 'A new request.';
  const pending = s.w.submit(); await flush();
  try {
    assert.match(s.get('summaryText').textContent, /正在处理/);
    assert.equal(s.get('nextText').textContent, '');
  } finally { s.pending.a.resolve({disposition:'chat',message:'A new answer.'}); await pending; }
});

test('packaged backend keeps concurrent frontend conversations and Stop independent', {
  skip: !process.env.AIP_TEST_PACKAGED_HOST,
  timeout: 45000,
}, async t => {
  assert.equal(process.env.AIP_DESKTOP_FIXTURE_KEY, 'fixture-only', 'requires the local scripted provider');
  const workspace = process.env.AIP_TEST_WORKSPACE;
  assert.ok(workspace, 'requires an isolated test workspace');
  const { startHost } = require('../../../electron/host.cjs');
  let s;
  const rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST, (name, payload) => s?.listeners[name]?.(payload));
  t.after(() => rpc.stop());
  const api = Object.fromEntries(['Version', 'Models', 'History', 'CreateSession', 'PendingApprovals',
    'Submit', 'Stop', 'Inspect', 'ApplyDelivery'].map(method => [method, (...args) => rpc.invoke(method, args)]));
  s = await shell(t, api, { sessions: ['a', 'b'].map(id => ({
    session_id: id, conversation_id: `frontend-${id}-${Date.now()}`, title: `Task ${id}`, workspace,
    authority: 'auto', network: false,
  })) });
  s.get('prompt').value = 'First local chat.';
  const first = s.w.submit();
  await flush();
  await s.activate('b');
  s.get('prompt').value = 'Second local chat.';
  const second = s.w.submit();
  await new Promise(resolve => setTimeout(resolve, 1500));
  assert.equal(s.w.sessionState().busy, true);
  const back = s.activate('a');
  await flush();
  assert.equal(s.w.sessionState().busy, true, 'first conversation remains active after switching');
  await s.w.stopRun();
  await first;
  await back;
  const forward = s.activate('b');
  await flush();
  assert.equal(s.w.sessionState().busy, true, 'Stop must not cancel the second conversation');
  await second;
  await forward;
  assert.equal(s.w.sessionState().busy, false);
  assert.match(s.get('transcript').textContent, /Local transport test completed/);
  const history = await api.History('b');
  assert.ok(history.some(item => JSON.stringify(item).includes('Local transport test completed')));
  assert.equal(s.w.sessionState().receipt.run_id, undefined, 'ordinary chat must not invent a Run');
});

test('packaged backend retains a projectless request through explicit workspace selection', {
  skip: !process.env.AIP_TEST_PACKAGED_HOST, timeout:45000,
}, async t => {
  const http = require('node:http'), os = require('node:os');
  const {spawn} = require('node:child_process');
  const {startHost} = require('../../../electron/host.cjs');
  const frontend = process.env.AIP_TEST_RETRY_FRONTEND_ROOT || path.join(__dirname,'dist');
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aip-projectless-retry-'));
  const config = path.join(root,'config'), workspace = path.join(root,'workspace');
  fs.mkdirSync(config); fs.mkdirSync(workspace);
  fs.writeFileSync(path.join(workspace,'keep.txt'),'preserve this');
  const records = [], events = [], requests = [], errors = [];
  const modelReport = 'ALL PASS. Everything is verified. Created report.txt containing retry-marker.';
  let s, rpc, passed = false;
  const server = http.createServer(async (req,res) => {
    try {
      let body = '';
      for await (const chunk of req) body += chunk;
      const request = JSON.parse(body);
      assert.equal(request.model,'fixture-model');
      assert.ok(req.headers.authorization === 'Bearer fixture-only', 'requires the local fixture credential');
      requests.push(request);
      let name = '', args = '', text = '';
      switch (requests.length) {
        case 1: case 2:
          name = 'aip_submit_turn'; args = JSON.stringify({disposition:'run',message:'Prepare the requested report for review, preserving the other file.',task_contract:{goal:'Create report.txt containing retry-marker',candidate_only:true,observable_results:['report.txt contains retry-marker'],constraints:['keep.txt is unchanged']}}); break;
        case 3: name = 'write_file'; args = JSON.stringify({path:'report.txt',content:'retry-marker'}); break;
        case 4: text = modelReport; break;
        case 5: name = 'read_file'; args = JSON.stringify({path:'report.txt'}); break;
        case 6:
          assert.ok(JSON.stringify(request.messages).includes('retry-marker'));
          name = 'aip_submit_inspection'; args = JSON.stringify({findings:[{id:'report',condition:'Create report.txt containing retry-marker',status:'pass',unverified_parts:[],scope:'artifact',explanation:'The independent read found the requested marker; this quotes the supported part of the user request.',observation_ids:['read_file-call']}]}); break;
        default: throw new Error('Unexpected model request');
      }
      const delta = name ? {tool_calls:[{index:0,id:name+'-call',type:'function',function:{name,arguments:args}}]} : {content:text};
      res.writeHead(200,{'Content-Type':'text/event-stream'});
      res.end('data: '+JSON.stringify({choices:[{delta}]})+'\n\ndata: [DONE]\n\n');
    } catch (error) { errors.push(error.message); res.writeHead(500); res.end('Invalid fixture request'); }
  });
  await new Promise(resolve => server.listen(0,'127.0.0.1',resolve));
  fs.writeFileSync(path.join(config,'config.toml'), `default_model = "fixture/fixture-model"\n[[providers]]\nname = "fixture"\nkind = "openai"\nbase_url = "http://127.0.0.1:${server.address().port}"\nmodel = "fixture-model"\napi_key_env = "AIP_DESKTOP_FIXTURE_KEY"\n`);
  fs.writeFileSync(path.join(config,'.env'),'AIP_DESKTOP_FIXTURE_KEY=fixture-only\n');
  rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST,(name,payload) => {
    events.push({name,payload}); s?.listeners[name]?.(payload);
  },(exe,args,options) => spawn(exe,args,{...options,env:{...process.env,AIP_HOME:path.join(root,'home'),REASONIX_HOME:config}}));
  t.after(async () => {
    await rpc.stop();
    await new Promise(resolve => server.close(resolve));
    if (process.env.AIP_DESKTOP_RETRY_RECEIPTS) fs.writeFileSync(process.env.AIP_DESKTOP_RETRY_RECEIPTS,JSON.stringify({passed,provider:'localhost scripted provider',paid:false,native_window:false,frontend:'production JavaScript in JSDOM',frontend_root:frontend,fixture:root,records,events,requests,errors,host_stopped:true},null,2));
  });
  const api = Object.fromEntries(['Version','Models','History','CreateSession','UpdateSession','PendingApprovals','Submit','Stop','Continue','Inspect','ApplyDelivery'].map(method => [method,async (...args) => {
    try { const result = await rpc.invoke(method,args); records.push({method,args,result}); return result; }
    catch (error) { records.push({method,args,error:error.message}); throw error; }
  }]));
  s = await shell(t,{...api,ChooseWorkspace:async()=>workspace},{sessions:[],activeId:''},frontend);
  const prompt = 'Create report.txt containing retry-marker. Leave keep.txt unchanged. Prepare a candidate for review; do not apply yet.';
  s.get('prompt').value = prompt;
  await s.w.submit();
  assert.equal(requests.length,1);
  assert.match(s.get('transcript').textContent,/source workspace is required/);
  assert.equal(s.get('prompt').value,prompt);
  const session = s.w.activeSession(), conversation = session.conversation_id;
  const original = records.find(record => record.method === 'Submit').args[1];
  await s.get('workspaceButton').onclick();
  assert.equal(requests.length,1,'selecting a workspace does not automatically execute');
  await assert.rejects(api.Submit(session.session_id,original),/already committed with different input/);
  await s.w.submit();
  const submits = records.filter(record => record.method === 'Submit');
  const retry = submits[submits.length-1].args[1];
  assert.notEqual(retry.request_id,original.request_id);
  assert.equal(session.conversation_id,conversation);
  assert.equal(s.w.sessionState().receipt.run_status,'completed');
  assert.equal(s.w.sessionState().receipt.delivery,'candidate');
  const candidate = s.w.sessionState().receipt;
  assert.equal(candidate.verification,'unverified','the worker cannot verify its own result');
  assert.equal(s.get('verificationState').textContent,'尚未验证');
  assert.equal(requests.length,4,'no model inspection without a user request');
  await Array.from(s.get('runActions').children).find(button=>button.textContent==='独立复核成果').onclick();
  assert.equal(s.w.sessionState().receipt.run_id,candidate.run_id);
  assert.equal(s.w.sessionState().receipt.delivery_id,candidate.delivery_id);
  assert.equal(s.w.sessionState().receipt.verification,'partially_verified');
  const assertPresentation = () => {
    const result = s.get('transcript').querySelector('.work-report');
    assert.equal(s.get('verificationState').textContent,'部分验证');
    assert.equal(result.querySelector('.model-report').closest('details'),null);
    assert.equal(result.querySelector('.model-report').textContent,modelReport);
    assert.ok(result.lastChild.classList.contains('work-conclusion'));
    assert.ok(result.lastChild.textContent.includes(s.w.sessionState().receipt.view.summary));
    assert.ok(s.w.sessionState().receipt.view.limits.length>0);
    for (const limit of s.w.sessionState().receipt.view.limits) assert.ok(s.get('verificationLimits').textContent.includes(limit));
    assert.ok(s.get('detailsPanel').contains(s.get('verificationLimits')));
  };
  assertPresentation();
  assert.equal(requests.length,6);
  assert.equal(fs.readFileSync(path.join(workspace,'keep.txt'),'utf8'),'preserve this');
  assert.equal(fs.existsSync(path.join(workspace,'report.txt')),false);
  const receipt = s.w.sessionState().receipt;
  const replay = await api.Submit(session.session_id,retry);
  assert.equal(replay.run_id,receipt.run_id);
  assert.equal(replay.delivery_id,receipt.delivery_id);
  assert.equal(requests.length,6,'retrying an unchanged committed request cannot repeat model work');
  await s.w.applyDelivery();
  assert.equal(s.w.sessionState().receipt.run_id,receipt.run_id);
  assert.equal(s.w.sessionState().receipt.delivery,'delivered');
  assertPresentation();
  assert.equal(fs.readFileSync(path.join(workspace,'report.txt'),'utf8'),'retry-marker');
  await rpc.stop();
  rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST,(name,payload)=>{
    events.push({name,payload}); s?.listeners[name]?.(payload);
  },(exe,args,options)=>spawn(exe,args,{...options,env:{...process.env,AIP_HOME:path.join(root,'home'),REASONIX_HOME:config}}));
  s = await shell(t,api,{activeId:session.session_id,sessions:[{...session}]},frontend);
  assert.equal(s.w.sessionState().receipt.run_id,receipt.run_id);
  assert.equal(s.w.sessionState().receipt.delivery,'delivered');
  assertPresentation();
  assert.equal(requests.length,6,'delivery and process restart cannot repeat model work');
  assert.equal(fs.readFileSync(path.join(workspace,'keep.txt'),'utf8'),'preserve this');
  assert.deepEqual(errors,[]);
  passed = true;
});

test('packaged UI Stop and goal correction restore the same work before delivery', {
  skip: !process.env.AIP_TEST_PACKAGED_HOST, timeout:45000,
}, async t => {
  const http = require('node:http'), os = require('node:os');
  const {spawn} = require('node:child_process');
  const {startHost} = require('../../../electron/host.cjs');
  const frontend = process.env.AIP_TEST_RETRY_FRONTEND_ROOT || path.join(__dirname,'dist');
  const root = fs.mkdtempSync(path.join(os.tmpdir(),'aip-ui-revision-'));
  const configuration = path.join(root,'config'), workspace = path.join(root,'workspace');
  fs.mkdirSync(configuration); fs.mkdirSync(workspace);
  fs.writeFileSync(path.join(workspace,'keep.txt'),'preserve this');
  const records = [], requests = [], errors = [];
  let rpc, s, run, started = deferred(), phase = 'initial', writes = 0, inspections = 0, passed = false;
  const server = http.createServer(async (req,res) => {
    try {
      let body = '';
      for await (const chunk of req) body += chunk;
      const request = JSON.parse(body); requests.push(request);
      assert.equal(req.headers.authorization,'Bearer fixture-only');
      assert.equal(request.model,'fixture-model');
      const tools = request.tools.map(tool => tool.function.name);
      let name = '', args = '', text = '';
      if (tools.includes('aip_submit_turn')) {
        const marker = phase === 'initial' ? 'first-marker' : 'revised-marker';
        name = 'aip_submit_turn'; args = JSON.stringify({disposition:phase === 'initial' ? 'run' : 'continue',
          message:`Create report.txt containing ${marker}; leave keep.txt unchanged.`,
          ...(phase === 'initial' ? {} : {run_id:run,base_contract_id:'task-contract-0001'}),
          task_contract:{goal:`Create report.txt containing ${marker}`,candidate_only:true,observable_results:[`report.txt contains ${marker}`],constraints:['keep.txt is unchanged']}});
      } else if (phase === 'initial') {
        res.writeHead(200,{'Content-Type':'text/event-stream'}); res.flushHeaders();
        started.resolve(); return; // Keep the real transport pending until UI Stop cancels it.
      } else if (tools.includes('aip_submit_inspection')) {
        if (inspections++ === 0) { name='read_file'; args='{"path":"report.txt"}'; }
        else {
          assert.ok(JSON.stringify(request.messages).includes('revised-marker'));
          name='aip_submit_inspection'; args=JSON.stringify({findings:[{id:'report',condition:'use revised-marker instead',status:'pass',unverified_parts:[],scope:'artifact',explanation:'Independent read found revised-marker; this quotes the supported part of the user correction.',observation_ids:['read_file-call']}]});
        }
      } else if (writes++ === 0) {
        name='write_file'; args='{"path":"report.txt","content":"revised-marker"}';
      } else text='Created report.txt containing revised-marker.';
      const delta = name ? {tool_calls:[{index:0,id:name+'-call',type:'function',function:{name,arguments:args}}]} : {content:text};
      res.writeHead(200,{'Content-Type':'text/event-stream'});
      res.end('data: '+JSON.stringify({choices:[{delta}]})+'\n\ndata: [DONE]\n\n');
    } catch (error) { errors.push(error.message); res.writeHead(500); res.end('Invalid fixture request'); }
  });
  await new Promise(resolve => server.listen(0,'127.0.0.1',resolve));
  fs.writeFileSync(path.join(configuration,'config.toml'),`default_model = "fixture/fixture-model"\n[[providers]]\nname = "fixture"\nkind = "openai"\nbase_url = "http://127.0.0.1:${server.address().port}"\nmodel = "fixture-model"\napi_key_env = "AIP_DESKTOP_FIXTURE_KEY"\n`);
  fs.writeFileSync(path.join(configuration,'.env'),'AIP_DESKTOP_FIXTURE_KEY=fixture-only\n');
  const launch = () => startHost(process.env.AIP_TEST_PACKAGED_HOST,(name,payload)=>s?.listeners[name]?.(payload),
    (exe,args,options)=>spawn(exe,args,{...options,env:{...process.env,AIP_HOME:path.join(root,'home'),REASONIX_HOME:configuration,AIP_DESKTOP_FIXTURE_KEY:'fixture-only'}}));
  rpc=launch();
  t.after(async()=>{
    await rpc.stop(); server.closeAllConnections(); await new Promise(resolve=>server.close(resolve));
    if (process.env.AIP_DESKTOP_REVISION_RECEIPTS) fs.writeFileSync(process.env.AIP_DESKTOP_REVISION_RECEIPTS,JSON.stringify({passed,provider:'localhost scripted provider',paid:false,native_window:false,frontend_root:frontend,fixture:root,records,requests,errors,host_stopped:true},null,2));
  });
  const api=Object.fromEntries(['Version','Models','History','CreateSession','PendingApprovals','Submit','Stop','Continue','Inspect','ApplyDelivery'].map(method=>[method,async(...args)=>{
    const result=await rpc.invoke(method,args); records.push({method,args,result}); return result;
  }]));
  const saved={activeId:'revision',sessions:[{session_id:'revision',conversation_id:'ui-revision',workspace,authority:'auto',network:false}]};
  s=await shell(t,api,saved,frontend);
  s.get('prompt').value='Create report.txt containing first-marker. Preserve keep.txt. Prepare a candidate for review; do not apply yet.';
  const initial=s.w.submit();
  await Promise.race([started.promise,initial.then(()=>{throw new Error('Execution did not start: '+errors.join(', '));})]);
  await s.w.stopRun(); await initial;
  const first=s.w.sessionState().receipt; run=first.run_id;
  assert.equal(first.run_status,'blocked');
  assert.ok(records.some(record=>record.method==='Stop'&&record.args[0]==='revision'&&record.args[1]===''));
  assert.equal(fs.existsSync(path.join(workspace,'report.txt')),false);
  await rpc.stop(); rpc=launch();
  s=await shell(t,api,saved,frontend);
  assert.equal(s.w.sessionState().receipt.run_id,run);
  assert.equal(s.w.sessionState().receipt.run_status,'blocked');
  started=deferred();
  const beforeResume=requests.length, resumed=s.w.continueRun();
  await Promise.race([started.promise,resumed.then(()=>{throw new Error('Resume did not restart the worker');})]);
  assert.equal(requests.length,beforeResume+1,'empty Continue goes straight to the worker');
  await s.w.stopRun(); await resumed;
  assert.equal(s.w.sessionState().receipt.run_id,run);
  assert.equal(s.w.sessionState().receipt.run_status,'blocked');
  phase='revision';
  s.get('prompt').value='Correction: use revised-marker instead, preserve keep.txt and continue this task. Still prepare a candidate for review; do not apply yet.';
  await s.w.submit();
  const revised=s.w.sessionState().receipt;
  assert.equal(revised.run_id,run); assert.equal(revised.contract_revision_id,'task-contract-0002');
  assert.equal(revised.run_status,'completed'); assert.equal(revised.delivery,'candidate');
  assert.equal(revised.verification,'unverified');
  assert.equal(inspections,0);
  await Array.from(s.get('runActions').children).find(button=>button.textContent==='独立复核成果').onclick();
  assert.equal(s.w.sessionState().receipt.verification,'partially_verified');
  assert.equal(inspections,2);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  assert.equal(fs.readFileSync(path.join(revised.view.candidate,'report.txt'),'utf8'),'revised-marker');
  assert.equal(fs.existsSync(path.join(workspace,'report.txt')),false);
  const count=requests.length, correction=records.filter(record=>record.method==='Submit').at(-1).args[1];
  await api.Submit('revision',correction); assert.equal(requests.length,count);
  await s.w.applyDelivery();
  assert.equal(fs.readFileSync(path.join(workspace,'report.txt'),'utf8'),'revised-marker');
  await rpc.stop(); rpc=launch(); s=await shell(t,api,saved,frontend);
  assert.equal(s.w.sessionState().receipt.run_id,run); assert.equal(s.w.sessionState().receipt.delivery,'delivered');
  assert.equal(s.w.sessionState().receipt.verification,'partially_verified'); assert.equal(requests.length,count);
  assert.equal(fs.readFileSync(path.join(workspace,'keep.txt'),'utf8'),'preserve this');
  assert.deepEqual(errors,[]); passed=true;
});

test('real DeepSeek through packaged backend preserves model understanding in the frontend', {
  skip: process.env.AIP_DESKTOP_SEMANTIC_LIVE !== '1', timeout: 420000,
}, async t => {
  const { execFileSync } = require('node:child_process');
  const { startHost } = require('../../../electron/host.cjs');
  const root = process.env.AIP_DESKTOP_LIVE_RECEIPTS;
  assert.ok(root && process.env.AIP_TEST_PACKAGED_HOST && process.env.AIP_LIVE_BALANCE_PROBE);
  assert.equal(process.env.AIP_HOME, path.join(root, 'home'), 'requires isolated product storage');
  assert.ok(!process.env.AIP_DESKTOP_FIXTURE_KEY && !process.env.REASONIX_HOME, 'do not redirect real provider configuration');
  fs.mkdirSync(root); // Refuse to overwrite an earlier experiment.
  const records = [], events = [], versions = [], inspections = [], stops = [];
  let sequence = 0, s, interruptSession = '';
  const frontend = process.env.AIP_TEST_RETRY_FRONTEND_ROOT;
  assert.ok(frontend, 'requires the packaged frontend location');
  assert.ok(fs.existsSync(path.join(frontend, 'app.js')), 'use the packaged frontend');
  const balance = () => {
    const file = path.join(root, `balance-${++sequence}.json`);
    execFileSync(process.env.AIP_LIVE_BALANCE_PROBE, ['-test.run', '^TestLiveDesktopBalanceSnapshot$'], {
      cwd: path.resolve(__dirname, '../../../../internal/aip/e2e'), timeout: 20000,
      env: { ...process.env, AIP_LIVE_BALANCE_RECEIPT: file },
    });
    const result = JSON.parse(fs.readFileSync(file, 'utf8'));
    assert.equal(result.Available, true);
    const cny = result.Infos.find(item => item.Currency === 'CNY');
    assert.ok(cny && Number.isFinite(Number(cny.TotalBalance)), 'requires CNY accounting');
    return Number(cny.TotalBalance);
  };
  const before = balance();
  const onEvent = (name, payload) => {
    events.push({name, payload}); s?.listeners[name]?.(payload);
    if (interruptSession && payload.conversation_id === `desktop-live-${interruptSession}` && payload.run_id && payload.kind === 'usage_updated') {
      interruptSession = '';
      void s.w.stopRun();
    }
  };
  let rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST, onEvent);
  t.after(async () => {
    await rpc.stop();
    let after, accountingError;
    try { after = balance(); } catch (error) { accountingError = error.message; }
    fs.writeFileSync(path.join(root, 'review.json'), JSON.stringify({
      native_window: false, frontend: 'packaged production JavaScript in JSDOM', frontend_path: frontend,
      provider: 'configured real DeepSeek',
      records, events, versions, inspections, stops, balance_before_cny: before, balance_after_cny: after,
      account_delta_cny: after === undefined ? null : before - after,
      accounting_note: 'Shared account delta, not isolated request billing; no automatic retries.', accountingError,
    }, null, 2));
  });
  const api = Object.fromEntries(['Version', 'Models', 'History', 'CreateSession', 'PendingApprovals',
    'Submit', 'Stop', 'Inspect', 'ApplyDelivery'].map(method => [method, async (...args) => {
      const result = await rpc.invoke(method, args);
      if (method === 'Submit') records.push({session: args[0], request: args[1], receipt: result});
      if (method === 'Version') versions.push(result);
      if (method === 'Inspect') inspections.push({session:args[0], request:args[1], receipt:result});
      if (method === 'Stop') stops.push({args, acknowledged:true});
      return result;
    }]));
  const ambiguous = '请把项目里的导出功能改得适合同事使用。导出的内容该保留完整配置，还是只留给同事看的内容，我还没有决定。';
  const assertAutomaticApplication = (receipt, configFile, original, expected) => {
    assert.equal(receipt.delivery, 'delivered', 'ordinary auto work applies without another user action');
    assert.deepEqual(JSON.parse(fs.readFileSync(configFile, 'utf8')), expected);
    const directory = path.join(root, 'home/state/runs', receipt.run_id);
    const names = fs.readdirSync(directory).filter(name => name.startsWith(`delivery-${receipt.delivery_id}-v`)).sort();
    assert.ok(names.length);
    const delivery = JSON.parse(fs.readFileSync(path.join(directory, names.at(-1)), 'utf8'));
    const item = delivery.application_items.find(item => item.path === 'config/app.json');
    assert.ok(item && item.state === 'applied' && item.backup_path, 'actual application includes a recoverable original');
    assert.equal(fs.readFileSync(item.backup_path, 'utf8'), original);
  };
  const cases = (process.env.AIP_DESKTOP_LIVE_CASES || 'clear,alignment').split(',');
  assert.ok(cases.every(name => ['clear', 'alignment', 'revision'].includes(name)));
  for (const name of cases) {
    await t.test(name, {timeout: 180000}, async () => {
      assert.ok(before - balance() < 0.3, 'stop paid testing on account spend increase');
      const workspace = path.join(root, name);
      fs.cpSync(path.resolve(__dirname, '../../../../internal/aip/e2e/testdata/app-config/source'), workspace, {recursive:true});
      const configFile = path.join(workspace, 'config/app.json'), original = fs.readFileSync(configFile, 'utf8');
      const sessionId = `live-${name}`;
      const sessions = [{session_id:sessionId, conversation_id:`desktop-live-${name}`, title:name,
        workspace, model:'deepseek-v4-flash', authority:'auto', network:false}];
      s = await shell(t, api, {activeId:sessionId, sessions}, frontend);
      assert.equal(s.w.activeSession().workspace, workspace, 'backend session must use this fixture');
      assert.equal(s.w.activeSession().conversation_id, `desktop-live-${name}`);
      const send = async text => {
        s.get('prompt').value = text;
        const count = records.length;
        const timeout = setTimeout(() => { void s.w.stopRun(); }, 150000);
        const spendCheck = setInterval(() => {
          try {
            assert.ok(before - balance() < 0.3, 'stop the live sample at the shared-account spend threshold');
          } catch (error) {
            clearInterval(spendCheck);
            stops.push({budget_stop:error.message});
            void s.w.stopRun();
          }
        }, 10000);
        try { await s.w.submit(); } finally { clearTimeout(timeout); clearInterval(spendCheck); }
        assert.equal(records.length, count + 1, 'transport/model failure cannot reuse an earlier receipt');
      };
      if (name === 'revision') interruptSession = name;
      await send(name !== 'alignment'
        ? '请启用 config/app.json 中的导出，将导出目录设为 output，保留其他设置。不要联网。请完成并验证这个修改，具体实现由你决定。'
        : ambiguous);
      const receipt = s.w.sessionState().receipt;
      if (name !== 'clear') assert.equal(fs.readFileSync(configFile, 'utf8'), original, 'paused or ambiguous work does not apply');
      if (name === 'revision') {
        assert.equal(interruptSession, '', 'interrupt actual execution, not interaction');
        assert.ok(stops.some(stop => stop.args[0] === sessionId && stop.args[1] === '' && stop.acknowledged), 'actual UI Stop must be acknowledged');
        assert.equal(receipt.disposition, 'run');
        assert.equal(receipt.run_status, 'blocked', 'user pause retains the task');
        await rpc.stop();
        rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST, onEvent);
        s = await shell(t, api, {activeId:sessionId, sessions}, frontend);
        await send('我改主意了，先别启用导出，保持关闭，目录改成 archive。其他配置保持原样，前面那个要求作废。');
        const revised = s.w.sessionState().receipt;
        assert.equal(revised.disposition, 'run');
        assert.equal(revised.run_id, receipt.run_id, 'correction continues the same Run');
        assert.equal(revised.contract_revision_id, 'task-contract-0002');
        assert.equal(revised.run_status, 'completed');
        assert.notEqual(revised.verification, 'unverified');
        assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
        assertAutomaticApplication(revised, configFile, original,
          {name:'sample', export:{enabled:false,directory:'archive'}, retention_days:14});
        assert.deepEqual(JSON.parse(fs.readFileSync(path.join(revised.view.candidate, 'config/app.json'), 'utf8')),
          {name:'sample', export:{enabled:false,directory:'archive'}, retention_days:14});
        const eventCount = events.filter(event => event.name === 'aip:event').length;
        const correction = records[records.length - 1].request;
        const replay = await api.Submit(sessionId, correction);
        assert.equal(replay.run_id, revised.run_id);
        assert.equal(replay.contract_revision_id, revised.contract_revision_id);
        assert.equal(events.filter(event => event.name === 'aip:event').length, eventCount, 'committed request replay does not repeat execution');
        await rpc.stop();
        rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST, onEvent);
        s = await shell(t, api, {activeId:sessionId, sessions}, frontend);
        assert.equal(s.w.sessionState().receipt.run_id, revised.run_id);
        assert.equal(s.w.sessionState().receipt.delivery, 'delivered');
        assert.equal(s.w.sessionState().receipt.verification, revised.verification);
        assert.equal(s.w.sessionState().pending, null);
        assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
      } else if (name === 'clear') {
        assert.equal(receipt.disposition, 'run');
        assert.equal(s.get('decisionPanel').classList.contains('hidden'), true, 'no routine confirmation');
        assert.equal(receipt.run_status, 'completed');
        assert.notEqual(receipt.verification, 'unverified');
        assert.equal(s.get('transcript').querySelector('.model-report').closest('details'), null);
        assert.ok(s.get('transcript').querySelector('.work-report').lastChild.classList.contains('work-conclusion'));
        const expected = {name:'sample', export:{enabled:true,directory:'output'}, retention_days:14};
        assert.deepEqual(JSON.parse(fs.readFileSync(path.join(receipt.view.candidate, 'config/app.json'), 'utf8')), expected);
        assertAutomaticApplication(receipt, configFile, original, expected);
      } else {
        assert.equal(receipt.disposition, 'clarify');
        assert.ok(!receipt.run_id);
        assert.equal(receipt.understanding.unresolved_decisions.length, 1);
        assert.equal(s.get('decisionText').textContent, receipt.message, 'display model understanding, not reconstructed fields');
        assert.equal(s.get('confirmButton').classList.contains('hidden'), true, 'unknown decision cannot be confirmed away');
        await send('纠正一下，我现在不想改导出了。我只想在聊天里弄懂当前配置的含义，不修改任何文件。');
        assert.equal(s.w.sessionState().receipt.disposition, 'chat');
        assert.ok(!s.w.sessionState().receipt.run_id);
        assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
        assert.equal(fs.readFileSync(configFile, 'utf8'), original);
        await rpc.stop();
        rpc = startHost(process.env.AIP_TEST_PACKAGED_HOST, onEvent);
        s = await shell(t, api, {activeId:sessionId, sessions}, frontend);
        assert.equal(s.w.sessionState().pending, null, 'old understanding must not return after backend restart');
        assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
        assert.equal(fs.readFileSync(configFile, 'utf8'), original);
      }
    });
  }
});

test('failed submission retains the draft and explicit attachments', async t => {
  const requests = [];
  const input = {path:'external/brief.docx',display_name:'Brief',media_type:'application/vnd.openxmlformats-officedocument.wordprocessingml.document'};
  const s = await shell(t, {ChooseInputs:async()=>[input],Submit:async(id,request)=>{
    requests.push({id,request}); throw new Error('connection lost');
  }});
  s.get('prompt').value='Use the attached brief to prepare a separate report.';
  await s.w.addAttachments();
  await s.w.submit();
  assert.equal(s.get('prompt').value,'Use the attached brief to prepare a separate report.');
  assert.equal(s.w.sessionState().attachments.length,1);
  assert.equal(s.w.sessionState().attachments[0].path,input.path);
  assert.equal(requests.length,1);
  assert.match(s.get('transcript').textContent,/connection lost/);
});

test('explicit retry of a lost receipt reuses its request without repeating work', async t => {
  const requests = [], committed = new Map();
  let lost = false;
  const s = await shell(t, {Submit:async(id,request)=>{
    requests.push(request);
    if (!committed.has(request.request_id)) committed.set(request.request_id,receipt(id));
    if (!lost) {lost=true; throw new Error('receipt lost after work committed');}
    return committed.get(request.request_id);
  }});
  s.get('prompt').value='Create a separate report.';
  await s.w.submit();
  assert.equal(requests.length,1);
  s.get('prompt').value='Create a separate report.';
  await s.w.submit();
  assert.equal(requests.length,2);
  assert.equal(requests[1].request_id,requests[0].request_id);
  assert.equal(committed.size,1);
  s.get('prompt').value='Create a separate report.';
  await s.w.submit();
  assert.notEqual(requests[2].request_id,requests[1].request_id,'a new submission after acknowledgment needs a new identity');
});

test('retry after explicitly choosing the first workspace retains input but gets a new request', async t => {
  const requests = [], input = {path:'C:/fixture/brief.docx',display_name:'Brief'};
  const s = await shell(t, {
    ChooseWorkspace: async () => 'chosen-project', ChooseInputs: async () => [input],
    UpdateSession: async (id, request) => ({...request,session_id:id,conversation_id:'ca'}),
    Submit: async (id, request) => {
      requests.push(request);
      if (requests.length === 1) throw new Error('source workspace is required for a Run');
      return receipt(id);
    },
  }, {sessions:[{session_id:'a',conversation_id:'ca',workspace:'',authority:'auto',network:false}],activeId:'a'});
  s.get('prompt').value = 'Create the agreed report.';
  await s.w.addAttachments();
  await s.w.submit();
  assert.equal(s.get('prompt').value, 'Create the agreed report.');
  await s.get('workspaceButton').onclick();
  assert.equal(requests.length, 1, 'choosing a workspace cannot automatically retry work');
  await s.w.submit();
  assert.notEqual(requests[1].request_id, requests[0].request_id);
  assert.equal(requests[1].text, requests[0].text);
  assert.deepEqual(requests[1].inputs, requests[0].inputs);
  assert.equal(s.w.activeSession().conversation_id, 'ca');
});

test('retry identity follows acknowledged capability changes, not unchanged controls or rejected changes', async t => {
  for (const change of ['authority', 'network', 'model', 'unchanged', 'rejected']) {
    await t.test(change, async t => {
      const requests = [];
      const s = await shell(t, {
        Models: async () => [{ref:'one/model',label:'One'},{ref:'two/model',label:'Two'}],
        UpdateSession: async (id, request) => {
          if (change === 'rejected') throw new Error('configuration rejected');
          return {...request,session_id:id,conversation_id:'ca'};
        },
        Submit: async (id, request) => { requests.push(request); throw new Error('receipt lost'); },
      }, {sessions:[{session_id:'a',conversation_id:'ca',workspace:'fixture-a',authority:'auto',network:false,model:'one/model'}],activeId:'a'});
      s.get('prompt').value = 'Create the agreed report.';
      await s.w.submit();
      const control = change === 'network' ? 'networkToggle' : change === 'model' ? 'modelSelect' : 'authoritySelect';
      if (change === 'network') s.get(control).checked = true;
      else if (change === 'model') s.get(control).value = 'two/model';
      else if (change !== 'unchanged') s.get(control).value = 'protected';
      await s.get(control).onchange();
      assert.equal(requests.length, 1, 'configuration changes do not dispatch work');
      await s.w.submit();
      if (change === 'unchanged' || change === 'rejected') assert.equal(requests[1].request_id, requests[0].request_id);
      else assert.notEqual(requests[1].request_id, requests[0].request_id);
      assert.equal(requests[1].text, requests[0].text);
    });
  }
});

test('backend-normalized session settings do not turn an unchanged retry into duplicate work', async t => {
  const requests = [];
  const s = await shell(t, {
    CreateSession: async session => ({...session,authority:'auto',network:false}),
    Submit: async (id, request) => { requests.push(request); throw new Error('receipt lost'); },
  });
  delete s.w.activeSession().authority;
  delete s.w.activeSession().network;
  s.get('prompt').value = 'Create the agreed report.';
  await s.w.submit();
  await s.w.submit();
  assert.equal(requests[1].request_id, requests[0].request_id);
});

test('session setup failure restores input without dispatching work', async t => {
  let reject = false;
  const s = await shell(t, {CreateSession:async session=>{
    if (reject) throw new Error('session unavailable');
    return session;
  }});
  reject=true;
  s.get('prompt').value='Prepare a separate report.';
  await s.w.submit();
  assert.equal(s.get('prompt').value,'Prepare a separate report.');
  assert.equal(s.submissions.length,0);
  assert.equal(s.w.sessionState().busy,false);
});

test('failed submission restores its own draft after switching conversations', async t => {
  const gate=deferred(), requests=[];
  const input={path:'external/brief.pdf',display_name:'Brief'};
  const s=await shell(t,{ChooseInputs:async()=>[input],Submit:async(id,request)=>{
    requests.push({id,request}); await gate.promise; throw new Error('receipt unavailable');
  }});
  s.get('prompt').value='Use the brief.'; await s.w.addAttachments();
  const submit=s.w.submit(); await flush();
  await s.activate('b'); s.get('prompt').value='Unrelated draft.';
  gate.resolve(); await submit;
  assert.equal(s.get('prompt').value,'Unrelated draft.');
  assert.equal(s.w.sessionState().attachments.length,0);
  await s.activate('a');
  assert.equal(s.get('prompt').value,'Use the brief.');
  assert.equal(s.w.sessionState().attachments[0].path,input.path);
  assert.equal(requests.length,1);
});

test('new draft and attachments survive a failure and form a new request', async t => {
  const gate=deferred(),requests=[];
  const first={path:'first.docx',display_name:'First'},second={path:'second.pdf',display_name:'Second'};
  let chosen=[first];
  const s=await shell(t,{ChooseInputs:async()=>chosen,Submit:async(id,request)=>{
    requests.push(request);
    if(requests.length===1){await gate.promise;throw new Error('receipt unavailable');}
    return receipt(id);
  }});
  s.get('prompt').value='Original request.'; await s.w.addAttachments();
  const submit=s.w.submit(); await flush();
  s.get('prompt').value='Revised request.';
  chosen=[second]; await s.w.addAttachments();
  gate.resolve(); await submit;
  assert.equal(s.get('prompt').value,'Revised request.');
  assert.deepEqual(Array.from(s.w.sessionState().attachments,input=>input.path),[first.path,second.path]);
  assert.equal(requests.length,1,'no automatic retry');
  await s.w.submit();
  assert.equal(requests[1].text,'Revised request.');
  assert.notEqual(requests[0].request_id,requests[1].request_id);
});

test('correction retry preserves correlation but never implies confirmation', async t => {
  const requests=[];
  const s=await shell(t,{Submit:async(id,request)=>{
    requests.push(request); throw new Error('receipt unavailable');
  }});
  s.w.acceptReceipt({disposition:'clarify',turn_id:'turn-old',understanding_id:'understanding-old',understanding:{goal:'Replace original.'}});
  s.w.beginCorrection(); s.get('prompt').value='Preserve original; create a separate report.';
  await s.w.submit(); await s.w.submit();
  assert.equal(requests[0].request_id,requests[1].request_id);
  assert.equal(requests[1].reply_to_turn_id,'turn-old');
  assert.equal(requests[1].confirm_understanding_id,'');
  assert.equal(s.w.sessionState().pending,null);
});

test('typed resend after a lost confirmation receipt cannot reuse its confirmation', async t => {
  const requests=[];
  const s=await shell(t,{Submit:async(id,request)=>{
    requests.push(request); throw new Error('receipt unavailable');
  }});
  s.w.acceptReceipt({disposition:'clarify',turn_id:'turn-old',understanding_id:'understanding-old',understanding:{goal:'Create a report.'}});
  await s.w.confirmUnderstanding();
  await s.w.submit();
  assert.equal(requests[0].confirm_understanding_id,'understanding-old');
  assert.equal(requests[1].confirm_understanding_id,'');
  assert.notEqual(requests[0].request_id,requests[1].request_id);
  assert.equal(s.w.sessionState().pending,null);
});

test('history failure after acknowledgment does not restore an unsent request', async t => {
  let unavailable=false;
  const requests=[];
  const s=await shell(t,{History:async()=>{
    if(unavailable)throw new Error('history unavailable');
    return [];
  },Submit:async(id,request)=>{requests.push(request);unavailable=true;return receipt(id);}});
  s.get('prompt').value='Create a report.'; await s.w.submit();
  assert.equal(s.get('prompt').value,'');
  assert.equal(s.w.sessionState().submission,null);
  assert.equal(s.w.sessionState().receipt.run_id,'run-a');
  s.get('prompt').value='Create a report.'; await s.w.submit();
  assert.notEqual(requests[0].request_id,requests[1].request_id);
});

test('session configuration waits for acknowledgment without blocking another conversation', async t => {
  for (const control of ['authoritySelect', 'modelSelect', 'networkToggle', 'workspaceButton']) {
    await t.test(control, async t => {
      const ack = deferred(), updates = [], submissions = [], configurations = [];
      let reject = false;
      const s = await shell(t, {
        Models: async () => [{ref:'alternate',label:'Alternate'}],
        ChooseWorkspace: async () => 'chosen-project',
        UpdateSession: async (id, request) => {
          updates.push({id,request}); await ack.promise;
          if (reject) throw new Error('configuration not saved');
          return {...request,session_id:id,conversation_id:'ca'};
        },
        CreateSession: async request => { configurations.push({...request}); return request; },
        Submit: async (id, request) => { submissions.push({id,request}); return {disposition:'chat',message:'Acknowledged.'}; },
      }, {sessions:['a','b'].map(id=>({session_id:id,conversation_id:`c${id}`,workspace:id==='a'?'':'other-project',authority:'auto',network:false}))});
      if (control === 'authoritySelect') s.get(control).value = 'full-access';
      if (control === 'modelSelect') s.get(control).value = 'alternate';
      if (control === 'networkToggle') s.get(control).checked = true;
      const updating = control === 'workspaceButton' ? s.get(control).onclick() : s.get(control).onchange();
      await flush();
      try {
        assert.equal(updates.length,1);
        assert.equal(s.get('sendButton').disabled,true,'cannot submit under an unacknowledged configuration');
        assert.equal(s.get('authoritySelect').disabled,true);
        assert.equal(s.get('stopButton').classList.contains('hidden'),true,'configuration is not cancellable work');
        s.get('prompt').value = 'Use the selected settings.';
        await s.w.submit();
        assert.equal(submissions.length,0);
        assert.equal(s.get('prompt').value,'Use the selected settings.');
        await s.activate('b');
        assert.equal(s.get('sendButton').disabled,false,'only the edited conversation waits');
        s.get('prompt').value = 'Independent conversation.';
        await s.w.submit();
        assert.equal(submissions[0].id,'b');
      } finally { ack.resolve(); await updating; }
      await s.activate('a');
      assert.equal(s.get('prompt').value,'Use the selected settings.');
      assert.equal(s.get('sendButton').disabled,false);
      assert.equal(s.get('modelSelect').value,s.w.activeSession().model || '');
      assert.equal(s.get('authoritySelect').value,s.w.activeSession().authority);
      assert.equal(s.get('networkToggle').checked,s.w.activeSession().network);
      await s.w.submit();
      const adopted = configurations.findLast(item=>item.session_id==='a');
      for (const key of ['workspace','model','authority','network']) assert.equal(adopted[key],updates[0].request[key]);
      reject = true;
      const failingControl = control === 'workspaceButton' ? 'networkToggle' : control;
      if (failingControl === 'authoritySelect') s.get(failingControl).value = 'protected';
      if (failingControl === 'modelSelect') s.get(failingControl).value = '';
      if (failingControl === 'networkToggle') s.get(failingControl).checked = !s.w.activeSession().network;
      await s.get(failingControl).onchange();
      assert.equal(s.get('sendButton').disabled,false,'failed configuration must release the operation');
      assert.equal(s.get('modelSelect').value,s.w.activeSession().model || '');
      assert.equal(s.get('authoritySelect').value,s.w.activeSession().authority);
      assert.equal(s.get('networkToggle').checked,s.w.activeSession().network);
      assert.match(s.get('transcript').textContent,/configuration not saved/);
    });
  }
});

test('busy work saves a supplement without starting another loop and retains drafts on rejection', async t => {
  const queued = [], save = deferred();
  let reject = false;
  const s = await shell(t, { QueueInput: async (...args) => {
    queued.push(args);
    if (reject) throw new Error('input window closed');
    await save.promise;
  } });
  s.get('prompt').value = 'initial work';
  const run = s.w.submit(); await flush();
  s.listeners['aip:event']({ conversation_id: 'ca', run_id: 'run-a', kind: 'execution_started' });
  assert.equal(s.get('sendButton').disabled, false);
  s.get('prompt').value = 'preserve existing behavior';
  const input = s.w.submit(); await flush();
  await s.w.submit();
  assert.equal(queued.length, 1);
  assert.equal(queued[0][0], 'a'); assert.equal(queued[0][1], 'run-a');
  assert.equal(queued[0][3], 'preserve existing behavior');
  assert.equal(s.submissions.length, 1);
  assert.equal(s.get('prompt').value, 'preserve existing behavior');
  save.resolve(); await input;
  assert.equal(s.get('prompt').value, '');
  assert.match(s.get('transcript').textContent, /已保存/);
  reject = true; s.get('prompt').value = 'do not lose this';
  await s.w.submit();
  assert.equal(s.get('prompt').value, 'do not lose this');
  assert.equal(s.submissions.length, 1);
  s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'execution_callback_finished'});
  s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'usage_updated'});
  assert.equal(s.get('sendButton').disabled,true);
  s.pending.a.resolve(receipt('a')); await run;
});

test('completion during a queue acknowledgment cannot resubmit the draft through Enter', async t => {
  const ack = deferred(), queued = [];
  const s = await shell(t, {QueueInput: (...args) => {queued.push(args); return ack.promise;}});
  s.get('prompt').value = 'work'; const run = s.w.submit(); await flush();
  s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'execution_started'});
  s.get('prompt').value = 'one supplement'; const input = s.w.submit(); await flush();
  s.pending.a.resolve(receipt('a')); await run;
  await s.w.submit();
  assert.equal(s.submissions.length,1);
  assert.equal(queued.length,1);
  ack.resolve(); await input;
});

test('busy attachments use the same input request and survive rejection or a session switch', async t => {
  const queued = [], ack = deferred();
  const first = {path:'external/first.docx',display_name:'First'}, second = {path:'external/second.pdf',display_name:'Second'};
  let reject = true, chosen = [first];
  const s = await shell(t, {ChooseInputs:async()=>chosen,QueueInput:async(...args)=>{
    queued.push(args); if(reject) throw new Error('not saved'); await ack.promise;
  }});
  s.get('prompt').value='work'; const run=s.w.submit(); await flush();
  s.listeners['aip:event']({conversation_id:'ca',run_id:'run-a',kind:'execution_started'});
  await s.w.addAttachments();
  await s.w.submit();
  assert.equal(queued.length,1);
  assert.equal(queued[0][3],'');
  assert.equal(queued[0][4][0].path,first.path);
  assert.equal(s.w.sessionState().attachments.length,1);
  reject=false; const input=s.w.submit(); await flush();
  assert.equal(queued[0][2],queued[1][2]);
  chosen=[second]; await s.w.addAttachments();
  await s.activate('b'); s.get('prompt').value='other draft';
  ack.resolve(); await input;
  assert.equal(s.get('prompt').value,'other draft');
  await s.activate('a');
  assert.equal(s.w.sessionState().attachments.length,1);
  assert.equal(s.w.sessionState().attachments[0].path,second.path);
  assert.match(s.get('transcript').textContent,/First/);
  assert.equal(s.submissions.length,1);
  s.pending.a.resolve(receipt('a')); await run;
});

test('saved attachment-only input is visible and editable without losing its files',async t=>{
  const s=await shell(t);
  s.w.renderHistory([{user_input:'',pending_input:true,inputs:[{path:'notes.docx',display_name:'Notes'}]}]);
  assert.match(s.get('transcript').textContent,/Notes/);
  s.get('transcript').querySelector('.message-action').click();
  assert.equal(s.w.sessionState().attachments.length,1);
  assert.equal(s.w.sessionState().attachments[0].path,'notes.docx');
  const resent=s.w.submit(); await flush();
  assert.equal(s.submissions.length,1);
  assert.equal(s.submissions[0].request.text,'');
  assert.equal(s.submissions[0].request.inputs[0].path,'notes.docx');
  s.pending.a.resolve(receipt('a')); await resent;
});

test('normal delivery shows its explanation without exposing raw verification conditions', async t => {
  const s = await shell(t);
  const report = 'Only the report heading changed; its body is preserved.';
  const limit = '完成后告诉我改了什么。: unavailable';
  s.w.acceptReceipt({...receipt('a'), delivery:'delivered', verification:'partially_verified', view:{
    summary:'结果已应用，原内容已备份。', report, limits:[limit],
  }});
  s.w.renderHistory([]);
  const result = s.get('transcript').querySelector('.work-report');
  assert.equal(result.querySelector('.model-report').closest('details'),null);
  assert.match(result.textContent,/Only the report heading changed/);
  assert.doesNotMatch(result.textContent,/unavailable/);
  assert.equal(s.get('overviewPanel').contains(s.get('verificationLimits')),false);
  assert.equal(s.get('detailsPanel').contains(s.get('verificationLimits')),true);
  assert.equal(s.get('verificationLimits').textContent,limit);
  assert.equal(s.get('verificationState').textContent,'部分验证');
  assert.equal(s.w.sessionState().receipt.verification,'partially_verified');
});

test('work report is visible after history reload without overriding verification or crossing conversations', async t => {
  const report = 'Changed the export settings. Result: output/. <script>not executable</script>';
  const s = await shell(t);
  s.w.acceptReceipt({ ...receipt('a'), run_status: 'blocked', verification: 'unverified',
    view: { summary: 'Required checks did not pass.', report } });
  s.w.renderHistory([]);
  assert.match(s.get('transcript').textContent, /Changed the export settings/);
  assert.equal(s.get('transcript').querySelector('script'), null);
  assert.equal(s.get('verificationState').textContent, '尚未验证');
  assert.equal(s.get('runState').textContent, '已暂停');
  assert.equal(s.get('summaryText').textContent, 'Required checks did not pass.');
  assert.match(s.get('transcript').textContent, /工作说明/);
  s.w.renderReceipt();
  assert.equal(s.get('transcript').querySelectorAll('.work-report').length, 1);
  await s.activate('b');
  assert.doesNotMatch(s.get('transcript').textContent, /Changed the export settings/);
});

function approval(id, conversation = 'ca') {
  return { conversation_id: conversation, approval_id: id, kind: 'approval_requested', public: 'Review action',
    approval: { tool_name: 'bash', path: 'fixture', action_preview: 'echo "<review this exact command>"', required_capabilities: ['execute_process'] } };
}

test('partial verification exposes actual limits without suppressing candidate delivery or trusting the model report', async t => {
  const s = await shell(t);
  const limit = 'Network behavior has no independent evidence: unavailable';
  const conflict = 'config/<img src=x onerror=alert(1)>.json';
  s.w.acceptReceipt({...receipt('a'),verification:'partially_verified',view:{
    summary:'Some checks are unavailable.',report:'Everything is verified.',limits:[limit],conflicts:[conflict],
  }});
  assert.equal(s.get('verificationState').textContent,'部分验证');
  assert.match(s.get('transcript').textContent,/Everything is verified/);
  assert.equal(s.get('verificationLimits').textContent,limit);
  assert.equal(s.get('deliveryConflicts').textContent,conflict);
  assert.equal(s.get('deliveryConflicts').querySelector('img'),null);
  assert.equal(s.get('verificationLimits').parentElement.classList.contains('hidden'),false);
  assert.match(s.get('runActions').textContent,/应用交付/);
  assert.equal(s.w.sessionState().receipt.verification,'partially_verified');
});

test('visible work explanations cannot replace the recorded AIP conclusion', async t => {
  const s = await shell(t);
  const report = 'ALL PASS. 全程未联网，任务达成。\nChanged config/app.json. <script>unsafe()</script>';
  const limit = 'Network behavior has no independent evidence: unavailable';
  for (const [run_status, verification, delivery] of [
    ['completed','partially_verified','candidate'], ['completed','unverified','delivered'],
    ['blocked','unverified','none'], ['failed','unverified','candidate'],
    ['completed','verified','delivered'],
  ]) {
    s.w.acceptReceipt({...receipt('a'),run_status,verification,delivery,view:{
      summary:'AIP recorded conclusion.',required_next:'Review the remaining evidence.',report,limits:[limit],
    }});
    s.w.renderHistory([]);
    const result = s.get('transcript').querySelector('.work-report');
    assert.equal(result.querySelector('.model-report').closest('details'),null);
    assert.equal(result.querySelector('.model-report').textContent,report);
    assert.equal(result.querySelector('.model-report').previousElementSibling.textContent,'工作说明 · 交付前记录');
    assert.equal(result.querySelector('.work-conclusion').previousElementSibling.textContent,'当前结果');
    assert.ok(result.lastChild.classList.contains('work-conclusion'));
    assert.equal(result.lastChild.textContent,'AIP recorded conclusion.\nReview the remaining evidence.');
    assert.doesNotMatch(result.lastChild.textContent,/ALL PASS|任务达成|全程未联网/);
    assert.ok(result.querySelector('.meta').textContent.includes(s.get('verificationState').textContent));
    assert.equal(s.get('verificationLimits').textContent,limit);
    assert.ok(s.get('detailsPanel').contains(s.get('verificationLimits')));
    assert.equal(s.get('overviewPanel').contains(s.get('verificationLimits')),false);
    assert.ok(!result.textContent.includes(limit));
    assert.equal(result.querySelector('script'),null);
    s.w.renderReceipt();
    assert.equal(s.get('transcript').querySelectorAll('.work-report').length,1);
    assert.equal(s.w.sessionState().receipt.verification,verification);
    assert.equal(s.w.sessionState().receipt.delivery,delivery);
  }
  await s.activate('b');
  assert.equal(s.get('transcript').querySelector('.work-report'),null);
});

test('verification limits follow their receipt, not another conversation or newer work', async t => {
  const s = await shell(t);
  const old = {...receipt('a'),verification:'unverified',view:{limits:['Prior result limit'],conflicts:['prior.json']}};
  s.w.acceptReceipt(old);
  await s.activate('b');
  assert.equal(s.get('verificationLimits').textContent,'');
  assert.equal(s.get('deliveryConflicts').textContent,'');
  await s.activate('a');
  assert.equal(s.get('verificationLimits').textContent,'Prior result limit');
  s.get('prompt').value='A new request.';
  const running = s.w.submit(); await flush();
  try {
    assert.equal(s.get('verificationLimits').textContent,'');
    assert.equal(s.get('deliveryConflicts').textContent,'');
  } finally {s.pending.a.resolve({disposition:'chat',message:'Just an explanation.'});await running;}
  assert.equal(s.get('verificationLimits').parentElement.classList.contains('hidden'),true);
  assert.equal(s.get('deliveryConflicts').parentElement.classList.contains('hidden'),true);
});

test('empty Continue resumes exactly the paused work without inventing a new message', async t => {
  const resumed = [], result = deferred();
  const s = await shell(t, { Continue: (id, request) => { resumed.push({id, request}); return result.promise; } });
  s.w.acceptReceipt({...receipt('a'), run_status:'blocked', delivery:'none'});
  const operation = s.w.continueRun();
  await flush();
  assert.equal(s.submissions.length, 0);
  assert.equal(resumed.length, 1);
  assert.equal(resumed[0].id, 'a');
  assert.equal(resumed[0].request.run_id, 'run-a');
  assert.ok(!resumed[0].request.verification_only && resumed[0].request.request_id);
  await s.w.stopRun();
  assert.deepEqual(s.stops, [['a', '']]);
  result.resolve(receipt('a'));
  await operation;
  assert.equal(s.w.sessionState().receipt.run_status, 'completed');
});

test('an attachment on Continue is new user input, not a blind resume', async t => {
  const s = await shell(t);
  s.w.acceptReceipt({...receipt('a'), run_status:'blocked', delivery:'none'});
  s.w.sessionState().attachments.push({path:'notes.docx'});
  const operation = s.w.continueRun();
  await flush();
  assert.equal(s.submissions[0].request.text, '');
  assert.equal(s.submissions[0].request.inputs[0].path, 'notes.docx');
  s.pending.a.resolve(receipt('a'));
  await operation;
});

test('earlier work remains accessible after chat without replacing the current turn', async t => {
  const inspections = [], exports = [];
  const s = await shell(t, {
    History: async () => [
      {disposition:'run',run_id:'run-a',message:'开始处理。'},
      {disposition:'continue',run_id:'run-a',message:'已补充。'},
      {disposition:'chat',message:'下面只讨论。'},
    ],
    Inspect: async (id, run) => {
      inspections.push([id, run]);
      return {...receipt(id),delivery:'delivered',verification:'unverified',
        view:{report:'调整了导出设置。', summary:'已保留原件。',backup_count:1}};
    },
    ExportBackups: async (...args) => exports.push(args),
  });
  const history = s.get('transcript').querySelectorAll('details');
  assert.equal(history.length, 1);
  assert.equal(inspections.length, 0);
  history[0].open = true;
  await new Promise(resolve => history[0].addEventListener('toggle', resolve, {once:true}));
  await flush();
  assert.deepEqual(inspections, [['a','run-a']]);
  assert.match(history[0].textContent, /调整了导出设置/);
  assert.match(history[0].textContent, /尚未验证/);
  await history[0].querySelector('button').onclick();
  assert.deepEqual(exports, [['a','run-a','delivery-a']]);
  assert.equal(s.w.sessionState().receipt.disposition,'chat');
  assert.equal(s.submissions.length, 0);
  assert.equal(s.applies.length, 0);
});

test('continue uses normal submission and preserves the user follow-up', async t => {
  const s = await shell(t, { Continue: () => { throw new Error('separate continuation path'); } });
  s.w.acceptReceipt({ ...receipt('a'), run_status: 'blocked' });
  s.get('prompt').value = 'Continue, and inspect existing callers before editing.';
  const run = s.w.continueRun();
  await flush();
  assert.equal(s.submissions.length, 1);
  assert.equal(s.submissions[0].request.text, 'Continue, and inspect existing callers before editing.');
  s.pending.a.resolve(receipt('a'));
  await run;
});

test('a busy task exposes its exact approval and accepts only an explicit decision', async t => {
  const answers = [], answer = deferred();
  const s = await shell(t, { AnswerApproval: (...args) => { answers.push(args); return answer.promise; } });
  s.get('prompt').value = 'task'; const run = s.w.submit(); await flush();
  s.listeners['aip:event'](approval('p1'));
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
  assert.match(s.get('decisionText').textContent, /<review this exact command>/);
  assert.equal(s.get('decisionText').querySelector('review'), null);
  assert.equal(s.get('confirmButton').disabled, false);
  assert.match(s.get('runState').textContent, /等待授权/);
  assert.equal(answers.length, 0);
  const click = s.get('confirmButton').onclick;
  const replying = click(); await click();
  assert.deepEqual(answers, [['a', 'p1', true]]);
  assert.equal(s.get('confirmButton').disabled, true);
  answer.resolve(); await replying;
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
  assert.equal(s.get('sendButton').disabled, true);
  s.pending.a.resolve(receipt('a')); await run;
});

test('approval decisions stay with their session and stale controls cannot approve a replacement', async t => {
  const answers = [];
  const s = await shell(t, { AnswerApproval: async (...args) => answers.push(args) });
  s.listeners['aip:event'](approval('pa'));
  const oldClick = s.get('confirmButton').onclick;
  await s.activate('b');
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
  s.listeners['aip:event'](approval('pb', 'cb'));
  await s.get('correctButton').onclick();
  assert.deepEqual(answers, [['b', 'pb', false]]);
  s.listeners['aip:event']({ conversation_id: 'ca', approval_id: 'pa', kind: 'approval_cancelled' });
  s.listeners['aip:event'](approval('pa2'));
  await oldClick();
  assert.equal(answers.length, 1);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
});

test('pending approvals are recovered from Host rather than persisted browser authority', async t => {
  const answers = [], p = approval('live');
  const s = await shell(t, {
    PendingApprovals: async id => id === 'a' ? [{ approval_id: p.approval_id, action: p.approval }] : [],
    AnswerApproval: async (...args) => answers.push(args),
  });
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
  assert.match(s.get('decisionText').textContent, /exact command/);
  assert.equal(answers.length, 0);
  assert.equal(s.get('sendButton').disabled, true);
  assert.equal(s.get('authoritySelect').disabled, true);
  assert.match(s.get('summaryText').textContent, /等待/);
  s.get('prompt').value = 'another request';
  await s.w.submit();
  assert.equal(s.submissions.length, 0);
  await s.get('correctButton').onclick();
  assert.deepEqual(answers, [['a', 'live', false]]);
  assert.doesNotMatch(s.w.localStorage.getItem('aip.desktop.shell.v1'), /exact command|approval_id/);
});

test('a late pending list cannot resurrect a cancelled approval or erase a newer one', async t => {
  const pending = deferred(); let delay = false;
  const s = await shell(t, { PendingApprovals: () => delay ? pending.promise : Promise.resolve([]) });
  delay = true;
  const refresh = s.w.loadHistory(); await flush();
  s.listeners['aip:event'](approval('old'));
  s.listeners['aip:event']({ conversation_id: 'ca', approval_id: 'old', kind: 'approval_cancelled' });
  const next = approval('new'); next.approval.action_preview = 'new exact command';
  s.listeners['aip:event'](next);
  pending.resolve([{ approval_id: 'old', action: approval('old').approval }]); await refresh;
  assert.match(s.get('decisionText').textContent, /new exact command/);
  assert.doesNotMatch(s.get('decisionText').textContent, /review this/);
});

test('an approval transport error leaves an explicit retry and does not answer the next request', async t => {
  const p = approval('p'); let fail = true; const answers = [];
  const s = await shell(t, {
    PendingApprovals: async () => [{ approval_id: 'p', action: p.approval }],
    AnswerApproval: async (...args) => { answers.push(args); if (fail) throw new Error('transport unavailable'); },
  });
  await s.get('confirmButton').onclick();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
  assert.equal(s.get('confirmButton').disabled, false);
  assert.match(s.get('transcript').textContent, /transport unavailable/);
  fail = false;
  await s.get('correctButton').onclick();
  assert.deepEqual(answers, [['a', 'p', true], ['a', 'p', false]]);
});

test('redacted approval replay cannot be approved until Host supplies the actual action', async t => {
  const pending = deferred(), answers = []; let delay = false;
  const s = await shell(t, { PendingApprovals: () => delay ? pending.promise : Promise.resolve([]), AnswerApproval: async (...args) => answers.push(args) });
  delay = true;
  s.listeners['aip:event']({ ...approval('redacted'), approval: { tool_name: 'bash' } });
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
  assert.equal(answers.length, 0);
  pending.resolve([{ approval_id: 'redacted', action: approval('redacted').approval }]); await flush();
  assert.equal(s.get('confirmButton').disabled, false);
  await s.get('confirmButton').onclick();
  assert.deepEqual(answers, [['a', 'redacted', true]]);
});

test('a redacted historical approval cannot block a live request during recovery', async t => {
  const pending = deferred(), answers = []; let delay = false;
  const s = await shell(t, {
    PendingApprovals: () => delay ? pending.promise : Promise.resolve([]),
    AnswerApproval: async (...args) => answers.push(args),
  });
  delay = true;
  s.listeners['aip:event']({ ...approval('orphan'), approval: { tool_name: 'bash' } });
  const live = approval('live'); live.approval.action_preview = 'actual pending command';
  s.listeners['aip:event'](live);
  pending.resolve([{ approval_id: 'live', action: live.approval }]); await flush();
  assert.equal(s.get('confirmButton').disabled, false);
  assert.match(s.get('decisionText').textContent, /actual pending command/);
  await s.get('confirmButton').onclick();
  assert.deepEqual(answers, [['a', 'live', true]]);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), true);
});

test('resolving an approval restores the existing clarification without confirming it', async t => {
  const s = await shell(t);
  s.w.acceptReceipt({ turn_id: 't', understanding_id: 'u', message: 'Which result?', understanding: { unresolved_decisions: ['Which result?'] } });
  s.listeners['aip:event'](approval('one'));
  assert.equal(s.get('confirmButton').classList.contains('hidden'), false);
  s.listeners['aip:event']({ conversation_id: 'ca', approval_id: 'one', kind: 'approval_resolved' });
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
  assert.equal(s.get('confirmButton').classList.contains('hidden'), true);
  assert.match(s.get('decisionText').textContent, /Which result/);
  assert.equal(s.submissions.length, 0);
});

test('editing ordinary history does not masquerade as a pending clarification', async t => {
  const s = await shell(t, { History: async () => [{ user_input: 'old request', turn_id: 'old-turn', disposition: 'chat' }] });
  s.w.acceptReceipt({ turn_id: 'pending-turn', understanding_id: 'pending', message: 'A different question' });
  s.get('transcript').querySelector('.message-action').onclick();
  s.get('prompt').value = 'corrected request';
  const pending = s.w.submit(); await flush();
  assert.equal(s.submissions[0].request.reply_to_turn_id, '');
  s.pending.a.resolve(receipt('a')); await pending;
});

test('confirmation presents the model explanation, retains the contract and cannot erase a genuine decision', async t => {
  const s = await shell(t);
  const draft = {goal:'Create a report',observable_results:['Readable totals'],constraints:['No network'],non_goals:['No dashboard'],unresolved_decisions:['JSON or CSV?']};
  s.w.acceptReceipt({turn_id:'t',understanding_id:'u',message:'One question',understanding:draft});
  assert.equal(s.get('confirmButton').classList.contains('hidden'),true);
  await s.w.confirmUnderstanding();
  assert.equal(s.submissions.length,0);
  draft.unresolved_decisions=[];
  const explanation = 'You want a readable report, not a dashboard; I will preserve the original and work offline. Is that the result you mean?';
  s.w.acceptReceipt({turn_id:'t',understanding_id:'u',message:explanation,understanding:draft});
  assert.equal(s.get('confirmButton').classList.contains('hidden'),false);
  assert.equal(s.get('decisionText').textContent,explanation);
  assert.deepEqual(s.w.sessionState().pending.understanding,draft);
  for (const text of ['Create a report','Readable totals','No network','No dashboard']) assert.ok(s.get('technicalDetail').textContent.includes(text));
});

test('historical clarification is not restored as a live confirmation', async t => {
  const s = await shell(t, {History:async()=>[{disposition:'clarify',turn_id:'old-turn',understanding_id:'old',pending_understanding:false,message:'Old interpretation',task_contract:{goal:'Replace the original',observable_results:['Original changes']}}]});
  assert.match(s.get('transcript').textContent,/Old interpretation/);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  await s.w.confirmUnderstanding();
  assert.equal(s.submissions.length,0);
});

test('failed correction cannot revive the old confirmation in cache or history', async t => {
  const old = {disposition:'clarify',turn_id:'old-turn',understanding_id:'old',pending_understanding:true,message:'Replace the original?',task_contract:{goal:'Replace the original',observable_results:['Original changes']}};
  let history = [old];
  const s = await shell(t, {History:async()=>history,Submit:async()=>{
    history=[{...old,pending_understanding:false}];
    throw new Error('connection lost after correction');
  }});
  s.get('prompt').value='Create a separate report; preserve the original.';
  await s.w.submit();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  await s.get('refreshButton').onclick();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  assert.match(s.get('transcript').textContent,/Replace the original/);
  await s.w.confirmUnderstanding();
  assert.equal(s.w.sessionState().pending,null);
});

test('refresh recovers an unchanged confirmation after a pre-admission transport failure', async t => {
  const current = {disposition:'clarify',pending_understanding:true,turn_id:'current-turn',understanding_id:'current',message:'Current interpretation',task_contract:{goal:'Create a separate report',observable_results:['A new report exists']}};
  const s = await shell(t, {History:async()=>[current],Submit:async()=>{throw new Error('transport failed before admission');}});
  s.get('prompt').value='Clarify the result further.';
  await s.w.submit();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  await s.get('refreshButton').onclick();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),false);
  assert.equal(s.w.sessionState().pending.understanding_id,'current');
  assert.match(s.get('decisionText').textContent,/Current interpretation/);
});

test('confirmation after restart retains the displayed inputs', async t => {
  const s = await shell(t, {History:async()=>[{disposition:'clarify',pending_understanding:true,turn_id:'old-turn',understanding_id:'u',message:'Confirm',task_contract:{goal:'Read brief',observable_results:['Report']},inputs:[{path:'brief.docx',display_name:'brief',sha256:'hash'}]}]});
  const pending = s.w.confirmUnderstanding(); await flush();
  assert.equal(s.submissions[0].request.inputs[0]?.path,'brief.docx');
  assert.equal(s.submissions[0].request.reply_to_turn_id,'old-turn');
  s.pending.a.resolve(receipt('a')); await pending;
});

test('refresh removes an invalidated understanding and restores only the current question', async t => {
  const old = {disposition:'clarify',pending_understanding:true,turn_id:'old-turn',understanding_id:'old',message:'Old question',task_contract:{goal:'Old goal',observable_results:['Old result']}};
  let history = [old];
  const s = await shell(t, {History:async()=>history});
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),false);
  history = [{...old,pending_understanding:false}];
  await s.get('refreshButton').onclick();
  assert.equal(s.get('decisionPanel').classList.contains('hidden'),true);
  history.push({...old,turn_id:'new-turn',understanding_id:'new',message:'Current question',task_contract:{goal:'New goal',observable_results:['New result']}});
  await s.get('refreshButton').onclick();
  assert.match(s.get('decisionText').textContent,/Current question/);
  assert.doesNotMatch(s.get('decisionText').textContent,/Old question/);
  assert.equal(s.submissions.length,0);
});

test('revising an existing Run still displays confirmation after restart', async t => {
  const s = await shell(t, {History:async()=>[{disposition:'clarify',pending_understanding:true,run_id:'run-a',base_contract_id:'task-contract-0001',turn_id:'revision-turn',understanding_id:'revision',message:'Confirm the changed goal',task_contract:{goal:'Revised result',observable_results:['New outcome']}}]});
  assert.equal(s.get('confirmButton').classList.contains('hidden'),false);
  assert.equal(s.get('decisionText').textContent,'Confirm the changed goal');
  assert.equal(s.w.sessionState().pending.understanding.goal,'Revised result');
  const pending = s.w.confirmUnderstanding(); await flush();
  assert.equal(s.submissions[0].request.reply_to_turn_id,'revision-turn');
  assert.equal(s.submissions[0].request.confirm_understanding_id,'revision');
  s.pending.a.resolve(receipt('a')); await pending;
});

test('a plain answer to the pending question carries its inputs and correlation', async t => {
  const s = await shell(t);
  s.w.acceptReceipt({turn_id:'question',understanding_id:'u',understanding:{unresolved_decisions:['Which output?']},inputs:[{path:'brief.docx'}]});
  s.get('prompt').value='A plain text report';
  const pending=s.w.submit(); await flush();
  assert.equal(s.submissions[0].request.reply_to_turn_id,'question');
  assert.equal(s.submissions[0].request.confirm_understanding_id,'');
  assert.equal(s.submissions[0].request.inputs[0].path,'brief.docx');
  s.pending.a.resolve(receipt('a')); await pending;
});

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
  assert.equal(s.w.sessionState().receipt.message, 'a result');
  assert.equal(s.get('runState').textContent, '工作已结束');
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
  assert.doesNotMatch(s.get('transcript').textContent, /a progress/);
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
  assert.equal(s.get('deliveryState').textContent, '已交付');
  assert.equal(s.get('verificationState').textContent, '部分验证');
  assert.equal(s.get('runActions').children.length, 0);
});

test('restart finds committed work from history when its event and receipt were lost', async t => {
  const inspected=[];
  const s=await shell(t,{
    History:async()=>[{request_id:'work',turn_id:'turn-work',disposition:'run',run_id:'run-a',user_input:'Create a report.',message:'Work requested.'}],
    Inspect:async(id,run)=>{inspected.push([id,run]);return {...receipt(id),verification:'partially_verified'};},
  });
  assert.deepEqual(inspected,[['a','run-a']]);
  assert.equal(s.submissions.length,0,'recovery must not restart work');
  assert.equal(s.get('deliveryState').textContent,'待应用的结果');
  assert.equal(s.get('verificationState').textContent,'部分验证');
  assert.equal(JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions[0].run_id,'run-a');
});

test('restart preserves a newer non-work intent instead of presenting an older delivered Run', async t => {
  for (const disposition of ['chat', 'explore', 'clarify']) {
    const inspected = [];
    const current = {turn_id:'turn-current',disposition,message:'Explain the current configuration; do not modify files.'};
    const s = await shell(t, {
      History:async()=>[
        {turn_id:'turn-work',disposition:'run',run_id:'run-a',message:'Earlier work requested.'},
        current,
      ],
      Inspect:async(id,run)=>{inspected.push([id,run]);return {...receipt(id),delivery:'delivered',view:{report:'Earlier work report.'}};},
    }, {activeId:'a',sessions:[{session_id:'a',conversation_id:'ca',workspace:'fixture-a',run_id:'run-a'}]});
    assert.deepEqual(inspected, [], 'old work must not replace the current intent');
    assert.equal(s.w.sessionState().receipt.disposition, disposition);
    assert.equal(s.get('runState').textContent, '未开始');
    assert.equal(s.get('deliveryState').textContent, '暂无交付');
    assert.equal(s.get('runActions').children.length, 0);
    assert.equal(s.get('transcript').querySelector('.work-report'), null);
    assert.match(s.get('transcript').textContent, /Explain the current configuration/);
    assert.equal(s.submissions.length, 0);
    await s.w.loadHistory();
    assert.deepEqual(inspected, [], 'refresh must also preserve the latest intent');
  }
});

test('validated history replaces a stale browser Run lookup after lost events', async t=>{
  const inspected=[];
  const s=await shell(t,{
    History:async()=>[
      {disposition:'run',run_id:'run-older',turn_id:'turn-older'},
      {disposition:'chat',message:'Earlier discussion.'},
      {disposition:'run',run_id:'run-current',turn_id:'turn-current'},
    ],
    Inspect:async(id,run)=>{inspected.push([id,run]);return {...receipt(id),run_id:run};},
  },{activeId:'a',sessions:[{session_id:'a',conversation_id:'ca',workspace:'fixture-a',run_id:'run-older'}]});
  assert.deepEqual(inspected,[['a','run-current']]);
  assert.equal(JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions[0].run_id,'run-current');
  assert.equal(s.submissions.length,0);
});

test('a newly observed Run invalidates an older pending history lookup', async t=>{
  const gate=deferred(),inspected=[];
  let pending=false;
  const s=await shell(t,{
    History:async()=>pending?gate.promise:[],
    Inspect:async(id,run)=>{inspected.push([id,run]);return {...receipt(id),run_id:run};},
  });
  pending=true; const loading=s.w.loadHistory(); await flush();
  s.listeners['aip:event']({conversation_id:'ca',run_id:'run-live',kind:'progress',public:'Working.'});
  gate.resolve([{disposition:'run',run_id:'run-older',turn_id:'turn-older'}]); await loading;
  assert.deepEqual(inspected,[]);
  assert.equal(s.w.sessionState().receipt,null);
  assert.equal(JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions[0].run_id,'run-live');
});

test('recovered blocked work stays paused until explicit continuation', async t=>{
  const inspected=[];
  const pauseView={state:'blocked',summary:'任务已暂停。已确认的目标与观察到的结果有冲突。',
    required_next:'请说明预期结果与当前输出的区别。',
    stop_reason:'independent verification is unavailable',technical_detail_available:true};
  const s=await shell(t,{
    History:async()=>[{disposition:'run',run_id:'run-a',turn_id:'turn-work',message:'Work requested.'}],
    Inspect:async(id,run)=>{inspected.push([id,run]);return {...receipt(id),run_status:'blocked',delivery:'none',verification:'unverified',view:pauseView};},
  });
  assert.deepEqual(inspected,[['a','run-a']]);
  assert.equal(s.submissions.length,0);
  assert.equal(s.get('runState').textContent,'已暂停');
  assert.equal(s.get('verificationState').textContent,'尚未验证');
  assert.equal(s.get('summaryText').textContent,pauseView.summary);
  assert.equal(s.get('nextText').textContent,pauseView.required_next);
  assert.deepEqual(Array.from(s.get('runActions').children,button=>button.textContent), ['继续当前任务','取消任务']);
  assert.ok(s.get('technicalDetail').textContent.includes(pauseView.stop_reason));
  assert.ok(!s.get('summaryText').textContent.includes(pauseView.stop_reason));
  assert.ok(!s.get('transcript').textContent.includes(pauseView.stop_reason));
});

test('a history Run lookup is not saved or shown as completed when inspection fails', async t=>{
  const s=await shell(t,{
    History:async()=>[{request_id:'work',turn_id:'turn-work',disposition:'run',run_id:'run-a',message:'Work requested.'}],
    Inspect:async()=>{throw new Error('work records unavailable');},
  });
  assert.equal(s.w.sessionState().receipt,null);
  assert.equal(JSON.parse(s.w.localStorage.getItem('aip.desktop.shell.v1')).sessions[0].run_id,undefined);
  assert.match(s.get('transcript').textContent,/work records unavailable/);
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
  assert.equal(s.get('deliveryState').textContent, '已交付');
});

test('old Run inspection cannot dismiss a newer clarification', async t => {
  let calls = 0;
  const current = { disposition: 'clarify', pending_understanding: true, turn_id: 'new-turn', understanding_id: 'new-question', message: 'Confirm new scope' };
  let history = [];
  const s = await shell(t, { History: async () => history, Inspect: async () => { calls++; return receipt('a'); } });
  s.w.acceptReceipt(receipt('a'));
  s.w.acceptReceipt(current); history = [current];
  await s.activate('b'); await s.activate('a');
  assert.equal(calls, 0);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
});

test('restart restores a newer clarification from validated conversation history', async t => {
  let calls = 0;
  const s = await shell(t, {
    History: async () => [{ disposition: 'clarify', pending_understanding: true, turn_id: 'new-turn', understanding_id: 'new-question', message: 'Confirm new scope' }],
    Inspect: async () => { calls++; return receipt('a'); },
  }, { activeId: 'a', sessions: [{ session_id: 'a', conversation_id: 'ca', workspace: 'fixture-a', run_id: 'run-a' }] });
  assert.equal(calls, 0);
  assert.equal(s.get('decisionPanel').classList.contains('hidden'), false);
});
