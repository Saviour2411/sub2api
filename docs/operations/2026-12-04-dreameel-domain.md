# dreameel.com 国内直连入口接入记录

日期与时间均为北京时间。用户授权将 Cloudflare 上的 `dreameel.com` 接入服务器1 `216.152.153.86`，要求保留正在运行的业务；如有必须中断业务的步骤，先说明并征求同意。本轮采用新增入口及 Nginx 平滑加载，没有需要中断应用的步骤。

关联既有 `CUST-OPS-003`。这是生产入口配置调整，不是应用版本发布，不创建 tag、构建镜像、切换蓝绿槽或执行数据库迁移。

## 生效配置

| 项目 | 结果 |
| --- | --- |
| 主入口 | `https://dreameel.com`，直接提供现有 Sub2API 站点 |
| 根域名 DNS | A → `216.152.153.86`，仅 DNS，TTL 300 秒 |
| www DNS | CNAME → `dreameel.com`，仅 DNS，TTL 300 秒 |
| www HTTPS | 308 跳转到根域名，保留路径和查询参数 |
| HTTP | 308 跳转 HTTPS；证书验证路径单独转发 |
| TLS 证书 | Let's Encrypt，覆盖 `dreameel.com` 与 `www.dreameel.com` |
| 证书到期 | 2027-03-04 20:27:57 |
| Nginx 转发 | 引用原 `sub2api_active`，自动跟随后续蓝绿切流 |
| 流式与 WebSocket | 关闭响应和请求缓冲，保留 Upgrade，代理读写超时3600秒 |
| 请求体上限 | 256MiB，与现有入口一致 |
| Turnstile | 原白名单 `saviour.cc.cd` 保留，追加 `dreameel.com`；site key、secret和验证模式均保持不变 |

Cloudflare 权威 DNS 已激活，名称服务器为 `carmelo.ns.cloudflare.com`、`mira.ns.cloudflare.com`。根域名原本已指向该服务器，但开启了代理；本轮改为直连。新域名使用浏览器信任的公开证书，不能复用仅供 Cloudflare 回源的原 API 证书。

仅 DNS 直连没有 Cloudflare 代理的请求等待限制，但也不是中国大陆 CDN。当前网络能访问不代表所有国内运营商、地区或时段的可达性和速度保证；本轮没有多省、多运营商测速。

## 服务器文件与自动续期

- 新站点：`/etc/nginx/sites-available/sub2api-dreameel.com`。
- 启用链接：`/etc/nginx/sites-enabled/sub2api-dreameel.com`。
- 仓库对应配置：`deploy/nginx-sub2api-dreameel.com.conf`。
- 新证书及私钥：`/etc/letsencrypt/live/dreameel.com/`；私钥只保存在服务器现有 Certbot 目录，没有导出到仓库或本地证据。
- 新旧续期清单：`/etc/letsencrypt/renewal/dreameel.com.conf`、`/etc/letsencrypt/renewal/direct.saviour.cc.cd.conf`。
- 本轮远端工作及证据目录：`/root/proj/sub2api/deploy/operations/dreameel-20261204/`。
- 本地证据目录：`.cache/dreameel-domain-20261204/`。

原证书使用 standalone 验证并直接占用80端口。若只增加永久HTTP跳转而不调整验证，会导致原域名以后续期失败。为保留自动续期，新站点的80端口同时识别 `dreameel.com`、`www.dreameel.com`、`direct.saviour.cc.cd`，仅把 `/.well-known/acme-challenge/` 转发至 `127.0.0.1:18888`。两个证书仍使用 standalone 验证，但只在续期时监听该回环地址和端口，无需停止Nginx。

分别执行 `certbot reconfigure`，带入 `--http-01-port 18888 --http-01-address 127.0.0.1`，通过实际 staging 续期模拟后保存配置。复用既有已启用、正在运行的 `certbot.timer`；续期成功的钩子为 `nginx -t && systemctl reload nginx`。原 direct HTTPS 证书、私钥及站点配置没有替换。

两份清单保存了本任务项目目录下的 `certbot-work`、`certbot-logs` 路径。这两个目录是后续续期依赖，不能把整个本轮运维目录当作临时数据删除。手动执行 Certbot 时也显式设置工作、日志和临时目录到本项目内。

Cloudflare API令牌仅用于本轮内存中的API请求，未写入项目文件、服务器配置或续期脚本。续期采用HTTP验证，不依赖该令牌。保留的Cloudflare配置证据已排除验证码secret等凭据。

## 操作顺序与保护

1. 只连接服务器1。检查真实活动槽、容器、挂载、生产配置摘要、现有站点、证书续期方式、监听端口、防火墙及资源余量。80/443本已放行，无需调整防火墙。
2. 保存`.env`、`data/config.yaml`、两份Compose、`blue-green/state.json`和全部既有Nginx加载文件的SHA-256；保留原direct续期清单备份，不导出生产配置的秘密值。
3. 追加Turnstile域名许可，保留原域名与密钥；21:25:51–21:25:52完成根域名及www的仅DNS配置。
4. 复用服务器现有Certbot和ACME账户，利用当时空闲的80端口完成初次证书签发，21:26:29退出0。
5. 取得与发布器相同的`blue-green/deploy.lock`，重新比较生产与原Nginx摘要，先测试完整候选配置，再启用新站点并测试已安装配置。
6. 21:28:06执行一次`systemctl reload nginx`。没有restart、强杀旧worker、设置强制worker退出超时或停止应用容器。
7. 21:30:03原direct证书、21:30:10新证书的续期模拟分别退出0并保存参数；该恢复步骤没有再次reload。
8. 检查新域名源站和公网的HTTPS、首页、健康、就绪及跳转，浏览器检查登录页，最后比较生产不变项并归档结果。

