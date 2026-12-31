# Agent 运维说明

## 二次开发功能历史

- `docs/custom-development-history.md` 是本仓库二次开发行为的事实来源。
- 新增、修改、停用、删除二次开发功能或改变其默认值时，必须在同一提交中更新对应功能清单项并追加变更记录。
- 新二次开发功能必须分配稳定的 `CUST-<DOMAIN>-<NUMBER>` 编号。不得复用或静默删除编号；退役功能必须标记为“已停用”或“已移除”。
- 上游同步影响二次开发功能时，必须同时更新 `docs/upstream-sync-history.md` 和 `docs/custom-development-history.md`。
- 没有本地行为覆盖的纯上游变化只记录在 `docs/upstream-sync-history.md`。

## USDT 收款网关

- 先读 [EPUSDT 部署与维护记录](docs/operations/2026-12-22-epusdt.md)。`CUST-OPS-009` 在服务器 1 的 `/opt/epusdt` 独立运行，配置源在 `deploy/epusdt/`。主站蓝绿发布不负责更新它。不要在主站 Compose 里启动网关。
- 主站在「系统设置 → 支付设置」用独立易支付弹窗实例仅提供 USDT (BEP20)，映射 `usdt_bep20` → `usdt.binance`。网关仅启用 BSC 自托管收款地址 `0x1736…2Ef256`，旧交易所地址和 TRC20 均已停用。只维护 USDT 实例，保留支付宝及全局充值规则。固定 1 USDT 兑 6.7 元，网关存储反向汇率。变更前核对在途订单，变更后验收新单地址、查单、扫链及已停用网络不可选。
- 网关后台仅可经 SSH 回环转发访问。禁止提交运行目录、备份、密码、商户密钥、完整支付链接或查单参数。只需要公开收款地址。不得以真实转账、标记支付成功或修改余额代替无资金验收。

## 快速开发与本地蓝绿上线工作流

适用于用户明确要求本地快速验收、跳过 GitHub CI 和版本/tag 发布的任务。跳过 CI 不等于跳过测试、迁移审查或蓝绿安全门禁；未获此授权时仍走正常 CI/发布流程。本节总结操作流程，不新增或延长旧槽强退授权。

### 1. 固定范围和源码

- 先检查分支、`git status`、本地与 GitHub 主线及实际生产提交；生产镜像可能先于代码归档，不能用 tag、槽位颜色或本文历史实例 ID 推断当前状态。
- 仅修改、暂存本任务文件或对应变更块，保留其他任务的脏改动和暂存状态，禁止 `git add .`、整文件覆盖其他人的修改或重置工作区。
- 修复、定向回归和二开历史记录一起形成固定功能提交；采用中文提交信息并保留 `[skip ci]`。不更新版本文件、Git tag 或发布镜像 tag，也不触发远程发布工作流。
- 从固定提交创建工作目录内的独立干净源码副本进行验收和构建，不能直接打包夹带其他任务改动的工作区。所有本地临时文件、测试数据、缓存和日志放在工作目录内的本任务目录。

### 2. 本地验收替代 CI

- 必须生成固定提交对应的五类验收证据：`backend`、`database`、`race`、`frontend`、`bluegreen`；每项保存实际命令、源码 SHA、退出码和原始日志 SHA-256。跳过的测试单独记录，不计为通过；失败日志保留，修正环境后重跑，不降低断言或伪造成功。
- `backend`：先跑问题回归，再按影响范围覆盖 repository、service、handler、routes 等相关包；涉及共享调度、扣费或请求转发时扩大包级回归。
- `database`：使用工作目录内独立测试环境的真实 PostgreSQL/Redis，版本满足仓库要求，验证迁移、关联查询、并发计数或权限隔离等本次风险；不得把生产库当测试库。
- `race`：对修改的并发、锁、租约和后台恢复路径执行定向竞态测试，必要时重复运行；不把普通单元测试等同于竞态验证。
- `frontend`：执行类型检查、相关测试、lint 和受影响产物构建；页面改动补桌面/手机及实际交互验证。只有源码、依赖和构建条件均可核验一致时才复用前端产物，并记录复用依据。
- `bluegreen`：覆盖 `deploy/tests/blue-green-local-test.py`、`blue-green-evidence-test.py`、`blue-green-preflight-test.py`、`blue-green-test.py`、`blue-green-force-integration.py`，并用本次二进制执行 `blue-green-integration.py` 的真实 HTTP/SSE/WS 切流和用量核对。涉及跨槽账号关联时额外验证请求 ID、用量归属及普通用户接口隐私，不能只测单实例。
- Windows 挂载目录不支持 Unix socket/Unix 权限时，在工作目录内经核验为空的专用目录使用 Linux 文件系统或 tmpfs 重跑同一提交；只清理本任务资源，不停止其他任务容器，不改测试以适配错误环境。

