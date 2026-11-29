"use strict";
let workbenchReady=false, evidenceDocument=null, requestTest="", requestState="";
let evidenceRevision=0, evidenceController, artifactJobId="", artifactRef="", artifactMarkup="", artifactRevision=0, artifactController, artifactTimer;
const signatureOperations = {
  seed: ["取得签名来源", "发送新的思考请求，取得后续测试使用的真实思考内容和签名。"],
  original_before: ["前置原样对照", "在变更测试前，原样回放思考内容和真实签名并续接对话；正常完成是预期结果。"],
  original_mid: ["中途原样对照", "在变更测试中途，再次原样回放思考内容和真实签名；正常完成是预期结果。"],
  original_after: ["后置原样对照", "在变更测试结束后，再次原样回放思考内容和真实签名；正常完成是预期结果。"],
  random_a: ["等长随机签名A", "将签名载荷替换为等长随机字节后重新编码，保留思考文本。"],
  random_b: ["等长随机签名B", "重新生成另一份等长随机签名，保留思考文本。"],
  char_head: ["头部修改一个字符", "只替换签名开头的一个字符，并确认解码后的签名字节发生变化。"],
  char_middle: ["中部修改一个字符", "只替换签名中部的一个字符，并确认解码后的签名字节发生变化。"],
  char_tail: ["尾部修改一个字符", "只替换签名最后一个非填充字符，并确认解码后的签名字节发生变化。"],
  char_random: ["随机位置修改一个字符", "随机选择一个非填充位置，只替换一个字符，并确认签名字节发生变化。"],
  decoded_bitflip: ["解码后翻转一个比特", "解码签名，在中间字节随机翻转1个比特，再重新编码；保留思考文本。"],
  splice: ["拼接另一真实签名的片段", "解码后保留原签名前半段，用另一份真实签名的字节填充后半段，再重新编码。"],
  truncate_tail: ["截去末尾四个字符", "仅删除签名字符串末尾4个字符，保留思考文本。"],
  truncate_half: ["截断至约一半长度", "仅保留签名字符串的前半段，保留思考文本。"],
  append: ["签名字符串末尾追加字符", "保留真实签名原串，在末尾追加8个随机字符；不先解码，属于编码边界测试。"],
  append_decoded_payload: ["解码后追加8字节再编码", "先解码真实签名，实际追加8个随机字节，再重新编码；签名载荷发生变化。"],
  empty: ["空字符串签名", "保留signature字段，但将值设为空字符串；保留思考文本。"],
  missing: ["删除signature字段", "仅删除思考块中的signature字段，保留思考文本和思考块。"],
  invalid_alphabet: ["签名包含非法编码字符", "将签名中间的一个字符替换为感叹号，制造非法编码字符。"],
  null: ["signature设为null", "保留signature字段，但将值设为null；保留思考文本。"],
  foreign_signature: ["使用另一响应的完整签名", "仅换入另一份真实响应的完整签名，保留本条思考文本；检查签名与文本的绑定行为。"],
  thinking_append: ["保留签名并追加思考文本", "真实签名保持不变，仅在思考文本末尾追加一段合成内容；检查绑定行为。"],
  thinking_replace: ["保留签名并替换思考文本", "真实签名保持不变，将思考文本替换为另一段合成内容；检查绑定行为。"],
  drop_block: ["删除整个思考块", "同时移除整个思考块及其中的文本和签名，继续请求；观察兼容性。"],
  foreign_block: ["替换另一响应的完整思考块", "将另一份真实响应的思考文本和签名一起换入，继续请求；观察兼容性。"]
};
const relayOperations = {
  seed: ["取得工具调用来源", "请求模型思考并调用arithmetic_check，取得带真实签名的工具调用。"],
  original_before: ["前置原样续接", "保留原题、思考内容和签名，提交工具结果中的六位编号，检查是否正确回显。"],
  original_after: ["后置原样续接", "测试结束后再次提交原样续接请求，检查是否仍能正确回显工具结果中的六位编号。"],
  changed_question: ["仅修改原题", "将原题中的19^607改为23^601，保留思考内容、真实签名和工具结果，观察续接行为。"],
  cross: ["跨渠道续接", "将来源渠道的完整思考及工具调用交给另一渠道，换用新的工具结果编号，检查是否正确回显。"]
};
function requestOperation(row) {
  if(row.test==="signature")return Object.hasOwn(signatureOperations,row.signature?.case)?signatureOperations[row.signature.case]:[row.signature?.label||"未记录具体用例","当前记录未包含具体变更信息，详情以请求体为准。"];
  if(row.test==="signature_relay")return Object.hasOwn(relayOperations,row.relay?.case)?relayOperations[row.relay.case]:["工具续接","当前记录未包含具体续接用例，详情以请求体为准。"];
  if(row.test==="conversation")return ["第"+row.round+"轮连续对话",Number(row.round)===1?"发送带独立缓存前缀的首轮请求，记录输入、缓存创建和缓存读取Token。":"携带前几轮实际回答继续对话，检查本轮输入、缓存命中及与上一轮缓存的衔接。"];
  if(row.test==="fingerprint")return ["固定请求快照回放","重放第"+row.round+"个固定请求快照，对照可信指纹的总输入Token；不拼接本次生成的回答。"];
  if(row.test==="signature_freshness")return ["解析签发时间","发送新的思考请求，解析返回签名的f21时间，核对请求发送和收到签名的时间窗口。"];
  if(row.test==="concurrency")return ["并发批次中的独立请求","按配置并发发送请求，记录本次首字时间、完成耗时和响应完整性。"];
  if(row.test==="intelligence")return [row.question_title||row.intelligence?.title||"按题目生成作品","发送该题配置的提示词及生成参数，保存返回的SVG、HTML或文本，供查看作品。"];
  return ["未记录具体操作","当前记录缺少可识别的测试项，详情以请求体为准。"];
}
function requestOperationMarkup(row) {
  const [title,detail]=requestOperation(row);
  return '<div class="request-operation"><span class="operation-title">'+esc(title)+'</span><span class="operation-detail">'+esc(detail)+'</span></div>';
}
function updateQuestionButtons() {
  const count = document.querySelectorAll(".iq-question").length;
  $("#add-question").disabled = count >= 4;
  document.querySelectorAll(".remove-question").forEach(button => { button.disabled = count <= 1; });
}
function questionEditor(question) {
  const box=document.createElement("div"); box.className="iq-question";
  box.innerHTML='<div class="question-heading"><input aria-label="题目名称" maxlength="80" required><button type="button" class="icon-button remove-question" title="删除题目" aria-label="删除题目"><i data-lucide="trash-2"></i></button></div><textarea aria-label="测试提示词" rows="7" maxlength="12000" required></textarea>';
  box.querySelector("input").value=question.title; box.querySelector("textarea").value=question.prompt;
  box.querySelector("button").onclick=()=>{if(document.querySelectorAll(".iq-question").length>1){box.remove();budget();notify("题目已删除");}};
  $("#iq-questions").append(box); updateQuestionButtons(); icons();
}
function initWorkbench(defaults) {
  if(workbenchReady)return; workbenchReady=true;
  (defaults.iq_questions||[]).forEach(questionEditor);
  $("#add-question").onclick=()=>{if(document.querySelectorAll(".iq-question").length<4){questionEditor({title:"自定义题目",prompt:""});budget();$("#iq-questions").lastElementChild.querySelector("textarea").focus();notify("题目已添加");}};
  for(const id of ["freshness","fingerprint","signature","relay","load"]){
    const panel=$("#"+id+"-options"),fold=document.createElement("details"),summary=document.createElement("summary");
    summary.textContent="参数设置";fold.className="parameter-fold";fold.append(summary);
    while(panel.firstChild)fold.append(panel.firstChild);panel.append(fold);
  }
  initModelPickers();
  $("#evidence-close").onclick=()=>$("#evidence-dialog").close();
  $("#evidence-dialog").addEventListener("close",()=>{evidenceRevision++;evidenceController?.abort();evidenceDocument=null;$("#evidence-download").disabled=true;});
  $("#evidence-download").onclick=()=>buttonAction($("#evidence-download"),"下载中…",()=>{if(evidenceDocument)downloadText(JSON.stringify(evidenceDocument,null,2),"请求证据-"+evidenceDocument.id+".json","application/json");},"证据已交给浏览器下载");
  document.addEventListener("click",async event=>{
    const evidence=event.target.closest("[data-evidence]"),filter=event.target.closest("[data-filter-test]"),preview=event.target.closest("[data-preview]"),download=event.target.closest("[data-download]");
    if(evidence)await buttonAction(evidence,"读取中…",()=>showEvidence(evidence.dataset.evidence));
    if(filter){requestTest=filter.dataset.filterTest;requestState="";$("[data-tab=requests]").click();renderEvidenceRequests(current);}
    if(preview)loadArtifact(preview.dataset.preview);
    if(download){event.preventDefault();await buttonAction(download,"下载中…",()=>downloadFile(download.getAttribute("href"),download.dataset.download),"文件已交给浏览器下载");}
  });
}
function reuseWorkbench(cfg) {
  document.querySelectorAll("[data-test-model]").forEach(input=>setModelValue(input,cfg.test_models?.[input.dataset.testModel]||""));
  if(cfg.iq_questions){$("#iq-questions").replaceChildren();cfg.iq_questions.forEach(questionEditor);}
  $("[name=iq_timeout_minutes]").value=(cfg.iq_timeout||1200)/60;
}
function evidenceButton(ref,label="查看请求"){
  return ref?'<button class="text-button" data-evidence="'+esc(ref)+'"><i data-lucide="file-search"></i>'+esc(label)+'</button>':"";
}
function renderAssessments(job){
  return table(["检测项目","判定","请求数","分项结果","定位"],(job.summary?.assessments||[]).map(a=>[
    esc(testNames[a.test]||a.test),tag(a.status),num(a.requests),Object.entries(a.counts).map(([s,n])=>tag(s,(labels[s]||s)+" "+n)).join(" ")+(a.reason?'<div class="field-note">'+esc(a.reason)+'</div>':""),
    '<div class="assessment-links">'+(job.summary.rows||[]).filter(r=>r.test===a.test&&['fail','unknown'].includes(r.assessment?.status)).slice(0,3).map(r=>evidenceButton(r.request_ref,'第'+r.round+'次')).join('')+'<button class="text-button" data-filter-test="'+esc(a.test)+'"><i data-lucide="list-filter"></i>全部请求</button></div>'
  ]));
}
function renderEvidenceRequests(job){
  if(!job)return;
  const rows=job.summary?.rows||[];
  let controls='<div class="request-filters"><select id="request-test" aria-label="筛选检测项"><option value="">全部项目</option>'+[...new Set(rows.map(r=>r.test))].map(t=>'<option value="'+esc(t)+'" '+(requestTest===t?'selected':'')+'>'+esc(testNames[t]||t)+'</option>').join('')+'</select><select id="request-state" aria-label="筛选检测结果"><option value="">全部结果</option>'+['fail','unknown','review','pass'].map(s=>'<option value="'+s+'" '+(requestState===s?'selected':'')+'>'+labels[s]+'</option>').join('')+'</select></div>';
  const filtered=rows.filter(r=>(!requestTest||r.test===requestTest)&&(!requestState||r.assessment?.status===requestState));
  $("#view-requests").innerHTML=controls+table(["项目 / 实际操作","结果","HTTP / 结束","耗时","请求ID","证据"],filtered.map(r=>[
    esc((testNames[r.test]||r.test)+" / "+r.round)+requestOperationMarkup(r)+'<span class="history-url">'+esc(r.request_model||r.result.response_model||job.config.model)+'</span>',
    tag(r.assessment?.status||"unknown")+'<div class="field-note">'+esc(r.assessment?.reason||"")+'</div>',esc(r.result.http_status)+" / "+esc(r.result.stop_reason||r.result.error),num(r.result.elapsed_seconds,2)+"s",
    '<span class="mono">'+esc(Object.entries(r.result.ids||{}).map(([k,v])=>k+": "+v).join("\n")||r.result.message_id||r.result.client_request_id||"未返回")+'</span>',evidenceButton(r.request_ref)
  ]));
  $("#request-test").onchange=e=>{requestTest=e.target.value;renderEvidenceRequests(job);};$("#request-state").onchange=e=>{requestState=e.target.value;renderEvidenceRequests(job);};icons();
  if(!job.summary&&job.evidence_count){const id=job.id;api('/api/jobs/'+id+'/evidence').then(data=>{if(current?.id!==id||current.summary)return;$("#view-requests").innerHTML=table(["项目 / 实际操作","开始时间","HTTP","证据"],data.items.map(r=>[esc(testNames[r.test]||r.test||"请求")+requestOperationMarkup(r),esc(date(r.started_at)),esc(r.http_status),evidenceButton(r.id)]));icons();}).catch(e=>error(e.message));}
}
function downloadText(content,name,mime="text/plain") {
  saveBlob(new Blob([content],{type:mime+";charset=utf-8"}),name);
}
async function showEvidence(ref) {
  if (!current || current.id !== selected) return;
  const jobId = current.id, revision = ++evidenceRevision, dialog = $("#evidence-dialog");
  evidenceController?.abort(); evidenceController = new AbortController();
  evidenceDocument=null; $("#evidence-download").disabled=true;
  dialog.querySelector("h2").textContent="请求证据"; $("#evidence-content").textContent="读取请求证据…";
  if(!dialog.open)dialog.showModal();
  try {
    const data=await api('/api/jobs/'+jobId+'/evidence/'+ref,undefined,{signal:evidenceController.signal});
    if(revision!==evidenceRevision||current?.id!==jobId||!dialog.open)return;
    evidenceDocument=data; $("#evidence-download").disabled=false;
    dialog.querySelector("h2").textContent="请求证据"+(data.test?" · "+(testNames[data.test]||data.test):"")+(data.round?" · 第"+data.round+"次":"");
    const row=(current.summary?.rows||[]).find(item=>item.request_ref===ref);
    $("#evidence-content").innerHTML='<h3>实际操作</h3>'+requestOperationMarkup(row||data)+'<p class="mono">'+esc(data.url)+'</p>'+(data.legacy?'<p class="notice">历史任务仅保留解析结果，未保存原始HTTP响应。</p>':'')+'<h3>请求标识与响应头</h3><pre id="evidence-headers"></pre><h3>请求体</h3><pre id="evidence-request"></pre><h3>原始响应</h3><pre id="evidence-response"></pre><details><summary>解析结果</summary><pre id="evidence-result"></pre></details>';
    $("#evidence-headers").textContent=JSON.stringify({客户端请求ID:data.result?.client_request_id,消息ID:data.result?.message_id,返回请求ID:data.result?.ids,请求头:data.request_headers,响应头:data.response_headers},null,2);
    $("#evidence-request").textContent=JSON.stringify(data.request,null,2);$("#evidence-response").textContent=data.response_body||"尚未收到响应体";$("#evidence-result").textContent=JSON.stringify(data.result||{},null,2);
  } catch(err) {
    if(revision!==evidenceRevision||err.name==="AbortError")return;
    $("#evidence-content").textContent="读取失败："+err.message;throw err;
  }
}
function resetArtifact() {
  artifactController?.abort(); clearTimeout(artifactTimer); artifactRevision++;
  artifactJobId=""; artifactRef=""; artifactMarkup="";
  $("#artifact-view")?.replaceChildren();
}
function highlightArtifact() {
  document.querySelectorAll("[data-preview]").forEach(button=>{
    const active=button.dataset.preview===artifactRef;
    button.setAttribute("aria-pressed",String(active));button.closest(".artifact-row").classList.toggle("active",active);
  });
}
function renderArtifacts(job) {
  if(artifactJobId!==job.id){resetArtifact();artifactJobId=job.id;$("#view-artifacts").replaceChildren();}
  const rows=(job.summary?.rows||[]).filter(row=>row.test==="intelligence");
  if(!rows.length){
    if(artifactMarkup!=="empty")$("#view-artifacts").innerHTML='<div class="empty-state"><i data-lucide="image"></i><h2>暂无作品</h2></div>';
    artifactMarkup="empty";return;
  }
  if(!$("#artifact-list"))$("#view-artifacts").innerHTML='<div id="artifact-list" class="artifact-list"></div><div id="artifact-view"></div>';
  const markup=rows.map(row=>'<div class="artifact-row"><button data-preview="'+esc(row.request_ref)+'" class="artifact-choice" aria-pressed="false"><i data-lucide="image"></i><span>'+esc(row.question_title||row.intelligence?.title||"未命名作品")+'</span></button><div class="artifact-meta">'+tag(row.assessment?.status||"review")+'<span class="subtle">'+esc(row.intelligence?.format||"text")+'</span></div><div class="row-actions">'+evidenceButton(row.request_ref)+'</div></div>').join("");
  if(artifactMarkup!==markup){$("#artifact-list").innerHTML=markup;artifactMarkup=markup;}
  if(!rows.some(row=>row.request_ref===artifactRef))loadArtifact((rows.find(row=>row.intelligence?.characters>0)||rows[0]).request_ref);
  else highlightArtifact();
}
async function loadArtifact(ref, force=false) {
  if(!current||current.id!==selected||!ref)return;
  if(!force&&artifactRef===ref&&$("#artifact-view")?.dataset.state!=="failed")return;
  const jobId=current.id, row=(current.summary?.rows||[]).find(item=>item.request_ref===ref&&item.test==="intelligence");
  if(!row)return;
  artifactController?.abort();clearTimeout(artifactTimer);
  const revision=++artifactRevision, controller=new AbortController();artifactController=controller;artifactRef=ref;highlightArtifact();
  const holder=$("#artifact-view");holder.replaceChildren();holder.dataset.state="loading";holder.setAttribute("aria-busy","true");
  const bar=document.createElement("div");bar.className="artifact-toolbar";
  bar.innerHTML='<span class="artifact-title">'+esc(row.question_title||row.intelligence?.title||"作品")+'</span><span id="artifact-status" class="subtle" role="status">载入中…</span><button class="text-button" data-evidence="'+esc(ref)+'"><i data-lucide="code"></i>源码</button><button class="text-button" id="artifact-download"><i data-lucide="download"></i>下载</button>';
  const pending=document.createElement("div");pending.className="preview-status";pending.innerHTML='<i data-lucide="loader-circle" class="spin"></i><span>正在载入作品…</span>';
  holder.append(bar,pending);
  $("#artifact-download").onclick=()=>buttonAction($("#artifact-download"),"下载中…",async()=>{
    const data=await api('/api/jobs/'+jobId+'/evidence/'+ref);
    downloadText(data.result?.text||"","作品源码.txt");
  },"作品源码已交给浏览器下载");
  const fail=message=>{
    if(revision!==artifactRevision)return;
    clearTimeout(artifactTimer);holder.querySelector("iframe")?.remove();pending.hidden=false;
    holder.dataset.state="failed";holder.setAttribute("aria-busy","false");$("#artifact-status").textContent="预览失败";
    pending.replaceChildren();const text=document.createElement("span");text.textContent=message;
    const retry=document.createElement("button");retry.className="text-button";retry.innerHTML='<i data-lucide="refresh-cw"></i>重试';retry.onclick=()=>loadArtifact(ref,true);
    pending.append(text,retry);icons();
  };
  icons();
  try {
    const path='/api/jobs/'+jobId+'/preview/'+ref;
    // 先确认状态；作品仍从带独立CSP的响应载入，不放宽主页策略。
    await requestResource(path,undefined,{method:"HEAD",signal:controller.signal});
    if(revision!==artifactRevision||current?.id!==jobId)return;
    const frame=document.createElement("iframe");frame.title="智商测试作品："+(row.question_title||row.intelligence?.title||"");frame.className="artifact-frame";frame.hidden=true;
    frame.setAttribute("sandbox","");frame.referrerPolicy="no-referrer";
    frame.onload=()=>{
      if(revision!==artifactRevision)return;
      clearTimeout(artifactTimer);pending.hidden=true;frame.hidden=false;holder.dataset.state="ready";holder.setAttribute("aria-busy","false");
      $("#artifact-status").textContent="已显示";artifactController=null;
    };
    frame.onerror=()=>fail("作品载入失败");
    artifactTimer=setTimeout(()=>fail("作品载入超时"),30000);
    frame.src=path;holder.append(frame);
  } catch(err) {if(err.name!=="AbortError")fail(err.message);}
}
