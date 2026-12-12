const backend = () => window.aip;

const statusLabels = {
  running: "运行中", blocked: "已暂停", failed: "未完成", cancelled: "已取消", completed: "工作已结束",
  verified: "验证通过", partially_verified: "部分验证", unverified: "尚未验证",
  none: "暂无交付", candidate: "待应用的结果", delivered: "已交付",
};

const state = {
  sessions: [], activeId: "", views: new Map(),
};

// Per-conversation view cache only. Run, Authority and Delivery remain owned by AIP.
function sessionState(session = activeSession()) {
  const id = session?.session_id || "";
  if (!state.views.has(id)) state.views.set(id, {
    attachments: [], busy: false, pending: null, receipt: null, details: [],
    replyTo: null, draft: "", history: [], progress: [], historyVersion: 0,
    stopping: false, dispatched: false, cancellable: false,
    approvals: new Map(), approvalVersion: 0, answeringApproval: "",
  });
  return state.views.get(id);
}

async function activateSession(session) {
  sessionState().draft = el("prompt").value;
  state.activeId = session.session_id;
  el("prompt").value = sessionState(session).draft;
  el("prompt").placeholder = "告诉 AIP 你想完成什么…";
  saveShellState(); render(); renderHistory(sessionState(session).history);
  await loadModels(session);
  await loadHistory(session);
}

const el = id => document.getElementById(id);
const makeId = prefix => `${prefix}-${Date.now()}-${Math.random().toString(16).slice(2)}`;

function loadShellState() {
  try {
    const saved = JSON.parse(localStorage.getItem("aip.desktop.shell.v1") || "{}");
    state.sessions = Array.isArray(saved.sessions) ? saved.sessions : [];
    state.activeId = saved.activeId || state.sessions[0]?.session_id || "";
    document.documentElement.dataset.theme = saved.theme === "dark" ? "dark" : "light";
  } catch { state.sessions = []; }
}

function saveShellState() {
  localStorage.setItem("aip.desktop.shell.v1", JSON.stringify({
    sessions: state.sessions, activeId: state.activeId,
    theme: document.documentElement.dataset.theme || "light",
  }));
}

function activeSession() { return state.sessions.find(item => item.session_id === state.activeId); }

async function createSession(workspace = "", options = activeSession()?.workspace_options) {
  const draft = activeSession() ? "" : el("prompt").value;
  const session = {
    session_id: makeId("session"), conversation_id: "", workspace,
    model: el("modelSelect").value, authority: el("authoritySelect").value,
    network: el("networkToggle").checked, title: "新任务",
  };
  if (session.authority === "custom") session.workspace_options = options;
  const view = await backend().CreateSession(session);
  Object.assign(session, view);
  state.sessions.unshift(session);
  sessionState(session).draft = draft;
  await activateSession(session);
}

async function chooseWorkspace() {
  const session = activeSession();
  if (sessionState(session).busy || sessionState(session).approvals.size) return;
  try {
    const workspace = await backend().ChooseWorkspace();
    if (!workspace || session !== activeSession() || sessionState(session).busy || sessionState(session).approvals.size) return;
    if (!session || session.workspace) {
      await createSession(workspace);
      return;
    }
    await runAction(session, async () => {
      const view = await backend().UpdateSession(session.session_id, {
        workspace, model: session.model || "", authority: session.authority || "auto", network: Boolean(session.network),
        workspace_options: session.workspace_options,
      });
      Object.assign(session, view); saveShellState(); render();
      await loadModels(session);
    });
  } catch (error) { showError(error, session); }
}

async function ensureSession(session = activeSession()) {
  if (!session) return false;
  try {
    const view = await backend().CreateSession(session);
    Object.assign(session, view);
    if (sessionState(session).needsReconfigure) {
      Object.assign(session, await backend().UpdateSession(session.session_id, session));
      sessionState(session).needsReconfigure = false;
    }
    return true;
  } catch (error) {
    showError(error, session);
    return false;
  }
}

