# Cirro V2 第六阶段（Phase 6）收敛修复执行规格

> **文档状态**：Phase 6 初版已实施（干净环境 CI、第一代 19/19、第二代 6/6 与第三代 9/10 冻结基线通过），经第四代独立复验与深度终审后转入终局第七阶段收敛与自审自查（详见 [08-phase7-final-convergence-plan.md](./08-phase7-final-convergence-plan.md)）  
> **前置规格**：[06-phase5-convergence-plan.md](./06-phase5-convergence-plan.md)  
> **编制日期**：2027-01-02  
> **审查来源**：
> 1. GPT 第五阶段独立复验报告：`C:/Users/moo/.codex/visualizations/2027/01/01/01a2d17c-4e96-7940-a1c8-b2635cf72c32/p5-1798821591229/Phase5-recheck.md` 及第三代证据包 `Cirro-phase5-recheck.zip`（干净环境 CI、第一代 `19/19`、第二代 `6/6` 全绿；新增 10 个末级场景中 8 失败 / 2 正常对照通过，按根因归为 3 个 P0、3 个 P1 及 2 项容器**静态代码审查风险（无 Docker Daemon 实机复验）**，全部经二次源码核验 **0 误报**）。
> 2. 二次全库深度源码审计新增发现：6 个 P0 级严重缺陷或 Phase 5 新引入回归（含 `cfgMu` 写锁等待时递归 `RLock` 死锁、MediaWarp 并发引用计数永不归零泄漏、STRM 盲写归属劫持外部文件、光鸭 `RemoveByID` 漏等异步任务、裸 `httpClient` + `streamHTTPClient` 放行内网 SSRF 与 `169.254.0.0/16`、本地大文件清源 20s 硬超时易失败与非原子还原竞态）及 9 组 P1 缺口。  
> **追踪条目**：`R6-01` ~ `R6-22`（共 22 项），拆分 3 个批次、8 张可执行任务卡（`T6.1` ~ `T6.8`）。

> [!CAUTION]
> **上线警戒**：在第六阶段（`T6.1` ~ `T6.8`）全部收敛并通过三代证据包全绿门禁前，**严禁**开启无人值守自动清源（`GlobalCleanup`）与订阅洗版清理（`AllowUpgrade`）。尤其在完成 `T6.3` 前，即便关闭 `GlobalCleanup`，OpenList/WebDAV 上传失败后的补偿回滚删除依然可能误删并发写入者文件。

---

## 一、给执行会话的施工纪律

1. **按批次串行推进**：严格遵循 `P6.1 → P6.2 → P6.3` 顺序施工。每完成一个批次，跑通全量 `go vet -mod=readonly ./...`、全包 `-race` 测试与对应专项测试，确认零回归后再进入下一批次。
2. **严格 TDD**：每张任务卡先补充能稳定复现缺陷的失败测试，再实施最小且完备的修复，最后确认转绿。
3. **禁止弱化测试与显式契约迁移边界**：
   - 历史三代外部 ZIP 证据包保持**只读冻结**，严禁修改其文件与哈希；
   - 凡因安全契约升级导致既有测试与新安全目标直接冲突的，本阶段**仅限显式列明的 3 处**按文档指定的契约迁移方案处理：① `T6.3` OpenList 重命名协议与第三代 `proof_engine_test.go/valid`；② `T6.3` `internal/slots/storage/phase5_storage_test.go:41-75` 的 WebDAV 回滚断言（以及 `pickOpenListHash` 签名适配）；③ `T6.6` `internal/sub/phase2_remediation_test.go:174-194` 两轮缺失确认迁移。**严禁在生产代码中为迁就旧测试夹具而增加弱化安全的特判分支**；
   - 保留当前工作区第五阶段有效改动，在原地收敛纠偏，禁止盲目 `git checkout` 丢弃改动。
4. **Fail-Closed 纪律**：凡涉及物理删除、远端补偿回滚、覆盖写入、清理核验、STRM 归属登记、订阅作品身份匹配、盘库回退与外联/SSRF 校验，遇到错误、未知状态、截断、非法业务响应、摘要不可比或无法证明对象归属/一致性时一律**拦截并保留原数据**，绝不 fail-open。

---

## 二、全局问题总览与编号映射表（22 项）