## 验证结果与首轮失败

候选和安装后的 `nginx -t` 均通过。Nginx master 前后均为PID `5679`，实际只执行一次平滑reload。

新域名首次健康探针在reload命令返回后约23毫秒发出，收到 `TLS unrecognized name`，退出35，操作脚本停止了后续续期步骤。保留 `new-entry-health.log/json` 及首轮观察记录，没有把这次失败计为成功。21:29:11重新检查同一已加载配置得到HTTP/2 200；21:29:55再次确认正常后，在同一发布锁和基线检查下继续证书续期验证，没有重启、再次reload或修改应用。

原入口的独立连续探针交替使用HTTP/1.1和HTTP/2，验证TLS证书及`/health`的JSON内容：

| 观察窗口 | direct | API | 失败数 |
| --- | --- | --- | --- |
| 21:28:01.004–21:28:06.180 | 6次 | 6次 | 0 |
| 21:29:55.149–21:30:29.868 | 34次 | 35次 | 0 |
| 合计 | 40次 | 41次 | 0 |

这是两个有限窗口共81次检查，窗口之间没有连续探针覆盖；不是峰值压测、全量请求审计或绝对无中断证明。

- 权威DNS和1.1.1.1返回根域名服务器地址及www别名。早期本地缓存请求仍曾经过Cloudflare旧代理地址；随后另用固定源站IP和正确SNI核验直连，避免把缓存中的代理响应当作直连证据。
- 新域名公开HTTPS证书验证成功，首页、`/login`、`/health`、`/readyz`可用；HTTP和www跳转保留路径。
- 内置浏览器显示“登录 - ZeroAPI”，表单和资源正常渲染，所采集的error/warn控制台记录为空。新域名首次使用会出现原产品既有的条款同意界面；本轮没有替用户接受条款、提交账号登录、解决验证码或发起收费模型请求。
- 新旧证书分别完成实际staging续期模拟；这比只确认存在定时任务多验证了HTTP挑战通道，但仍不替代将来续期时的DNS、网络和服务可用性。
- 21:32:10复核：原Nginx加载文件、应用持久配置、两份Compose及蓝绿state摘要完全一致；三个业务容器ID、启动时间、重启计数和挂载不变且healthy。新配置额外增加站点文件，没有覆盖原入口。
- 同次快照仍有26个旧Nginx worker自然排空，256个新worker工作；未强制回收旧连接。这些是Nginx接入进程，与已完成退役的旧应用槽不是同一对象。

## 应用身份与登录限制

活动槽继续为green，phase为stable，pending为空。本次没有消耗任何旧槽强退授权。

- 实例：`id1c828ffcfe44810b7072f72560764c0`。
- 容器：`f95ec15c838b5091c6592cf9734769cae383a3ef8335d522845fe0a2597f688a`。
- 版本：`0.1.274`。
- 源码：`f10215afff37d9650528ad37df6b0675c4a7a402`。
- 镜像ID：`sha256:92f9f20fd1a199de494d869d8876c6f0b26b59875b8c62b013d834406963143a`。

新增域名提供同一站点和同源API，账户、余额、用量数据仍来自同一后端。不同域名的浏览器本地登录状态不能自动共享，新入口需要重新登录。

只读核验发现两项既有认证配置绑定原域名：

- WebAuthn RP为`saviour.cc.cd`，允许的Origin只有原API/direct域名；原Passkey不能在`dreameel.com`直接使用。
- LinuxDo回调固定为`https://api.saviour.cc.cd/api/v1/auth/oauth/linuxdo/callback`，OAuth状态cookie绑定发起请求的主机。在新域名发起后回到旧域名会缺少对应状态cookie，不能宣称该登录已兼容新入口。
- 全局`frontend_url`仍为`https://api.saviour.cc.cd`；使用该设置生成的回站链接继续指向原入口。

本次保留原用户登录路径和上述全局配置。新入口的密码登录表单已接通，Turnstile也已获得域名许可，但没有使用真实账号完成登录实测。需要LinuxDo或Passkey时继续使用原入口；完整支持多个无共同父域的登录入口需要单独的认证兼容设计与应用发布，不能通过直接替换全局域名实现而声称不影响原用户。

## 回退与后续维护

回退前仍应取得发布锁，核验实际活动实例、挂载、双入口与文件摘要，不使用restart或直接停止业务容器。

若需要撤销新入口，先从Nginx取消新站点的启用链接，经`nginx -t`后平滑reload，确认新配置的80端口监听已经释放；然后恢复本轮保存的direct原续期清单，使其重新使用独立80端口，并验证旧证书续期。新域名自身的续期清单必须同时处理，不能继续指向已撤销的18888转发通道。恢复Cloudflare记录或移除新增验证码域名许可时仅处理本次对象，保留原域名和密钥。

不能只删除此Nginx站点而保留两份18888续期配置，否则下一次证书验证会失败。也不能只恢复旧direct的80端口验证却让Nginx继续占用80端口。

本轮配置示例、二开清单和运维结果共同归档；仅记录入口配置，不改变已上线应用SHA。原始证据索引及归档提交、主线核验结果保存在本地任务目录的`delivery.json`，避免本文自引用提交SHA。