async function loadModels(session = activeSession()) {
  if (!session) return;
  const models = await backend().Models(session.workspace);
  if (session !== activeSession()) return;
  const select = el("modelSelect");
  select.innerHTML = '<option value="">默认模型</option>';
  for (const model of models) {
    const option = document.createElement("option");
    option.value = model.ref;
    option.textContent = model.label;
    select.appendChild(option);
  }
  select.value = session.model || "";
}

async function loadHistory(session = activeSession()) {
  if (!session) return;
  const view = sessionState(session), version = ++view.historyVersion;
  if (!await ensureSession(session)) return;
  await loadApprovals(session);
  const items = await backend().History(session.session_id);
  if (version !== view.historyVersion) return;
  view.history = items || [];
  if (session === activeSession()) renderHistory(view.history);
  if (!view.busy) {
    const pending = view.history.findLast(item => item.pending_understanding && item.understanding_id);
    view.pending = null;
    if (pending) acceptReceipt({ ...pending, understanding: pending.task_contract }, session);
    else render();
  }
  const latest = view.history.findLast(item => item.disposition && !item.pending_input);
  const runId = latest ? latest.run_id : session.run_id;
  if (!view.busy && !view.pending && latest && !runId) acceptReceipt({...latest, understanding_id: ""}, session);
  if (!view.busy && !view.pending && runId) {
    try {
      const receipt = await backend().Inspect(session.session_id, runId);
      if (version === view.historyVersion && !view.busy) acceptReceipt(receipt, session);
    } catch (error) {
      if (version === view.historyVersion && !view.busy) showError(error, session);
    }
  }
}

async function loadApprovals(session) {
  const view = sessionState(session), version = ++view.approvalVersion;
  try {
    const pending = await backend().PendingApprovals(session.session_id);
    if (version !== view.approvalVersion) return;
    view.approvals = new Map((pending || []).map(item => [item.approval_id, item]));
    render();
  } catch (error) { showError(error, session); }
}

async function answerApproval(session, approval, allow) {
  const view = sessionState(session), id = approval.approval_id;
  if (view.answeringApproval || view.approvals.get(id) !== approval) return;
  if (allow && !approval.action?.action_preview && !approval.action?.path) return;
  view.answeringApproval = id; view.approvalVersion++; render();
  try {
    await backend().AnswerApproval(session.session_id, id, allow);
    view.approvalVersion++;
    view.approvals.delete(id);
  } catch (error) {
    showError(error, session);
    await loadApprovals(session);
  } finally { view.answeringApproval = ""; render(); }
}

function messageWithInputs(text, inputs = []) {
  return [text, ...inputs.map(input => `附件：${input.display_name || input.path}`)].filter(Boolean).join("\n");
}

function renderHistory(items) {
  const transcript = el("transcript");
  transcript.innerHTML = "";
  const progress = sessionState().progress;
  if (!items.length && !progress.length && !sessionState().receipt?.view?.report) {
    transcript.innerHTML = '<div class="empty-state"><strong>告诉 AIP 你想完成什么</strong><span>普通问题直接回答。选好项目后，可以让 AIP 动手修改，随时暂停或继续。</span></div>';
    return;
  }
  // The transcript keeps pointers, not copies of past results. Inspect only
  // when requested and keep the latest conversation intent in the sidebar.
  const latest = items.findLast(item => item.disposition && !item.pending_input);
  const prior = new Map();
  for (const item of items) {
    if (item.run_id && item.run_id !== latest?.run_id && ["run", "continue"].includes(item.disposition)) prior.set(item.run_id, item);
  }
  for (const item of items) {
    if (item.user_input || item.inputs?.length) {
      const node = appendMessage(messageWithInputs(item.user_input, item.inputs), "user", item.pending_input ? "已保存，待继续" : "你");
      const edit = document.createElement("button");
      edit.className = "message-action"; edit.textContent = "编辑重发";
      edit.onclick = () => {
        el("prompt").value = item.user_input || ""; sessionState().replyTo = "";
        sessionState().attachments = (item.inputs || []).map(input => ({...input}));
        renderAttachments(); el("prompt").focus();
      };
      node.appendChild(edit);
    }
    if (item.message) appendMessage(item.message, "assistant", "AIP");
    if (prior.get(item.run_id) === item) appendEarlierWork(activeSession(), item.run_id);
  }
  for (const item of progress) appendMessage(item.text, item.kind, item.label);
  renderWorkReport();
  transcript.scrollTop = transcript.scrollHeight;
}