| ID | 来源 | 级别 | 模块 | 核心缺陷摘要 | 关键代码位置 | 任务卡 |
| --- | --- | --- | --- | --- | --- | --- |
| `R6-01` | GPT P0-01 + 同构深化 | P0 | 上传/清源 | OpenList 事后 `Stat` 回查建立目标身份；`workflow_v2.go` 与兼容路径硬编码 `TargetHashAlg="etag"`、从未比对目标内容与上传流摘要；`runner.go` 允许无内容摘要仅凭 `TargetFileID` 放行删源 | `internal/slots/storage/remote.go:461-478, 683-696`, `internal/engine/workflow_v2.go:539-564`, `internal/engine/runner.go:1280-1305, 2505-2519` | T6.1 |
| `R6-02` | 二次深审 | P0/P1 | 写入/源绑定 | 上传前算源哈希未与 `OpenRead` 句柄做 `os.SameFile` 绑定（上传期 TOCTOU）；本地目标清源直接把源哈希当作 `TargetHash`；`LocalDriver.WriteStream` 锁外调用 `Stat`；`pan123`/`guangya` 对 `*os.File` 先算哈希再分片读缺上传字节数/ETag 复核 | `internal/engine/workflow_v2.go:437, 541-543`, `internal/engine/runner.go:1182, 1282-1284`, `internal/slots/storage/local.go:514-516`, `internal/slots/storage/providers/pan123/upload.go:123-131, 205-250`, `internal/slots/storage/providers/guangya/upload.go:228-295, 530-585` | T6.1 |
| `R6-03` | GPT P0-02 + 深化 | P0 | 洗版快照 | `enqueueUpgradeCleanups` 对新文件重新 `Stat` 直接覆盖已有选片 `FileID`/`Size`（含 0 字节），`openStorage`/`Stat`/本地哈希失败仍静默入队、丢弃入队 error 且未填 `OldHashAlg`；消费端对 `ref.Size==0` 或 `-1` 放行删旧；跨轮合并污染 `Size=0` 及残留旧 `target_file_id` | `internal/sub/engine.go:1120-1163`, `internal/engine/runner.go:2005-2034, 2104-2130`, `internal/store/subscriptions.go:1322-1324, 1395-1410` | T6.2 |
| `R6-04` | 二次深审 | P0 | 本地伪ID | `LocalDriver.Stat` 仍返回纯路径哈希 `sha1(normRel)[:8]`，旧文件 `LandedSize==0` 时被同名新文件替换仍可通过 `oi.FileID` 比对导致误删；本地新替代文件消费端缺 `Lstat` 软链拦截与强制哈希校验 | `internal/slots/storage/local.go:180, 360-372`, `internal/sub/engine.go:1084-1097`, `internal/engine/runner.go:2020, 2155` | T6.2 |
| `R6-05` | 二次深审 | P1 | 洗版入口 | 离线洗版 Priority 2 未实现入库前目录快照差分；分享过滤显式集号/单视频分支仍用包级 `candPrio` 而非单文件 `choice` 判可升级；秒传/分享目录超 2000 截断时过度依赖 `afterMap[ep]` | `internal/sub/engine.go:2357-2394, 2593-2650, 2802-2868, 3862-3896` | T6.2 |
| `R6-06` | GPT P0-03 | P0 | 失败回滚 | OpenList 与 WebDAV 上传失败（`ShortErr`/`CheckExactEOF`）按上传前 `os.ErrNotExist` 直接对最终路径发 `Remove`，误删并发写入者文件（独立于 `GlobalCleanup`） | `internal/slots/storage/remote.go:629-681, 1195-1224` | T6.3 |
| `R6-07` | 二次深审 | P0/P1 | 覆盖保护 | OpenList/WebDAV `overwrite=true` 直接 `PUT` 最终路径，截断/超长流失败已破坏原有完好目标；OpenList `overwrite=false` 无原子互斥保护；`pan123` `overwrite=false` 并发 `"duplicate": 1` 静默改名副本却返回原 `cleanRel` | `internal/slots/storage/remote.go:598-682, 1191-1225`, `internal/slots/storage/providers/pan123/upload.go:108-115, 159-184` | T6.3 |
| `R6-08` | GPT P1-01 + 同构深化 | P1 | 响应校验 | OpenList `WriteStream` 与 `postJSON(out==nil)`（覆盖 `Mkdir`/`Rename`/`Move`/`Remove`）对 HTTP 200 HTML 错误页、空体及 `{}` 均判成功；`guangya` `postOpenAPI` 对无 `code` 合法风控 JSON 未拦截 | `internal/slots/storage/remote.go:313-320, 664-675`, `internal/slots/storage/providers/guangya/client.go:580-591` | T6.4 |
| `R6-09` | 二次深审 | P0 | 假删除 | `guangya.Driver.RemoveByID` 遗漏调用 `g.waitTaskDone(ctx, out.Data.TaskID)`，后端异步删除失败仍判 `deleted` 假删除；`pan123` OpenAPI 分支漏调 `deleteFileMeta` | `internal/slots/storage/providers/guangya/driver.go:542-575`, `internal/slots/storage/providers/pan123/openapi.go:1022` | T6.4 |
| `R6-10` | GPT P1-02 + 同构深化 | P1 | 清理异常 | `verifyOneCleanupItem` 进入 `deleting` 后（含 `sub_upgrade` 与本地清源）发生 panic，`defer recover()` 仅做 `verifying -> blocked` 致 DB 滞留 `deleting`；删后空父目录清理 panic 误覆写返回值为 `deleted=false, blocked=true` | `internal/engine/runner.go:1901-1908, 2285-2306, 2526-2538` | T6.4 |
| `R6-11` | 二次深审 | P0 | 超时/还原 | 整条清理写死 20s 硬超时，大文件在低吞吐磁盘上多次全文件 SHA-256 易超时失败；`quarantineAndVerifyDeleteLocal` 未区分 `isCtxCancelled`（重算超时误报 TOCTOU 永久 `blocked`）、`restore()` 非原子 `Lstat+Rename` 在 POSIX 上可覆盖新文件、`:138` 未判 `expectedSize>=0`；未到期退回 `ready` 需保留公开返回 `(0, 1)` 兼容口径并校准内部状态语义；`WaitActiveCleanups` 超时堆积 goroutine | `internal/engine/runner.go:118-149, 1872, 1945-1947, 2416-2418, 2653-2674` | T6.4 |
| `R6-12` | Phase 5 新引入回归 | P0 | 并发死锁 | 订阅引擎 `cfgMu` 存在写锁等待（如并发调用 `SetProviders`/`RegisterProvider`/`SetNotifier`）时，同 goroutine 递归 `RLock()` 会触发永久死锁；`sub/engine.go` 多处链式调用 `e.getRegistry()` 存在并发替换竞态 | `internal/sub/magnet_activity.go:838-840`, `internal/sub/engine.go:196-202, 258-259, 3195-3209, 4266-4295, 4470-4487` | T6.5 |
| `R6-13` | Phase 5 新引入回归 | P0 | 内存泄漏 | MediaWarp `activeSFKeys`/`activeRedir` 在 `singleflight.Do`/`DoChan` 外部递增、仅在领导者回调内部 `defer untrack()`，并发 Range 请求导致引用计数永不归零、无界泄漏 | `internal/mediawarp/mediawarp.go:1146-1149, 3015-3018` | T6.5 |
| `R6-14` | Phase 5 新引入回归 | P0 | STRM 归属 | STRM 跳过已有文件时盲写 `file_states`（`STRM_SYNCED`），劫持外部/手工 `.strm` 归属并击穿 `no_history` 保护导致后续源端移除时误删 | `internal/engine/strm.go:1627-1669, 1740-1748` | T6.5 |
| `R6-15` | Phase 5 新引入回归 | P1 | 设置/鉴权 | `handleSettings` 中 `SyncExtZhAIFallback` 失败提前 `return 500`，跳过 `clearSessions()`、首次开鉴权 `SetCookie`、`ResetProviderStates()` 与 `Scheduler.Reload()`，导致旧会话未踢出或首次开鉴权自锁 | `internal/api/server.go:2840-2864` | T6.5 |
| `R6-16` | GPT P1-03 + 深化 | P1 | 缺集/对账 | `reconcileDisk` 成功 `Stat` 未重置 `MissingStrikes`、未检 `st.IsDir`、单集/电影/单集偶断绕过 2 轮保护、`seenPathsByStorage` 路径未归一化、未检 `ep.LandedPath` 归属 `tg.dst`、`season_num==0` 回退后重认产生冲突双行（`saved`/`offline_pending` 自愈同病）；`ResetSubscriptionProgress` 漏清 `missing_strikes` | `internal/sub/engine.go:1625-1775, 2960`, `internal/store/subscriptions.go:821` | T6.6 |
| `R6-17` | 二次深审 | P1 | TG/解析/镜像 | TG 公开频道突发超 5 页触发 `backfillIncomplete=true` 导致水位永久卡死；单字片名带扩展名或拼目录上下文仍 100% 失败；分享落盘扫描误传 `isSharePack=true`；`SeasonCovers` 尾缀漏剥离 `[`/`【`；`SubCard`/`SubDetailDialog` 仍缺副盘最近一次镜像结果状态持久化与展示 | `internal/sub/tg_public.go:250-355`, `internal/sub/types.go:351-355, 577-579`, `internal/sub/engine.go:755-780, 2811`, `web/src/views/subscriptions/SubCard.tsx:143-147`, `web/src/views/subscriptions/SubDetailDialog.tsx:141-143` | T6.6 |
| `R6-18` | 二次深审 | P0 | SSRF 防护 | 裸 `httpClient()` 无安全拨号与重定向检查；`streamHTTPClient` 写死 `allowPrivate=true` 放行公网 302/DNS Rebinding 至内网/回环；`safeRedirectCheck` 不剥离跨站 `Authorization`；`isPrivateOrLoopbackHost` 误放行 `169.254.0.0/16`；WebDAV `direct` 漏 `ValidateDirectURL`；`ApplyProxyToTransport` 直连未清 `tr.Proxy=nil`、HTTP 代理不拦元数据目标、SOCKS5 未查目标域名 DNS | `internal/slots/storage/remote.go:23-68, 552-590, 1137-1140, 1236-1285`, `internal/store/proxy.go:113-128, 255-305` | T6.7 |
| `R6-19` | 二次深审 | P1 | 媒体库巡检 | `GET /api/v2/library/assets` 复用 `LIMIT 200` 全库查询再内存过滤（超 200 条丢失、`truncated` 恒假）且误杀含冒号本地路径（如 `Re:Zero`）；`LibraryAuditPanel.tsx` 切换存储未清残缺告警与 `truncated`；本地巡检缺 `IncompleteReason`；`audit_cloud.go` 残缺提示与季目录作剧名瑕疵；MCP `library.audit` 脱敏泄露 Windows 盘符 | `internal/api/server.go:706-711, 2502-2558`, `internal/store/repos.go:2400-2412`, `internal/engine/audit_cloud.go:299, 443, 457-485`, `internal/engine/runner.go:3227-3321`, `web/src/views/files/LibraryAuditPanel.tsx:68-80`, `web/src/lib/api.ts:1008-1011` | T6.7 |
| `R6-20` | 二次深审 | P1 | 暂停/备份/链接 | 暂停任务排空队列时误把后续合法 `manual` 手动触发一并取消；MCP `backup.create` `ai-` 配额未即时裁剪；备份恢复未收敛快照内 `deletion_queue` 的 `verifying`/`deleting`；`tryAtomicLocalLink` 与 `local.go` 双锁不互斥、漏 `Lstat` 源文件、Windows 大小写未折叠；`LocalDriver.Remove` 仍递归删目录 | `internal/engine/runner.go:39-166, 579-596, 691-708, 3606-3641, 3835-3842`, `internal/api/server.go:803-813`, `internal/slots/storage/local.go:324-333, 411-518` | T6.7 |
| `R6-21` | GPT 容器风险 + 深化 | P1 | Docker/版本 | 静态代码审查风险（尚缺 Docker Daemon 实机验证）：`docker-entrypoint.sh` 对可配置 `CIRRO_DATA` 无安全白名单限制、未校验 `PUID`/`PGID` 正整数且仅检顶层目录属主漏修混合属主子目录/文件；`Dockerfile` `COPY --chmod=0755` 依赖 BuildKit 且 `HEALTHCHECK` 以 root 运行；`-ldflags` 未同步注入 `internal/mcp.DefaultServerVersion`；`docker-compose.yml` 缺 `PUID`/`PGID` 示例注释 | `docker-entrypoint.sh:4-16`, `Dockerfile:19, 23-44`, `docker-compose.yml:14-17`, `internal/mcp/server.go:47` | T6.8 |
| `R6-22` | 二次深审 | P1/P2 | 驱动/STRM 细节 | `guangya` OpenAPI 分页漏用 `len(seen)` 且 `ResolveDirectURL` 吞 `os.ErrNotExist`；`pan123/web_client` `rawFetched` 累加重复页；`pan123/upload` 接受 `FileId==0`；`OpenList.List`/`WebDAV.List` 404 未包 `os.ErrNotExist`、`OpenList.List` 未过滤 `..`/`/` 且未提 `hash_info`、`WebDAV.List`/`HEAD` 漏填 `ETag`；`strm.go` 单线程/并发扫描排序一致性与 `MaxDeletePct==0` 语义明确 | `internal/slots/storage/providers/guangya/driver.go:154-166, 730-740`, `internal/slots/storage/providers/pan123/web_client.go:381, 443-465`, `internal/slots/storage/providers/pan123/upload.go:172, 297-302`, `internal/slots/storage/remote.go:349-382, 845, 899-909, 1003-1028`, `internal/engine/strm.go:542-699, 1770` | T6.8 |

---

## 三、批次 P6.1：致命回归止血与写入/清理一致性闭环

### T6.1 上传内容与目标对象端到端一致性证明（`R6-01`、`R6-02`）