### 3. 构建与发布清单

- 使用仓库要求的工具链构建目标平台镜像；Go 二进制 `vcs.revision` 和镜像 `org.opencontainers.image.revision` 必须等于已验收 SHA，`vcs.modified=false`。代码或构建输入变化后重新验收对应产物，不能沿用旧证据冒充新提交。
- 以不可变本地镜像 ID `sha256:...` 发布，导出镜像归档并计算摘要。通过 `deploy/blue-green/evidence.py --mode local` 生成 `release.json`，设置 `validation_mode=local`、`ci=not_run`、`security=not_run`，附上述五类 `local_validation`；不得填写虚假的 CI/Security 成功。
- `compatible_from` 必须来自当前活动实例的实际 SHA；迁移仅允许经审查的 `none` 或兼容 `expand`，保留迁移保护清单和回滚边界。活动基线变化时重新核对，不手改 SHA 绕过门禁。
- 将镜像、清单、验收日志和同一固定提交的完整发布器文件放入服务器本次专用目录 `blue-green/releases/local-<短SHA>-<日期或唯一后缀>`；加载后重新核对归档摘要、镜像 ID、revision 和验收摘要。不要覆盖其他发布目录或复用历史任务的硬编码脚本参数。

### 4. 生产预检与旧槽回收

- 只连接本次任务需要的生产服务器。先只读核对 `blue-green/state.json`、实际容器及实例 ID、活动/待退役槽、HTTP/SSE/WS、后台和待入库用量、会话租约、双入口健康及数据库/内存余量。
- 任何停止、回收或发布前，执行下文数据安全核验；记录 `.env`、`data/config.yaml`、两份 Compose 和生产 bind mount 的基线。保留既有资源、共享密钥、用户串行扣费、5 秒 usage task 与 3600 秒通用响应头超时，不为赶进度修改生产参数。
- 蓝绿必须使用已验收发布器及其发布锁、身份和迁移检查；禁止用普通 `docker compose up -d` 替代应用蓝绿切流，禁止删除正在服务的容器腾槽。本文静态版本、单实例容器名和端口只作历史基线，以实际状态为准。
- 示例中的 `RELEASE_DIR` 必须替换为本次已上传并校验的发布目录，后续命令均在部署目录执行：

```bash
cd /root/proj/sub2api/deploy
RELEASE_DIR='/root/proj/sub2api/deploy/blue-green/releases/<本次发布目录>'
python3 "$RELEASE_DIR/deploy.py" --directory "$PWD" --snapshot
```

- 有遗留 `pending` 时先处理旧槽，确认退役完成、`pending` 清空且状态为 `stable` 后才复用槽位。没有正在恢复的强退操作时，可先用 `--retire-pending --window 0` 尝试自然回收；未排空就保留当前业务流量。
- `--window 120` 只是短期观察窗口；没有 `--force-after-window` 时，超时只留下 `drain_pending`。本地发布命令结束后不会自动继续等一小时再强退，不能假定跳过 CI 后仍有工作流负责回收。
- 遗留旧槽超时且未自动退出时，核对本次授权是否明确覆盖当前非活动旧实例；未覆盖则先向用户说明在途请求风险并取得授权。已消耗的一次性授权不复用，也不自动覆盖本次切流后形成的新旧槽；获授权后使用：

```bash
python3 "$RELEASE_DIR/deploy.py" --directory "$PWD" \
  --retire-pending --window 3600 --force-after-window
```