function appendEarlierWork(session, runId) {
  const panel = document.createElement("details"), heading = document.createElement("summary");
  panel.className = "message earlier-work";
  heading.textContent = "查看这次工作";
  panel.appendChild(heading);
  el("transcript").appendChild(panel);
  panel.ontoggle = async () => {
    if (!panel.open) return;
    const body = document.createElement("div");
    body.textContent = "读取中…";
    panel.replaceChildren(heading, body);
    try {
      const receipt = await backend().Inspect(session.session_id, runId);
      body.textContent = workLabel(receipt);
      fillReport(body, receipt.view);
      addResultActions(body, session, receipt);
    } catch { body.textContent = "未能读取这次工作，重新展开可再试。"; }
  };
}

function workLabel(receipt) {
  return `AIP · ${[receipt.run_status, receipt.verification, receipt.delivery].map(value => statusLabels[value]).filter(Boolean).join(" · ")}`;
}

function renderWorkReport() {
  const previous = el("transcript").querySelector(".work-report");
  const view = sessionState(), receipt = view.receipt;
  previous?.remove();
  if (view.busy || !receipt?.view || !(receipt.view.summary || receipt.view.report)) return;
  const node = appendMessage("", "assistant", workLabel(receipt));
  node.classList.add("work-report");
  fillReport(node, receipt.view);
}

function fillReport(node, view) {
  if (view.report) {
    const heading = document.createElement("span"), report = document.createElement("div");
    heading.className = "meta"; heading.textContent = "工作说明 · 交付前记录";
    report.className = "model-report"; report.textContent = view.report;
    const status = document.createElement("span");
    status.className = "meta"; status.textContent = "当前结果";
    node.append(heading, report, status);
  }
  const conclusion = document.createElement("p"); conclusion.className = "work-conclusion";
  conclusion.textContent = [view.summary, view.required_next].filter(Boolean).join("\n");
  node.appendChild(conclusion);
}

function appendMessage(text, kind, label) {
  const transcript = el("transcript");
  transcript.querySelector(".empty-state")?.remove();
  const node = document.createElement("div");
  node.className = `message ${kind}`;
  const meta = document.createElement("span");
  meta.className = "meta";
  meta.textContent = label;
  node.append(meta, document.createTextNode(text));
  transcript.appendChild(node);
  transcript.scrollTop = transcript.scrollHeight;
  return node;
}

async function submit(overrides = {}) {
  if (!activeSession()) {
    await createSession();
    if (!activeSession()) return;
  }
  const session = activeSession(), view = sessionState(session);
  if (view.sendingInput) return;
  if (view.busy) { await queueInput(session); return; }
  if (view.approvals.size) return;
  const prompt = el("prompt");
  const text = overrides.text ?? prompt.value.trim();
  if (!text && !view.attachments.length) return;
  appendMessage(text, "user", "你");
  view.progress.push({ text, kind: "user", label: "你" });
  prompt.value = "";
  view.draft = "";
  const replyTo = overrides.reply_to_turn_id ?? view.replyTo ?? view.pending?.turn_id ?? "";
  const priorInputs = replyTo && replyTo === view.pending?.turn_id ? view.pending.inputs || [] : [];
  const inputs = [...new Map([...priorInputs, ...view.attachments].map(input => [input.path, {
    path: input.path, display_name: input.display_name, media_type: input.media_type,
  }])).values()];
  const body = {text, reply_to_turn_id: replyTo, confirm_understanding_id: overrides.confirm_understanding_id || "", inputs};
  let acknowledged = false;
  view.attachments = [];
  try {
    await runAction(session, async () => {
      if (!await ensureSession(session) || view.stopping) return;
      // Retry only the same input and backend-acknowledged session configuration.
      const identity = JSON.stringify([body, session.workspace, session.authority, session.network,
        session.access_roots, session.workspace_options, session.model, session.effort]);
      if (view.submission?.identity !== identity) view.submission = {identity, request: {request_id: makeId("request"), ...body}};
      const request = view.submission.request;
      view.dispatched = true;
      view.pending = null; view.replyTo = null; render();
      const receipt = await backend().Submit(session.session_id, request);
      acknowledged = true; view.submission = null;
      acceptReceipt(receipt, session);
      view.replyTo = null;
      view.progress = [];
      await loadHistory(session);
    }, true);
  } finally {
    if (!acknowledged) {
      if (session === activeSession()) {
        if (!prompt.value.trim()) prompt.value = text;
        view.draft = prompt.value;
      } else if (!view.draft.trim()) view.draft = text;
      view.attachments = [...new Map([...inputs, ...view.attachments].map(input => [input.path, input])).values()];
      view.replyTo ??= replyTo;
      render();
    }
  }
}

