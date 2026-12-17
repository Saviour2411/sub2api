# v0.1.280 代理分组成本规则验收和蓝绿发布

本记录使用北京时间，开发基线为 `7a696aff024a5815973f25ad9de34b70c8b45555`，关联 `CUST-PROD-009` 和 `CUST-OPS-007`。下文分别记录生产切流和新计价规则的生效状态。

## 业务约定

- 删除默认成本的页面、接口字段和正常计费回退。未配置的余额分组按当前分组原倍率计费，代理不能改价，消费收益为零。
- 管理员维护全局分组成本，代理按组选择不参与、跟随全局或独立成本。一键跟随仅覆盖尚未配置且存在全局价的分组。旧独立配置保持独立，新建全局成本不自动启用任何代理分成。
- 涨价只调整明确跟随的代理，将其绑定用户低于新成本的原始专属倍率上调，含暂未获授权或停用的分组配置，不改变权限、RPM 或更高售价。降价保留售价，清空全局价取消跟随，零成本仍是有效配置。
- 未参与时保留并屏蔽原用户专属倍率，解绑后恢复生效。历史收益及结算单不重算。

## 升级边界

仅追加原始 255，保留旧默认成本列供重叠期间兼容。固定放行仅覆盖生产 v0.1.279 的 `db7ae3ba8b89f1f38a70f13fa0bd2ca4b51836c0` 和 15 处旧读写契约。

受审迁移在同一事务内安装计价保护。旧实例尚未退役期间，新旧实例都沿用旧计价，成本、绑定和调价新接口返回明确的升级中提示。旧实例及旧代理 worker 完全退役后，发布器复核身份、配置、挂载及双入口，统一启用并广播缓存失效。此前允许回滚，启用后不能恢复旧镜像。

保留 PostgreSQL 18、配置表 16 MiB、NOWAIT 和 1/5/10 秒预算。不扩大既有强退授权，自动发布只自然排空，超时保留保护。

## 本地验收

Go 1.27.5、PostgreSQL 18.1/18.4、Redis 8.4。测试资源位于本工作目录，未使用生产数据。竞态测试含两轮完整代理资金、全局涨价、重复提交、事务回滚、跨代理隔离与收益对账。升级测试覆盖原规则实扣、结构漂移拒绝、锁冲突、统一启用、幂等解除和历史收益不变。

前端采用 pnpm 9.15.9，类型、定向 eslint、11 项组件及翻译测试、生产构建均通过。桌面和手机交互使用真实 Vue 组件与模拟 API，截图保存在任务目录，真实数据库业务由集成测试覆盖。

以下原始日志均保存在 `.tmp/cost-1217/`，退出码为 0，摘要采用 SHA-256。

| 检查 | 日志 | SHA-256 |
|---|---|---|
| 代理资金与分组成本竞态 | `guard-race.log` | `77682bdf8a1dde658ca88cf5d40273e6be7fa3bc5806b6e27a3be3ad5a3612da` |
| 跨实例缓存与精度 | `guard-service-cache.log` | `bb2f09c7d8cf6980fd768634996f16711b082cdeb3c774ec037e67fda3fff1d5` |
| 蓝绿迁移含 255 全套回归 | `guard-upgrade-2.log` | `64e63d3d5b2f04f05de910e4605990e5a503a2ce3dbfcd704e8215ed8c1e7d5d` |
| 后端定向单测 | `guard-unit-2.log` | `2813da92cce528c9f5b8bac5929a3ed9c7a072cf7e52ec1a14fd8954a8a192d5` |
| 发布器 81 项测试 | `linux-blue-green-test-2.log` | `f81a08a2c5ef874b0f4c5a1081c56d96f9aba76c7cebdeba672f63a270b116bf` |
| 发布证据 28 项测试 | `linux-blue-green-evidence-test.py.log` | `cc090956ad319162ceebbbfba97dda3b4570319b4051a3da553a003aed9ffcce` |
| 本地清单 3 项测试 | `linux-blue-green-local-test.py.log` | `921b60a7fd52e978fbb551cacd29df2d6708879400278e1fcc70fceeb0c6f8e0` |
| 预检 3 项测试 | `linux-blue-green-preflight-test.py.log` | `33060fd73862c5e1af97335504d5b45211fce6d229657f556d8deceeadc52ce4` |
| 真实 Docker 强退隔离回归 | `linux-blue-green-force-integration.log` | `012d0965c0d996f82c983e21c4a8200e92b76395d49deb143d3c717c5711ba20` |
| 前端类型检查 | `frontend-type-final.log` | `aa174544be9702f1b40253aba0f8c0c8d9ecae837865b317a2401bf3ad8341f9` |
| 前端定向 eslint | `frontend-lint-final.log` | `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855` |
| 前端 11 项测试 | `frontend-test-final.log` | `be0cf2874626bb44c79ea28faaf5d3453b7a1d5cdefaba9f24d6c1278afdec34` |
| 前端生产构建 | `frontend-build-final.log` | `3cce5476b6bc8536d76ae01fba0cb32a706690f81d3505d83abe604a76a86b76` |