- 一小时按发布器保存的原排空起始时间累计；已超时不重新计一小时。缺少起始时间、实例/容器身份不符或活动双入口不健康时停止，禁止修改状态文件伪造超时，也不得直接 `docker kill`、`docker rm -f`、批量清空 Redis 或强杀 Nginx 旧 worker。
- 强退可能中断旧请求及用量收尾，记录退役前工作计数、授权目标、退出码、OOM、用量丢弃/强制 shutdown 日志、`clean_exit`、`usage_loss_unknown` 和归属清理结果。退出 137、非 OOM 或健康探针零错误均不能证明无损。
- 若停机后的归属清理超时并留下 `force_retiring`/游标，保留首轮失败证据，复核同一已停止旧实例及活动槽健康后，使用同一已验收发布器和同一退役命令续跑。由发布器恢复游标及安全检查，未完成清理、旧代理 worker 退出和槽位释放前不启动新候选。

### 5. 蓝绿切流与上线复核

- 保持旧活动槽和既有长连接运行，在空闲槽启动候选；由发布器执行候选 ready、合成流、资源和迁移检查，再原子切换 API/direct 共用 upstream。正常发布示例不携带强退参数，避免把只针对发布前遗留槽的授权扩大到刚切流的旧活动槽：

```bash
python3 "$RELEASE_DIR/deploy.py" --directory "$PWD" \
  --release "$RELEASE_DIR/release.json" --window 120
```

- 发布前后持续观察 API/direct 两个入口，复核实际活动实例、镜像和源码 SHA、ready/health、业务错误、真实用量及目标功能；页面更新还要确认前端产物已更新，浏览器旧缓存不等于后端未上线。未获授权不额外发起收费检测。
- 再次比较配置摘要、Compose 和生产挂载，确认没有非预期变更。`drain_pending` 表示新版本可能已上线但旧槽尚未退役，分别报告两种状态，不把发布命令退出 0 当作全部回收完成。
- 上线异常时只在原实例仍保留且迁移兼容门禁允许的情况下走发布器 `--rollback`；不能重启已退役旧镜像、回退生产数据库或仅改 DNS 冒充安全回滚。
- 清理本任务的本地测试资源，保留发布清单、状态快照、首轮/恢复日志、双入口观察和校验摘要；运维文档使用北京时间，明确采样窗口、残余旧槽及用量完整性风险，不把短期验证描述为峰值压测或绝对无中断。

### 6. 代码合入主线才算收尾

- 发布完成后补齐 `docs/operations/` 的实际结果及二开历史记录，并单独提交上线记录；发布成功不能代替代码归档，禁止把最终功能和上线记录只留在本地功能分支。
- 完成本轮必须将功能提交及验收/上线记录合入本地 `main` 并推送 GitHub `main`，沿用 `[skip ci]`，不因此创建 tag 或再次发布。优先快进；主线有新提交则先合并并验证冲突，不强制推送，不静默丢弃任一侧改动。
- 合入时保留固定发布 SHA 的提交身份及可追溯关系；若合并产生新的功能代码，不把此前镜像宣称为已包含它，按影响重新验收。其他任务的未提交变更继续留在原工作区，不纳入归档。
- 推送后通过 `git ls-remote` 或 GitHub API 实时核对本地 `main` 与远端主线 SHA，不能只看缓存的 `origin/main`；使用 `D:\project\github_token.sh` 中的 GitHub token，不将凭据写入日志、文档或永久 Git 配置。
- 最终交付同时说明：已上线源码 SHA/镜像 ID、本地与 GitHub 主线 SHA、验收结果、旧槽状态、授权消耗及剩余风险。未推送或未合入时不得宣布整轮完成。

参考已执行记录：`docs/operations/2026-11-28-model-quality-svg-privacy.md`、`docs/operations/2026-11-28-wait-queue-recovery.md`。只复用流程，不直接照搬历史实例、提交、镜像和授权。

## 生产 Sub2API 服务器

- 新生产机：`root@216.152.153.86 -p 22748`，运维和 GitHub 使用 SSH 密钥登录；用户明确要求继续允许 root 密码登录。22 端口已关闭。
- 旧服务器1：`root@152.53.115.95 -p 22748`，自北京时间 2026-09-14 03:19:55 起仅保留 Nginx 固定 IP 转发，应用和数据库已停用，Docker 与业务定时任务禁止自动启动。
- 旧机至少保留到北京时间 2026-09-21 03:19:55，并在连续48小时无有效业务流量后征得用户同意再退役。不得自行启动旧应用/旧库、删除旧数据或关闭旧机。
- 新机已开始写入，禁止仅修改 DNS 或启动旧库回退；完整回迁必须先反向同步并重新核验。
- 本次迁移记录：`docs/operations/2026-09-14-server-migration.md`。
- 部署目录：`/root/proj/sub2api/deploy`。
- 活动 Compose 文件：`/root/proj/sub2api/deploy/docker-compose.yml`。
- 该服务器上的 `docker-compose.yml` 必须与 `docker-compose.sub2api.yml` 保持完全一致。
- 生产操作禁止使用 `docker-compose.local.yml`、`docker-compose.standalone.yml` 或 `docker-compose.dev.yml`。
- 除非有明确理由，否则必须从部署目录执行 Docker 命令：