async function queueInput(session) {
  const view = sessionState(session), text = el("prompt").value.trim();
  if ((!text && !view.attachments.length) || view.sendingInput || !view.inputRunId || view.stopping || view.approvals.size) return;
  const attachments = [...view.attachments];
  const inputs = [...new Map(attachments.map(input => [input.path, {path:input.path, display_name:input.display_name, media_type:input.media_type}])).values()];
  const identity = JSON.stringify(inputs);
  if (!view.inputRequest || view.inputRequest.text !== text || view.inputRequest.runId !== view.inputRunId || view.inputRequest.identity !== identity) {
    view.inputRequest = { id: makeId("input"), text, runId: view.inputRunId, identity };
  }
  const request = view.inputRequest;
  view.sendingInput = true; render();
  try {
    await backend().QueueInput(session.session_id, request.runId, request.id, text, inputs);
    view.inputRequest = null;
    view.attachments = view.attachments.filter(input => !attachments.includes(input));
    if (session === activeSession() && el("prompt").value.trim() === text) el("prompt").value = "";
    if (view.draft.trim() === text) view.draft = "";
    if (view.busy) {
      view.progress.push({text: messageWithInputs(text, inputs), kind: "user", label: "已保存的补充"});
      if (session === activeSession()) renderHistory(view.history);
    } else { await loadHistory(session); }
  } catch (error) { showError(error, session); }
  finally { view.sendingInput = false; render(); }
}

async function runAction(session, action, cancellable = false) {
  const view = sessionState(session);
  if (view.busy) return;
  view.historyVersion++;
  view.busy = true; view.inputRunId = ""; view.cancellable = cancellable; view.stopping = false; view.dispatched = false; render();
  try { await action(); }
  catch (error) { showError(error, session); }
  finally { view.busy = false; view.inputRunId = ""; view.dispatched = false; render(); }
}

function acceptReceipt(receipt, session = activeSession()) {
  const view = sessionState(session);
  view.historyVersion++;
  view.receipt = receipt;
  view.pending = receipt?.understanding_id && (receipt.disposition === "clarify" || !receipt.run_id) ? receipt : null;
  if (session && receipt?.run_id && session.run_id !== receipt.run_id) {
    session.run_id = receipt.run_id;
    saveShellState();
  }
  if (session && session.title === "新任务") {
    const first = receipt?.understanding?.goal || receipt?.message || "AIP 任务";
    session.title = first.slice(0, 34);
    saveShellState();
  }
  view.details.unshift(JSON.stringify(receipt, null, 2));
  render();
}

async function confirmUnderstanding() {
  const pending = sessionState().pending;
  if (!pending || pending.understanding?.unresolved_decisions?.length) return;
  await submit({text: "理解一致，继续。", reply_to_turn_id: pending.turn_id, confirm_understanding_id: pending.understanding_id});
}

function beginCorrection() {
  sessionState().replyTo = sessionState().pending?.turn_id || "";
  el("prompt").focus();
  el("prompt").placeholder = "说明需要纠正或补充的地方…";
}