- **对应编号**：`R6-01`、`R6-02`
- **涉及文件**：
  - `internal/slots/storage/driver.go`（`Entry` 结构）
  - `internal/slots/storage/remote.go:461-478, 683-696`
  - `internal/slots/storage/local.go:441-518`
  - `internal/slots/storage/providers/pan123/upload.go:123-131, 205-250`
  - `internal/slots/storage/providers/guangya/upload.go:228-295, 530-585`
  - `internal/engine/workflow_v2.go:437, 539-564`
  - `internal/engine/runner.go:1182, 1280-1305, 2505-2519`
- **精确修改方案**：
  1. **补齐真实摘要算法字段**：
     - `storage.Entry` 新增 `HashAlg string`（规范取值：`"sha256"` / `"sha1"` / `"md5"` / `"gcid"` / `"etag"` / `""`）。
     - `OpenListDriver` 的 `pickOpenListHash` 改为返回 `(hash string, alg string)`（按 `sha256 > sha1 > md5` 优先级保留真实算法名），并同步适配 `internal/slots/storage/phase5_storage_test.go:41` 的断言；`pan123` 返回 `"md5"`；`guangya` 返回 `"gcid"`；`WebDAV` 仅对强 `ETag` 返回 `"etag"`；`LocalDriver` 落盘时计算并返回真实 `"sha256"`。
  2. **统一上传流内容绑定并保留可寻址 `*os.File` 快速路径（消除 `workflow_v2.go` 与兼容路径 `runner.go` 漂移）**：
     - 本地源文件打开前先获取 `linfo1, err := os.Lstat(srcFull)`，打开 `*os.File` 后立刻 `finfo, err := f.Stat()`，使用两份 `os.FileInfo` 执行 `os.SameFile(linfo1, finfo)`（拒绝软链与目录；严禁仅凭大小和 mtime 猜测同一实体）。
     - **保留 `*os.File` 快速路径**：严禁在 `WriteStream` 最外层用普通 `io.TeeReader` 包装破坏 `pan123/upload.go:125-161` 与 `guangya/upload.go:518-555` 的 `r.(*os.File)` 类型断言（否则允许实传时可能将整部影片复制落临时盘）：
       - 对 `pan123` / `guangya` 保持直传可寻址 `*os.File`，由驱动在**实际分片读取处**累计字节数校验总上传字节等于 `written`，并在上传前后再次比对 `os.SameFile` / 大小 / mtime，同时显式区分重试 `Seek(0, 0)` 与零流量秒传；
       - 对流式驱动（`OpenList` / `WebDAV`）在流式传输层使用 `io.TeeReader` / `io.MultiWriter` 单遍同步计算 `sha256`、`sha1`、`md5` 并记录真实读取字节数 `streamBytes`。
     - 当 `dstSt.DriverType == "local"`：`LocalDriver.WriteStream` 在**释放 `localWriteLockFor` 写锁前**采样落盘目标 `Entry`（并计算目标 SHA-256 或由入队端独立重读目标盘校验），禁止直接把上传前源哈希写进 `TargetHash`。
     - 当目标为远端（OpenList / WebDAV / `pan123` / `guangya`）时，入队延迟清源前执行**内容一致性交叉校验**：
       - 若远端返回可比的内容摘要算法（`sha256`/`sha1`/`md5`/`gcid`），必须与本次上传流算出的**同算法摘要完全一致**，否则拒绝入队清源并记告警日志（“目标内容摘要与本次上传流不一致，已拒绝入队清源”）；
       - OpenList：仅当回查到的 `hash_info` 含可比摘要且与本次上传流同算法摘要匹配时，才允许入队；若无 `hash_info` 或仅返回普通 `FileID`，**严禁**入队清源；
       - WebDAV：不透明 `ETag` 不视为内容摘要证明，禁止仅凭不透明 `ETag` 或 `FileID` 入队/放行删源；
       - `pan123` / `guangya`：服务端按客户端提交的 MD5 / GCID 原子校验并绑定 `FileID`；在 `*os.File` 分片上传路径核对总上传字节数等于 `fileSize`，`pan123` `uploadPart` 核对 S3 响应 ETag（与分片 MD5 一致或非空合法）。
  3. **清理核验消费端收口（`runner.go:2505-2519`）**：
     - 保留并写入真实 `TargetHashAlg`（废除硬编码 `"etag"`）。
     - 若 `TargetHashAlg` 为内容摘要算法（`"sha256"`/`"sha1"`/`"md5"`/`"gcid"`），必须 `remoteEntry.Hash != "" && strings.EqualFold(remoteEntry.Hash, item.TargetHash)`；若为 `"sha256"` 且 `item.ExpectedHash != ""`，同时断言 `strings.EqualFold(item.TargetHash, item.ExpectedHash)`。
     - **旧队列/历史记录 `TargetHashAlg == ""` 兼容契约**（对齐第二代 `extra_engine_test.go:44-67` 正常对照）：严禁将所有未知算法摘要一概视为可信；**仅当** `item.ExpectedHash` 为合法 64 位 SHA-256 十六进制串，且 `strings.EqualFold(item.TargetHash, item.ExpectedHash)` 且 `strings.EqualFold(remoteEntry.Hash, item.ExpectedHash)`（即源、入队目标快照、实时远端三方 SHA-256 完全一致）时允许放行；其余 `TargetHashAlg == ""` 场景一律 fail-closed 拦截。
     - 废除无内容摘要证明时仅凭 `hasFileIDProof` 放行删源的逻辑（仅在同时满足同算法内容摘要校验匹配时才允许放行删源）。
- **避坑要点**：
  - 严禁在未核对 `streamBytes == expectedSize` 时以任何方式入队延迟清源；
  - 同一份 `Entry.Hash` 跨算法比对必须拒绝（如 `md5` vs `sha256`）。
- **必写回归测试**：
  - `TestOpenListSyncCleanup_ReplacedEqualSizeContentBlocked`（对应 GPT P0-01）：上传 `original` 后目标路径被等长 `replaced` 占用，断言 `queued=0`（或入队核验 `blocked`）、`deleted=0`、源文件完好保留；
  - `TestOpenListSyncCleanup_FileIDOnlyWithoutHashInfoBlocked`：远端仅返 `FileID` 无 `hash_info`，断言不放行删源；
  - `TestLocalSyncCleanup_WriteStreamStatInsideLock`：验证并发覆写下 `LocalDriver.WriteStream` 返回本写入对象元数据；
  - `TestUploadStream_SourceMutatedMidStreamRejected`：验证读取前与实际流传输字节/哈希不一致时拒绝入队清源。

---

### T6.2 洗版双向身份校验、消费端禁 0 字节放行与入口闭环（`R6-03`、`R6-04`、`R6-05`）

- **对应编号**：`R6-03`、`R6-04`、`R6-05`
- **涉及文件**：
  - `internal/sub/engine.go:1084-1163, 2357-2394, 2593-2650, 2802-2868, 3862-3896`
  - `internal/engine/runner.go:2005-2034, 2104-2135, 2155`
  - `internal/slots/storage/local.go:180, 360-372`
  - `internal/store/subscriptions.go:1322-1324, 1395-1410`
- **精确修改方案**：
  1. **`enqueueUpgradeCleanups` 新文件双向冲突校验（`sub/engine.go:1120-1163`）**：
     - 对新版本 `grp.refs[i]` 执行与旧版本完全对等的冲突检查：
       - 若 `e.openStorage(newStorageID)` 失败、`newDrv.Stat` 报错或返回目录、本地新文件 `localFileSHA256` 报错，**直接跳过本次入队（`continue`）并记录告警日志**，禁止写入 `Size: -1`/`Hash: ""` 的残缺记录；
       - 若选片时已记录 `grp.refs[i].FileID != ""` 且 `ni.FileID != grp.refs[i].FileID`，判定新文件已被替换，跳过入队；
       - 若选片时已记录 `grp.refs[i].Size > 0` 且 `ni.SizeByte != grp.refs[i].Size`（含截断为 0 字节），或 `ni.SizeByte <= 0`（视频替代文件不得为空文件），跳过入队。
     - **补齐 `OldHashAlg` / `source_hash_alg` 持久化、迁移、恢复与读写链路**：
       - `internal/store/schema.sql:114-120` `deletion_queue` 表新增列 `source_hash_alg TEXT NOT NULL DEFAULT ''`；
       - `internal/store/db.go` 新增 `ensureColumn("deletion_queue", "source_hash_alg", "TEXT NOT NULL DEFAULT ''")` 幂等迁移，保障旧库无损升级与 `RestoreBackupUnderMaintenance` 列交集恢复兼容；
       - `internal/store/types.go:289-308`：`CleanupItem` 新增 `SourceHashAlg string`，`UpgradeDeletionInput` 新增 `OldHashAlg string`；
       - 同步更新 `internal/store/repos.go`（`cleanupSelectCols`、`scanCleanupItem`、`EnqueueCleanup`）、`internal/store/subscriptions.go`（`EnqueueUpgradeDeletionWithSnapshot`）、`internal/sub/engine.go`（写入点）及 `internal/engine/runner.go`（消费点：历史旧记录 `SourceHashAlg == ""` 时按驱动类型保守校验，绝不放松 fail-closed）；检查并记录 `EnqueueUpgradeDeletionWithSnapshot` 返回错误（禁止 `_ =` 吞错）。
  2. **消费端禁止 0 字节 / 未知体积 / 无指纹放行删旧（`runner.go:2005-2034, 2104-2135`）**：
     - `verifyOneReplacement` 与单替代分支均强制要求：
       - 视频替代文件实时大小 `rInfo.SizeByte > 0`（`newInfo.SizeByte > 0`）且预期体积 `ref.Size > 0`（`item.ExpectedSize > 0`）；
       - 至少具备一种强指纹（`FileID != ""` 或 `Hash != ""`），否则直接 `block`；
       - 本地替代文件先 `os.Lstat` 拦截软链，且强制要求 `ref.Hash != ""` 计算真实 SHA-256 核验。
  3. **根治 `LocalDriver.Stat` 伪路径 `FileID` 与跨轮合并污染**：
     - `internal/slots/storage/local.go:180, 360-372`：不再将纯路径哈希 `sha1(normRel)[:8]` 填入 `Entry.FileID`（留空 `""` 或使用真实操作系统文件 ID），让本地存储强制走 `Size + MtimeNs + SHA-256` 防同路径文件替换。
     - `internal/store/subscriptions.go:1322-1324`（`mergeUpgradeMeta`）：拒绝用 `0` 覆盖 `-1`（仅当 `r.Size > 0 && (cur.Size <= 0 || r.Size > cur.Size)` 才更新正体积）。
     - `internal/store/subscriptions.go:1395-1410`：合并已有 `ready` 项更新 `target_ref` 时，同步直接覆盖 `target_file_id`、`target_hash`、`target_hash_alg`（禁止在新值为空时残留上一轮旧文件指纹）。
  4. **三入口洗版传参收口**：
     - 离线入口（`sub/engine.go:3862-3896`）：创建离线任务前保存目标目录文件快照，Priority 2 扫描严格执行“入库前目录快照差分”（仅认可新增视频文件，拒绝误认目录内既有旧副本）。
     - 分享过滤（`sub/engine.go:2593-2650`）：显式集号分支与单视频分支均改为用单文件实测 `choice.prio`/`choice.qr`/`choice.zh` 校验 `canUpgradeEpisode`（禁止用虚标候选包级 `candPrio` 转存入盘）。
     - 秒传/分享在目录超 2000 截断时，若 `newlyLanded` 为空且扫描不完整，禁止退化信任 `afterMap[ep]` 触发洗版删旧。