```bash
cd /root/proj/sub2api/deploy
docker compose -f docker-compose.yml ps
docker compose -f docker-compose.yml up -d
```

## 旧槽回收授权历史

以下为实例级历史授权和消耗记录，不是后续发布的长期强退许可；新任务按上面的流程确认当前目标和有效授权。

- 2026-11-28 用户明确授权：下次本地构建并更新生产时，如遗留旧槽尚未排空且未触发超时强制退出，允许强制退役该旧槽，释放槽位继续蓝绿发布，无需再次询问。
- 执行前核验实际活动槽健康、API/direct 双入口、待退役实例身份、生产 bind mount 和两份 Compose 一致性；不得仅凭槽位颜色判断对象。
- 使用既有发布器的 `--retire-pending --window 3600 --force-after-window`，按已记录的排空起始时间累计一小时；已经超时则进入强制退役流程。不得直接删除活动容器或绕过发布器的身份和清理检查。
- 强退可能中断旧请求与用量收尾，必须保留退出码、OOM、用量完整性及归属清理结果；本授权限下次更新前的遗留槽回收，不改变发布器的默认参数。
- 此次授权已于北京时间2026-11-28 11:53执行：遗留蓝槽实例if7cd880840f8470ea78de0986e845e90已退役，退出137、非OOM，用量完整性未知；证据见docs/operations/2026-11-28-model-quality-improvements.md。本授权已消耗，不适用于本轮切流后形成的旧绿槽或未来更新。
- 用户随后针对SVG适配与账号隐私发布单独授权回收遗留绿槽。该授权已于北京时间2026-11-28 15:01:03执行完毕：实例i8938fd547cb340ce8507519597487654退出137、非OOM、用量完整性未知，归属清理从保存游标恢复后完成，共清理581条；活动蓝槽及API/direct双入口保持健康。证据见docs/operations/2026-11-28-model-quality-svg-privacy.md。
- 此次追加授权也已消耗，仅覆盖上述遗留绿槽，不包含15:01:28切流后形成的旧蓝槽i53989889673a4d11bd960a13acbb21da；该旧蓝槽仅自然排空，不能据此再次强退或扩大未来授权。
- 2026-11-28用户针对等待计数泄漏修复另行明确授权“可以强制退出当前旧的槽”。20:51核验当前活动绿槽为id9591a1ee6cf4bc5abc8664f76241391，指定遗留蓝槽为i53989889673a4d11bd960a13acbb21da。本次独立授权仅覆盖该遗留蓝槽，仍经既有发布器累计一小时排空窗口、身份和数据安全检查；不覆盖此次切流后形成的旧绿槽。执行结果记录在docs/operations/2026-11-28-wait-queue-recovery.md。
- 本次等待计数修复授权已于北京时间2026-11-28 21:37:06执行完毕：上述旧蓝实例退出137、非OOM，用量完整性未知，53条归属清理完成。21:38:31已切流至新蓝icd96c75198b14c2ab7a976c51333449c；旧绿id9591a1ee6cf4bc5abc8664f76241391仅自然排空。本授权已消耗，不得用于强退该旧绿槽或未来实例。
- 2026-11-29 用户针对使用记录秒级查询与跳页发布明确回复“授权，继续”，仅授权强退遗留旧绿实例 `id9591a1ee6cf4bc5abc8664f76241391`。12:50核验活动蓝实例仍为 `icd96c75198b14c2ab7a976c51333449c`，目标容器及双入口、配置、生产挂载一致；通过既有发布器按原排空起始时间累计一小时执行。12:55:36完成退役，退出137、非OOM、用量完整性未知，归属清理首次超时后从保存游标恢复，共清理144条。
- 上述授权已消耗。12:56:15切流至新绿 `i94625b7b6b54493da0429b6dbfd867cd`，旧蓝 `icd96c75198b14c2ab7a976c51333449c` 仅自然排空；本授权不覆盖该旧蓝或未来实例。证据见 `docs/operations/2026-11-29-usage-query-precision.md`。
- 2026-11-29 用户在正式发布准备后，对强退当前旧蓝可能中断旧请求及用量收尾的确认回复“授权”。本次独立授权仅覆盖旧蓝实例 `icd96c75198b14c2ab7a976c51333449c`、容器 `cd75c9847adf483993cf3a6f4c64ae3b2f4909650c7081688567a833ebabddf9`，不包含活动绿槽、未来实例或再次发布。
- 本次旧蓝授权已于北京时间2026-11-29 15:16:38执行完毕并消耗：通过既有发布器按原排空起始时间累计一小时强退，退出137、非OOM、用量完整性未知，归属清理322条；旧容器、socket、18080端口、存活租约及旧代理worker均已释放，状态stable、pending为空。活动绿实例 `i94625b7b6b54493da0429b6dbfd867cd` 及API/direct双入口保持健康，本次未切流、未重新部署。证据见 `docs/operations/2026-11-29-release-preparation.md`；不得再次复用本次授权。