async function continueRun() {
  if (el("prompt").value.trim() || sessionState().attachments.length) return submit();
  return continueWork(false);
}

async function continueWork(verificationOnly) {
  const session = activeSession(), view = sessionState(session), runId = view.receipt?.run_id;
  if (!runId) return;
  await runAction(session, async () => {
    view.dispatched = true;
    const receipt = await backend().Continue(session.session_id, {
      request_id: makeId("request"), run_id: runId, verification_only: verificationOnly,
    });
    acceptReceipt(receipt, session);
    if (!verificationOnly) {
      view.progress = [];
      await loadHistory(session);
    }
  }, !verificationOnly);
}

async function stopRun() {
  const session = activeSession(), view = sessionState(session);
  if (view.busy && !view.cancellable) return;
  view.stopping = true;
  if (view.busy && !view.dispatched) return;
  const runId = view.busy ? "" : view.approvals.values().next().value?.run_id ?? (view.approvals.size ? "" : view.receipt?.run_id);
  if (runId == null) return;
  try { await backend().Stop(session.session_id, runId); }
  catch (error) { showError(error, session); }
}

async function applyDelivery() {
  const session = activeSession(), receipt = sessionState(session).receipt;
  if (!receipt?.run_id || !receipt?.delivery_id) return;
  await runAction(session, async () => {
    acceptReceipt(await backend().ApplyDelivery(session.session_id, {run_id: receipt.run_id, delivery_id: receipt.delivery_id}), session);
  });
}

async function cancelRun() {
  const session = activeSession(), runId = sessionState(session).receipt?.run_id;
  if (!runId) return;
  await runAction(session, async () => {
    acceptReceipt(await backend().Cancel(session.session_id, runId, "用户取消任务。"), session);
  });
}

function addResultActions(container, session, receipt) {
  if (receipt.view?.candidate) addAction(container, "查看成果文件", async () => {
    try { await backend().RevealResult(session.session_id, receipt.run_id); }
    catch (error) { showError(error, session); }
  }, false);
  if (receipt.view?.backup_count) addAction(container, `导出修改前的文件（${receipt.view.backup_count}）`, async () => {
    try { await backend().ExportBackups(session.session_id, receipt.run_id, receipt.delivery_id); }
    catch (error) { showError(error, session); }
  }, false);
}

async function addAttachments() {
  if (!activeSession()) await createSession();
  const session = activeSession();
  if (!session) return;
  try {
    const inputs = await backend().ChooseInputs();
    sessionState(session).attachments.push(...(inputs || []));
    renderAttachments();
  } catch (error) { showError(error, session); }
}

function showError(error, session = activeSession()) {
  const message = String(error?.message || error || "未知错误");
  sessionState(session).details.unshift(message);
  if (session === activeSession()) {
    appendMessage(`操作未完成：${message}`, "assistant", "AIP");
    el("connectionState").textContent = "需要处理";
  }
}