- **避坑要点**：
  - 本地存储清空伪 `FileID` 后，务必同步核对依赖 `LocalDriver.Stat().FileID` 的既有测试与索引逻辑，避免破坏 STRM 同步状态 key。
- **必写回归测试**：
  - `TestEnqueueUpgradeCleanups_NewFileReplacedOrTruncatedSkipped`（对应 GPT P0-02）：分别覆盖 `newIDChanged`、`sizeShrank(0)`、`statError`，断言均未入队且旧版零删除；
  - `TestCleanupSubUpgrade_ZeroSizeAndNoFingerprintBlocked`：构造 `Size=0` 或无指纹记录直接跑核验，断言 `blocked` 且零删除；
  - `TestOfflineUpgrade_Priority2RequiresBeforeSnapshotDiff`：预置同剧未入库旧副本后执行离线 Priority 2，断言不误认旧副本触发洗版删旧；
  - `TestExecuteCandidate_ShareExplicitEpsUsesPerFileChoice`：候选标题虚标 4K、包内实为 720p，断言拒绝转存。

---

### T6.3 OpenList/WebDAV 远端写入安全回滚与防覆盖破坏（`R6-06`、`R6-07`）

- **对应编号**：`R6-06`、`R6-07`
- **涉及文件**：
  - `internal/slots/storage/remote.go:598-682, 1191-1225`
  - `internal/slots/storage/providers/pan123/upload.go:108-115, 159-184`
- **精确修改方案**：
  1. **严禁对最终路径执行上传失败补偿 `Remove(cleanRel)`**：
     - OpenList（`remote.go:598-682`）与 WebDAV（`remote.go:1191-1225`）统一改为**唯一临时名上传 + 受控提交**：
       - 生成本次写入专属的唯一临时文件名（如 `.cirro-up-<randHex>.tmp`，同目录放置）；
       - 先向 `tmpPath` 执行 `PUT` 上传；
       - 上传结束后依次校验：① HTTP 状态码与业务 JSON 成功响应（见 T6.4）；② `sr.ShortErr()`；③ `sr.CheckExactEOF()`。
       - 任意一步失败：**仅对本次创建的 `tmpPath` 执行清理删除**，绝对禁止向最终路径 `cleanRel` 发送 `DELETE` / `/api/fs/remove`，同时保证 `overwrite=true` 场景下远端原本完好的旧文件绝不会被截断/破坏。
  2. **原子/受控提交到最终路径**：
     - **WebDAV**：使用 HTTP `MOVE` 将 `tmpPath` 移至 `cleanRel`：
       - `overwrite=false` 时带请求头 `Overwrite: F`；若返回 `412 Precondition Failed`，清理 `tmpPath` 并返回 `ErrAlreadyExists`（绝不动并发写入者的 `cleanRel`）。
       - `overwrite=true` 时带请求头 `Overwrite: T`；失败时清理 `tmpPath` 并返回错误。
     - **OpenList**：通过 `/api/fs/rename` 将 `tmpPath` 重命名提交。注意“提交前 `Stat` 复查 + `/api/fs/rename`”是两步操作，**无法单独保证不覆盖**：
       - `overwrite=false`：必须确认 OpenList 后端具备目标同名冲突原子拒绝能力（目标已存在时 `/api/fs/rename` 返回错误）；若无法保证原子拒绝或后端不支持 rename，直接失败并清理自建 `tmpPath`，严禁盲目覆盖或删最终路径。
       - `overwrite=true`：若 OpenList `/api/fs/rename` 不支持原子替换已有文件，采用保守三步替换——先将原最终文件重命名为唯一备份名 `.cirro-bak-<rand>.tmp` → `rename(tmpPath, cleanRel)` → 成功后再删除备份名；若 rename 失败则尝试还原备份名并清理 `tmpPath`，确保原完好文件绝不被半途截断破坏。
  3. **`pan123` `overwrite=false` 并发重名修正（`pan123/upload.go:108-115, 159-184`）**：
     - 禁止在 `overwrite=false` 时静默使用 `"duplicate": 1` 制造带后缀副本却返回原 `cleanRel`；若远端返回实际文件名与请求名不一致，在 `overwrite=false` 模式下删除自建重复副本并返回 `ErrAlreadyExists`（若不可删除则返回实际落盘 `Entry.Path` 并报错提醒冲突，绝不伪造原路径）。
  4. **显式测试契约迁移（与第三代证据包冲突说明）**：
     - 第三代 `Cirro-phase5-recheck.zip` 中的 `proof_engine_test.go:37-65` 仅模拟了 `/api/fs/list`、`/api/fs/get`、`/api/fs/put` 且未区分临时名与最终名，实施本卡后旧夹具 `valid` 对照因后端不支持 rename 而安全失败属于**预期安全行为**；**冻结原包，严禁在生产代码中为迁就旧夹具增加回退裸 `PUT` 的特判分支**。
     - 同步升级 `internal/slots/storage/phase5_storage_test.go:41-75` 的 WebDAV 回滚断言（验证失败仅删 `.cirro-up-*.tmp`，绝不删 `/over.bin`）。
- **避坑要点**：
  - 临时文件名清理前必须确保确实是本次生成的 `tmpPath`；若 `MOVE`/`rename` 自身返回网络超时等结果未知错误，记录警告而不误删可能已生效的最终文件。
- **必写回归测试**：
  - `TestRemoteWriteStream_FailedUploadNeverDeletesFinalPath`（对应 GPT P0-03）：`webdav` 与 `openlist` 并发占用最终路径 + 本次流超长/截断失败，断言最终路径零删除请求且临时文件已清理；
  - `TestOpenListProtocolV2_RenameCommitConflictAndBackupRollback`（新建仓内协议升级夹具，按路径维护状态，支持 `rename`、同名冲突、提交结果未知与临时对象清理）：覆盖 ① 正常临时上传 + 提交后清源；② 复查后、提交前另一客户端创建最终文件时，最终文件内容与归属不变；③ `overwrite=true` 失败保留原文件；④ 后端不支持 rename 时安全失败且保留源文件；
  - `TestRemoteWriteStream_OverwriteFailurePreservesOriginal`：`overwrite=true` 传截断/超长流失败，断言原完好目标内容未被篡改。

---

### T6.4 OpenList 严格业务响应、光鸭 `RemoveByID`、删除异常恢复与本地清源大文件超时（`R6-08`、`R6-09`、`R6-10`、`R6-11`）

- **对应编号**：`R6-08`、`R6-09`、`R6-10`、`R6-11`
- **涉及文件**：
  - `internal/slots/storage/remote.go:313-320, 664-675`
  - `internal/slots/storage/providers/guangya/client.go:580-591`
  - `internal/slots/storage/providers/guangya/driver.go:542-575`
  - `internal/slots/storage/providers/pan123/openapi.go:1022`
  - `internal/engine/runner.go:118-149, 1872, 1880-1915, 1945-1947, 2285-2310, 2416-2418, 2526-2540, 2653-2674`