- 2026-12-17 用户针对 v0.1.279 启用代理明确授权退役旧绿实例 `i6488b29c63f148338f486de633def7d7`，容器 `7c01da95db7fd6cd06439d1df6805ceea886604a8bc01fd4f4acde04caa1fe84`，并确认无需继续等待最后一个 HTTP 请求。授权仅限该实例。
- 北京时间 2026-12-17 14:24:19 原发布器完成强退并解除迁移 254 的代理创建保护。旧容器退出码 137，非 OOM，最后一个请求可能中断，用量完整性未知。已清理 306 条归属，状态为 `stable`，无待退役实例。该授权已消耗，不覆盖活动蓝槽 `ic8b9f5fe66c54faa87222f0c04d567df` 或后续实例。详见 `docs/operations/2026-12-17-v0.1.279-release.md`。

- 2026-12-17 用户明确授权强制退役 v0.1.280 切流后的旧蓝实例 `ic8b9f5fe66c54faa87222f0c04d567df`，容器 `473520856dadd6e63f3b7b085d8c7f83643dcb9b58364c53c288b9a13b705960`。本次授权仅限该实例。
- 北京时间 20:06:27 原发布器完成退役，清理 4054 条归属。旧容器退出码 137，非 OOM，退役前仍有 HTTP 16、SSE 11，旧请求可能中断，用量完整性未知。20:06:28 迁移 255 计价保护自动解除，状态为 `stable`，无待退役实例。授权已消耗，不覆盖活动绿槽 `idca242d77fcc4d88b6c6c1151c5c2c11` 或后续实例。详见 `docs/operations/2026-12-17-reseller-group-costs.md`。

- 2026-12-26 本轮 tag 自动蓝绿发布的超时退役授权已消耗，仅用于 v0.1.289 切流后的旧蓝实例 `i60d3c82570a74423bce82cb494f36939`、容器 `a549e12eac8412be022e649222b748e18d7fd648e3b216af527024586d6deb75`。05:26:22 原发布器按一小时排空窗口启动强退，05:28:09 完成并清理 1,009 条归属，状态 `stable`、无待退役实例。退出前 HTTP 4、SSE 0、会话租约 1,026，容器退出 137、非 OOM，用量完整性未知。本授权不覆盖活动绿实例 `i6d665fb5fc2d49d9984ea271b683c7c3` 或未来发布。详见 `docs/operations/2026-12-26-v0.1.289-usage-image-8k-blue-green.md`。

- 2026-12-28 用户授权 v0.1.290 切流后仅对旧绿实例 `i6d665fb5fc2d49d9984ea271b683c7c3` 超时强退一次，容器为 `fd9df953d5b752e2725239d48683b34324059c8e89748db409f1a213de74b757`。10:57:34 按一小时排空窗口开始强退，10:59:11 完成退役并清理 2,392 条归属，活动蓝实例 `i3c07800e5a5f4a71a22e988c1d56d64b` 保持健康，状态 `stable`、无待退役实例。旧容器退出 137、非 OOM，退役前 HTTP 7、SSE 5，`usage_loss_unknown=true`。该授权已消耗，不覆盖活动蓝实例或后续发布。详见 `docs/operations/2026-12-28-v0.1.290-upstream-0.2.33-blue-green.md`。