function render() {
  renderSessions(); renderAttachments(); renderReceipt();
  const session = activeSession();
  const view = sessionState(session);
  el("sessionTitle").textContent = session?.title || "新任务";
  el("workspaceLabel").textContent = session?.workspace || "未选择工作区";
  if (session) {
    el("modelSelect").value = session.model || "";
    el("authoritySelect").value = session.authority || "auto";
    el("authoritySelect").querySelector('[value="edit-custom"]').hidden = session.authority !== "custom";
    el("networkToggle").checked = Boolean(session.network);
  }
  for (const id of ["sendButton", "modelSelect", "authoritySelect", "networkToggle", "confirmButton", "correctButton", "workspaceButton"]) el(id).disabled = view.busy || Boolean(view.approvals.size);
  el("sendButton").disabled = Boolean(view.sendingInput || view.approvals.size || (view.busy && (view.stopping || !view.inputRunId)));
  el("stopButton").classList.toggle("hidden", !view.approvals.size && !(view.busy && view.cancellable) && view.receipt?.run_status !== "running");
  const approval = view.approvals.values().next().value;
  el("decisionPanel").classList.toggle("hidden", !view.pending && !approval);
  el("decisionTitle").textContent = approval ? "需要授权" : "需要你决定";
  el("confirmButton").textContent = approval ? "允许此次操作" : "确认并继续";
  el("correctButton").textContent = approval ? "拒绝此次操作" : "补充或纠正";
  el("confirmButton").onclick = approval ? () => answerApproval(session, approval, true) : confirmUnderstanding;
  el("correctButton").onclick = approval ? () => answerApproval(session, approval, false) : beginCorrection;
  el("confirmButton").classList.toggle("hidden", Boolean(view.pending?.understanding?.unresolved_decisions?.length));
  if (approval) {
    const action = approval.action || {};
    el("confirmButton").classList.remove("hidden");
    el("confirmButton").disabled = Boolean(view.answeringApproval) || !(action.action_preview || action.path);
    el("correctButton").disabled = Boolean(view.answeringApproval);
    el("decisionText").textContent = [action.tool_name, action.path, action.action_preview].filter(Boolean).join("\n");
  } else if (view.pending) {
    el("decisionText").textContent = view.pending.message || "请补充你希望得到的结果。";
  }
}

function renderSessions() {
  const list = el("sessionList"); list.innerHTML = "";
  for (const session of state.sessions) {
    const button = document.createElement("button"); button.className = `session-item${session.session_id === state.activeId ? " active" : ""}`;
    button.innerHTML = `<strong></strong><span></span>`;
    const view = sessionState(session);
    const status = view.approvals.size ? "待授权" : view.busy && view.cancellable ? "进行中" : view.pending ? "待补充" : view.receipt?.run_status === "blocked" ? "已暂停" : "";
    button.querySelector("strong").textContent = (status ? status + " · " : "") + (session.title || "新任务");
    button.querySelector("span").textContent = session.workspace || "";
    button.onclick = () => activateSession(session);
    list.appendChild(button);
  }
}

function renderAttachments() {
  const view = sessionState();
  const box = el("attachments"); box.innerHTML = "";
  view.attachments.forEach((input, index) => {
    const item = document.createElement("div"); item.className = "attachment";
    item.innerHTML = '<span></span><button title="移除" aria-label="移除">×</button>';
    item.querySelector("span").textContent = input.display_name || input.path;
    item.querySelector("button").onclick = () => { view.attachments.splice(index, 1); renderAttachments(); };
    box.appendChild(item);
  });
}

function renderReceipt() {
  const view = sessionState(), receipt = view.receipt || {};
  el("runState").textContent = view.approvals.size ? "等待授权" : view.inputRunId ? "运行中" :
    view.busy && view.cancellable && activeSession()?.run_id ? "状态更新中" : statusLabels[receipt.run_status] || "未开始";
  el("verificationState").textContent = statusLabels[receipt.verification] || "尚未验证";
  el("deliveryState").textContent = statusLabels[receipt.delivery] || "暂无交付";
  el("summaryText").textContent = view.approvals.size ? "正在等待你决定是否允许此次操作。" : view.busy ? "AIP 正在处理当前工作。" :
    receipt.view?.summary || statusLabels[receipt.run_status] || (view.pending ? "正在等待你补充或确认理解。" : receipt.disposition ? "本轮回复已在对话中显示。" : "尚未开始工作。");
  el("nextText").textContent = view.busy ? "" : receipt.view?.required_next || "";
  for (const [id, items] of [["verificationLimits", receipt.view?.limits], ["deliveryConflicts", receipt.view?.conflicts]]) {
    const list = el(id);
    list.replaceChildren();
    for (const text of view.busy ? [] : items || []) {
      const item = document.createElement("li"); item.textContent = text; list.appendChild(item);
    }
    list.parentElement.classList.toggle("hidden", !list.children.length);
  }
  el("technicalDetail").textContent = view.details.join("\n\n") || "暂无技术详情。";
  const actions = el("runActions"); actions.innerHTML = "";
  if (!view.busy && !view.approvals.size && receipt.run_status === "blocked") {
    addAction(actions, "继续当前任务", continueRun, true);
    addAction(actions, "取消任务", cancelRun, false);
  }
  if (!view.busy && !view.approvals.size && receipt.delivery === "candidate" && receipt.delivery_id) addAction(actions, "应用交付", applyDelivery, true);
  if (!view.busy && !view.approvals.size) {
    addResultActions(actions, activeSession(), receipt);
    if (receipt.view?.candidate && ["completed", "blocked"].includes(receipt.run_status)) addAction(actions, "独立复核成果", () => continueWork(true), false);
    if (receipt.verification === "verified" && receipt.view?.lesson) {
      const details = document.createElement("details");
      const label = document.createElement("summary");
      const lesson = document.createElement("p"), hint = document.createElement("p");
      label.textContent = "值得借鉴的经验";
      lesson.textContent = receipt.view.lesson;
      hint.className = "subtle";
      hint.textContent = "不会自动写入记忆。想在其他项目参考时，可以说：“跨项目记住这条经验。”";
      details.append(label, lesson, hint);
      actions.appendChild(details);
    }
  }
  renderWorkReport();
}