- **精确修改方案**：
  1. **OpenList 与光鸭严格业务响应校验（`R6-08`）**：
     - 抽取公共函数 `validateOpenListJSONResponse(raw []byte) (int, string, error)`：要求 `len(strings.TrimSpace(string(raw))) > 0`、`json.Unmarshal` 成功、存在显式 `code` 字段（结构体用 `Code *int` 区分缺省与 `0`）且 `*Code == 200`（若为 `401` 同步触发 token 清理）。
     - 同时接入 `OpenListDriver.WriteStream`（`remote.go:664-675`）与 `OpenListDriver.postJSON` 的 `out == nil` 分支（`remote.go:313-320`，覆盖 `Mkdir`/`Rename`/`Move`/`Remove`/`RefreshDir`）。
     - `guangya/client.go:580-591` `postOpenAPI` 对齐 `postAPIRaw`：当 `parseGuangyaJSONStatus` 返回 `parsed == false` 时报错返回（拒绝 `{}`/`[]`/`{"status":"denied"}` 等无状态码风控响应）。
  2. **光鸭 `RemoveByID` 等待异步任务 & `pan123` 缓存清理（`R6-09`）**：
     - `guangya/driver.go:542-575`：在 `postAPI("/nd.bizuserres.s/v1/file/delete_file", ...)` 之后必须调用 `if err := g.waitTaskDone(ctx, out.Data.TaskID); err != nil { return err }`，并将 `invalidateCachePrefix` 放入 `defer`。
     - `pan123/openapi.go:1022`：`RemoveByID` 的 OpenAPI 分支补调 `p.deleteFileMeta(expectedFileID)`。
  3. **删除阶段 panic 精确状态转换（`R6-10`）**：
     - 在 `verifyOneCleanupItem` 中维护局部变量 `phase := "verifying"`：
       - `CommitCleanupDelete(id)` 返回 `true` 后立刻置 `phase = "deleting"`；
       - 物理删除成功并 `finishChecked("deleting", "deleted", ...)` 后置 `phase = "deleted"`。
     - `defer recover()` 按 `phase` 精确收口：
       - `phase == "verifying"`：`finishChecked("verifying", "blocked", ...)`，置 `deleted = false, blocked = true`；
       - `phase == "deleting"`：`finishChecked("deleting", "blocked", "物理删除阶段异常中断，结果未知，需人工核实：...")`，置 `deleted = false, blocked = true`；
       - `phase == "deleted"`（删后空父目录清理 panic）：仅记录告警日志，**严禁**覆盖已成功的 `deleted = true, blocked = false` 与数据库终态。
  4. **本地清源大文件超时模型、原子还原与辅助边界（`R6-11`）**：
     - 移除 `verifyOneCleanupItem` 入口（`runner.go:1872`）写死 20s 的全局超时，改为：**仅对单次远端网络 RPC（`Stat`/`Ping`/`RemoveByID`）附加独立 20s~30s 子超时，本地大文件 SHA-256 遵循 `parentCtx` 取消信号**（避免大文件在低吞吐磁盘上因多次全文件 SHA-256 易超 20s 硬超时而失败）。
     - `quarantineAndVerifyDeleteLocal`（`runner.go:118-149`）：
       - 仅在 `expectedSize >= 0` 时比较 `qInfo.Size() != expectedSize`（兼容 `sub_upgrade` 仅 `SourceHash` 无 `SourceSize` 场景）；
       - 区分 `isCtxCancelled(ctx, herr)`：重算哈希时取消/超时立即执行 `restore()` 并向上返回取消信号（不误报 `"TOCTOU 替换"` 永久 `blocked`）；
       - `restore()` 在 POSIX 下使用原子 `os.Link(quarantinePath, targetPath)` + `os.Remove(quarantinePath)`（目标已存在时 `os.Link` 原子返 `EEXIST`，绝不覆盖新文件）；Windows 下保留排他创建/重命名保护；仅当实际确认目标路径被占用时才提示“原路径已被新文件占用”，权限/IO 错误输出真实原因。
     - **未到期项公开统计口径（兼容 `internal/engine/strm_test.go:187-196`）**：`runner.go:1945-1947` 与 `2416-2418` 保留 `VerifyAndDeleteCleanup` / `VerifyAndDeleteCleanupContext` 对未到期项返回 `(deleted=0, blocked=1)` 的公开兼容口径，同时严格确保内部数据库状态经 `finishChecked("verifying", "ready", ...)` 保持为 `ready`（绝不写入 `blocked`），并在日志中明确区分“未到期暂缓”与“安全拦截”。
     - `WaitActiveCleanups`（`runner.go:2653-2674`）：消除超时循环中重复泄漏的匿名 goroutine（使用单一通知机制或 `time.AfterFunc` 唤醒 `Cond` 后立即停止定时器）。
- **必写回归测试**：
  - `TestOpenList_HTMLAndEmptyResponseRejected`（对应 GPT P1-01）：覆盖 `WriteStream` 与 `postJSON(out==nil)`（`Remove`/`Mkdir`）收到 HTTP 200 HTML、空体、`{}` 均报错；
  - `TestGuangya_RemoveByIDWaitsAsyncTaskFailure`：模拟异步删除任务返回失败，断言 `RemoveByID` 报错且清理项转为 `blocked`；
  - `TestVerifyOneCleanupItem_PanicDuringDeletingMarksBlocked`（对应 GPT P1-02）：覆盖 `sub_upgrade` 与本地清源进入 `deleting` 后 panic，断言 DB 均落为 `blocked`；删后空目录清理 panic 断言仍保持 `deleted=true`；
  - `TestQuarantineLocal_CancelDoesNotMarkBlockedAndRestoreNoClobber`：覆盖取消还原与 POSIX `restore()` 不覆盖并发新文件。

---

### T6.5 Phase 5 高危回归紧急止血（`R6-12`、`R6-13`、`R6-14`、`R6-15`）

- **对应编号**：`R6-12`、`R6-13`、`R6-14`、`R6-15`
- **涉及文件**：
  - `internal/sub/magnet_activity.go:838-840`
  - `internal/sub/engine.go:196-202, 258-259, 3195-3209, 4266-4295, 4470-4487`
  - `internal/mediawarp/mediawarp.go:1146-1149, 3015-3018`
  - `internal/engine/strm.go:1627-1669, 1740-1748`
  - `internal/api/server.go:2840-2864`
- **精确修改方案**：
  1. **消除 `cfgMu` 写锁等待时的递归读锁死锁（`R6-12`）**：
     - 当存在并发写锁等待（如 `SetProviders`、`RegisterProvider`、`SetNotifier`）时，同 goroutine 递归 `RLock()` 将触发永久死锁。删除 `internal/sub/magnet_activity.go:838, 840` 外层多余的 `e.cfgMu.RLock()` / `e.cfgMu.RUnlock()`，直接调用 `provs := e.getProviders()`。
     - 将 `internal/sub/engine.go:258-259, 3195-3196, 3204-3209, 4266-4267, 4289-4295, 4470-4471, 4482-4487` 中连续链式调用 `e.getRegistry()` 统一改为先赋值局部变量 `reg := e.getRegistry()` 再判空并使用，杜绝并发替换竞态。
  2. **修复 MediaWarp 引用计数永不归零泄漏（`R6-13`）**：
     - `internal/mediawarp/mediawarp.go:1146-1149`（`resolveCachedURLHit`）：将 `defer untrack()` 移至 `s.sf.Do(...)` **外部**（紧跟 `untrack := s.trackSFKey(key)` 之后），保证每次 `track` 与一次 `untrack` 严格配对。
     - `internal/mediawarp/mediawarp.go:3015-3018`（`followFinalRedirectWithUA`）：将 `defer untrackRedir()` 移至 `s.redirSF.DoChan(...)` 外部的函数作用域（或等待 `select` 结束返回前统一调用），彻底消除并发 Range 搭便车导致的无界内存泄漏。
  3. **阻止 STRM 盲写归属劫持外部文件（`R6-14`）**：
     - `internal/engine/strm.go:1627-1669`：
       - 本地已存在检查（`:1628`）从 `os.Stat` 改为 `os.Lstat`（拒绝目录/软链命中跳过并入库）；
       - `!CompareContent` 本地已存在分支（`:1639-1645`）与远端 `!shouldOverwrite && errors.Is(werr, storage.ErrAlreadyExists)` 分支（`:1663-1668`）：**仅当通过 `CompareContent` 验证内容与期望完全一致，或 `GetFileStateErr` 确认 `file_states` 已有本任务历史归属时**，才允许调用 `UpsertFileStateWithRemote`；对于内容未核验且无历史归属的外部/手工 `.strm`，仅 `stats.Skipped++` 跳过，**严禁**盲写 `STRM_SYNCED` 劫持归属或击穿 `no_history`。
  4. **修复 `handleSettings` 提前 return 导致自锁（`R6-15`）**：
     - `internal/api/server.go:2840-2864`：将 `s.clearSessions()`、首次开鉴权 `http.SetCookie`、`ResetProviderStates()` 与 `s.Scheduler.Reload()` 提前到 `SyncExtZhAIFallback` 错误返回之前执行（或者在调用 `SaveSystemSettings` 前预先校验 `ext_zh` 插件 JSON 合法性），确保只要密码/鉴权变更已落库，会话清理与新 Cookie 下发绝对不会被后续同步错误跳过。