- 2026-12-29 用户授权 v0.1.292 自动蓝绿切流满一小时后，仅对旧绿实例 `idc499931f0e54436b913f7e120507b09`、容器 `c0aae86c9553a7cd4017f5e8b698c054e90383316d0c7520cca35e947b2fe812` 强制退役一次。北京时间 16:55:09 原发布器开始执行，授权已消耗。退役前仍有 HTTP 46、SSE 40，退出码 137，非 OOM，用量完整性未知。17:38:48 归属清理从保存的游标恢复完成，共清理 12,437 条，状态 `stable`，无待退役实例。本授权不覆盖活动蓝实例 `iedf628d1db67430d9935fb94db0d352c` 或后续发布。详见 `docs/operations/2026-12-29-v0.1.292-claude-compaction-billing.md`。

- 2026-12-30 用户授权 v0.1.293 标签自动蓝绿部署，排空一小时后的强制退役仅覆盖旧蓝实例 `iedf628d1db67430d9935fb94db0d352c`、容器 `b58104b5d8709afb3004973b02377e5e6ad1f98334b1450329af47d8c3971324`。北京时间 05:21:42 原发布器开始执行，授权已消耗。退役前 HTTP、SSE 和用量任务计数均为 0，仍有 594 条会话租约。旧容器退出 137，非 OOM，用量完整性未知。05:23:08 清理 582 条旧归属后恢复 `stable`，无待退役实例。退役期间有 15 条会话归属 502。本授权不覆盖活动绿实例 `i913087f73a434f5ea8f6df7e23f6a1c4` 或后续发布。详见 `docs/operations/2026-12-30-v0.1.293-header-override-blue-green.md`。

- 2026-12-31 用户授权 v0.1.294 标签自动蓝绿切流满一小时后，仅强制退役旧绿实例 `i913087f73a434f5ea8f6df7e23f6a1c4`、容器 `9561cd167a099a8bb9d1b4520c3435fad9cf8596e706b036107b31660ef5ba8f` 一次。北京时间 23:46:31 原发布器启动强退，授权已消耗。退役前 HTTP 1、SSE 0、会话租约 1,526，旧容器退出 137、非 OOM，用量完整性未知。23:47:56 清理 1,486 条旧归属后恢复 `stable`，无待退役实例。退役期间有 16 条会话归属 502，涉及 4 位用户。本授权不覆盖活动蓝实例 `ia4cb96e662f5443eb4f541a30599db98` 或后续发布。详见 `docs/operations/2026-12-31-v0.1.294-kimi-chat-usage-blue-green.md`。

## 数据安全

- 生产数据保存在以下 bind mount 本地目录：
  - `/root/proj/sub2api/deploy/data`
  - `/root/proj/sub2api/deploy/postgres_data`
  - `/root/proj/sub2api/deploy/redis_data`
- 活动 PostgreSQL 容器必须挂载：

```text
/root/proj/sub2api/deploy/postgres_data -> /var/lib/postgresql/data
```

- 活动应用容器必须挂载：

```text
/root/proj/sub2api/deploy/data -> /app/data
```

- 禁止将生产环境切换到 `deploy_postgres_data`、`deploy_sub2api_data` 或 `deploy_redis_data` 等 Docker 命名卷。
- 执行任何远程重启或清理前，必须核验。双槽环境的 `ACTIVE_CONTAINER` 和 `ACTIVE_PORT` 必须从发布器状态及实际容器确认，不能默认 `sub2api` 或 `18080`；所有仍运行的应用槽也要核对数据挂载：

```bash
docker compose -f /root/proj/sub2api/deploy/docker-compose.yml ps
docker inspect sub2api-postgres --format '{{range .Mounts}}{{.Source}} -> {{.Destination}}{{println}}{{end}}'
docker inspect "${ACTIVE_CONTAINER:?先确认实际活动应用容器名}" --format '{{range .Mounts}}{{.Source}} -> {{.Destination}}{{println}}{{end}}'
curl -fsS "http://127.0.0.1:${ACTIVE_PORT:?先确认实际活动端口}/health"
```

