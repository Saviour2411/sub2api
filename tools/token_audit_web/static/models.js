"use strict";
const modelPickers = new Set();
const manualModel = "@manual";
let availableModels = ["claude-opus-5-5", "claude-sonnet-4-6"], modelDirectoryState = "default";
let modelTimer, modelController, modelRevision = 0, modelContext = "", modelBusyDone;

function updatePicker(picker) {
  const {input, select, follow} = picker, value = input.value.trim();
  select.replaceChildren();
  if (follow) select.add(new Option("跟随待检模型", ""));
  if (value && !availableModels.includes(value)) {
    const group = document.createElement("optgroup"); group.label = "当前设置（未在目录确认）";
    group.append(new Option(value, value)); select.append(group);
  }
  if (availableModels.length) {
    const group = document.createElement("optgroup");
    group.label = modelDirectoryState === "default" ? "默认模型" : modelDirectoryState === "partial" ? "已读取的部分目录" : "渠道模型目录";
    availableModels.forEach(model => group.append(new Option(model, model))); select.append(group);
  }
  select.add(new Option("手动输入模型…", manualModel));
  select.value = picker.custom || (!value && !follow) ? manualModel : value;
  input.hidden = select.value !== manualModel;
  input.required = !input.hidden && (picker.main || Boolean($('[name="test"][value="'+input.dataset.modelTest+'"]')?.checked));
}

function updateModelPickers() {
  for (const picker of modelPickers) {
    if (!picker.input.isConnected) modelPickers.delete(picker);
    else updatePicker(picker);
  }
}

function createModelPicker(input, {follow=true, main=false, changed=()=>{}}={}) {
  const wrapper = document.createElement("div"), select = document.createElement("select");
  wrapper.className = "model-picker";
  const label = input.dataset.modelLabel || "模型";
  select.setAttribute("aria-label", label);
  if (main) select.id = "model-choice";
  input.removeAttribute("list"); input.setAttribute("aria-label", label + "（手动输入）");
  input.placeholder = "输入模型ID"; input.autocomplete = "off";
  input.before(wrapper); wrapper.append(select, input);
  const picker = {input, select, follow, main, custom:false}; modelPickers.add(picker);
  select.onchange = () => {
    picker.custom = select.value === manualModel;
    if (!picker.custom) input.value = select.value;
    updatePicker(picker); changed(); syncFreshnessModels(); budget();
    if (picker.custom) input.focus();
  };
  input.addEventListener("input", () => { changed(); syncFreshnessModels(); });
  updatePicker(picker);
  return picker;
}

function setModelValue(input, value) {
  input.value = value || "";
  const picker = [...modelPickers].find(p => p.input === input);
  if (picker) { picker.custom = false; updatePicker(picker); }
}

function syncFreshnessModels() {
  const inputs = [...document.querySelectorAll("#freshness-model-list input")];
  const primary = $('[name="model"]').value.trim();
  $('[name="freshness_models"]').value = inputs.length === 1 && !inputs[0].value.trim() ? "" : inputs.map((input,index) => input.value.trim() || (index === 0 ? primary : "")).join(",");
  $("#add-freshness-model").disabled = inputs.length >= 4;
}

function addFreshnessModel(value="") {
  const row = document.createElement("div"); row.className = "freshness-model-row";
  const input = document.createElement("input"); input.value = value;
  input.dataset.modelLabel = "现签模型 " + (document.querySelectorAll(".freshness-model-row").length + 1);
  input.dataset.modelTest = "signature_freshness";
  row.append(input); $("#freshness-model-list").append(row);
  createModelPicker(input, {follow:document.querySelectorAll(".freshness-model-row").length === 1});
  if (document.querySelectorAll(".freshness-model-row").length > 1) {
    const remove = document.createElement("button"); remove.type = "button"; remove.className = "icon-button";
    remove.title = "移除现签模型"; remove.setAttribute("aria-label", remove.title);
    remove.innerHTML = '<i data-lucide="x"></i>';
    remove.onclick = () => { row.remove(); updateModelPickers(); syncFreshnessModels(); budget(); notify("已移除现签模型"); };
    row.append(remove);
  }
  syncFreshnessModels(); icons();
}