- **必写回归测试**：
  - `TestSubEngine_MagnetActivityNoRecursiveRLockDeadlock`：并发循环调用 `SetProviders` 与触发 `magnet_activity` 的 `e.getProviders()` 分支，设短超时断言零死锁零竞态；
  - `TestMediaWarp_ConcurrentRangeRequestsDrainActiveTrackingMaps`：并发 50 个 Range 请求命中同一直链与重定向后，断言 `len(activeSFKeys) == 0 && len(activeRedir) == 0`；
  - `TestStrmSync_DoesNotHijackUnownedExistingStrm`：目录预置外部手工 `.strm`（无历史且未开 `CompareContent`），执行 `sync` 模式两轮（第 2 轮移除源视频），断言外部 `.strm` 未被登记 `STRM_SYNCED` 且未被误删；
  - `TestHandleSettings_CorruptExtZhStillClearsSessionsAndSetsCookie`：损坏 `ext_zh` JSON 后同时开启鉴权并改密，断言旧会话失效且响应包含新会话 Cookie。

---

## 四、批次 P6.2：订阅对账、SSRF 全量收口与巡检/备份/暂停纠偏

### T6.6 连续缺集计数、TG 水位、单字片名与双盘镜像前端（`R6-16`、`R6-17`）

- **对应编号**：`R6-16`、`R6-17`
- **涉及文件**：
  - `internal/sub/engine.go:755-780, 1625-1775, 2811, 2960`
  - `internal/store/subscriptions.go:821`
  - `internal/sub/tg_public.go:250-355`
  - `internal/sub/types.go:351-355, 577-579`
  - `web/src/views/subscriptions/SubCard.tsx:143-147`
  - `web/src/views/subscriptions/SubDetailDialog.tsx:141-143`
- **精确修改方案**：
  1. **`reconcileDisk` 缺集计数与路径归一化（`R6-16`）**：
     - `sub/engine.go:1672`：保留 `st, serr := drv.Stat(ctx, ep.LandedPath)` 返回值：
       - `serr == nil && !st.IsDir`：若 `ep.MissingStrikes > 0`，立即调 `ResetEpisodeMissingStrikes(s.ID, ep.SeasonNum, epNum)` 清零并同步更新内存 `epMap`；
       - `serr == nil && st.IsDir`（原文件被替换为目录）或 `errors.Is(serr, os.ErrNotExist)`：走连续缺失确认分支；
       - 其余非 `os.ErrNotExist` 瞬时错误或不完整扫描：严禁递增 `MissingStrikes` 或回退 `missing`。
     - 将“连续 2 轮确认缺失才回退 `missing`”的保护扩展到**所有**已入库集数（包括单集剧、电影/成人与单集偶断，去掉 `verifiedCount > 1 && videoCount == 0` 限制），并明确两轮语义状态表：
       | 检查结果 | 数据库 `status` / 路径 | `missing_strikes` | 订阅窗口状态语义 |
       | --- | --- | --- | --- |
       | 首次缺失（`os.ErrNotExist` 或 `IsDir`） | 保留 `verified` 与 `landed_path` | `1`（已入库，待复核） | **不得返回 `CAUGHT_UP`**（满足第一代 `sub_review_test.go:80-81` 拒绝 `verified && CAUGHT_UP` 不变量） |
       | 再次确认存在（列表命中或 `Stat` 正常且非目录） | `verified` | `0`（归零） | 正常按已入库计算 |
       | 连续两次缺失（达 2 轮） | 回退 `missing`，清空 `landed_*`/`priority` | `0` | 触发缺集待追 |
       | 网络异常 / 扫描不完整 | 保持原状态不变 | 不增加 | 保持原状态 |
     - **显式旧测试契约迁移**：仓内 `internal/sub/phase2_remediation_test.go:174-194` 原要求首次 `CheckOne` 即变为 `missing`，需显式迁移为两轮语义断言（首轮 `missing_strikes==1` 且非 `CAUGHT_UP`，第二轮连续缺失后变为 `missing` 且清空 `LandedPath`，并单测中间确认存在清零）；严禁在单次 `CheckOne` 内作弊计两次。
     - `seenPathsByStorage` 写入与查找统一先经过 `cleanVirtualDir`；匹配 `targets` 时校验 `ep.LandedPath` 确位于 `tg.dst` 目录树下。
     - `ep.SeasonNum == 0` 历史记录回退与自愈（`:1690` vs `:1751`、`:1770`、`:2960`）：`saved` 超 24h 与 `offline_pending` 孤儿自愈改传 `ep.SeasonNum`；回退 `season_num == 0` 后重新认领时原位更新或先删除旧 `season_num == 0` 占位行，避免产生 `(sub, 0, ep)` 与 `(sub, 1, ep)` 冲突双行。
     - `ResetSubscriptionProgress`（`subscriptions.go:821`）：重置进度时同步将 `missing_strikes = 0`。
  2. **TG 公开频道突发超 5 页改用持久化续翻状态机与单字片名（`R6-17`）**：
     - `tg_public.go:250-355`（严禁直接跳过积压推进至 `maxID`）：在 `tg_source_channels` 表（`schema.sql:370` + `db.go` `ensureColumn`）新增 `backfill_before_id TEXT NOT NULL DEFAULT ''` 与 `backfill_high_id INTEGER NOT NULL DEFAULT 0`；
       - 单轮最多翻 5 页：若翻满仍未衔接旧水位 `lastID`，持久化 `backfill_before_id` 与待提交高水位 `backfill_high_id`（不提前推进主水位 `last_cursor_iso`）；
       - 后续轮次从 `backfill_before_id` 继续补翻，直至衔接 `lastID` 且全部回调成功后一次性推进主水位至 `backfill_high_id` 并清空续翻字段；
       - 若补翻期间又产生新消息（`> backfill_high_id`），下轮常规轮询自动接续，零漏消息且绝不永久卡死；若中间页网络错误则保留当前续翻游标待下轮重试。
     - `types.go:577-579` + `sub/engine.go:755-780`：单字片名精确相等匹配前，剥离媒体扩展名并按路径段逐段比对（支持 `"她.mkv"`、`"/movies/她/movie.mkv"`）。
     - `sub/engine.go:2811`：分享落地后扫描目标盘 `dstDir` 时改传 `isSharePack = false`。
     - `types.go:351-355`：`SeasonCovers` 短括号尾缀剥离补充 `[` 与 `【`。
  3. **双盘镜像结果状态持久化与展示**：
     - 持久化最近一次副盘镜像结果（`last_mirror_status`、`last_mirror_note`、`last_mirror_at`，通过幂等 `ensureColumn` 迁移），并在秒传/分享/离线三入口更新；`SubCard.tsx` 与 `SubDetailDialog.tsx` 清晰展示成功 / 失败 / 跨品牌跳过。
- **必写回归测试**：
  - `TestReconcileDisk_PositiveStatResetsStrikes`（对应 GPT P1-03）：`缺失 → 存在 → 缺失` 三轮后第 2 轮 `strikes=0`、第 3 轮仍 `verified`；
  - `TestReconcileDisk_SingleEpisodeAndDirReplacement`：单集/电影首轮缺失保留 `verified`，视频变目录被识别缺失；
  - `TestReconcileDisk_SeasonZeroNoDuplicateConflictRow`；
  - `TestTGPublicPoll_BackfillSevenPagesAcrossRounds`（覆盖 7 页积压跨轮补齐、补齐期间新增消息、进程重启恢复续翻、回调失败断点续传与重复消息去重）；
  - `TestMatchSeriesIdentity_SingleCharTitleWithExt`。

---

### T6.7 SSRF 全量收口、巡检 SQL 过滤、备份裁剪与暂停队列（`R6-18`、`R6-19`、`R6-20`）

- **对应编号**：`R6-18`、`R6-19`、`R6-20`
- **涉及文件**：
  - `internal/slots/storage/remote.go:23-68, 552-590, 1137-1140, 1236-1285`
  - `internal/store/proxy.go:113-128, 255-305`
  - `internal/api/server.go:706-711, 803-813, 2502-2558`
  - `internal/store/repos.go:2400-2412`
  - `internal/engine/audit_cloud.go:299, 443, 457-485`
  - `internal/engine/runner.go:39-166, 579-596, 691-708, 3227-3321, 3606-3641, 3835-3842`
  - `internal/slots/storage/local.go:324-333, 411-518`
  - `web/src/views/files/LibraryAuditPanel.tsx:68-80`
  - `web/src/lib/api.ts:1008-1011`