function addAction(container, label, handler, primary) {
  const button = document.createElement("button"); button.textContent = label;
  button.className = primary ? "primary-command" : "secondary-command";
  button.onclick = handler; container.appendChild(button);
}

let configuredProviders = [];

function selectProviderSettings() {
  const entry = configuredProviders.find(item => item.name === el("providerSelect").value);
  el("providerName").value = entry?.name || "";
  el("providerName").readOnly = Boolean(entry);
  el("providerKind").value = entry?.kind || "openai";
  el("providerURL").value = entry?.base_url || "";
  el("providerModels").value = entry?.models.join("\n") || "";
  el("providerKey").value = "";
  el("providerKey").placeholder = entry?.has_key ? "已保存，留空不更改" : "";
  el("providerDefault").checked = entry?.default || false;
}

async function openModelSettings() {
  el("settingsError").textContent = "";
  try {
    const settings = await backend().ModelSettings();
    configuredProviders = settings.providers || [];
    el("providerKind").replaceChildren(...settings.kinds.map(kind => new Option(kind, kind)));
    el("providerSelect").replaceChildren(...configuredProviders.map(entry => new Option(entry.name, entry.name)), new Option("添加服务商", ""));
    el("providerSelect").value = configuredProviders.find(entry => entry.default)?.name || "";
    selectProviderSettings();
    el("settingsDialog").showModal();
  } catch (error) { showError(error); }
}

async function saveModelSettings(event) {
  event.preventDefault();
  el("saveSettingsButton").disabled = true;
  el("settingsError").textContent = "";
  try {
    await backend().SaveModelSettings({
      name: el("providerName").value.trim(), kind: el("providerKind").value,
      base_url: el("providerURL").value.trim(),
      models: el("providerModels").value.split(/[\n,]/).map(value => value.trim()).filter(Boolean),
      api_key: el("providerKey").value, default: el("providerDefault").checked,
    });
    el("providerKey").value = "";
    for (const session of state.sessions) sessionState(session).needsReconfigure = true;
    const session = activeSession();
    if (session && !sessionState(session).busy) await ensureSession(session);
    await loadModels(session);
    el("settingsDialog").close();
  } catch (error) { el("settingsError").textContent = error.message || String(error); }
  finally { el("saveSettingsButton").disabled = false; }
}