function setFreshnessModels(value) {
  $("#freshness-model-list").replaceChildren();
  (value ? value.split(",").map(v => v.trim()) : [""]).forEach(addFreshnessModel);
  updateModelPickers(); syncFreshnessModels();
}

function modelStatus(message, state="") {
  $("#model-status").textContent = message;
  $("#model-status").dataset.state = state;
}

function resetModelLookup(keepModels=false) {
  clearTimeout(modelTimer); modelController?.abort(); modelRevision++; modelContext = "";
  modelBusyDone?.(); modelBusyDone = null;
  if (!keepModels) { availableModels = []; modelDirectoryState = "empty"; updateModelPickers(); }
  modelStatus(keepModels && availableModels.length ? "已保留 " + availableModels.length + " 个模型" : "");
}

function modelConnection() {
  return {url:$('[name="url"]').value.trim(), key:$("#api-key").value.trim(), auth:$('[name="auth"]').value};
}

function scheduleModels() {
  const connection = modelConnection(), context = JSON.stringify(connection);
  if (context === modelContext) return;
  resetModelLookup(); modelContext = context;
  if (!connection.url || !connection.key || !$('[name="url"]').checkValidity()) {
    modelStatus("等待完整的渠道URL与Key"); return;
  }
  modelStatus("等待读取模型…", "loading");
  modelTimer = setTimeout(() => loadModels(false), 900);
}

async function loadModels(manual=false) {
  clearTimeout(modelTimer);
  const connection = modelConnection();
  if (!connection.url || !connection.key) { modelStatus("请先填写渠道URL与Key", "error"); return; }
  modelController?.abort(); modelBusyDone?.();
  const revision = ++modelRevision; modelContext = JSON.stringify(connection);
  const controller = new AbortController(); modelController = controller;
  const done = busy($("#load-models"), "读取中…"); modelBusyDone = done;
  modelStatus("正在读取渠道模型目录…", "loading");
  try {
    const data = await api("/api/models", connection, {signal:controller.signal, timeout:210000});
    if (revision !== modelRevision) return;
    availableModels = [...new Set((data.models || []).filter(m => typeof m === "string" && /^[A-Za-z0-9._:/-]{1,150}$/.test(m)))];
    modelDirectoryState = data.status === "complete" ? "complete" : "partial";
    updateModelPickers();
    const message = data.status === "complete" ? "已读取 " + availableModels.length + " 个模型" : "已读取 " + availableModels.length + " 个模型，目录未完整：" + (data.reason || "返回不完整");
    modelStatus(message, data.status === "complete" ? "success" : "error");
    if (manual) notify(message, data.status === "complete" ? "success" : "error");
  } catch (err) {
    if (revision !== modelRevision || err.name === "AbortError") return;
    modelStatus("读取失败：" + err.message, "error");
    if (manual) notify(err.message, "error");
  } finally {
    done();
    if (revision === modelRevision) { modelController = null; modelBusyDone = null; }
  }
}

function initModelPickers() {
  createModelPicker($('[name="model"]'), {follow:false, main:true});
  document.querySelectorAll("[data-test-model]").forEach(input => {
    input.dataset.modelTest = input.dataset.testModel; createModelPicker(input);
  });
  setFreshnessModels($('[name="freshness_models"]').value);
  $("#add-freshness-model").onclick = () => {
    if (document.querySelectorAll(".freshness-model-row").length >= 4) return;
    const selectedModels = ($('[name="freshness_models"]').value || $('[name="model"]').value).split(",");
    addFreshnessModel(availableModels.find(model => !selectedModels.includes(model)) || ""); budget(); notify("已添加现签模型");
  };
  $("#load-models").onclick = () => loadModels(true);
  for (const event of ["input", "change"]) $("#audit-form").addEventListener(event, e => {
    if (e.target.matches('[name="url"], [name="key"], [name="auth"]')) scheduleModels();
  });
}