- **精确修改方案**：
  1. **`remote.go` 与 `proxy.go` SSRF 全量收口（`R6-18`）**：
     - `httpClient(timeoutSec)`（及 `storage.NewHTTPClient`）：改为接入 `store.NewSafeDialContext(allowPrivate)` 与安全 `CheckRedirect`（跨站跳转剥离 `Authorization`/`Cookie`，并按 `allowPrivate` 做 DNS/IP 校验）。
     - `streamHTTPClient`：按 `(timeoutSec, allowPrivate)` 分桶缓存 `Transport`（废除写死 `allowPrivate = true`）；公网 OpenList/WebDAV 传入 `allowPrivate = false`。
     - `isPrivateOrLoopbackHost`：复用 `safe_http.go` 的 `IsLocalOrPrivateOrigin`（含 `netip.Addr.Unmap()`），**严格剔除 `ip.IsLinkLocalUnicast()`**（绝不放行 `169.254.0.0/16` 云元数据段）。
     - WebDAV `strmMode == "direct"` 同样接入 `ValidateDirectURL`。
     - `ApplyProxyToTransport`（`store/proxy.go:255-305`）：① `proxyURL == ""` 时显式设置 `tr.Proxy = nil` 防宿主机 `HTTP_PROXY`/`HTTPS_PROXY` 环境变量劫持；② HTTP/HTTPS 代理分支在 `ProxyFunc` 与拨号期均拒绝 `IsBlockedProxyHost` 云元数据/保留地址；③ SOCKS5 分支对非字面量目标域名先做 DNS 校验拒绝解析至元数据/保留地址。
  2. **媒体库巡检 SQL 过滤与展示纠偏（`R6-19`）**：
     - `GET /api/v2/library/assets`（`server.go:2502-2558` + `repos.go:2400-2412`）：改为 DB 层按 `storageId` SQL 过滤与统计聚合（复用 `splitVirtualScope` 语义，修复 Linux 含冒号合法本地路径如 `Re:Zero` 被误杀及 `local*` 云盘混入，并准确返回 `truncated`）。
     - `LibraryAuditPanel.tsx:68-80` 与 `api.ts:1008-1011`：补齐 `truncated` 类型声明，切换存储时清空旧存储遗留的 `scanIncomplete`、`incompleteReason`、`failedDirs`、`scannedRoot` 与 `auditTruncated`。
     - `audit_cloud.go:443` 文件超 `maxItems` 时补置 `hitMaxItems = true`；`:299` 报错改为引用 `IncompleteReason`（消除“失败目录 0 个”误报）；`:457-485` 防止将 `Season 01` 当作 `showBase` 覆盖 `info.Title`。
     - `runner.go:3227-3321` 本地巡检补填 `out.IncompleteReason`。
     - `server.go:706-711` MCP `library.audit` 非 human 脱敏 `scannedRoot` 正确识别 Windows 盘符路径（`C:\...` 不泄露盘符）。
  3. **暂停队列、备份配额/恢复与本地链接（`R6-20`）**：
     - `runner.go:579-596, 691-708`：暂停任务排空队列时仅移除 `isAutoTriggerSource` 项，保留排在其后的管理员合法 `manual` 运行。
     - `server.go:803-813` + `runner.go:3606-3641`：MCP `backup.create` 创建 `ai-` 备份后**立即调用** `pruneOldBackups` 执行 `ai-` 3 份即时配额裁剪。
     - `runner.go:3835-3842`：`RestoreBackupUnderMaintenance` 恢复完成后同步执行 `deletion_queue` 收敛（`verifying -> ready`、`deleting -> blocked`）。
     - `tryAtomicLocalLink`（`runner.go:39-166`）：与 `local.go` 统一共用同一套路径写锁；`os.Lstat(resolvedSrc)` 拦截源目录/软链；Windows/macOS 下防掉盘比较做大小写折叠并解析 `resolvedDst` 软链。
     - `LocalDriver.Remove`（`local.go:324-333`）：清理单文件时提供非递归单文件删除或由 `RemoveFile` 严格拒绝目录与软链。
- **必写回归测试**：
  - `TestRemoteSSRF_PublicOpenListBlocks302ToLoopbackAndMetadata`；
  - `TestApplyProxyToTransport_ClearsEnvProxyAndBlocksMetadata`；
  - `TestLibraryAssets_SQLFilterAndLinuxColonPath`（超过 200 条资产且含 `/media/Re:Zero/S01E01.mkv`）；
  - `TestRunner_PausedQueueSkipsAutoKeepsManual`；
  - `TestBackupCreate_AIQuotaPrunedImmediately`；
  - `TestRestoreBackup_NormalizesInFlightCleanupRows`。

---

## 五、批次 P6.3：容器边界加固、驱动细节补齐与三代证据包全绿门禁

### T6.8 容器安全边界、驱动细节与版本统一（`R6-21`、`R6-22`）

- **对应编号**：`R6-21`、`R6-22`
- **涉及文件**：
  - `docker-entrypoint.sh:4-16`
  - `Dockerfile:19, 23-44`
  - `docker-compose.yml:14-17`
  - `internal/mcp/server.go:47`
  - `internal/slots/storage/providers/guangya/driver.go:154-166, 730-740`
  - `internal/slots/storage/providers/pan123/web_client.go:381, 443-465`
  - `internal/slots/storage/providers/pan123/upload.go:172, 297-302`
  - `internal/slots/storage/remote.go:349-382, 845, 899-909, 1003-1028`
  - `internal/engine/strm.go:542-699, 1770`
- **精确修改方案**：
  1. **`docker-entrypoint.sh` 安全加固（`R6-21`）**：
     - 严格校验 `PUID`、`PGID` 均为合法正整数（`^[1-9][0-9]*$`，禁止 `0` 或非数字用户名）。
     - 通过 `readlink -f` 解析 `DATA_DIR` 真实路径，严格限定仅当真实路径等于 `/data` 或其子目录（`/data/*`）时才允许自动 `chown`（禁止对 `/`、`/media`、`/strm` 或跨挂载符号链接执行递归 `chown`）。
     - 解决深层混合属主漏修与跨挂载保护：移除 `-maxdepth 3` 限制，改用 `-xdev`（严格禁止跨越挂载点边界，防止数据目录内的嵌套挂载卷被递归 `chown`）配合 `! -type l`（拒绝跟随符号链接），通过 `find "$REAL_DATA" -xdev ! -type l \( ! -user "$PUID" -o ! -group "$PGID" \) -print -quit` 检测任意深度（含 `>3` 层）是否存在非目标属主文件/子目录（覆盖 `cirro.db`/WAL、`backups/`、`mediawarp_cache/`），仅在命中时对非软链同文件系统条目执行 `chown -h "${PUID}:${PGID}"` 后再 `exec su-exec "${PUID}:${PGID}" /usr/local/bin/cirro "$@"` 降权。
  2. **`Dockerfile` / `docker-compose.yml` / 版本注入**：
     - `Dockerfile:29` 将 `COPY --chmod=0755` 改为 `COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh` + `RUN chmod 0755 /usr/local/bin/docker-entrypoint.sh`（兼容非 BuildKit）。
     - `Dockerfile:19` `-ldflags` 同步注入 `-X github.com/XziXmn/CloudGather/v2/internal/mcp.DefaultServerVersion=${VERSION}`。
     - `HEALTHCHECK` 通过 `su-exec` 或轻量无副作用 HTTP 探活运行，避免持续以 root 执行；`docker-compose.yml` 补充 `PUID`/`PGID` 配置注释示例。
  3. **驱动分页、404、路径与 STRM 细节补齐（`R6-22`）**：
     - `guangya/driver.go:154-166`：`listByParentOpenAPI` 同步改用去重计数 `len(seen)` 判 `Total`；`:730-740` `ResolveDirectURL` 保留 `%w` 包装 `os.ErrNotExist`。
     - `pan123/web_client.go:381, 443-465`：改用去重原始条目计数 `len(seenRawIDs)+len(seenRawNoID)` 替代累加重复页的 `rawFetched`。
     - `pan123/upload.go:172, 297-302`：秒传或 `upload_complete/v2` 返回 `FileId == 0` 时报错拦截（拒绝产出伪 `p123_0`）。
     - `OpenList.List`（`remote.go:349-382`）与 `WebDAV.List`（`:845`）：404 统一 `%w` 包装 `os.ErrNotExist`；`OpenList.List` 过滤含 `..`/`/` 非法文件名并提取 `hash_info` 填充 `Entry.Hash` + `Entry.HashAlg`；`WebDAV.List` 与 `Stat` 的 `HEAD` fallback 补填强 `ETag`。
     - `strm.go:542-699`：单线程与并发扫描统一按路径排序去重，并发循环每层检查 `ctx.Err()`；`strm.go:1770` 明确 `MaxDeletePct == 0` 语义（`0` 表示禁用比例阈值，不再静默篡改为 30%）。
- **避坑要点**：
  - `docker-entrypoint.sh` 必须保持纯 LF（无 CR），通过 `sh -n` 语法检查，并确保无 Docker 环境时仍能编写 shell 逻辑单测验证路径白名单、`PUID`/`PGID` 校验、深层混合属主与 `-xdev` 跨挂载保护。
- **必写回归测试**：
  - `TestEntrypointScript_WhitelistNestedMountAndDeepMixedOwner`（验证路径白名单拒绝 `/media`/`/`、无效 `PUID=0`/非数字拒绝、深层 `>3` 层混合属主修复覆盖、`-xdev` 与 `! -type l` 跨挂载/软链保护）；
  - `TestGuangya_OpenAPIPaginationAndResolveDirectNotExist`；
  - `TestPan123_WebClientDuplicatePageAndZeroFileIDRejected`；
  - `TestRemoteList_404IsErrNotExistAndRejectsTraversalName`（覆盖 `OpenList`/`WebDAV` 404、`..`/`/` 过滤、`hash_info`/`ETag` 提取）；
  - `TestStrm_DeterministicScanAndZeroMaxDeletePctSemantics`；
  - `TestCrossBuild_VersionInjectionForAPIAndMCP`（验证 `-ldflags` 同时注入 `api.AppVersion` 与 `mcp.DefaultServerVersion`）。

