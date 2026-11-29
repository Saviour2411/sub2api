"use strict";
const $ = (selector) => document.querySelector(selector);
const labels = {queued:"排队中",running:"检测中",cancelling:"停止中",cancelled:"已停止",finished:"已完成",failed:"执行失败",interrupted:"已中断",completed:"检查完成",observations:"存在差异",incomplete:"部分无法确认",pass:"通过",fail:"不通过",unknown:"无法确认",skipped:"已跳过",accepted:"完整接受",rejected_http_400:"HTTP400拒绝",rejected_stream_error:"流内拒绝",review:"待评阅",inconclusive:"无法判定",source_valid:"有效来源",source_invalid:"来源无效",rejected_signature:"HTTP400拒签"};
const testNames = {conversation:"三轮缓存",fingerprint:"Token指纹",signature_freshness:"实时签名",signature_relay:"工具续接",signature:"伪造签名",concurrency:"并发能力",intelligence:"智商与图形"};
const relayNames = {seed:"取得来源",original_before:"前置对照",original_after:"后置对照",changed_question:"修改原题",cross:"跨渠道"};
let selected = null, current = null, authenticated = false, historyJobs = [];
let refreshPromise = null, historyRevision = 0, authRevision = 0, historyMarkup = "", historyAction = 0;
const detailRequests = new Map();
const esc = (v) => String(v ?? "—").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const num = (v, digits=0) => typeof v === "number" ? v.toLocaleString("zh-CN",{maximumFractionDigits:digits,minimumFractionDigits:digits}) : "—";
const date = (v) => v ? new Date(typeof v === "number" ? v * 1000 : v).toLocaleString("zh-CN",{timeZone:"Asia/Shanghai",hour12:false}) : "—";
const tag = (value, text) => `<span class="tag ${esc(value)}">${esc(text || labels[value] || value)}</span>`;
const icons = () => window.lucide?.createIcons();
function table(head, rows) {return `<div class="table-scroll"><table><thead><tr>${head.map(h=>`<th>${esc(h)}</th>`).join("")}</tr></thead><tbody>${rows.length ? rows.map(r=>`<tr>${r.map(c=>`<td>${c}</td>`).join("")}</tr>`).join("") : `<tr><td class="muted-cell" colspan="${head.length}">暂无记录</td></tr>`}</tbody></table></div>`;}
function error(message, repeat=true) {
  if (message && (repeat || $("#global-error").textContent !== message)) notify(message, "error");
  $("#global-error").textContent = message; $("#global-error").hidden = !message;
}
function showLogin() {
  authenticated = false; authRevision++; selected = null; current = null;
  detailRequests.clear(); refreshPromise = null; resetModelLookup(); resetArtifact();
  $("#api-key").value = ""; $('[name="peer_key"]').value = "";
  $("#evidence-dialog").close(); $("#login").hidden = false; $("#workspace").hidden = true; icons();
}
function config() {
  const form = new FormData($("#audit-form"));
  const data = Object.fromEntries(form.entries());
  data.tests = form.getAll("test"); delete data.test;
  data.require_awsb = form.has("require_awsb") && data.tests.includes("signature_freshness");
  for(const name of ["concurrency","timeout","signature_samples","freshness_samples","freshness_interval","load_max_tokens"]) data[name]=Number(data[name]);
  if(!data.tests.includes("signature_relay")) {data.peer_url="";data.peer_key="";}
  data.test_models=Object.fromEntries([...document.querySelectorAll("[data-test-model]")].filter(e=>e.value.trim()&&data.tests.includes(e.dataset.testModel)).map(e=>[e.dataset.testModel,e.value.trim()]));
  data.iq_questions=[...document.querySelectorAll(".iq-question")].map(e=>({title:e.querySelector("input").value,prompt:e.querySelector("textarea").value}));
  data.iq_effort=form.get("iq_effort");data.iq_max_tokens=Number(form.get("iq_max_tokens"));data.iq_timeout=Number(form.get("iq_timeout_minutes"))*60;
  if(!data.tests.includes("intelligence")){delete data.iq_questions;delete data.iq_effort;delete data.iq_max_tokens;delete data.iq_timeout;}
  return data;
}
function budget(){
  const data=config();let count=0;
  if(data.tests.includes("conversation")) count+=3;
  if(data.tests.includes("fingerprint") && (data.test_models.fingerprint||data.model)==="claude-opus-5-5") count+=3;
  if(data.tests.includes("signature_freshness")) count+=(data.freshness_models||data.model).split(",").filter(v=>v.trim()).length*data.freshness_samples;
  if(data.tests.includes("signature_relay")) count+=data.peer_url?10:4;
  if(data.tests.includes("signature")) count+=data.signature_samples*50;
  if(data.tests.includes("concurrency")) count+=data.concurrency;
  if(data.tests.includes("intelligence"))count+=data.iq_questions.length;
  $("#budget").textContent=`最多${count}次生成请求 · 按渠道用量计费`;
  $("#freshness-options").hidden=!data.tests.includes("signature_freshness");
  $("#relay-options").hidden=!data.tests.includes("signature_relay");
  $("#load-options").hidden=!data.tests.includes("concurrency");
  for(const [id,test] of [["iq","intelligence"],["signature","signature"],["fingerprint","fingerprint"]])$("#"+id+"-options").hidden=!data.tests.includes(test);
  document.querySelectorAll(".iq-question input,.iq-question textarea").forEach(input=>input.required=data.tests.includes("intelligence"));
  for (const picker of modelPickers) picker.input.required = !picker.input.hidden && (picker.main || data.tests.includes(picker.input.dataset.modelTest));
  updateQuestionButtons();
}
function findings(summary){
  const seen=new Set();return summary.observations.filter(v=>{if(seen.has(v.message)) return false;seen.add(v.message);return true;}).map(v=>`<div class="finding"><i data-lucide="${v.level==="incomplete"?"circle-help":"triangle-alert"}"></i><span>${esc(v.message)}</span></div>`).join("");
}
function renderOverview(job){
  const s=job.summary;
  if(!s){$("#view-overview").innerHTML=`<div class="working">${esc(labels[job.state])} · 已记录${job.completed_requests}次请求${job.error?`<p class="error">${esc(job.error)}</p>`:""}</div>`;return;}
  let html=`<div class="section-heading"><h2>检测结论</h2>${tag(s.status)}</div>${renderAssessments(job)}<div class="findings">${findings(s)||'<div class="finding"><i data-lucide="circle-check"></i><span>所选检查已完成，未发现已定义的偏差。</span></div>'}</div>`;
  if(s.signature_freshness){
    html+='<h3>实时签名与AWSB标记</h3>' + table(["模型","样本","实时签名","AWSB标记","综合"],s.signature_freshness.models.map(m=>[esc(m.model),`${m.samples}/${m.expected_samples}`,tag(m.freshness),tag(m.awsb),tag(m.status)]));
    html+='<div class="section-heading signature-heading"><h3>实时签名时间明细</h3><span class="subtle">北京时间 UTC+8</span></div>'+signatureTimeTable(s.rows.filter(row=>row.test==="signature_freshness"));
    html+='<p class="metric-comparison">f21 为秒精度，按整秒请求窗口比较；缺少该字段无法确认现签。AWSB字段仅为来源特征。</p>';
  }
  const cache=s.rows.filter(r=>["conversation","fingerprint"].includes(r.test));
  if(cache.length){html+='<h3>Token与缓存</h3>'+table(["项目","轮次","普通输入","缓存读取","缓存创建","总输入","参照","偏差","命中率","衔接差"],cache.map(r=>[esc(testNames[r.test]),r.round,num(r.result.usage.input_tokens),num(r.result.usage.cache_read_input_tokens),num(r.result.usage.cache_creation_input_tokens),num(r.result.total_input_tokens),num(r.comparison?.expected_total),r.comparison?.ratio!=null?num((r.comparison.ratio-1)*100,2)+"%":"—",r.result.cache_hit_rate!=null?num(r.result.cache_hit_rate*100,2)+"%":"—",num(r.cache_check?.delta)]));}
  if(s.signature){const sig=s.signature;html+='<h3>伪造签名</h3>'+table(["有效来源对照","核心可判定","HTTP400拒绝","完整接受","未评估"],[[`${sig.valid_control_samples}/${sig.expected_samples}`,`${sig.evaluated_core_cases}/${sig.expected_core_cases}`,sig.http_400_rejected_core_cases,sig.accepted_core_cases,sig.unassessed_core_cases]]);const ref=sig.reference?.cases?.append;if(ref)html+=`<p class="metric-comparison">签名末尾追加字符：与可信HTTP400参照一致 ${ref.matched_samples} 次，不同 ${ref.different_samples} 次，未评估 ${ref.unassessed_samples} 次。</p>`;}
  if(s.signature_relay){html+='<h3>工具续接与原题绑定</h3>'+table(["方向","案例","结果","原样对照"],s.signature_relay.cases.map(c=>[esc(c.direction),esc(relayNames[c.case]||c.case),tag(c.outcome),tag(c.controls_valid?"pass":"unknown")]));}
  if(s.concurrency){const m=s.concurrency.metrics;html+='<h3>并发性能</h3>'+table(["指标","P50 / 秒","P90 / 秒","P95 / 秒"],[["首字延迟",num(m.first_text_seconds_success.p50,3),num(m.first_text_seconds_success.p90,3),num(m.first_text_seconds_success.p95,3)],["完整响应",num(m.response_seconds_success.p50,3),num(m.response_seconds_success.p90,3),num(m.response_seconds_success.p95,3)]]);html+=`<p class="metric-comparison">完整正文 ${m.successful_requests}/${m.requests}；接口完整结束 ${m.protocol_successful_requests}/${m.requests}；已发送在途峰值 ${m.peak_sent_in_flight}；发送跨度 ${num(m.send_spread_seconds,3)} 秒。</p>`;}
  html+='<div class="download-links">'+job.files.map(f=>`<a data-download="${esc(f)}" href="/api/jobs/${job.id}/files/${encodeURIComponent(f)}">${esc(f)}</a>`).join("")+'</div>';
  $("#view-overview").innerHTML=html;
}
function timeCell(value, milliseconds=false) {
  if (typeof value !== "number" || !Number.isFinite(value)) return '<span class="subtle">未记录</span>';
  const instant = new Date(value * 1000);
  if (!Number.isFinite(instant.getTime())) return '<span class="error">无效时间戳</span>';
  const options = {timeZone:"Asia/Shanghai", hourCycle:"h23", year:"numeric", month:"2-digit", day:"2-digit", hour:"2-digit", minute:"2-digit", second:"2-digit"};
  if (milliseconds) options.fractionalSecondDigits = 3;
  const parts = Object.fromEntries(new Intl.DateTimeFormat("zh-CN", options).formatToParts(instant).map(p => [p.type,p.value]));
  return '<time class="signature-time" datetime="'+instant.toISOString()+'"><span>'+parts.year+'-'+parts.month+'-'+parts.day+'</span><strong>'+parts.hour+':'+parts.minute+':'+parts.second+(milliseconds?'.'+parts.fractionalSecond:'')+'</strong></time>';
}
function signatureTimeTable(rows) {
  return table(["模型 / 样本", "请求发送时间", "解析出的签发时间", "收到签名时间", "时间窗口 / 证据"], rows.flatMap(row => {
    const samples = row.freshness?.signatures || [];
    return (samples.length ? samples : [{}]).map(sample => {
      const sent = sample.sent_at ?? row.result.request_sent_at;
      const received = sample.received_at ?? row.result.signature_received_at?.[String(sample.index)];
      const stamp = sample.f2_f1_f21;
      const delta = typeof sent === "number" && typeof stamp === "number" ? '<span class="field-note">签发距请求 '+num(stamp-sent,3)+' 秒</span>' : '';
      return [esc(row.freshness?.request_model || row.request_model || row.result.response_model)+'<span class="field-note">第'+row.round+'次'+(sample.index != null?' · 内容块'+sample.index:'')+'</span>',
        timeCell(sent,true), stamp == null ? '<span class="subtle">未解析出 f21</span>' : timeCell(stamp)+'<span class="field-note mono">f21: '+esc(stamp)+' · 秒精度</span>',
        timeCell(received,true), tag(sample.freshness || "unknown")+delta+evidenceButton(row.request_ref)];
    });
  }));
}
function renderSignatures(job) {
  const rows = job.summary?.rows || []; let html = "";
  const fresh = rows.filter(row => row.test === "signature_freshness");
  if (fresh.length) {
    html += '<div class="section-heading"><h2>签发时间窗口</h2><span class="subtle">北京时间 UTC+8</span></div>'+signatureTimeTable(fresh);
    html += '<h3>签名结构与响应</h3>'+table(["模型 / 样本", "HTTP / 结束", "解析", "f2.f1.f2", "f2.f1.f3 / 顶层f3", "AWSB"], fresh.flatMap(row => {
      const samples = row.freshness?.signatures || [];
      return (samples.length ? samples : [{}]).map(sample => [esc((row.freshness?.request_model || row.request_model)+' / '+row.round), esc(row.result.http_status+' / '+(row.result.stop_reason || row.result.error || '未完成')),
        esc(sample.decode_status === 'decoded' ? '已解析' : sample.decode_error || '无法解析'), esc(sample.f2_f1_f2), esc((sample.f2_f1_f3 ?? '—')+' / '+(sample.f3 ?? '—')), tag(sample.awsb || 'unknown')]);
    }));
  }
  const signatures = rows.filter(row => row.test === "signature");
  if (signatures.length) html += '<h3>签名变更矩阵</h3>'+table(["序号", "场景 / 样本", "测试项", "HTTP", "结果", "原样对照", "证据"], signatures.map(row => [row.round, esc(row.signature.scenario+' / '+row.signature.sample), esc(row.signature.label), esc(row.result.http_status), tag(row.signature.outcome), tag(row.signature.controls_valid?'pass':'unknown'), evidenceButton(row.request_ref)]));
  $("#view-signatures").innerHTML = html || '<div class="empty-state"><i data-lucide="shield-question"></i><h2>暂无签名样本</h2></div>';
}
function renderRequests(job){renderEvidenceRequests(job);}
function render(job){
  if(current?.id!==job.id){requestTest="";requestState="";$("#evidence-dialog").close();}
  current=job;const s=job.summary;const total=job.plan.target_requests_max+job.plan.reference_requests_max+(job.plan.peer_requests_max||0);
  $("#result-title").textContent=job.label;$("#result-meta").textContent=`${job.config.model} · ${job.config.url} · ${date(job.created_at)}`;
  $("#metric-state").textContent=labels[job.state]||job.state;
  $("#metric-requests").innerHTML=`${job.completed_requests} <small>/ ${total}</small>`;
  $("#metric-freshness").textContent=s?.signature_freshness?labels[s.signature_freshness.status]:"未检测";
  $("#metric-success").textContent=s?.concurrency?num(s.concurrency.metrics.success_rate*100,1)+"%":"未检测";
  $("#progress").max=total||1;$("#progress").value=job.completed_requests;
  syncResultActions();
  $("#log-output").textContent=job.log||"等待任务开始";
  renderOverview(job);renderSignatures(job);renderRequests(job);renderArtifacts(job);icons();
}
function syncResultActions() {
  const ready = current && current.id === selected;
  const cancel = $("#cancel"), download = $("#download");
  cancel.hidden = !current || !['queued','running','cancelling'].includes(current.state);
  download.hidden = !current?.files.includes("report.md");
  if (!pendingButtons.has(cancel)) {
    cancel.disabled = !ready || current.state === "cancelling";
    cancel.innerHTML = current?.state === "cancelling" ? '<i data-lucide="loader-circle" class="spin"></i>停止中' : '<i data-lucide="square"></i>停止';
  }
  if (!pendingButtons.has(download)) download.disabled = !ready;
  icons();
}
function resultLoading(loading) {
  $("#result-status").hidden = !loading;
  $("#result-status").textContent = loading ? "正在读取检测记录…" : "";
  $("#result-content").inert = loading;
  $("#result-content").setAttribute("aria-busy", String(loading));
  syncResultActions();
}
function clearResult() {
  current = null; resetArtifact(); resultLoading(false);
  $("#result-title").textContent = "检测工作台"; $("#result-meta").textContent = "尚未选择任务";
  $("#metric-state").textContent = "待开始"; $("#metric-requests").textContent = "0 / 0";
  $("#metric-freshness").textContent = "未检测"; $("#metric-success").textContent = "未检测";
  $("#progress").value = 0; $("#log-output").textContent = "暂无日志";
  for (const name of ["overview","signatures","requests","artifacts"]) $("#view-"+name).innerHTML = '<div class="empty-state"><i data-lucide="scan-search"></i><h2>暂无检测结果</h2></div>';
  icons();
}
function highlightHistory() {
  document.querySelectorAll("#history-body [data-job-id]").forEach(row => {
    const active = row.dataset.jobId === selected;
    row.classList.toggle("selected",active); row.querySelector("[data-open]").setAttribute("aria-pressed",String(active));
  });
}
function renderHistory() {
  $("#history-count").textContent = historyJobs.length+"个任务";
  if (historyAction) { highlightHistory(); return; }
  const html = historyJobs.length ? historyJobs.map(job => '<tr data-job-id="'+job.id+'"><td>'+esc(job.label)+'<span class="history-url">'+esc(job.config.url||'历史未记录')+'</span></td><td class="mono">'+esc(job.config.model)+'</td><td>'+esc(date(job.created_at))+'</td><td>'+tag(job.state)+'</td><td><div class="row-actions"><button class="icon-button" title="查看结果" aria-label="查看结果" aria-pressed="false" data-open="'+job.id+'"><i data-lucide="arrow-up-right"></i></button><button class="icon-button" title="复用配置" aria-label="复用配置" data-reuse="'+job.id+'"><i data-lucide="copy"></i></button>'+(!['queued','running','cancelling'].includes(job.state)?'<button class="icon-button danger" title="删除记录" aria-label="删除记录" data-delete="'+job.id+'"><i data-lucide="trash-2"></i></button>':'')+'</div></td></tr>').join('') : '<tr><td colspan="5" class="muted-cell">暂无历史任务</td></tr>';
  if (html !== historyMarkup) { historyMarkup = html; $("#history-body").innerHTML = html; icons(); }
  highlightHistory();
}
async function loadHistory() {
  const revision = ++historyRevision, auth = authRevision;
  const data = await api("/api/jobs");
  if (!authenticated || revision !== historyRevision || auth !== authRevision) return;
  historyJobs = data.jobs;
  if (!selected && historyJobs.length) selected = historyJobs[0].id;
  renderHistory();
}
async function loadSelectedJob(id) {
  if (!id) { clearResult(); return; }
  const auth = authRevision;
  if (current?.id !== id && selected === id) resultLoading(true);
  let pending = detailRequests.get(id);
  if (!pending) {
    pending = api("/api/jobs/"+id).finally(() => { if (detailRequests.get(id) === pending) detailRequests.delete(id); });
    detailRequests.set(id, pending);
  }
  try {
    const job = await pending;
    if (selected !== id || !authenticated || auth !== authRevision) return;
    if (!current || current.id !== job.id || current.state !== job.state || current.finished_at !== job.finished_at || ['running','queued','cancelling'].includes(job.state)) render(job);
    resultLoading(false);
    return job;
  } catch (err) {
    if (selected === id && auth === authRevision) {
      clearResult(); $("#result-status").hidden = false; $("#result-status").textContent = "检测记录读取失败，可点击刷新重试";
      throw err;
    }
  }
}
async function refresh(force=false) {
  if (!authenticated) return;
  if (refreshPromise) {
    if (!force) return refreshPromise;
    try { await refreshPromise; } catch (_) {}
    if (!authenticated) return;
  }
  const task = (async () => { await loadHistory(); if (authenticated) await loadSelectedJob(selected); })();
  refreshPromise = task;
  try { await task; } finally { if (refreshPromise === task) refreshPromise = null; }
}
async function init() {
  try {
    const me = await api("/api/me"); initWorkbench(me.defaults);
    authenticated = true; $("#login").hidden = true; $("#workspace").hidden = false;
    await refresh(true);
  } catch (err) { if (!authenticated) showLogin(); else error(err.message); }
  icons(); budget();
}
$("#login-form").addEventListener("submit", async event => {
  event.preventDefault(); const done = busy(event.submitter, "登录中…");
  try { await api("/api/login", {password:$("#password").value}); $("#password").value = ""; $("#login-error").textContent = ""; await init(); notify("已登录"); }
  catch (err) { $("#login-error").textContent = err.message; }
  finally { done(); }
});
$("#logout").onclick = () => buttonAction($("#logout"), "退出中…", async () => { await api("/api/logout", {}); showLogin(); }, "已退出登录");
$("#audit-form").addEventListener("input", budget);
let validationNotice = false;
$("#audit-form").addEventListener("invalid", event => {
  for (let parent = event.target.parentElement; parent; parent = parent.parentElement) if (parent.tagName === "DETAILS") parent.open = true;
  if (!validationNotice) {
    notify("配置尚未填写完整，或输入值不符合要求", "error"); validationNotice = true;
    setTimeout(() => { validationNotice = false; }, 0);
  }
}, true);
$("#audit-form").addEventListener("submit", event => {
  event.preventDefault();
  buttonAction($("#start"), "提交中…", async () => {
    error(""); const job = await api("/api/jobs", config()); selected = job.id;
    $("#api-key").value = ""; $('[name="peer_key"]').value = ""; resetModelLookup(true);
    await loadSelectedJob(job.id); await loadHistory();
    if (innerWidth < 761) $(".results").scrollIntoView({behavior:"smooth"});
  }, "检测任务已提交");
});
$("#toggle-key").onclick = () => {
  const show = $("#api-key").type === "password", button = $("#toggle-key");
  $("#api-key").type = show ? "text" : "password"; button.title = show ? "隐藏Key" : "显示Key";
  button.setAttribute("aria-label", button.title); button.setAttribute("aria-pressed", String(show));
  button.innerHTML = '<i data-lucide="'+(show?'eye-off':'eye')+'"></i>'; icons();
};
$("#refresh").onclick = () => buttonAction($("#refresh"), "刷新中…", async () => { await refresh(true); error(""); }, "检测结果已更新");
$("#cancel").onclick = async () => {
  if (!current || current.id !== selected) return;
  const id = current.id;
  await buttonAction($("#cancel"), "停止中…", async () => { await api('/api/jobs/'+id+'/cancel', {}); await refresh(true); }, "停止请求已发送");
  syncResultActions();
};
$("#download").onclick = () => {
  if (current?.id === selected) buttonAction($("#download"), "下载中…", () => downloadFile('/api/jobs/'+selected+'/files/report.md', 'report.md'), "报告已交给浏览器下载");
};
$("#dismiss-notification").onclick = () => { $("#notification").hidden = true; };
const tabButtons = [...document.querySelectorAll("[data-tab]")];
$(".tabs").setAttribute("role", "tablist");
function selectTab(button, focus=false) {
  for (const tab of tabButtons) {
    const active = tab === button; tab.classList.toggle("active", active); tab.setAttribute("aria-selected", String(active)); tab.tabIndex = active ? 0 : -1;
  }
  document.querySelectorAll(".view").forEach(view => { view.hidden = view.id !== 'view-'+button.dataset.tab; });
  if (focus) button.focus();
}
for (const button of tabButtons) {
  button.setAttribute("role", "tab"); button.setAttribute("aria-controls", 'view-'+button.dataset.tab); button.id = 'tab-'+button.dataset.tab;
  const view = $('#view-'+button.dataset.tab); view.setAttribute("role", "tabpanel"); view.setAttribute("aria-labelledby", button.id);
  button.onclick = () => selectTab(button);
  button.onkeydown = event => {
    if (!["ArrowLeft","ArrowRight","Home","End"].includes(event.key)) return;
    event.preventDefault();
    const index = event.key === "Home" ? 0 : event.key === "End" ? tabButtons.length-1 : (tabButtons.indexOf(button)+(event.key === "ArrowRight"?1:-1)+tabButtons.length)%tabButtons.length;
    selectTab(tabButtons[index],true);
  };
}
selectTab(tabButtons[0]);
$("#history-body").addEventListener("click", async event => {
  const button = event.target.closest("button"); if (!button || button.disabled) return;
  if (button.dataset.delete && !confirm("删除该任务及其报告？")) return;
  historyAction++;
  try {
    if (button.dataset.open) await buttonAction(button, "读取中…", async () => {
      const id = button.dataset.open; selected = id; highlightHistory();
      const job = await loadSelectedJob(id);
      if (job) { notify("已显示："+job.label); $(".results").scrollIntoView({block:"start",behavior:"auto"}); }
    });
    if (button.dataset.reuse) await buttonAction(button, "复用中…", () => {
      const job = historyJobs.find(item => item.id === button.dataset.reuse);
      for (const [name,value] of Object.entries(job.config)) {
        const input = $('[name="'+name+'"]');
        if (input && !["tests","test_models","iq_questions","model","freshness_models"].includes(name)) {
          if (input.type === "checkbox") input.checked = Boolean(value); else input.value = value;
        }
      }
      setModelValue($('[name="model"]'), job.config.model);
      document.querySelectorAll('[name="test"]').forEach(input => { input.checked = job.config.tests.includes(input.value); });
      reuseWorkbench(job.config); setFreshnessModels(job.config.freshness_models || "");
      $("#api-key").value = ""; $('[name="peer_key"]').value = ""; resetModelLookup(); budget();
      $(".configuration").scrollIntoView({behavior:"smooth"});
    }, "配置已复用，请填写渠道Key");
    if (button.dataset.delete) await buttonAction(button, "删除中…", async () => {
      const id = button.dataset.delete; await api('/api/jobs/'+id+'/delete', {});
      if (selected === id) { selected = null; clearResult(); }
      await refresh(true);
    }, "检测记录已删除");
  } finally { historyAction--; renderHistory(); }
});
setInterval(() => { if (!document.hidden && authenticated) refresh().catch(err => error("自动刷新失败："+err.message,false)); }, 2500);
init();
