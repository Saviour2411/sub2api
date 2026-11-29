// 通过 playwright-cli run-code --filename 执行；只允许本地页面，所有 API 均由浏览器模拟。
async (page) => {
  if (!['127.0.0.1', 'localhost'].includes(new URL(page.url()).hostname)) throw new Error('仅允许本地模拟页面');
  const checks = [], submissions = [], jobs = [], errors = [];
  const check = (ok, label) => { if (!ok) throw new Error(label); checks.push(label); };
  let loggedIn = true, failNext = false;
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/api/**', async route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    const reply = (json, status = 200) => route.fulfill({status, json});
    if (path === '/api/login') { loggedIn = true; return reply({}); }
    if (!loggedIn) return reply({error: '登录已过期，请重新登录'}, 401);
    if (path === '/api/me') return reply({defaults: {iq_questions: [{title: '本地回归', prompt: '仅模拟，不生成'}]}});
    if (path === '/api/logout') { loggedIn = false; return reply({}); }
    if (path === '/api/models') return reply({status: 'complete', models: ['claude-opus-5-5', 'local-test-model']});
    if (path === '/api/jobs' && request.method() === 'GET') return reply({jobs});
    if (path === '/api/jobs' && request.method() === 'POST') {
      const body = request.postDataJSON(); submissions.push(body);
      await new Promise(resolve => setTimeout(resolve, 150));
      if (failNext) { failNext = false; return reply({error: '模拟提交失败'}, 503); }
      const {key, peer_key, ...config} = body;
      const job = {id: String(jobs.length + 1).padStart(24, '0'), label: body.label || '凭据保留回归',
        config, state: 'running', created_at: new Date().toISOString(), completed_requests: 0,
        plan: {target_requests_max: 4, reference_requests_max: 0, peer_requests_max: 0}, files: [], log: ''};
      jobs.unshift(job);
      return reply(job, 201);
    }
    const job = jobs.find(item => path === '/api/jobs/' + item.id);
    if (job) return reply(job);
    errors.push('未预期的请求：' + path);
    return reply({error: '未预期的模拟请求'}, 404);
  });
  try {
    for (const width of [1440, 390]) {
      await page.setViewportSize({width, height: width === 390 ? 844 : 1000});
      loggedIn = true;
      await page.reload();
      await page.locator('#workspace').waitFor({state: 'visible'});
      await page.locator('[name="url"]').fill('https://target.example.invalid');
      const main = 'local-main-test-key-' + width, peer = 'local-peer-test-key-' + width;
      await page.locator('#api-key').fill(main);
      for (const input of await page.locator('[name="test"]').all()) {
        await input.setChecked(await input.getAttribute('value') === 'signature_relay');
      }
      await page.locator('#relay-options summary').click();
      await page.locator('[name="peer_url"]').fill('https://peer.example.invalid');
      await page.locator('[name="peer_key"]').fill(peer);
      await page.waitForFunction(() => document.querySelector('#model-status').textContent.includes('2 个模型'));
      const count = submissions.length;
      for (let round = 1; round <= 2; round++) {
        await page.locator('#start').click();
        check(await page.locator('#start').isDisabled(), width + 'px：提交中禁用按钮');
        await page.waitForFunction(() => !document.querySelector('#start').disabled);
        check(await page.locator('#api-key').inputValue() === main, width + 'px：第' + round + '次提交保留主Key');
        check(await page.locator('[name="peer_key"]').inputValue() === peer, width + 'px：第' + round + '次提交保留对端Key');
        const body = submissions.at(-1);
        check(body.key === main && body.peer_key === peer, width + 'px：直接重测使用原凭据');
        jobs[0].state = 'finished'; jobs[0].finished_at = new Date().toISOString();
        await page.locator('#refresh').click();
        await page.waitForFunction(() => document.querySelector('#metric-state').textContent === '已完成');
        check(await page.locator('#api-key').inputValue() === main && await page.locator('[name="peer_key"]').inputValue() === peer,
          width + 'px：任务完成仍保留两端Key');
      }
      check(submissions.length === count + 2, width + 'px：每次点击只提交一次');
      check(await page.locator('#api-key').getAttribute('type') === 'password', width + 'px：仍以密码形式显示');
      check((await page.locator('#model-status').innerText()).includes('2 个模型'), width + 'px：模型目录未重置');
      failNext = true;
      await page.locator('#start').click();
      await page.waitForFunction(() => !document.querySelector('#start').disabled);
      check((await page.locator('#global-error').innerText()).includes('模拟提交失败') && await page.locator('#api-key').inputValue() === main
        && await page.locator('[name="peer_key"]').inputValue() === peer, width + 'px：失败提示明确且保留凭据');
      const storage = await page.evaluate(() => JSON.stringify({local: {...localStorage}, session: {...sessionStorage}, cookie: document.cookie}));
      check(!storage.includes(main) && !storage.includes(peer), width + 'px：浏览器持久存储不含Key');
      check(!JSON.stringify(jobs).includes(main) && !JSON.stringify(jobs).includes(peer), width + 'px：历史未恢复凭据');
      check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), width + 'px：无横向溢出');
      await page.screenshot({path: 'output/playwright/audit-key-retention-' + width + '.png', fullPage: true});
      await page.locator('[data-reuse]').first().click();
      check(await page.locator('#api-key').inputValue() === '' && await page.locator('[name="peer_key"]').inputValue() === '',
        width + 'px：历史复用仍清空凭据');
      await page.locator('#api-key').fill(main); await page.locator('[name="peer_key"]').fill(peer);
      await page.locator('#logout').click();
      await page.locator('#login').waitFor({state: 'visible'});
      check(await page.locator('#api-key').inputValue() === '' && await page.locator('[name="peer_key"]').inputValue() === '',
        width + 'px：退出登录清空凭据');
      await page.locator('#password').fill('local-only-password');
      await page.locator('#login-form button').click();
      await page.locator('#workspace').waitFor({state: 'visible'});
      await page.locator('#api-key').fill(main); await page.locator('[name="peer_key"]').fill(peer);
      loggedIn = false;
      await page.locator('#refresh').click();
      await page.locator('#login').waitFor({state: 'visible'});
      check(await page.locator('#api-key').inputValue() === '' && await page.locator('[name="peer_key"]').inputValue() === '',
        width + 'px：发现会话过期清空凭据');
      loggedIn = true;
      await page.reload(); await page.locator('#workspace').waitFor({state: 'visible'});
      await page.locator('[name="test"][value="signature_relay"]').check();
      await page.locator('#relay-options summary').click();
      await page.locator('#api-key').fill(main); await page.locator('[name="peer_key"]').fill(peer);
      await page.reload(); await page.locator('#workspace').waitFor({state: 'visible'});
      check(await page.locator('#api-key').inputValue() === '' && await page.locator('[name="peer_key"]').inputValue() === '',
        width + 'px：刷新页面不恢复凭据');
    }
    check(errors.length === 0, '浏览器无运行错误或非预期请求');
    return {checks, submitted: submissions.length, realUpstreamRequests: 0};
  } finally {
    await page.unroute('**/api/**');
  }
}
