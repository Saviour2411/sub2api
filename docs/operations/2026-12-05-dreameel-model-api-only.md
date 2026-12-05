# dreameel.com 调整为仅模型 API 入口

时间均为北京时间。用户修正前次需求：域名继续使用橙云，只允许模型API调用，不能访问站点Web。用户进一步确认：登录、管理REST API和MCP管理接口均留在原域名。

本轮维护既有 `CUST-OPS-003`，采用单域名Nginx路径白名单，配合Cloudflare禁用缓存和清理旧缓存。没有修改Go/Vue代码、发布镜像、升级版本、重启应用或切换蓝绿槽。

## 最终行为

| 请求类别 | dreameel.com 上的行为 |
| --- | --- |
| OpenAI、Claude兼容API | 保留 `/v1/` 及现有根路径别名，继续使用原API Key、分组和计费 |
| Gemini API | 保留 `/v1beta/` |
| Codex、Antigravity | 保留既有专用协议入口 |
| 图片、视频、语音、搜索、异步任务 | 保留当前发布版本注册的模型网关路由，包括Seedance `/api/v3/contents/generations/tasks` 等别名 |
| 健康与客户端配套 | 保留 `/health`、`/readyz` 和Claude Code遥测空响应端点 |
| 首页、登录、注册、控制台、Canvas和静态资源 | 404 JSON：`API endpoint only` |
| `/api/v1/` 登录、用户、管理及MCP接口 | 404 JSON，不转发到应用 |
| OAuth发现、设置页面及其他非模型路径 | 拒绝，不进入前端页面兜底 |
| www与HTTP | 保留原HTTPS/主域名跳转；跳转后的目标受同一API白名单限制 |

OpenAI兼容客户端可以继续把Base URL配置为`https://dreameel.com/v1`；Claude客户端通常使用`https://dreameel.com`。直接在浏览器打开根地址返回404属于预期行为。

原`api.saviour.cc.cd`和`direct.saviour.cc.cd`继续提供原有网页与接口。橙云只是网络代理方式，API响应不应被作为网页静态资源缓存；根域名和www仍为`proxied=true`，SSL为Full (strict)，WebSockets保持开启。

## 最小变更及前次配置的处理

生产应用入口只修改 `/etc/nginx/sites-available/sub2api-dreameel.com`，仓库对应 `deploy/nginx-sub2api-dreameel.com.conf`。

- 将原来的全路径转发改为12组协议前缀、19个精确入口及默认404。共享代理参数上移至同一server层，保留真实客户端IP、请求头、请求体、SSE、WebSocket和3600秒代理读写超时。
- 每条允许路径使用带URI的`proxy_pass`，由Nginx向后端传递规范化后的路径。例如`/foo/../v1/models`只能到模型鉴权接口，不能因Nginx和应用看到的路径不同而落入前端HTML兜底。对`/v1/../login`等越界路径仍拒绝。
- 本域名响应设置`Cache-Control: no-store`。Cloudflare新增一条仅匹配根域名和www的Cache Rule，`cache=false`；没有放宽WAF、防护或鉴权。
- 清理整个`dreameel.com` zone的旧缓存。当时该zone仅有根域名和www两条记录，不涉及原站点zone。前次已命中的CSS资源随后验证为404、无缓存HIT。
- 撤回此前为网页登录新增的Turnstile域名许可：删除`dreameel.com`，保留`saviour.cc.cd`。site key、secret和验证模式不变。

HTTPS证书、Full (strict)、橙云、可信Cloudflare回源网段以及既有证书自动续期都仍是API入口所需配置，继续保留。未删除www解析或缩减证书SAN，避免引入无必要的客户端跳转与续期变更。18888证书验证转发和原direct证书续期参数保持现状；仅为了撤销前次修改而回退这部分会增加额外风险。

本轮没有改动全局`frontend_url`、LinuxDo回调或WebAuthn RP；新域名不再承担这些网页登录功能，因此无需为它们增加跨域登录适配。

Cloudflare缓存规则信息：

- Ruleset：`c5dedef267464fadbe13c0f4c4989e50`。
- Rule：`5b879dd61f364ed1ac87db750230e75a`，ref为`dreameel_model_api_no_cache`。
- 匹配：`(http.host in {"dreameel.com" "www.dreameel.com"})`。
- 执行前该阶段没有entrypoint ruleset；没有覆盖其他现有规则。

## 实施与验证

1. 先核对实际生产身份、Nginx和证书配置，并核对已发布源码中的模型路由。确认路由文件与当前生产SHA一致，避免遗漏图片、视频和根路径兼容别名。
2. 在服务器项目目录启动仅绑定回环地址的独立Nginx测试进程与合成上游，不使用业务应用作为成功模型请求的上游。128条注册模型及配套路由全部通过转发检查；加上网页/管理阻断、规范化路径、SSE和WebSocket，共169项全部通过。测试进程及合成上游已退出。
3. 10:24:36建立本域名的Cloudflare禁止缓存规则。10:25在既有`blue-green/deploy.lock`下重新比对生产摘要，通过完整候选与安装后的`nginx -t`，执行一次平滑reload。
4. 10:25:14.709–10:25:32.247，对原API、原direct和新域名源站各18次健康检查，共54次，失败0。Nginx master保持PID5679，旧worker自然排空，未强退连接。
5. 源站生效后清理旧网页缓存、撤回新域名Turnstile许可，再做Cloudflare公网检查。
6. 10:26:40源站复核的12项HTTP检查符合预期：新域名首页、登录和公开设置404，模型列表进入401鉴权，健康与就绪200；原两个入口的首页、公开设置与健康仍200。
7. 公网检查覆盖14种网页、管理与异常路径，均为不缓存的404 JSON；10类模型接口通过Cloudflare访问时，与原direct入口的缺少API Key响应在状态码及完整JSON内容上保持一致。所用请求均不带客户API Key，没有提交收费模型任务。
8. 新域名与www的Certbot staging续期dry-run再次通过，没有运行部署钩子或追加reload。HTTP证书验证路径保持独立可用。

