"use strict";
const pendingButtons = new WeakMap();
let notificationTimer;

function notify(message, kind="success") {
  const box = $("#notification");
  clearTimeout(notificationTimer);
  box.dataset.kind = kind;
  box.setAttribute("role", kind === "error" ? "alert" : "status");
  box.querySelector("span").textContent = message;
  box.hidden = false;
  notificationTimer = setTimeout(() => { box.hidden = true; }, kind === "error" ? 10000 : 4500);
}

function busy(button, message) {
  if (!button) return () => {};
  const previous = pendingButtons.get(button);
  if (previous) previous();
  const saved = {html:button.innerHTML, disabled:button.disabled, title:button.title, label:button.getAttribute("aria-label")};
  button.disabled = true;
  button.setAttribute("aria-busy", "true");
  button.setAttribute("aria-label", message);
  button.title = message;
  button.innerHTML = '<i data-lucide="loader-circle" class="spin"></i>';
  if (!button.classList.contains("icon-button")) button.append(document.createTextNode(message));
  icons();
  const done = () => {
    if (pendingButtons.get(button) !== done) return;
    pendingButtons.delete(button);
    button.innerHTML = saved.html;
    button.disabled = saved.disabled;
    button.title = saved.title;
    button.removeAttribute("aria-busy");
    if (saved.label === null) button.removeAttribute("aria-label");
    else button.setAttribute("aria-label", saved.label);
  };
  pendingButtons.set(button, done);
  return done;
}

async function buttonAction(button, message, work, success) {
  if (pendingButtons.has(button)) return;
  const done = busy(button, message);
  try {
    const value = await work();
    if (success) notify(typeof success === "function" ? success(value) : success);
    return value;
  } catch (err) {
    if (err.name !== "AbortError") error(err.message);
  } finally { done(); }
}

async function requestResource(path, data, options={}) {
  const sessionRevision = authRevision;
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (options.signal?.aborted) abort();
  else options.signal?.addEventListener("abort", abort, {once:true});
  let expired = false;
  const timer = setTimeout(() => { expired = true; controller.abort(); }, options.timeout || 30000);
  try {
    const response = await fetch(path, {method:options.method || (data === undefined ? "GET" : "POST"),
      headers:data === undefined ? {} : {"Content-Type":"application/json"},
      body:data === undefined ? undefined : JSON.stringify(data), signal:controller.signal});
    if (response.status === 401 && path !== "/api/login" && sessionRevision === authRevision) showLogin();
    if (!response.ok) {
      let message = "";
      if (options.method !== "HEAD") {
        try { message = (await response.json()).error || ""; } catch (_) {}
      }
      throw new Error(message || (response.status === 401 ? "登录已过期，请重新登录" : "请求失败（HTTP " + response.status + "）"));
    }
    if (options.method === "HEAD") return;
    if (options.format === "blob") return await response.blob();
    if (options.format === "text") return await response.text();
    return await response.json();
  } catch (err) {
    if (expired) throw new Error("请求超时，请重试");
    if (options.signal?.aborted) throw new DOMException("请求已取消", "AbortError");
    if (err instanceof TypeError) throw new Error("网络请求失败，请检查连接后重试");
    if (err instanceof SyntaxError) throw new Error("服务返回了无效的JSON响应");
    throw err;
  } finally {
    clearTimeout(timer);
    options.signal?.removeEventListener("abort", abort);
  }
}

const api = (path, data, options) => requestResource(path, data, options);
function saveBlob(blob, name) {
  const url = URL.createObjectURL(blob), link = document.createElement("a");
  link.href = url; link.download = name; link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
async function downloadFile(path, name) {
  saveBlob(await requestResource(path, undefined, {format:"blob"}), name);
}