首次精确金额断言依赖文本尾零格式，已改为数据库精确数值相等，未降低金额断言。Windows 挂载目录不支持 Unix socket，发布器全套测试转移至本任务 Linux tmpfs 重跑。原失败日志保留，未修改测试来绕过环境问题。

生产构建仅有既存的大包体积与 Browserslist 提示，本轮没有变更依赖或拆包策略。本次二进制完成 20 轮真实 HTTP/SSE/WS 切流与逐笔用量核对，全部通过。

真实协议测试的原始日志为 `guard-http-integration-2.log`，退出码为 0，SHA-256 为 `e1b0562358180ad3b2b8d8367cae2125bae10addac771c2aa983ed7b1cb6cc5b`。结构化结果保存在 `protocol-result.json`，测试期间未连接生产入口。

## 正式发布

- [PR #77](https://github.com/Saviour2411/sub2api/pull/77) 的提交为 `b63dda5f29eded92e11e33351e5fbe912d21ee93`，[CI](https://github.com/Saviour2411/sub2api/actions/runs/50021374458) 9 项和[安全扫描](https://github.com/Saviour2411/sub2api/actions/runs/50021374509) 2 项均通过。另一个只面向上游仓库的 CLA Assistant 工作流报告启动失败，未计入上述检查。
- 合并提交为 `53dcd7a1ebbd558e1ab1695a831c690f34704e19`，与 PR 提交的文件树一致。[主线 CI](https://github.com/Saviour2411/sub2api/actions/runs/50024180104) 9 项和[安全扫描](https://github.com/Saviour2411/sub2api/actions/runs/50024179952) 2 项均通过。主线重新构建并完成 20 轮蓝绿协议验证。本地协议日志对应提交前工作区，记录的基线 SHA 为 `7a696aff0`，其中 121 笔上游调用与 121 条用量匹配，10907 个普通请求未记录错误。
- `v0.1.280` 的标签对象为 `6ad15bde2f0df5789ddb7a465e1d7eff5efe7369`，指向合并提交。[自动发布](https://github.com/Saviour2411/sub2api/actions/runs/50026867023) 完成前端和五个平台的程序构建，随后回写版本。版本提交 `df0995a715adc7aa84aba8ff97a7c98c195398e4` 只改动 VERSION。
- 生产镜像为 `saviour2411/sub2api@sha256:6c4ea582731492d8e815f2ab9ed0ed5ea7393c6315f82a14491a99deede58d36`，本机镜像 ID 为 `sha256:d8f9cb20de8bf9941344c782a554d8ebe46d591d41412a5b5b3f7726cf57a523`，revision 与标签源码一致。

## 生产核验

- 18:01:52 原蓝槽为 `ic8b9f5fe66c54faa87222f0c04d567df`，容器 `473520856dadd6e63f3b7b085d8c7f83643dcb9b58364c53c288b9a13b705960`，状态为 `stable`，无待退役实例。原代理结构摘要为 `c8354eb898003d46335b8ccce2bbbf15769806a4c6564a3e4ffae1f2cd0fc891`，与固定基线一致。统计到 1 位代理、14 位绑定用户、43 条独立分组成本，当时可用分组都已单独设置成本。
- 18:11:48 切流至绿槽 `idca242d77fcc4d88b6c6c1151c5c2c11`，容器 `4e5b27fbaf2150fdf5f014fdca9cc848388eb18a62f2d29af057f4254e6baacd`，耗时约 1.30 秒。18:12:23 两个入口的就绪和健康检查均返回 200，指向同一绿槽。PostgreSQL 18.4 的数据目录仍为 `/var/lib/postgresql/data`，应用、数据库和 Redis 的生产数据绑定挂载正确。两份 Compose 相同，切流前后与 .env 及 data/config.yaml 的各自摘要一致。未改动串行扣费、5 秒用量任务超时及 3600 秒通用响应头超时。
- 迁移账本从 332 条增至 333 条，仅追加 `255_reseller_group_pricing.sql`。SQL 摘要为 `a0e991ef146b95eb12ca41aa13a038c6d9f323494440d34b0012e20671aec82c`，实际结构摘要为 `2d4bdb456d3750ae354e85a3fb31d1d90f0008e65791d141a8922a3aad300ada`。首次切流复核时临时约束 `sub2api_bg255_hold` 仍在，`enabled=false`，为避免混用计价规则，旧请求继续依照原规则入账。
- 18:13:21 API 和 direct 均返回新版资源 `ResellerView-CmR7YSPj.js`，摘要为 `7d78860261b82128a0e24259d5d64340d660cdbbd6964397c72d1d5323a33bc4`。均包含全局配置、跟随、独立成本和不参与选项，页面已移除默认成本。未代管理员配置生产价格，也未发起计费测试。

## 一小时观察

- 自动发布首轮 10 个任务均成功，观察窗口内 API 和 direct 各 3432 次健康检查均无错误。19:12:00 旧蓝槽还有 HTTP 40、SSE 19、WS 0，后台与待入账用量为零，剩余 6572 个会话租约。会话仍可续接，计数可能波动。
- 19:12:36 复核为 `drain_pending`，绿槽接流，两个入口均正常。前两分钟实际用量记录 3116 条。两份 Compose、.env、data/config.yaml 各自摘要仍与切流前相同，数据挂载无变化。上述观察不保证所有请求都无中断。
- 观察期结束时未强退旧蓝槽。计价保护仍生效，成本、调价和绑定操作暂不可用，余额和结算继续沿用原有流程。历史旧绿槽授权已消耗，本次没有复用该授权。

## 旧蓝槽授权退役与分组计价启用

用户本次明确授权强制退役旧蓝实例 `ic8b9f5fe66c54faa87222f0c04d567df`。授权已消耗，仅适用于上文记录的旧蓝容器，不涵盖当前绿槽和后续实例。

- 20:02:10 复核状态为 `drain_pending`。旧蓝有 HTTP 24、SSE 15、WS 0、会话租约 4240。绿槽已就绪，双入口健康。已核对两槽容器和实例、生产数据挂载、两份 Compose、环境与配置文件摘要。正式发布目录 `blue-green/releases/50026867023-1` 的 `deploy.py` 与标签原文的 SHA-256 均为 `f3301e1b3270997a38a20daaf77a34b9c52723dbde8aef4d749a97b4437e3c75`。
- 20:04:33 原排空已持续 6764 秒。再次核对配置、容器、实例和两个入口后，以原发布器执行 `--retire-pending --window 3600 --force-after-window`。停止前记录 HTTP 16、SSE 11、WS 0、会话租约 4138，后台、上游收尾、待入账、生产中及执行中的用量任务均为 0。HTTP 与 SSE 计数不相加。
- 20:05:38 确认旧容器已停止。停止宽限为 60 秒，容器退出码 137，`oom_killed=false`。发布器成功读取停止期间日志，`usage_drop_count=0`、`forced_shutdown_count=0`。此次 `clean_exit=false`、`usage_loss_unknown=true`，部分旧请求可能中断，无法确认其用量完整性。
- 20:06:27 归属清理完成，共清理 4054 条，游标回到 0。发布器单轮退出码为 0，状态为 `stable`，`pending=null`。20:06:28 发布器为 `53dcd7a1ebbd558e1ab1695a831c690f34704e19` 自动解除 255 保护。退役期间 API 和 direct 各 110 次健康检查均无错误。
- 20:07:31 至 20:07:46 复核仅有原活动绿槽，镜像及容器身份未变。旧蓝容器、18080 监听、控制 socket 和旧实例存活租约均已释放，记录的 256 个旧 Nginx worker 均已退出。两个入口的 `/readyz` 和 `/health` 均为 200。两份 Compose、环境与配置摘要和生产数据挂载与切流前一致，5 秒用量任务超时保持不变。Redis 客户端查询时报告默认用户未配置密码的认证警告，旧蓝和当前绿槽的存活键查询分别返回 0、1，本次未改 Redis 配置。
- 数据库账本仍为 333 条，迁移与结构摘要未变。`sub2api_bg255_hold` 已移除，`reseller_pricing_state.enabled=true`。保留 1 位代理、14 位绑定用户和 43 条独立成本，未设置全局价，未自动建立跟随关系。
- 截至 20:08:50，自启用起生产新增 4185 条用量记录。只读复核同时间段的 463 笔代理实扣，按每笔金额、倍率、成本及分成快照重算收益，未发现收益或北京时间日期差异，当前参与分组没有倍率越界。退役开始至本次采样的绿槽日志未发现用量任务丢弃标记或代理相关报错。上述数据仅覆盖已入账记录和采样时间段。

本轮本地证据位于 `.tmp/cost-1217/`，摘要采用 SHA-256。

| 文件 | SHA-256 |
|---|---|
| `retire-1.log` | `6cef462397b2e3ec6557d526de4d2640937924919cdead6aeb2ea25aee9fc34f` |
| `retire-1.err.log` | `82eeba81f01065cb1406a6a3d78233fe1578b2e3565f4330cc787ff8dd8c090a` |
| `retire-status-1.json` | `2baef16afb938c51fee74237bf15eaf922d6d33c2198febe4b13ca97d35c0edc` |
| `check-after-retire.json` | `49149c9f1f5d23b85554356ec9ca00ba77724f322101c24c0bf87ac33960200c` |
| `retire-usage.json` | `426f9c6530d7e1b16b023d40830971a63b0fa8b3d514a364db2547bc7fdb1f28` |