function bindUI() {
  el("settingsButton").onclick = openModelSettings;
  el("providerSelect").onchange = selectProviderSettings;
  el("settingsForm").onsubmit = saveModelSettings;
  el("closeSettingsButton").onclick = () => { el("providerKey").value = ""; el("settingsDialog").close(); };
  el("settingsDialog").addEventListener("close", () => { el("providerKey").value = ""; });
  el("newSessionButton").onclick = () => createSession();
  el("workspaceButton").onclick = chooseWorkspace;
  el("refreshButton").onclick = async () => {
    const session = activeSession(), view = sessionState(session);
    if (!session) return;
    if (view.busy) { await loadApprovals(session); return; }
    await loadHistory(session);
  };
  el("attachButton").onclick = addAttachments;
  el("sendButton").onclick = () => submit();
  el("stopButton").onclick = stopRun;
  el("prompt").addEventListener("keydown", event => { if (event.key === "Enter" && !event.shiftKey) { event.preventDefault(); submit(); } });
  el("themeButton").onclick = () => { document.documentElement.dataset.theme = document.documentElement.dataset.theme === "dark" ? "light" : "dark"; saveShellState(); };
  el("aboutButton").onclick = () => el("aboutDialog").showModal();
  el("closeAboutButton").onclick = () => el("aboutDialog").close();
  const reconfigure = async (options = activeSession()?.workspace_options) => {
    const session = activeSession();
    if (!session) {
      if (options) await createSession("", options);
      return;
    }
    if (sessionState(session).busy || sessionState(session).approvals.size) return;
    const configuration = {
      workspace: session.workspace, model: el("modelSelect").value,
      authority: el("authoritySelect").value, network: el("networkToggle").checked,
      workspace_options: el("authoritySelect").value === "custom" ? options : null,
    };
    await runAction(session, async () => {
      const view = await backend().UpdateSession(session.session_id, configuration);
      Object.assign(session, view); saveShellState(); render();
    });
  };
  el("modelSelect").onchange = el("networkToggle").onchange = () => reconfigure();
  const mode = el("authoritySelect"), dialog = el("permissionsDialog");
  mode.onchange = () => {
    if (mode.value !== "custom" && mode.value !== "edit-custom") return reconfigure();
    const options = activeSession()?.workspace_options;
    mode.value = activeSession()?.authority || "auto";
    el("askChanges").checked = options?.ask ?? false;
    el("allowCommands").checked = options?.commands ?? true;
    el("autoApply").checked = options?.apply ?? true;
    dialog.showModal();
  };
  el("closePermissions").onclick = () => dialog.close();
  el("savePermissions").onclick = () => {
    dialog.close();
    mode.value = "custom";
    return reconfigure({ask: el("askChanges").checked, commands: el("allowCommands").checked, apply: el("autoApply").checked});
  };
  document.querySelectorAll(".tab").forEach(tab => tab.onclick = () => {
    document.querySelectorAll(".tab").forEach(item => item.classList.toggle("active", item === tab));
    el("overviewPanel").classList.toggle("hidden", tab.dataset.panel !== "overview");
    el("detailsPanel").classList.toggle("hidden", tab.dataset.panel !== "details");
  });
}

async function start() {
  loadShellState(); bindUI(); render();
  try { el("versionLabel").textContent = `AIP ${await backend().Version()}`; } catch {}
  if (backend()?.onEvent) {
    backend().onEvent("aip:event", event => {
      const session = state.sessions.find(item => item.conversation_id === event.conversation_id);
      if (!session) return;
      if (event.run_id && session.run_id !== event.run_id) {
        sessionState(session).historyVersion++;
        session.run_id = event.run_id;
        saveShellState();
      }
      const view = sessionState(session);
      if (view.busy && view.cancellable && event.run_id && event.kind === "execution_started") view.inputRunId = event.run_id;
      if (event.kind === "execution_callback_finished") view.inputRunId = "";
      if (event.kind === "approval_requested") {
        view.approvalVersion++;
        // Journal replay omits action details and does not prove it is still pending.
        if (event.approval?.action_preview || event.approval?.path) {
          view.approvals.set(event.approval_id, { approval_id: event.approval_id, run_id: event.run_id, action: event.approval });
        } else { void loadApprovals(session); }
      } else if (event.kind === "approval_resolved" || event.kind === "approval_cancelled") {
        view.approvalVersion++;
        view.approvals.delete(event.approval_id);
      }
      view.details.unshift(JSON.stringify(event, null, 2));
      render();
    });
  }
  if (state.sessions.length) { await loadModels(); await loadHistory(); render(); }
}

window.addEventListener("DOMContentLoaded", start);
