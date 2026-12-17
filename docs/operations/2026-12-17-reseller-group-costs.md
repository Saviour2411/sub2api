# 代理分组成本规则开发验收

本记录使用北京时间，开发基线为 `7a696aff024a5815973f25ad9de34b70c8b45555`，关联 `CUST-PROD-009` 和 `CUST-OPS-007`。正式发布和实际主线 SHA 另行归档，本文件不代表生产已经启用。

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

生产构建仅有既存的大包体积与 Browserslist 提示，本轮没有变更依赖或拆包策略。本次二进制完成 20 轮真实 HTTP/SSE/WS 切流与逐笔用量核对，全部通过。GitHub CI 与正式发布结果在完成后追加。


真实协议测试的原始日志为 `guard-http-integration-2.log`，退出码为 0，SHA-256 为 `e1b0562358180ad3b2b8d8367cae2125bae10addac771c2aa983ed7b1cb6cc5b`。结构化结果保存在 `protocol-result.json`，测试期间未连接生产入口。
