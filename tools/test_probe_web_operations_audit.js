// 通过playwright-cli run-code执行；仅使用本地模拟历史，不发起检测请求。
async (page) => {
  if (!['127.0.0.1', 'localhost'].includes(new URL(page.url()).hostname)) throw new Error('仅允许本地模拟页面');
  const checks = [], errors = [];
  const check = (ok, label) => { if (!ok) throw new Error(label); checks.push(label); };
  const cases = ['seed', 'original_before', 'original_mid', 'original_after', 'random_a', 'random_b',
    'char_head', 'char_middle', 'char_tail', 'char_random', 'decoded_bitflip', 'splice', 'truncate_tail',
    'truncate_half', 'append', 'append_decoded_payload', 'empty', 'missing', 'invalid_alphabet', 'null',
    'foreign_signature', 'thinking_append', 'thinking_replace', 'drop_block', 'foreign_block'];
  const rows = cases.map((name, index) => ({test: 'signature', round: name === 'append' ? 89 : name === 'append_decoded_payload' ? 90 : index + 1,
    signature: {case: name, label: '历史用例', scenario: 'chat', sample: 1, outcome: name === 'append_decoded_payload' ? 'rejected_http_400' : 'accepted', controls_valid: true}}));
  rows.push({test: 'signature', round: 101, signature: {case: 'future_case', label: '<img src=x onerror="window.operationInjected=1">', scenario: 'tool', sample: 1}});
  for (const name of ['seed', 'original_before', 'original_after', 'changed_question', 'cross']) rows.push({test: 'signature_relay', round: rows.length + 1, relay: {case: name}});
  rows.push(...[1, 2, 3].map(round => ({test: 'conversation', round})), {test: 'fingerprint', round: 1},
    {test: 'signature_freshness', round: 1}, {test: 'concurrency', round: 1},
    {test: 'intelligence', round: 1, question_title: '本地图形题', intelligence: {format: 'text', characters: 5}});
  rows.forEach((row, index) => {
    row.request_ref = index === 0 ? 'legacy-0' : String(index + 1).padStart(32, '0');
    row.result = {http_status: row.signature?.case === 'append_decoded_payload' ? 400 : 200,
      stop_reason: 'end_turn', elapsed_seconds: 1, usage: {}, ids: {'x-oneapi-request-id': 'local-trace-' + index}};
    row.assessment = {status: row.signature?.case === 'append' ? 'fail' : 'pass', reason: '本地模拟判定'};
  });
  const job = {id: '100000000000000000000001', label: '实际操作展示回归', state: 'finished',
    created_at: '2026-11-29T12:00:00+08:00', config: {url: 'https://local.example.invalid', model: 'local-model'},
    completed_requests: rows.length, plan: {target_requests_max: rows.length, reference_requests_max: 0},
    files: [], summary: {status: 'completed', observations: [], rows,
      assessments: [{test: 'signature', status: 'fail', requests: 26, counts: {pass: 25, fail: 1}}]}};
  const onError = error => errors.push(error.message);
  page.on('pageerror', onError);
  await page.route('**/api/**', async route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    const reply = json => route.fulfill({status: 200, json});
    if (request.method() !== 'GET' && request.method() !== 'HEAD') throw new Error('不应提交检测或修改历史');
    if (path === '/api/me') return reply({defaults: {iq_questions: [{title: '本地题目', prompt: '仅模拟'}]}});
    if (path === '/api/jobs') return reply({jobs: [job]});
    if (path === '/api/jobs/' + job.id) return reply(job);
    if (path.includes('/preview/')) return route.fulfill({status: 200, contentType: 'text/html', body: '<p>本地作品</p>'});
    const row = rows.find(item => path === '/api/jobs/' + job.id + '/evidence/' + item.request_ref);
    if (row) return reply({id: row.request_ref, test: row.test, round: row.round, url: job.config.url,
      legacy: row.request_ref.startsWith('legacy-'), request: {model: 'local-model', messages: []}, result: row.result,
      response_body: '本地模拟响应', response_headers: {'x-oneapi-request-id': 'local-evidence'}});
    errors.push('未预期的请求：' + path);
    return route.fulfill({status: 404, json: {error: '未预期的请求'}});
  });
  try {
    for (const width of [1440, 390]) {
      await page.setViewportSize({width, height: width === 390 ? 844 : 1000});
      await page.reload();
      await page.locator('#workspace').waitFor({state: 'visible'});
      await page.waitForFunction(() => document.querySelector('#result-title').textContent === '实际操作展示回归');
      await page.locator('[data-tab="requests"]').click();
      const tableRows = page.locator('#view-requests tbody tr');
      check(await tableRows.count() === rows.length, width + 'px：全部历史请求均可查看');
      check(await page.locator('#view-requests .request-operation').count() === rows.length, width + 'px：每条请求直接显示操作');
      const descriptions = await page.locator('#view-requests .operation-detail').allTextContents();
      check(descriptions.slice(0, 25).every(text => text.length > 10 && !text.includes('未包含')), width + 'px：21种变更及来源、前中后对照均有说明');
      check(descriptions[2].includes('原样回放') && descriptions[2].includes('正常完成是预期结果'), width + 'px：真实签名对照含正常预期');
      const appendIndex = cases.indexOf('append'), bytesIndex = cases.indexOf('append_decoded_payload');
      check(descriptions[appendIndex].includes('8个随机字符') && descriptions[appendIndex].includes('不先解码'), width + 'px：第89次说明字符串尾随操作');
      check(descriptions[bytesIndex].includes('实际追加8个随机字节'), width + 'px：第90次明确真正修改载荷');
      check(descriptions[cases.indexOf('foreign_signature')].includes('保留本条思考文本'), width + 'px：另一真实签名说明文本未变');
      check(descriptions.slice(26).every(text => text.length > 10 && !text.includes('未包含')), width + 'px：续接及其余测试也有操作说明');
      check(await page.locator('#view-requests .request-operation img').count() === 0 && await page.evaluate(() => !window.operationInjected), width + 'px：历史标签按文本转义');
      check(descriptions[25].includes('未包含具体变更信息'), width + 'px：未知历史用例明确缺少信息');
      await tableRows.nth(appendIndex).locator('[data-evidence]').click();
      await page.waitForFunction(() => document.querySelector('#evidence-content .operation-detail')?.textContent.includes('8个随机字符'));
      check((await page.locator('#evidence-dialog h2').innerText()).includes('第89次'), width + 'px：详情定位对应序号');
      check((await page.locator('#evidence-headers').innerText()).includes('local-evidence'), width + 'px：操作说明保留原请求ID证据');
      await page.screenshot({path: 'output/playwright/audit-operations-evidence-' + width + '.png'});
      await page.locator('#evidence-close').click();
      await tableRows.first().locator('[data-evidence]').click();
      await page.waitForFunction(() => document.querySelector('#evidence-content .operation-title')?.textContent === '取得签名来源');
      check((await page.locator('#evidence-content .notice').innerText()).includes('历史任务'), width + 'px：旧版证据可从历史汇总显示操作');
      await page.locator('#evidence-close').click();
      await page.locator('#request-test').selectOption('signature');
      await page.locator('#request-state').selectOption('fail');
      check(await page.locator('#view-requests tbody tr').count() === 1 && (await page.locator('#view-requests .operation-detail').innerText()).includes('不先解码'), width + 'px：筛选后仍保留对应操作');
      await page.screenshot({path: 'output/playwright/audit-operations-requests-' + width + '.png'});
      await page.locator('[data-tab="signatures"]').click();
      check(await page.locator('#view-signatures .request-operation').count() === 26, width + 'px：签名矩阵同步展示操作');
      await page.locator('#view-signatures .request-operation').nth(appendIndex).scrollIntoViewIfNeeded();
      await page.screenshot({path: 'output/playwright/audit-operations-signatures-' + width + '.png'});
      check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), width + 'px：页面无横向溢出');
    }
    check(errors.length === 0, '浏览器无运行错误或非预期请求');
    return {checks, realUpstreamRequests: 0};
  } finally {
    await page.unroute('**/api/**');
    page.off('pageerror', onError);
  }
}
