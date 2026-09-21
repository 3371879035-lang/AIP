const backend = () => window.go?.main?.App;

const state = {
  sessions: [], activeId: "", views: new Map(),
};

// Per-conversation view cache only. Run, Authority and Delivery remain owned by AIP.
function sessionState(session = activeSession()) {
  const id = session?.session_id || "";
  if (!state.views.has(id)) state.views.set(id, {
    attachments: [], busy: false, pending: null, receipt: null, details: [],
    replyTo: "", draft: "", history: [], progress: [], historyVersion: 0,
    stopping: false, dispatched: false, cancellable: false,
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

async function createSession(workspace = "") {
  const draft = activeSession() ? "" : el("prompt").value;
  if (!workspace) workspace = await backend().ChooseWorkspace();
  if (!workspace) return;
  const session = {
    session_id: makeId("session"), conversation_id: "", workspace,
    model: el("modelSelect").value, authority: el("authoritySelect").value,
    network: el("networkToggle").checked, title: "新任务",
  };
  const view = await backend().CreateSession(session);
  Object.assign(session, view);
  state.sessions.unshift(session);
  sessionState(session).draft = draft;
  await activateSession(session);
}

async function ensureSession(session = activeSession()) {
  if (!session) return false;
  try {
    const view = await backend().CreateSession(session);
    Object.assign(session, view);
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
  const items = await backend().History(session.session_id);
  if (version !== view.historyVersion) return;
  view.history = items || [];
  if (session === activeSession()) renderHistory(view.history);
  const latest = view.history.at(-1);
  if (!view.busy && latest?.disposition === "clarify" && latest.understanding_id) {
    acceptReceipt({ ...latest, understanding: latest.task_contract }, session);
  }
  if (!view.busy && !view.pending && session.run_id) {
    try {
      const receipt = await backend().Inspect(session.session_id, session.run_id);
      if (version === view.historyVersion && !view.busy) acceptReceipt(receipt, session);
    } catch (error) {
      if (version === view.historyVersion && !view.busy) showError(error, session);
    }
  }
}

function renderHistory(items) {
  const transcript = el("transcript");
  transcript.innerHTML = "";
  const progress = sessionState().progress;
  if (!items.length && !progress.length) {
    transcript.innerHTML = '<div class="empty-state"><strong>告诉 AIP 你想完成什么</strong><span>普通问题会直接回答，需要持续执行的工作会形成可恢复的 Run。</span></div>';
    return;
  }
  for (const item of items) {
    if (item.user_input) {
      const node = appendMessage(item.user_input, "user", item.disposition || "用户");
      const edit = document.createElement("button");
      edit.className = "message-action"; edit.textContent = "编辑重发";
      edit.onclick = () => { el("prompt").value = item.user_input; sessionState().replyTo = item.turn_id || ""; el("prompt").focus(); };
      node.appendChild(edit);
    }
    if (item.message) appendMessage(item.message, "assistant", "AIP");
  }
  for (const item of progress) appendMessage(item.text, item.kind, item.label);
  transcript.scrollTop = transcript.scrollHeight;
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
  if (view.busy) return;
  const prompt = el("prompt");
  const text = overrides.text ?? prompt.value.trim();
  if (!text) return;
  appendMessage(text, "user", "你");
  view.progress.push({ text, kind: "user", label: "你" });
  prompt.value = "";
  view.draft = "";
  const inputs = view.attachments, replyTo = overrides.reply_to_turn_id || view.replyTo || "";
  view.attachments = [];
  await runAction(session, async () => {
    if (!await ensureSession(session) || view.stopping) return;
    view.dispatched = true;
    const receipt = await backend().Submit(session.session_id, {
      request_id: makeId("request"), text,
      reply_to_turn_id: replyTo,
      confirm_understanding_id: overrides.confirm_understanding_id || "",
      inputs,
    });
    acceptReceipt(receipt, session);
    view.replyTo = "";
    view.progress = [];
    await loadHistory(session);
  }, true);
}

async function runAction(session, action, cancellable = false) {
  const view = sessionState(session);
  if (view.busy) return;
  view.historyVersion++;
  view.busy = true; view.cancellable = cancellable; view.stopping = false; view.dispatched = false; render();
  try { await action(); }
  catch (error) { showError(error, session); }
  finally { view.busy = false; view.dispatched = false; render(); }
}

function acceptReceipt(receipt, session = activeSession()) {
  const view = sessionState(session);
  view.historyVersion++;
  view.receipt = receipt;
  view.pending = receipt?.understanding_id && !receipt?.run_id ? receipt : null;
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
  if (!pending) return;
  await submit({text: "理解一致，继续。", reply_to_turn_id: pending.turn_id, confirm_understanding_id: pending.understanding_id});
}

function beginCorrection() {
  sessionState().replyTo = sessionState().pending?.turn_id || "";
  el("prompt").focus();
  el("prompt").placeholder = "说明需要纠正或补充的地方…";
}

async function continueRun() {
  const session = activeSession(), view = sessionState(session), runId = view.receipt?.run_id;
  if (!runId) return;
  await runAction(session, async () => {
    view.dispatched = true;
    acceptReceipt(await backend().Continue(session.session_id, {request_id: makeId("continue"), run_id: runId}), session);
    await loadHistory(session);
  }, true);
}

async function stopRun() {
  const session = activeSession(), view = sessionState(session);
  if (view.busy && !view.cancellable) return;
  view.stopping = true;
  if (view.busy && !view.dispatched) return;
  const runId = view.busy ? "" : view.receipt?.run_id;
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
  el("workspaceLabel").textContent = session?.workspace || "请选择工作区";
  if (session) {
    el("authoritySelect").value = session.authority || "auto";
    el("networkToggle").checked = Boolean(session.network);
  }
  for (const id of ["sendButton", "modelSelect", "authoritySelect", "networkToggle", "confirmButton", "correctButton"]) el(id).disabled = view.busy;
  el("stopButton").classList.toggle("hidden", !(view.busy && view.cancellable) && view.receipt?.run_status !== "running");
  el("decisionPanel").classList.toggle("hidden", !view.pending);
  if (view.pending) el("decisionText").textContent = view.pending.message || view.pending.understanding?.goal || "请确认 AIP 对目标与边界的理解。";
}

function renderSessions() {
  const list = el("sessionList"); list.innerHTML = "";
  for (const session of state.sessions) {
    const button = document.createElement("button"); button.className = `session-item${session.session_id === state.activeId ? " active" : ""}`;
    button.innerHTML = `<strong></strong><span></span>`;
    button.querySelector("strong").textContent = session.title || "新任务";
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
  el("runState").textContent = view.busy ? "运行中" : receipt.run_status || "未开始";
  el("verificationState").textContent = receipt.verification || "无";
  el("deliveryState").textContent = receipt.delivery || "无";
  el("summaryText").textContent = receipt.view?.summary || receipt.message || (view.busy ? "AIP 正在处理当前工作。" : "尚未开始工作。");
  el("nextText").textContent = receipt.view?.required_next || "";
  el("technicalDetail").textContent = view.details.join("\n\n") || "暂无技术详情。";
  const actions = el("runActions"); actions.innerHTML = "";
  if (!view.busy && receipt.run_status === "blocked") addAction(actions, "继续当前 Run", continueRun, true);
  if (!view.busy && receipt.delivery === "candidate" && receipt.delivery_id) addAction(actions, "应用交付", applyDelivery, true);
}

function addAction(container, label, handler, primary) {
  const button = document.createElement("button"); button.textContent = label;
  button.className = primary ? "primary-command" : "secondary-command";
  button.onclick = handler; container.appendChild(button);
}

function bindUI() {
  el("newSessionButton").onclick = () => createSession();
  el("workspaceButton").onclick = () => createSession();
  el("refreshButton").onclick = async () => {
    const session = activeSession(), view = sessionState(session);
    if (!session || view.busy) return;
    await runAction(session, async () => {
      if (view.receipt?.run_id) acceptReceipt(await backend().Inspect(session.session_id, view.receipt.run_id), session);
      await loadHistory(session);
    });
  };
  el("attachButton").onclick = addAttachments;
  el("sendButton").onclick = () => submit();
  el("stopButton").onclick = stopRun;
  el("confirmButton").onclick = confirmUnderstanding;
  el("correctButton").onclick = beginCorrection;
  el("prompt").addEventListener("keydown", event => { if (event.key === "Enter" && !event.shiftKey) { event.preventDefault(); submit(); } });
  el("themeButton").onclick = () => { document.documentElement.dataset.theme = document.documentElement.dataset.theme === "dark" ? "light" : "dark"; saveShellState(); };
  el("aboutButton").onclick = () => el("aboutDialog").showModal();
  el("closeAboutButton").onclick = () => el("aboutDialog").close();
  const reconfigure = async () => {
    const session = activeSession();
    if (!session || sessionState(session).busy) return;
    try {
      const view = await backend().UpdateSession(state.activeId, {
        workspace: session.workspace, model: el("modelSelect").value,
        authority: el("authoritySelect").value, network: el("networkToggle").checked,
      });
      Object.assign(session, view); saveShellState(); render();
    } catch (error) { showError(error, session); }
  };
  el("modelSelect").onchange = reconfigure;
  el("authoritySelect").onchange = reconfigure;
  el("networkToggle").onchange = reconfigure;
  document.querySelectorAll(".tab").forEach(tab => tab.onclick = () => {
    document.querySelectorAll(".tab").forEach(item => item.classList.toggle("active", item === tab));
    el("overviewPanel").classList.toggle("hidden", tab.dataset.panel !== "overview");
    el("detailsPanel").classList.toggle("hidden", tab.dataset.panel !== "details");
  });
}

async function start() {
  loadShellState(); bindUI(); render();
  try { el("versionLabel").textContent = `AIP ${await backend().Version()}`; } catch {}
  if (window.runtime?.EventsOn) {
    window.runtime.EventsOn("aip:event", event => {
      const session = state.sessions.find(item => item.conversation_id === event.conversation_id);
      if (!session) return;
      if (event.run_id && session.run_id !== event.run_id) {
        session.run_id = event.run_id;
        saveShellState();
      }
      const view = sessionState(session);
      view.details.unshift(JSON.stringify(event, null, 2));
      view.progress.push({ text: event.public || event.kind, kind: "assistant", label: "AIP" });
      if (session !== activeSession()) return;
      const line = document.createElement("div"); line.className = "progress-line"; line.textContent = event.public || event.kind;
      el("transcript").appendChild(line);
      renderReceipt();
    });
  }
  if (state.sessions.length) { await loadModels(); await loadHistory(); render(); }
}

window.addEventListener("DOMContentLoaded", start);