## 当前运行基线

- 应用镜像由 `.env` 控制：
  - `SUB2API_IMAGE=saviour2411/sub2api`
  - `SUB2API_TAG=0.1.233`
- 应用只允许暴露在本机回环地址：
  - `BIND_HOST=127.0.0.1`
  - `SERVER_PORT=18080`
- 业务明确要求允许 HTTP upstream：
  - `SECURITY_URL_ALLOWLIST_ENABLED=false`
  - `SECURITY_URL_ALLOWLIST_ALLOW_INSECURE_HTTP=true`
  - `SECURITY_URL_ALLOWLIST_ALLOW_PRIVATE_HOSTS=true`

## 当前生产请求超时

- 新生产机的持久化配置文件：`/root/proj/sub2api/deploy/data/config.yaml`。
- 必须保留 `gateway.response_header_timeout: 3600`，将通用上游响应头等待上限设为 1 小时；后端及通用示例默认仍为 600 秒。
- 此参数不是分组专属，也不代表请求总时长或流式传输总时长；OpenAI/Codex、Grok 的独立响应头超时保持原值。
- 当前 Compose 未透传 `GATEWAY_RESPONSE_HEADER_TIMEOUT`，不能仅修改 `.env` 并假定生效；现有配置通过 `/app/data/config.yaml` 持久化读取。
- 修改该配置需要重启应用；应用仅有 5 秒优雅退出等待，执行前必须考虑正在处理的长请求并完成既有生产安全核验。
- 不得把响应头超时与 `GATEWAY_USAGE_RECORD_TASK_TIMEOUT_SECONDS=5` 混淆；后者必须继续保持 5 秒。

## 当前生产性能参数

- 新生产主机为 128 物理核心、256 逻辑 CPU、约 251.668 GiB 内存。2026-09-14 经用户授权，按逻辑 CPU 数、总内存比例调整资源，并完成系统升级及新内核重启。执行记录见 `docs/operations/2026-09-14-production-resource-update.md`。实例专用 `.env` 必须与以下参数保持一致：
  - `GOMAXPROCS=256`
  - `GOMEMLIMIT=216181080064B`
  - `DATABASE_MAX_OPEN_CONNS=512`
  - `DATABASE_MAX_IDLE_CONNS=32`
  - `GATEWAY_MAX_CONNS_PER_HOST=2048`
  - `GATEWAY_MAX_IDLE_CONNS=2048`
  - `GATEWAY_MAX_IDLE_CONNS_PER_HOST=256`
  - `GATEWAY_USAGE_RECORD_WORKER_COUNT=64`
  - `GATEWAY_USAGE_RECORD_QUEUE_SIZE=16384`
  - `GATEWAY_USAGE_RECORD_TASK_TIMEOUT_SECONDS=5`
  - `GATEWAY_USAGE_RECORD_AUTO_SCALE_ENABLED=false`
  - `POSTGRES_MAX_CONNECTIONS=600`
  - `POSTGRES_SHM_SIZE=2g`
  - `POSTGRES_SHARED_BUFFERS=64426MB`
  - `POSTGRES_EFFECTIVE_CACHE_SIZE=128853MB`
  - `POSTGRES_MAINTENANCE_WORK_MEM=128MB`
  - `POSTGRES_MAX_PARALLEL_WORKERS=4`
  - `POSTGRES_MAX_PARALLEL_WORKERS_PER_GATHER=2`
  - `DOCKER_LOG_MAX_SIZE=100m`
  - `DOCKER_LOG_MAX_FILE=3`
- 当前连接池512为用户明确授权按逻辑 CPU 数两倍设置，数据库上限600保留管理及后台余量；不得仅为了匹配 worker 数量继续扩池。
- Go 80%软内存限制与 PostgreSQL 25%缓存预算合计超过物理内存，极端负载仍有 OOM 风险，已明确告知用户；不得将其描述为硬内存上限或经过峰值压力验证的安全预算。
- Nginx master 的 systemd 文件限制为 `65535:524288`；Redis `vm.overcommit_memory=1`；Fail2ban 封禁1小时。BBR/CAKE由用户配置，后续不得无故覆盖。
- 必须保留按用户串行扣费和 5 秒 usage task 超时；这两项用于保护数据库连接，不限制请求入口并发。