---

## 六、统一验收门禁（Phase 6 完成判定标准）

全部 3 个批次完成后，执行会话必须分层跑通并如实记录退出码与关键输出（禁止把计划目标写成当前结果）：

1. **干净源码副本 CI 全流程**（不含 `web/dist`、`.git`、`node_modules`、`tsbuildinfo`）：
   ```powershell
   npm --prefix web ci
   npx --prefix web tsc --noEmit -p web
   npm --prefix web run build
   go vet -mod=readonly ./...
   go test -mod=readonly -count=1 -timeout 180s ./...
   go test -mod=readonly -race -count=1 -timeout 240s ./...
   ```
   预期：全部退出码 `0`，前端主 chunk `< 500 kB` 无告警，13/13 包零竞态。

2. **历史基线证据包与协议升级后测试分层验收**：
   - **第一代 `Cirro-review-evidence.zip`**（冻结原包）：**19/19 PASS**（其中 `sub_review_test.go:80-81` 在首轮即满足 `!(verified && CAUGHT_UP)` 不变量，同步留档两轮契约迁移对照）；
   - **第二代 `Cirro-recheck.zip`**（冻结原包）：**6/6 PASS**（`extra_engine_test.go:44-67` 按 `T6.1` 三方 SHA-256 兼容契约核验通过）；
   - **第三代 `Cirro-phase5-recheck.zip`**（冻结原包）：如实记录基线复跑结果——`proof_engine_test.go/valid` 因旧夹具仅模拟 `list`/`get`/`put` 而被 `T6.3` 安全拒绝属于预期行为（严禁生产特判强求旧夹具 `10/10`）；
   - **仓内协议升级版夹具测试 + Phase 6 全量新增回归测试**（覆盖 `T6.1` ~ `T6.8` 全部场景，含第三代对应 10 场景与新增并发重命名冲突/深层混合属主/TG 7 页续翻）：**100% PASS 且 `-race` 零竞态**。

3. **双架构交叉编译、脚本与格式检查**：
   - `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ...` 与 `GOARCH=arm64 go build ...` 均通过（核验 `api.AppVersion` 与 `mcp.DefaultServerVersion` 均被正确注入）；
   - `docker-entrypoint.sh` 通过 `sh -n` 且纯 LF（无 CR）；
   - `git diff --check` 退出码 `0`。

4. **实机容器验收清单（无 Docker Daemon 环境明确标注“静态检查与脚本逻辑测试通过，待 Docker Daemon 实机验收”）**：
   - 模拟顶层 `1000:1000` + 深层（`>3` 层）`root:root` 的混合属主旧 `./v2-data`（含 `cirro.db`/WAL、`0o700` `backups/` 与 `0o700` MediaWarp L2 缓存）以及数据目录内嵌套挂载卷，确认 `-xdev` 不跨挂载且精准修复属主、降权运行且健康检查 `healthy`；
   - 模拟错误设置 `CIRRO_DATA=/media` 或 `PUID=0`，确认 entrypoint 安全拒绝修改外部目录或保持最小权限保护。

---

## 七、执行完成状态回填区（供执行会话更新）

| 批次 | 状态 | 执行日期 | 验证命令退出码 / 备注 |
| --- | --- | --- | --- |
| P6.1（`T6.1` ~ `T6.5`） | 已完成 | 2027-01-02 | 全量 `go vet -mod=readonly ./...` exit 0；全包 `-race` 零竞态；覆盖 `copyStreamWithBinding`（保留 `pan123`/`guangya` `*os.File` 快速路径）、`TargetHashAlg` 与历史三方 64 位 SHA-256 兼容、消费端禁 `etag`/仅 `FileID`/0 字节/无指纹、OpenList/WebDAV 临时名+受控提交、`validateOpenListJSONResponse`、光鸭 `waitTaskDone`、`phase` panic 收口、Windows `SameFile` 预热、重试 `ErrAlreadyExists` 不掩盖前次失败、以及 Phase 5 四大高危回归止血 |
| P6.2（`T6.6` ~ `T6.7`） | 已完成 | 2027-01-02 | 全量 `go vet -mod=readonly ./...` 与 `-race` 通过；前端 `tsc --noEmit` 与 `vite build` exit 0（主 JS `185.77 kB / gzip 56.71 kB`）；完成 `reconcileDisk` 全集两轮缺失确认与 `Stat` 清零、`CAUGHT_UP` 不变量、TG 公开频道持久化续翻状态机、单字片名匹配、`mirror_both` 镜像状态持久化与前端展示、`proxy.go`/`remote.go` SSRF 收口、`ListMediaAssetsByStorage` SQL 过滤、`LibraryAuditPanel` 切换清告警、MCP 盘符脱敏、暂停保留 `manual`、`ai-` 备份即时裁剪与恢复收敛 |
| P6.3（`T6.8`） | 已完成 | 2027-01-02 | `docker-entrypoint.sh` 纯 LF（`HAS_CR=False`）、`sh -n` exit 0、`PUID`/`PGID` 正整数校验、`/data` 白名单与 `-xdev ! -type l` 深层混合属主修复；`Dockerfile`/`docker-compose.yml` 双版本 `-ldflags` 注入与 `su-exec` 健康检查；Linux `amd64`/`arm64` 双架构交叉编译通过且各命中 `VER_HITS=2`；`strm.go` 确定性排序去重与 `MaxDeletePct==0` 禁用比例阈值语义 |
| 干净副本 CI + 分层证据包验收 | 已完成 | 2027-01-02 | 干净副本 CI：`npm ci` 0 漏洞、`tsc --noEmit` 0 错、`vite build` 主 JS `185.77 kB / gzip 56.71 kB`、`go vet` exit 0、常规 `go test` 13/13 包全绿（`mediawarp` 首次遇瞬态端口 `24684` 后重跑 `ok 5.188s`）、`-race` 13/13 包零竞态（`engine` 含新增重试回归测试 `ok 125.799s`，`mediawarp` `ok 11.034s`）；第一代 `Cirro-review-evidence.zip` **19/19 PASS**（exit 0）；第二代 `Cirro-recheck.zip` **6/6 PASS**（exit 0）；第三代 `Cirro-phase5-recheck.zip` **9/10 PASS**（`TestProofOpenList/htmlResponse` 已转 PASS，仅 `TestProofOpenList/valid` 因旧夹具无 `/api/fs/rename` 按 `T6.3` 预期被安全拒绝）；仓内 `TestOpenListProtocolV2_RenameCommitConflictAndBackupRollback` 全绿；`git diff --check` exit 0 |
| Docker 实机混合属主验收 | 待实机验收 | 2027-01-02 | 静态检查与脚本逻辑测试通过，待 Docker Daemon 实机验收（本机无 Docker CLI） |

> **显式迁移记录（共 6 处，均未放宽生产安全）**：计划既定 3 处（① 第三代 `proof_engine_test.go/valid` 冻结原包如实记录因无 rename 被安全拒绝；② `internal/slots/storage/phase5_storage_test.go:41-75`；③ `internal/sub/phase2_remediation_test.go:174-194`），以及经审核确认因 `T6.2` 安全升级需同步的 3 处旧测试夹具（④ `internal/engine/engine_test.go:64` 本地移除伪 `FileID` 后降级 `/play/path/s_mid/`；⑤ `internal/engine/workflow_regression_test.go:1575-1595` 先验证无指纹被拦再补指纹验证放行；⑥ `internal/sub/regression_test.go:1733` 补全 `RelPath: "/Show.2160p.中字/Show.S01E01.mkv"`）。

---

## 八、终局第七阶段收敛入口

第六阶段初版交付后，经 GPT 第四代独立复验（`Phase6-review.md`、`recheck-1798867107922/current.log`）与本轮深度终审确认：第一代 `19/19`、第二代 `6/6` 与第三代 `9/10` 冻结基线均已通过，但第四代专项测试仅 **8/15 通过、7 个失败**，且独立终审发现容器实机必炸 P0 与虚假通过测试：

- **GPT 第四代独立复验（0 误报）**：3 个 P0（OpenList 未核验最终文件即删旧备份导致 `corruptOverwrite`/`unknownCommit` 丢失原远端版本、条件覆盖未绑定目标版本致 `newerDuringUpload` 丢失并发更新、光鸭快速路径 `changedAndRestored` 未校验同批数据 GCID）、3 个 P1（WebDAV `MOVE` `207 Multi-Status` 含 `423 Locked` 误判成功、临时 `PUT` `412` 冲突仍发 `DELETE`、TG 续翻遇回调失败跳过消息）。
- **独立深度终审新增**：1 个容器实机必炸 P0（Alpine BusyBox `find -quit` 静默失效、`mkdir` 先于白名单、`HEALTHCHECK` 硬编码 `su-exec 1000:1000`）、9 组 P1 生产/安全/状态机缺口，以及 6 处虚假通过/浅层替代的 Phase 6 测试。

后续终局收敛修复与强制 12 条自审自查闸门统一按 **[08-phase7-final-convergence-plan.md](./08-phase7-final-convergence-plan.md)**（`R7-01` ~ `R7-18`，任务卡 `T7.1` ~ `T7.6`）执行并验收。