公网检查保留一次测试断言失败：首轮63项检查通过后，异常路径鉴权检查误以为响应包含`error`对象，而生产实际契约是`code: API_KEY_REQUIRED`和`message`。原响应为正确的401鉴权JSON，没有返回Web页面。保留首轮失败与原始响应，修正为与原入口完整JSON逐字段比对后，三种规范化路径及HTTP/www跳转共10项定向检查全部通过；没有为消除失败修改生产配置或放宽鉴权。

最终比对生产.env、持久配置、两份Compose、蓝绿state和全部原Nginx站点摘要一致；应用、PostgreSQL、Redis的ID、启动时间、重启计数和挂载不变且healthy。只有本次新域名的入口配置按预期变化。

## 运行身份与范围

- 版本仍为`0.1.274`，源码仍为`f10215afff37d9650528ad37df6b0675c4a7a402`。
- 镜像ID仍为`sha256:92f9f20fd1a199de494d869d8876c6f0b26b59875b8c62b013d834406963143a`。
- 活动green实例仍为`id1c828ffcfe44810b7072f72560764c0`，容器仍为`f95ec15c838b5091c6592cf9734769cae383a3ef8335d522845fe0a2597f688a`。
- phase为stable、pending为空；本轮未使用任何旧槽强退授权。

有限窗口的健康检查、隔离协议测试和未授权请求比对不能等同于峰值压测或真实供应商付费调用成功率验证。未使用真实客户Key执行模型请求；合成SSE/WS测试验证的是本次Nginx转发配置，不是供应商链路。

Cloudflare边缘的长请求与请求体限制继续存在，原direct入口可继续用于相应需求。新增不同顶层前缀的模型协议时需要同步白名单；当前`/v1/`、`/v1beta/`等已允许命名空间内的新增模型接口可继续转发。此前已经下载到用户浏览器的内容不能远程抹除，但新域名无法继续获取站点页面、静态文件和控制台接口。

## 后续 tag 与蓝绿部署兼容性

用户随后询问后续更新tag、蓝绿切换是否兼容。本次只读核对了实际Nginx、蓝绿状态与配置，以及当前主线的Release工作流和发布器；没有为核验执行生产切槽。

- 原API、原direct和新域名都引用同一个`sub2api_active`。发布器在切流或回滚时原子更新`/etc/nginx/conf.d/sub2api-blue-green.conf`并平滑reload，因此新域名随共享upstream切换，不需要另改DNS或Cloudflare配置。核验时三个入口的`/readyz`均为200，实例ID一致，指向既有green实例。
- 当前Release工作流上传本次发布器、迁移保护脚本和发布清单，正常切流不覆盖新域名的独立站点配置；更新应用镜像不会重新开放其Web入口。该结论基于当前发布流程，不表示未来任意修改后的发布器都已验证兼容。
- 自动切流探针目前只包含原API/direct，尚未增加新域名的自动验收。发布后应额外核对新域名`/readyz`指向新实例、模型API鉴权正常、首页及管理路径仍404，并区分源站检查与Cloudflare公网检查。
- 不能仅手工向`blue-green/config.json`追加第三个入口：当前`probe()`要求探针数量恰为2，预检也要求vhosts集合恰为API/direct。扩展自动验收需同步调整发布器校验、配置兼容和回归测试；本次没有实施这项功能。
- 后续若新增白名单以外的顶层模型API路径，应同步修改仓库模板与服务器实际配置，并经配置检查和平滑加载生效。仅提交Nginx模板或发布应用tag不会自动下发这份独立站点文件。
- 正式tag工作流仍使用原有一小时观察及超时强退策略；未结束的长请求仍有被中断的风险。本次域名变更不新增或扩大强退授权，也不把共享upstream兼容性核对表述为所有未来发布都无风险。

## 证据与回退

- 本地：`.cache/dreameel-domain-20261204/api-only-20261205/`。
- 服务器：`/root/proj/sub2api/deploy/operations/dreameel-20261204/api-only-20261205/`。
- 主要证据：`model-api-routes.json`、`routing-test-result.json`、`apply-result.json`、`origin-final-verification.json`、`public-verification-first-attempt.json`、`public-check-correction.json`、`public-verification-followup.json`、`certbot-dry-run.json`、`cloudflare-before.json`及`cloudflare-final.json`。
- `nginx-before.conf`保留本轮之前的独立站点配置，`delivery.json`记录归档提交及本地/GitHub主线实时核验结果；Cloudflare令牌和验证码secret不进入代码、文档或配置证据。

需要回退时仍取得发布锁、核对当前配置及业务身份，恢复本轮备份，通过`nginx -t`后平滑reload；不得restart应用或强杀旧worker。恢复旧站点配置会重新开放Web，必须明确这是回退的结果。仅回退代理白名单无需动证书或数据库。

若明确恢复该域名的网页服务，再按当时实际配置决定是否移除本次专用缓存规则及重新加入Turnstile域名；只处理本次rule，不覆盖后续他人增加的规则或重置原验证码密钥。本轮结果和Nginx配置、二开清单共同归档主线，不创建tag或再次发布应用。
