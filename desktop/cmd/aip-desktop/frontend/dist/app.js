const backend = () => window.go?.main?.App;

const state = {
  sessions: [], activeId: "", attachments: [], busy: false,
  pending: null, receipt: null, details: [], replyTo: "",
};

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
  state.activeId = session.session_id;
  state.receipt = null;
  state.pending = null;
  state.details = [];
  saveShellState();
  await loadModels();
  await loadHistory();
  render();
}

async function ensureSession() {
  let session = activeSession();
  if (!session) return false;
  try {
    const view = await backend().CreateSession(session);
    Object.assign(session, view);
    return true;
  } catch (error) {
    showError(error);
    return false;
  }
}

async function loadModels() {
  const session = activeSession();
  if (!session) return;
  const models = await backend().Models(session.workspace);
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

async function loadHistory() {
  if (!await ensureSession()) return;
  const items = await backend().History(state.activeId);
  renderHistory(items || []);
}

function renderHistory(items) {
  const transcript = el("transcript");
  transcript.innerHTML = "";
  if (!items.length) {
    transcript.innerHTML = '<div class="empty-state"><strong>告诉 AIP 你想完成什么</strong><span>普通问题会直接回答，需要持续执行的工作会形成可恢复的 Run。</span></div>';
    return;
  }
  for (const item of items) {
    if (item.user_input) {
      const node = appendMessage(item.user_input, "user", item.disposition || "用户");
      const edit = document.createElement("button");
      edit.className = "message-action"; edit.textContent = "编辑重发";
      edit.onclick = () => { el("prompt").value = item.user_input; state.replyTo = item.turn_id || ""; el("prompt").focus(); };
      node.appendChild(edit);
    }
    if (item.message) appendMessage(item.message, "assistant", "AIP");
  }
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
  if (state.busy) return;
  if (!activeSession()) {
    await createSession();
    if (!activeSession()) return;
  }
  if (!await ensureSession()) return;
  const prompt = el("prompt");
  const text = overrides.text ?? prompt.value.trim();
  if (!text) return;
  appendMessage(text, "user", "你");
  prompt.value = "";
  const inputs = state.attachments;
  state.attachments = [];
  state.busy = true;
  render();
  try {
    const receipt = await backend().Submit(state.activeId, {
      request_id: makeId("request"), text,
      reply_to_turn_id: overrides.reply_to_turn_id || state.replyTo || "",
      confirm_understanding_id: overrides.confirm_understanding_id || "",
      inputs,
    });
    acceptReceipt(receipt);
    state.replyTo = "";
    await loadHistory();
  } catch (error) { showError(error); }
  finally { state.busy = false; render(); }
}

function acceptReceipt(receipt) {
  state.receipt = receipt;
  state.pending = receipt?.understanding_id ? receipt : null;
  const session = activeSession();
  if (session && session.title === "新任务") {
    const first = el("prompt").value || receipt?.understanding?.goal || receipt?.message || "AIP 任务";
    session.title = first.slice(0, 34);
    saveShellState();
  }
  state.details.unshift(JSON.stringify(receipt, null, 2));
  render();
}

async function confirmUnderstanding() {
  if (!state.pending) return;
  const pending = state.pending;
  await submit({text: "理解一致，继续。", reply_to_turn_id: pending.turn_id, confirm_understanding_id: pending.understanding_id});
}

function beginCorrection() {
  el("prompt").focus();
  el("prompt").placeholder = "说明需要纠正或补充的地方…";
}

async function continueRun() {
  const runId = state.receipt?.run_id;
  if (!runId || state.busy) return;
  state.busy = true; render();
  try { acceptReceipt(await backend().Continue(state.activeId, {request_id: makeId("continue"), run_id: runId})); }
  catch (error) { showError(error); }
  finally { state.busy = false; render(); }
}

async function stopRun() {
  if (!state.receipt?.run_id) return;
  try { await backend().Stop(state.activeId, state.receipt.run_id); }
  catch (error) { showError(error); }
}

async function applyDelivery() {
  const receipt = state.receipt;
  if (!receipt?.run_id || !receipt?.delivery_id) return;
  try { acceptReceipt(await backend().ApplyDelivery(state.activeId, {run_id: receipt.run_id, delivery_id: receipt.delivery_id})); }
  catch (error) { showError(error); }
}

async function addAttachments() {
  try {
    const inputs = await backend().ChooseInputs();
    state.attachments.push(...(inputs || []));
    renderAttachments();
  } catch (error) { showError(error); }
}

function showError(error) {
  const message = String(error?.message || error || "未知错误");
  appendMessage(`操作未完成：${message}`, "assistant", "AIP");
  state.details.unshift(message);
  el("connectionState").textContent = "需要处理";
}

function render() {
  renderSessions(); renderAttachments(); renderReceipt();
  const session = activeSession();
  el("sessionTitle").textContent = session?.title || "新任务";
  el("workspaceLabel").textContent = session?.workspace || "请选择工作区";
  if (session) {
    el("authoritySelect").value = session.authority || "auto";
    el("networkToggle").checked = Boolean(session.network);
  }
  el("sendButton").disabled = state.busy;
  el("stopButton").classList.toggle("hidden", !state.busy && state.receipt?.run_status !== "running");
  el("decisionPanel").classList.toggle("hidden", !state.pending);
  if (state.pending) el("decisionText").textContent = state.pending.message || state.pending.understanding?.goal || "请确认 AIP 对目标与边界的理解。";
}

function renderSessions() {
  const list = el("sessionList"); list.innerHTML = "";
  for (const session of state.sessions) {
    const button = document.createElement("button"); button.className = `session-item${session.session_id === state.activeId ? " active" : ""}`;
    button.innerHTML = `<strong></strong><span></span>`;
    button.querySelector("strong").textContent = session.title || "新任务";
    button.querySelector("span").textContent = session.workspace || "";
    button.onclick = async () => { state.activeId = session.session_id; state.receipt = null; state.pending = null; saveShellState(); await loadModels(); await loadHistory(); render(); };
    list.appendChild(button);
  }
}

function renderAttachments() {
  const box = el("attachments"); box.innerHTML = "";
  state.attachments.forEach((input, index) => {
    const item = document.createElement("div"); item.className = "attachment";
    item.innerHTML = '<span></span><button title="移除" aria-label="移除">×</button>';
    item.querySelector("span").textContent = input.display_name || input.path;
    item.querySelector("button").onclick = () => { state.attachments.splice(index, 1); renderAttachments(); };
    box.appendChild(item);
  });
}

function renderReceipt() {
  const receipt = state.receipt || {};
  el("runState").textContent = receipt.run_status || (state.busy ? "运行中" : "未开始");
  el("verificationState").textContent = receipt.verification || "无";
  el("deliveryState").textContent = receipt.delivery || "无";
  el("summaryText").textContent = receipt.view?.summary || receipt.message || (state.busy ? "AIP 正在处理当前工作。" : "尚未开始工作。");
  el("nextText").textContent = receipt.view?.required_next || "";
  el("technicalDetail").textContent = state.details.join("\n\n") || "暂无技术详情。";
  const actions = el("runActions"); actions.innerHTML = "";
  if (receipt.run_status === "blocked") addAction(actions, "继续当前 Run", continueRun, true);
  if (receipt.delivery === "candidate" && receipt.delivery_id) addAction(actions, "应用交付", applyDelivery, true);
}

function addAction(container, label, handler, primary) {
  const button = document.createElement("button"); button.textContent = label;
  button.className = primary ? "primary-command" : "secondary-command";
  button.onclick = handler; container.appendChild(button);
}

function bindUI() {
  el("newSessionButton").onclick = () => createSession();
  el("workspaceButton").onclick = () => createSession();
  el("refreshButton").onclick = async () => { if (state.receipt?.run_id) acceptReceipt(await backend().Inspect(state.activeId, state.receipt.run_id)); await loadHistory(); };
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
    if (!session || state.busy) return;
    try {
      const view = await backend().UpdateSession(state.activeId, {
        workspace: session.workspace, model: el("modelSelect").value,
        authority: el("authoritySelect").value, network: el("networkToggle").checked,
      });
      Object.assign(session, view); saveShellState(); render();
    } catch (error) { showError(error); }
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
      if (event.conversation_id !== activeSession()?.conversation_id) return;
      const line = document.createElement("div"); line.className = "progress-line"; line.textContent = event.public || event.kind;
      el("transcript").appendChild(line);
      state.details.unshift(JSON.stringify(event, null, 2));
    });
  }
  if (state.sessions.length) { await loadModels(); await loadHistory(); render(); }
}

window.addEventListener("DOMContentLoaded", start);
