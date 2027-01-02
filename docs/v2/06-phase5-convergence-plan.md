# Cirro V2 第五阶段（Phase 5）收敛修复执行规格

> **文档状态**：Phase 5 初版已实施（干净环境 CI、第一代 19/19 与第二代 6/6 证据包全绿），经第三代独立复验与二次深审后转入第六阶段收敛（详见 [07-phase6-convergence-plan.md](./07-phase6-convergence-plan.md)）  
> **前置规格**：[05-reliability-and-security-remediation-plan.md](./05-reliability-and-security-remediation-plan.md)  
> **编制日期**：2027-01-01  
> **审查来源**：
> 1. GPT 独立复验报告：`C:/Users/moo/.codex/visualizations/2027/01/01/01a2d17c-4e96-7940-a1c8-b2635cf72c32/check-1798816922234/recheck.md` 及新增证据包 `Cirro-recheck.zip`（原始 19/19 场景已全绿；新发现 3 个 P0、1 个 P1、1 个干净环境 CI 阻断与 4 项交付差异，全部经源码二次核验 **0 误报**）。
> 2. 二次全库深度源码审计新增发现：5 个 P0 级回归/漏拦、10 组 P1 级缺陷或半成品修复及多项 P2 交付缺口。  
> **追踪条目**：`R5-01` ~ `R5-24`（共 24 项），拆分 4 个批次、11 张可执行任务卡（`T5.1` ~ `T5.11`）。

> [!CAUTION]
> **上线警戒**：在第五阶段（`T5.1` ~ `T5.11`）全部收敛并通过干净环境 CI 门禁与两代外部复现证据包双过前，**严禁**开启无人值守自动清源（`GlobalCleanup`）、订阅洗版清理（`AllowUpgrade`）、大规模云盘 STRM `sync` 模式同步删除及生产镜像发布。补充警戒：在第六阶段（`T6.1` ~ `T6.8`）全部收敛并通过三代证据包全绿前，仍严禁开启无人值守自动清源与洗版清理；且在修复 `T6.3` 前，即便关闭 `GlobalCleanup`，OpenList/WebDAV 同步失败后的补偿回滚删除本身即存在误删并发写入者文件的风险。

---

## 一、给执行会话的施工纪律

1. **按批次串行推进**：严格遵循 `P5.1 → P5.2 → P5.3 → P5.4` 顺序施工。每完成一个批次，跑通全量 `go vet -mod=readonly ./...`、全包 `-race` 测试与对应专项测试，确认零回归后再进入下一批次。
2. **严格 TDD**：每张任务卡先补充能稳定复现缺陷的失败测试，再实施最小且完备的修复，最后确认转绿。
3. **禁止弱化测试**：严禁修改、跳过或放宽既有测试与两代外部复现证据包的断言；完整保留当前工作区四阶段有效改动，在原地收敛纠偏，禁止盲目 `git checkout` 丢弃改动。
4. **Fail-Closed 纪律**：凡涉及物理删除、覆盖写入、清理核验、远端扫描完整性、订阅作品身份匹配、盘库回退与外联/SSRF 校验，遇到错误、未知状态、截断、元数据缺失或无法证明对象一致性时一律**拦截并保留原数据**，绝不 fail-open。
5. **SQLite 兼容升级**：若新增列（如 `missing_strikes`），必须同步更新 `internal/store/schema.sql` 与 `internal/store/db.go` 的幂等迁移逻辑（`ensureColumn`），确保旧库无损升级与备份恢复兼容。

---

## 二、全局问题总览与编号映射表（24 项）

| ID | 来源 | 级别 | 模块 | 核心缺陷摘要 | 关键代码位置 | 任务卡 |
| --- | --- | --- | --- | --- | --- | --- |
| `R5-01` | GPT P0-01 + 深化 | P0 | 清理/TOCTOU | 本地与洗版清源核验后删前 TOCTOU；`fileSHA256Ctx` 缺 `os.SameFile`；`LocalDriver.Remove` 用 `os.RemoveAll` 可误删目录；`pan123`/`guangya` `Remove` 按路径重查未绑定核验过的 `FileID` | `internal/engine/runner.go:2039-2127, 2248-2335`, `internal/slots/storage/local.go:303` | T5.1 |
| `R5-02` | GPT P0-03 + 深化 | P0 | 清理核验 | 6 处“两边非空才比较”漏拦（证据缺失反放行删旧/删源）；单替代 `else` 分支缺 `allowedRoot`、缺本地 SHA-256，且 fallback 与 `TargetFileID`/`TargetHash` 语义冲突 | `internal/engine/runner.go:1910-1925, 1931-2026, 2054, 2311` | T5.1 |
| `R5-03` | GPT P1-01 + 深化 | P0/P1 | 取消/状态机 | `ctx.Err()` 取消后仍提交并物理删除；取消误打永久 `blocked`；`RecoverStaleRuns` 误将 `deleting` 滚回 `ready`；`WaitActiveCleanups` WaitGroup 并发 panic 风险；去重漏 `verifying`/`deleting`；`FinishCleanupStatus` 丢错；无 panic 兜底释放 `verifying`；`UpdateCleanupStatus` 未排除 `deleting` | `internal/engine/runner.go:2119-2127, 2273-2335, 2442-2487`, `internal/store/db.go:393`, `internal/store/repos.go:1174-1177, 1358-1361`, `internal/store/subscriptions.go:1337-1340` | T5.1 |
| `R5-04` | 二次深审 | P0 | 存储驱动 | `pan123.resolveDirID` 与 `guangya.resolveDirID` 目录不存在未 `%w` 包装 `os.ErrNotExist`，导致向 123/光鸭同步新建嵌套子目录 100% 报错失败，且 `reconcileDisk` 整剧目录被删无法回退 `missing` | `internal/slots/storage/providers/pan123/openapi.go:769, 1063`, `internal/slots/storage/providers/guangya/driver.go:332, 599`, `internal/engine/sync_decision.go:29-32`, `internal/sub/engine.go:1449` | T5.2 |
| `R5-05` | 二次深审 | P0 | 光鸭清源 | 光鸭上传 `finalizeEntry` 返回 32 位 `md5Hex`，而 full API `Stat`/`List` 返回 40 位 `GCID`（OpenAPI 返空），导致光鸭自动清源 100% 哈希不匹配必死拦截 | `internal/slots/storage/providers/guangya/upload.go:610`, `internal/slots/storage/providers/guangya/driver.go:255`, `internal/engine/runner.go:2314` | T5.2 |
| `R5-06` | GPT 交付差异 + 二次深审 | P1 | 写入/分页/同步 | OpenList/WebDAV 写入与 `Stat` 缺 `FileID`/强 `ETag`/`hash_info` 致清源恒拦；`strictSizeReader` + `req.ContentLength = size` 致超长流与 `size==0` 非空流静默截断；`guangya/upload.go` 轻信 `fi.Size()`；`pan123/web_client.go` 缺 `Total` 截断检查；`guangya/driver.go` 跳过非法文件名后误报截断；`tryAtomicLocalLink` 未解软链/无并发锁/缺 `IsDir`；兼容路径缺 `defIfMissing=true`；`workflow_v2.go` 跳过仍写 `SYNCED` | `internal/slots/storage/driver.go:34-74`, `internal/slots/storage/remote.go:465-476, 572-630, 714-720, 1043-1144`, `internal/slots/storage/providers/guangya/upload.go:520-577`, `internal/slots/storage/providers/guangya/driver.go:260`, `internal/slots/storage/providers/pan123/web_client.go:436-455`, `internal/engine/runner.go:38-95, 1065-1071`, `internal/engine/workflow_v2.go:509-515` | T5.2 |
| `R5-07` | 二次深审 | P1 | STRM 防误删 | `CheckSafetyGate` 传完整 `p.Safety` 使超 `MaxDeletePct` 正常批量删除永远无法进入 `StrmProtectionManager` 推进 3 轮宽限期；命中 `ErrAlreadyExists` 漏写状态索引；`walkDirVisitKey` 多软链并发路径抖动 | `internal/engine/strm.go:1651, 1759` | T5.3 |
| `R5-08` | GPT P0-02 + 深化 | P0 | 洗版快照 | `enqueueUpgradeCleanups` 重 `Stat` 无条件覆盖旧文件身份快照、未填 `HashAlg`/`NewHashAlg`、`LocalDriver.Stat` 伪路径 `FileID` 无法防复用、跨轮分拆旧合集永久拦截；`landed_size` 残留旧值；秒传/分享 `newSize` 污染；离线洗版未用 `actualMediaQualityAndPrio` 且 Priority 2 缺 `newlyLanded` 差分；秒传 `1958` 漏 `extractEntryEpisodesWithContext`/`seasonCoversWithPath`；分享 `2445-2459` 推导漏 `matchSeriesIdentity` | `internal/sub/engine.go:880-944, 1954-2098, 2443-2548, 3317-3431`, `internal/store/subscriptions.go:691`, `internal/slots/storage/local.go:349-378` | T5.4 |
| `R5-09` | 二次深审 | P0 | 订阅排期 | T2.3 手动总集数逻辑运算符写反（`s.ManualTotalEpisode \|\| !hasScheduleOv \|\| !hasLiveSchedule`），导致所有正常 TMDB 连载剧未播/未定档集数全部提前进 `missing` | `internal/sub/engine.go:1872` | T5.5 |
| `R5-10` | 二次深审 | P0 | 作品身份匹配 | `isDedicatedSubDir` 与 `matchSeriesIdentity` 存在 5 处漏拦与误杀：`reVersionOrTagSubdir` 无锚点放行异剧子目录；季目录 `/tv/剧名/Season 01` 被判非专属致全量拒认；分享包顶层目录如 `/群主分享/...` 整包拒转；重叠检测漏比 `StorageID` 且跳过 `completed`；单视频深层 BDMV/收藏年份目录与单字片名误杀 | `internal/sub/engine.go:611-733, 1557, 2307`, `internal/sub/types.go:577` | T5.5 |
| `R5-11` | 二次深审 | P0 | 分享过滤 | `ADD-04` 仅修一半：无显式集号合集分享包过滤后 `len(packEpsSet)==0` 但 `len(allVideoIDs)>0` 时仍掉入 `else { fileIDs = allVideoIDs }` 全量转存；单文件升级判定仍用包级 `candPrio` | `internal/sub/engine.go:2281-2385` | T5.5 |
| `R5-12` | 二次深审 | P1 | 队头阻塞/对账 | `pendingEpsByFP`/`execEpsByFP` 未归一化单视频 `hc.Episodes`，致电影/成人队头阻塞未解；`reconcileDisk` 中 `SeasonNum==0` 无法回退、缺连续缺失计数（`missing_strikes`）、认领与回退顺序倒置、深度 > 3 瘫痪全盘回退 | `internal/sub/engine.go:1309, 1362, 1441-1464, 2683-2739` | T5.6 |
| `R5-13` | 二次深审 | P1 | 双盘镜像 | 跨驱动副盘 `ResolveOffline` 失败漏跳过仍调 `CreateOfflineTask`；主盘先 `verified` 后副盘离线 10 分钟必报 `failed` 死锁；前端 `SubCard`/`SubDetailDialog` 缺副盘镜像结果状态 | `internal/sub/engine.go:2166-2184, 3411-3425`, `web/src/views/subscriptions/SubCard.tsx:143-147`, `web/src/views/subscriptions/SubDetailDialog.tsx:142` | T5.6 |
| `R5-14` | 二次深审 | P1 | 解析/TG/AI | `meta_ai.go` 未转义 `</candidate_title>` 可闭合逃逸提示词隔离；规则组未转语义摘要；`tg_public.go` 中间页失败跳水位丢消息与空/公告页清空 Bot 提示；`reZhCNKeywords` 漏 `(?i)`；`SeasonCovers` 端点季失效；`reEpUpdateTo` 小数体积/分辨率误展开；`ComputeConfidence` 漏 `adult` | `internal/engine/meta_ai.go:657-662`, `internal/sub/engine.go:2885-2886`, `internal/sub/tg_public.go:240-349`, `internal/sub/types.go:73, 93, 343-358, 444-466, 655` | T5.6 |
| `R5-15` | 二次深审 | P1 | 鉴权/密码 | 前端已移除密码 `.trim()`，但后端仍强制 `strings.TrimSpace(in.AdminPassword)` 而登录校验不 trim，含首尾空格密码保存后立即自锁；`BackupSettingsPanel.tsx` 残留 `.trim()` | `internal/api/server.go:2729`, `internal/api/server_ext.go:348`, `web/src/views/settings/BackupSettingsPanel.tsx:140` | T5.7 |
| `R5-16` | 二次深审 | P1 | 任务暂停 | `isAutoTriggerSource` 精确匹配 `"webhook"` 未匹配 `webhook:*` 前缀，5 大真实 Webhook 适配器全部穿透暂停 | `internal/engine/runner.go:356-364`, `internal/api/webhook.go:667, 744, 788, 870, 1149` | T5.7 |
| `R5-17` | 二次深审 | P1 | 媒体库巡检 | `audit_cloud.go` 循环内 `if scanIncomplete { break }` 遇深度 6 即砍断整个 BFS 队列且永久拒写快照；本地 `seriesDir` 退化漏改 2 处；Linux 根 `/` 清空全表且逐行删；MCP `library.audit` 漏脱敏 `ScannedRoot`/`FailedDirs`；前端切换存储未过滤资产/统计且残缺扫描仍覆写视图；3 处“本地/STRM”残留文案 | `internal/engine/audit_cloud.go:364-368, 557-559`, `internal/engine/runner.go:2846, 2875`, `internal/store/repos.go:2194-2205`, `internal/api/server.go:689-703`, `web/src/views/files/LibraryAuditPanel.tsx:83-164, 218`, `internal/store/db.go:1638`, `web/src/data/moduleCatalog.ts:87` | T5.7 |
| `R5-18` | 二次深审 | P1 | SSRF 防护 | `OpenListDriver.ResolveDirectURL` 仅检 `"元数据"` 子串且跳过 loopback；`WebDAV`/`streamHTTPClient` 缺拨号期 DNS/IP 校验且 `direct` 拼明文账密；`ApplyProxyToTransport` 直连跳过/DNS 失败 fail-open/仅拨 `ips[0]`/SOCKS5 未查 DNS；`TGBridgeClient` 仅拨 `ips[0]`；`SolveCloudflare` 放行内网/回环解析 | `internal/slots/storage/remote.go:39-53, 508-523, 657-661, 1152-1190`, `internal/store/proxy.go:207-263`, `internal/sub/tg_client.go:53`, `internal/sub/cf_solver.go:191-199` | T5.8 |
| `R5-19` | 二次深审 | P1 | 恢复/MCP | 备份恢复维护期门控漏拦带写库副作用的 `GET /api/v2/bootstrap`；`VerifyAndDeleteCleanupContext` 无恢复门控；`stopServerQuietly` 漏调 `WaitActiveCleanups`；MCP `backup.create` 仅 60s 频控缺数量配额，可轮转挤出管理员历史备份 | `internal/api/server_ext.go:96, 572-580`, `internal/api/server.go:774-782, 1246`, `internal/engine/runner.go:2470`, `cmd/cirro/main.go:363-388`, `internal/store/repos.go:2821` | T5.8 |
| `R5-20` | 二次深审 | P1 | 缓存/并发 | MediaWarp `activeSFKeys`/`activeRedir` 缺引用计数致二次失效漏 `Forget` + `ClearCache` 漏 `Forget(s.cacheSF)`；`SyncExtZhAIFallback` 两处调用方吞错；订阅引擎 `cfgMu` 漏锁 20+ 处读访问 | `internal/mediawarp/mediawarp.go:419-443, 980-1007`, `internal/api/server.go:2759`, `internal/api/server_ext.go:2036`, `internal/sub/engine.go:52, 152-190`, `internal/sub/magnet_activity.go:866` | T5.9 |
| `R5-21` | GPT CI 阻断 + 深化 | P0/CI | CI 工作流 | 干净 checkout 先跑 `go vet`/`go test`/`-race` 后构建 `web/dist`，必触发 `web/embed.go:8` 报错；Fork PR 无条件 `cache-to: type=gha,mode=max` 失败；`Dockerfile` 缺 `--platform=$BUILDPLATFORM` 与 Go 交叉编译致 QEMU ARM64 极慢；`docker` job 隐式依赖 `node` | `.github/workflows/docker-build.yml:47-63, 78, 124`, `web/embed.go:8`, `Dockerfile:2-19` | T5.10 |
| `R5-22` | GPT 交付差异 + 深化 | P1 | Docker 兼容 | `docker-compose.yml` `timeout: 3s` 覆盖 `Dockerfile` `5s`；非固定 UID `USER cirro` 导致老部署 `./v2-data`（含 `cirro.db`、`0o700` `backups/`、`0o700` MediaWarp L2 缓存）及挂载 `/media`/`/strm` 升级权限拒绝 | `docker-compose.yml:22`, `Dockerfile:23-36`, `cmd/cirro/main.go:81`, `internal/engine/runner.go:3348, 3359`, `internal/mediawarp/cache.go:302, 530` | T5.10 |
| `R5-23` | GPT 交付差异 + 深化 | P2 | 清理队列 UI | `LogsView.tsx` 将 `verifying`/`deleting` 全标为「已拦截」，且 `deleting` 行仍渲染可点击的「忽略」按钮（必撞 409）；`types.ts` 缺 `'verifying' \| 'deleting'` | `web/src/data/types.ts:264`, `web/src/views/LogsView.tsx:433-434, 792-822` | T5.11 |
| `R5-24` | GPT 交付差异 + 二次深审 | P2 | 仓库/版本 | `web/tsconfig.tsbuildinfo` 被 Git 追踪导致每次构建脏 diff；`internal/mcp/server.go:50` 默认构造硬编码 `"v0.1.0"`；需明确 Tag 与 `workflow_dispatch` 推送策略 | `.gitignore`, `web/tsconfig.tsbuildinfo`, `internal/mcp/server.go:50` | T5.11 |

---

## 三、批次 P5.1：数据安全与不可逆操作闭环（优先阻断项）

### T5.1 清理执行链路原子性、TOCTOU、取消边界与状态机闭环（`R5-01`、`R5-02`、`R5-03`）

- **对应编号**：`R5-01`、`R5-02`、`R5-03`
- **涉及文件**：
  - `internal/engine/runner.go:1895-2130, 2248-2350, 2440-2492`
  - `internal/slots/storage/local.go:303`
  - `internal/slots/storage/providers/pan123/openapi.go`（删除入口）
  - `internal/slots/storage/providers/guangya/driver.go`（删除入口）
  - `internal/store/db.go:393`
  - `internal/store/repos.go:1174-1177, 1358-1361`
  - `internal/store/subscriptions.go:1337-1340`
- **精确修改方案**：
  1. **本地清源 TOCTOU 根治（跨 Windows/Linux 通用“同目录原子隔离 → 复核 → 删除/还原”）**：
     - 核验阶段 `fileSHA256Ctx` 改为打开单个 `*os.File` 后立即对 `f.Stat()` 与 `linfo` 执行 `os.SameFile(linfo, finfo)` 校验（拒绝软链与竞态替换），再从该句柄读取计算 SHA-256。
     - 完成远端/本地目标校验且确认 `ctx.Err() == nil` 后，先执行 `db.CommitCleanupDelete(id)`；失败或返回 `false` 立刻停止。
     - 物理删除前禁止直接 `os.Remove(item.File)`：先在源文件同目录执行 `os.Rename(item.File, quarantinePath)`（如 `.cirro-del-<id>-<rand>.tmp`）；随后对 `quarantinePath` 打开句柄执行 `Lstat`（非目录、非软链）+ `Size == item.ExpectedSize` + SHA-256 校验：
       - 若校验一致：执行 `os.Remove(quarantinePath)` 并调用 `FinishCleanupStatus(id, "deleting", "deleted", ...)`；
       - 若校验不一致（说明在核验与隔离之间被替换！）：仅在原路径 `item.File` 不存在时原子 `os.Rename(quarantinePath, item.File)` 还原（若原路径已被占用则保留 `quarantinePath` 不覆盖新文件并在 reason 中报告隔离路径），调用 `FinishCleanupStatus(id, "deleting", "blocked", ...)` 拦截。
     - 若远端目标校验阶段返回错误但 `ctx.Err() != nil`，禁止进入 `CommitCleanupDelete` 也禁止标 `blocked`。
  2. **`sub_upgrade` 远端与本地删除身份绑定**：
     - 在 `internal/slots/storage` 定义可选接口（如 `IdentityRemover`）：`RemoveByID(ctx context.Context, relPath, expectedFileID string) error`。
     - `pan123` 与 `guangya` 实现该接口：先校验 `expectedFileID` 与当前目标 `FileID` 一致，仅向远端删除 API 提交已核验的 `expectedFileID`，严禁按 `relPath` 重新查询拿新 `FileID` 删新文件。
     - `LocalDriver.Remove` 针对单个普通文件删除路径禁止调用 `os.RemoveAll`（或在接口侧新增 `RemoveFile`：先 `Lstat` 确认非目录非软链再 `os.Remove`），杜绝路径被替换成目录后整目录删除；`sub_upgrade` 本地旧文件同样走上述“原子隔离 → 复核 → 删除/还原”流程。
  3. **全量消除 6 处“两边非空才比较”并收口单替代分支**：
     - `runner.go:1910`：`if ref.FileID != "" && rInfo.FileID != ref.FileID`（移除 `&& rInfo.FileID != ""`）。
     - `runner.go:1914-1922`：只要 `ref.Hash != ""`，本地存储（`rSt.DriverType == "local"`）一律计算真实 SHA-256 比对（不再依赖 `strings.EqualFold(ref.HashAlg, "sha256")`）；远端存储要求 `rInfo.Hash != "" && strings.EqualFold(rInfo.Hash, ref.Hash)`。
     - `runner.go:2021`：`if item.TargetFileID != "" && newInfo.FileID != item.TargetFileID`。
     - `runner.go:2024`：`if item.TargetHash != ""` 时本地算 SHA-256、远端要求 `newInfo.Hash != "" && strings.EqualFold(newInfo.Hash, item.TargetHash)`。
     - `runner.go:2054`：`if item.SourceMtimeNs > 0 && oldInfo.MtimeNs != item.SourceMtimeNs`。
     - `runner.go:2311`：`if item.TargetFileID != "" && remoteEntry.FileID != item.TargetFileID`。
     - `runner.go:1931-2026`（单替代 `else` 分支）：① 补齐 `if !allowedRoot(newSID, newPath)` 拦截；② 补齐本地 SHA-256 校验；③ 与 `TargetFileID`/`TargetHash` 冲突的 fallback 逻辑仅允许在历史无指纹记录（`item.TargetFileID == "" && item.TargetHash == ""`）时触发，且命中替代文件后必须同步更新 `newSt`、校验作品剧名身份（不得仅凭集号）。
  4. **取消边界与清理状态机完整闭环**：
     - 在 `CommitCleanupDelete` 之前与物理删除之前均检查 `if ctx != nil && ctx.Err() != nil`：若已取消，使用 `FinishCleanupStatus(id, "verifying", "ready", "任务取消或服务停机，已退回待核验队列")` 恢复为 `ready`，绝不提交 `deleting` 也不打 `blocked`。
     - 核验中途（`Stat` / 哈希 / `Ping`）若返回 `errors.Is(err, context.Canceled)` 或 `errors.Is(err, context.DeadlineExceeded)` 或 `ctx.Err() != nil`，统一滚回 `ready`（不得标 `blocked`）。
     - `internal/store/db.go:393` `RecoverStaleRuns()` 拆成两条 SQL：
       - `UPDATE deletion_queue SET status='ready', updated_at=? WHERE status='verifying'`
       - `UPDATE deletion_queue SET status='blocked', reason='服务在物理删除过程中中断，结果未知，需人工核实', updated_at=? WHERE status='deleting'`
     - `WaitActiveCleanups` / `VerifyAndDeleteCleanupContext`（`runner.go:2440-2487`）：移除无锁保护的 `sync.WaitGroup`，改为 `sync.Mutex` + `sync.Cond`（维护 `activeCount int`），避免并发 `Add(1)` 与 `Wait()` 触发 Go runtime panic。
     - `EnqueueCleanup`（`repos.go:1174`）与 `EnqueueUpgradeDeletionWithSnapshot`（`subscriptions.go:1337`）去重查询改为 `status IN ('ready','verifying','deleting','blocked')`；命中 `verifying` 或 `deleting` 时直接返回 `existingID` 且不得修改状态或元数据。
     - 检查全部 `FinishCleanupStatus` 返回值 `(ok, err)`，`err != nil` 或 `!ok` 时必须记录明确 `err`/`warn` 日志（禁止 `_, _ =` 静默吞错）。
     - `verifyOneCleanupItem` 入口增加 `defer recover()` 兜底：若核验过程发生 panic 且仍处于 `verifying`，回滚为 `blocked`（说明核验异常中断）并记录日志，防止永久卡死。
     - `UpdateCleanupStatus`（`repos.go:1359`）SQL 条件改为 `status NOT IN ('deleted','dismissed','deleting')`。
- **避坑要点**：
  - 原子 `os.Rename` 隔离文件命名须避开媒体扩展名（使用 `.tmp` 结尾），防止扫描器或 Emby/STRM 误认；
  - 若 `CommitCleanupDelete` 返回 `false`（并发被忽略），立刻退出且不得动磁盘文件；
  - `RecoverStaleRuns` 切勿把 `deleting` 滚回 `ready`，因为物理删除可能已经执行。
- **必写回归测试**：
  - `TestCleanupLocalTOCTOU_ReplaceDuringRemoteStat`：核验远端期间替换源文件，断言新文件未被删、隔离失败转 `blocked`、原内容或新内容均未丢失；
  - `TestCleanupSubUpgrade_RemoteMissingEvidenceBlocked`：分别构造 `TargetFileID`/`TargetHash`/`SourceMtimeNs` 在到期 `Stat` 时变空，断言均 `blocked` 且驱动零删除调用；
  - `TestCleanupSubUpgrade_RemoveByIDRejectsSwappedFile`：模拟驱动在 `Stat` 与 `Remove` 间替换 `FileID`，断言驱动拒绝删除新文件；
  - `TestCleanupCancelBeforeCommitReturnsReady`：远端 `Stat` 返回瞬间取消 `ctx`，断言 `deleted=0`、状态回退为 `ready` 而非 `blocked`/`deleting`；
  - `TestRecoverStaleRuns_VerifyingReadyDeletingBlocked`：预置 `verifying` 与 `deleting` 各一条，断言重启恢复后分别为 `ready` 与 `blocked`；
  - `TestWaitActiveCleanups_ConcurrentStressRace`：高并发调用 `VerifyAndDeleteCleanupContext` 与 `WaitActiveCleanups` 在 `-race` 下无 panic、无竞态；
  - `TestEnqueueCleanup_DedupsVerifyingAndDeleting`：状态为 `verifying`/`deleting` 时重复入队，断言不插入第二条 `ready`。

---

### T5.2 存储驱动 `os.ErrNotExist` 规范化、光鸭/OpenList/WebDAV 凭据与写入完整性加固（`R5-04`、`R5-05`、`R5-06`）

- **对应编号**：`R5-04`、`R5-05`、`R5-06`
- **涉及文件**：
  - `internal/slots/storage/providers/pan123/openapi.go:769, 1063`
  - `internal/slots/storage/providers/pan123/web_client.go:436-455`
  - `internal/slots/storage/providers/guangya/driver.go:255, 260, 332, 599`
  - `internal/slots/storage/providers/guangya/upload.go:520-577, 610`
  - `internal/slots/storage/driver.go:34-74`
  - `internal/slots/storage/remote.go:465-476, 572-630, 714-720, 1043-1144`
  - `internal/engine/runner.go:38-95, 1065-1071`
  - `internal/engine/workflow_v2.go:509-515`
- **精确修改方案**：
  1. **`os.ErrNotExist` 统一包装**：
     - `pan123/openapi.go:769` 与 `guangya/driver.go:332`：`resolveDirID` 未找到目标段时改为 `fmt.Errorf("...目录不存在：%s: %w", nextPath, os.ErrNotExist)`。
     - 排查 `pan123`、`guangya`、`remote.go` 所有 `Stat`/`List` 错误分支，确保目标文件或父目录不存在时均能被 `errors.Is(err, os.ErrNotExist)` 命中，同时确保认证失效、限流、网络超时等错误**绝不**误包 `os.ErrNotExist`。
  2. **光鸭 MD5 vs GCID 对齐**：
     - `guangya/upload.go:610` 的 `finalizeEntry` 与 `guangya/driver.go:255` 的 `List`/`Stat` 统一 `Entry.Hash` 口径：优先统一使用 `gcidHex`（full API `Stat` 实际返回的摘要）；若某一上传分支（如仅拿到 `md5Hex` 而无 `gcidHex`）未产出 GCID，则上传后执行一次受控 `Stat` 回查或置 `Hash = ""` 避免把 MD5 填进与 GCID 比对的字段，保证 `TargetHashAlg` 与 `Entry.Hash` 口径严格一致。
  3. **OpenList / WebDAV 身份凭据补齐**：
     - OpenList `Stat`（`remote.go:465-476`）解析 `data.hash_info`（优先 `sha256`/`sha1`/`md5`）与 `data.id`/`sign`；`WriteStream`（`remote.go:630`）成功后回查 `Stat`（失败仅记日志不报错写入失败，按 fail-closed 留空凭据阻断自动清源）以填回 `Entry.FileID` 与 `Entry.Hash`。
     - WebDAV `Stat` / `WriteStream` 解析响应头 `ETag`（严格剔除弱 ETag `W/` 前缀，拒绝将弱 ETag 作为强一致性凭据）；文档/提示语明确说明不支持强 `ETag` 的 WebDAV 后端在自动清源时将被安全机制拦截。
  4. **写入长度完整性消除截断盲区**：
     - 修改 `OpenList`/`WebDAV` `WriteStream` 对 `strictSizeReader` 的处理：由于设置 `req.ContentLength = size` 后 Go `net/http` 只读满 `size` 字节即停，永远不会读到 `size+1`，因此需要在上传结束后额外探测源 reader 是否仍有剩余字节（如 `strictSizeReader.CheckExactEOF()` 再试读 1 字节；对 `size == 0` 同样必须探测 1 字节确保确实为空流）——若检测到超长数据，立刻尝试回滚删除刚写入的远端文件（仅限新建/或提示写入流超长中止），并返回明确错误，不得返回成功覆盖完好目标。
     - `guangya/upload.go:520-577`：读取 `*os.File` 时不盲信初始 `fi.Size()`，由 `CalculateFileHashesContext` 累计实际读取字节数并与已知 `size` 严格比对，不相等立即报错中止。
  5. **分页与同步边界细节修复**：
     - `pan123/web_client.go:436-455`：增加 `Total` 字段校验，总条目不足且返回空页或达页数上限时报错中止（与 OpenAPI 对齐）。
     - `guangya/driver.go:260`：单独维护 `rawFetched` 计数器累加每次 `len(resp.Data.List)`，用 `rawFetched < resp.Data.Total` 判断提前结束，避免因过滤非法文件名导致 `len(out) < Total` 永久误报分页截断。
     - `tryAtomicLocalLink`（`runner.go:38-95`）：防掉盘校验前 `EvalSymlinks` 解软链、检查非目录（拒绝将目录当作文件链接），并加目标路径写锁（与 `localWriteLockFor` 对齐）。
     - `runner.go:1065-1071`：兼容路径条件覆盖策略对齐 `workflow_v2.go:341-345` 的全关兜底 `defIfMissing=true`。
     - `workflow_v2.go:509-515`：目标已存在且跳过（`ErrAlreadyExists`）时不再误写 `SYNCED` 状态。
- **避坑要点**：
  - `os.ErrNotExist` 仅包裹明确的“资源不存在”语义，不得吞掉网络错误或 HTTP 5xx；
  - OpenList `hash_info` 不同后端返回的键可能大小写不一，解析时统一转小写；
  - WebDAV 遇到 `W/"..."` 弱 `ETag` 必须丢弃。
- **必写回归测试**：
  - `TestPan123AndGuangya_StatMissingParentDirIsErrNotExist`：模拟嵌套新目录不存在，断言 `errors.Is(err, os.ErrNotExist)` 且同步任务能自动创建目录并写入成功；
  - `TestGuangya_UploadHashMatchesStatGCID`：模拟上传与 `Stat`，断言光鸭延迟清源核验通过（不再因 MD5 vs GCID 拦截）；
  - `TestRemoteWriteStream_RejectsOversizedAndNonEmptyZeroSize`：构造声明 5 字节实传 8 字节及声明 0 字节实传 2 字节，断言 `OpenList`/`WebDAV` 均报错拒绝；
  - `TestGuangya_ListSkipsIllegalNameNoFalseTruncation`：模拟 `Total=2` 含 1 条非法文件名与 1 条正常文件，断言正常完成不误报截断；
  - `TestPan123WebClient_ShortPageRejected`：模拟返回空页但未达 `Total`，断言报错中止。

---

### T5.3 STRM 防误删门控语义与状态索引收敛（`R5-07`）

- **对应编号**：`R5-07`
- **涉及文件**：
  - `internal/engine/strm.go:1651, 1759`
  - `internal/engine/strm_test.go`（或对应 STRM 回归测试）
- **精确修改方案**：
  1. **`CheckSafetyGate` 与 `StrmProtectionManager` 职责分工**：
     - `CheckSafetyGate`（`strm.go:1759`）仅负责**灾难性硬阻断**：`!walkRes.complete`（扫描截断/不完整）、`stats.Failed > 0`（本轮有读取/写入失败）、`stats.FlattenCollision`（平铺冲突）、以及 `minFileCount` 基线保护。
     - 单轮删除比例超过 `MaxDeletePct` 时，**不再**在 `CheckSafetyGate` 一刀切硬拦截，而是交由 `StrmProtectionManager.ProcessScoped` 接管进入 `GraceRuns`（默认 3 轮）宽限期——连续 3 轮确认文件持续消失后才放行删除，期间文件回归即重置计数并记录告警日志。
  2. **已有合法 STRM 补齐归属索引**：
     - `strm.go:1651` 命中 `!shouldOverwrite && errors.Is(werr, storage.ErrAlreadyExists)` 时，补调 `r.db.UpsertFileStateWithRemote(effectiveScopeKey, strmRel, f.FileID, f.Path, int64(len(content)), f.MtimeNs, "", "STRM_SYNCED")`（仅在确认对应源文件存在时更新归属）。
  3. **多软链并发遍历确定性**：
     - 对 `walkDirVisitKey` 并发扫描下的同真实路径多别名场景，改为按字典序确定的规范路径去重，消除不同 goroutine 调度顺序引发的 STRM 路径漂移抖动。
- **避坑要点**：
  - 宽限期逻辑绝不能在 `!walkRes.complete`、`stats.Failed > 0` 或 `ctx.Err() != nil` 时推进计数。
- **必写回归测试**：
  - `TestStrmSync_OverMaxDeletePctEntersGraceRuns`：模拟超 `MaxDeletePct` 删除比例连续运行 3 轮，验证第 1~2 轮暂缓保护、第 3 轮放行；验证若第 2 轮文件恢复则计数归零；
  - `TestStrmSync_ErrAlreadyExistsRecordsStateIndex`：预先放置目标 STRM 后执行 `shouldOverwrite=false` 同步，断言 `file_states` 中存在归属记录。

---

## 四、批次 P5.2：订阅引擎回归清零

### T5.4 洗版身份快照与三入口数据一致性闭环（`R5-08`）

- **对应编号**：`R5-08`
- **涉及文件**：
  - `internal/sub/engine.go:880-944, 1954-2098, 2443-2548, 3317-3431`
  - `internal/store/subscriptions.go:691`
  - `internal/slots/storage/local.go:349-378`
- **精确修改方案**：
  1. **`enqueueUpgradeCleanups`（`engine.go:880-944`）防历史快照覆写**：
     - 若历史记录 `grp.prev.LandedFileID != ""` 或 `grp.prev.LandedSize > 0`，先与 `oldDrv.Stat(ctx, grp.oldPath)` 结果核对：
       - 若 `Stat` 返回 `os.ErrNotExist`、`oi.IsDir`、`oi.FileID != grp.prev.LandedFileID`（双方非空或历史非空而现为空）、或 `oi.SizeByte != grp.prev.LandedSize`（历史 `> 0` 时），说明旧路径已被清理或被新文件复用，**严禁覆写快照，直接 `continue` 跳过入队并记录告警日志**。
       - 仅当历史快照与当前 `Stat` 无冲突时，才允许补充历史缺失的非冲突元数据（如 `MtimeNs`、`Hash`）。
     - 若历史 `grp.prev` 既无 `LandedFileID` 又无 `LandedSize > 0`（本地盘或无记录老数据），必须拒绝凭空把当前路径登记为待删旧版。
     - 填充 `HashAlg` / `NewHashAlg`；对本地存储主动计算真实 SHA-256 哈希，不依赖 `LocalDriver.Stat` 返回的纯路径哈希 `sha1(normRel)[:8]`。
     - 跨轮分拆旧合集时，复用并合并已有同 `oldPath` 的 `sub_upgrade` 队列项的 `CoveredEpisodes` 与 `ReplacementRefs`。
  2. **修复 `landed_size` 残留旧值与三入口数据污染**：
     - `internal/store/subscriptions.go:691`：`landed_size` 更新 SQL 改为当切换到新的 `landed_path` 且 `excluded.landed_size <= 0` 时置 `0`（绝不保留旧文件的体积）。
     - 秒传入口（`engine.go:2045-2056`）与分享入口（`engine.go:2485-2505`）：新文件大小 `newSize` 仅从 `matchNewlyLandedEp` 实际命中的新文件取；若驱动返回 `0` 则置 `0`，严禁残留旧文件或候选包体积；`BestVersionFull` 写回 `CurrentPriority` 改用实际落盘分集的最低优先级而非候选包 `candPrio`。
     - 秒传入口（`engine.go:1958`）：改为 `extractEntryEpisodesWithContext(s, ent.Name, ent.Path)` 并叠加 `seasonCoversWithPath` 过滤。
     - 分享入口（`engine.go:2445-2459`）：推导 `targetShareEps` 时补全 `matchSeriesIdentity`、`seasonCoversWithPath`、`extractEntryEpisodesWithContext`。
     - 离线入口（`engine.go:3317-3431`）：① `3411`、`3429` 行改用 `actualMediaQualityAndPrio` 计算实测画质与优先级再决定洗版与落盘（防止虚标 4K 实下 720p 误删高画质旧版）；② Priority 2 目录扫描补入库前目录快照差分，禁止误认目录内既有旧副本为本次新落盘文件；③ `3317-3331` 行补 `inSubTargetRange(s, me)` 过滤。
- **避坑要点**：
  - 兼容多集旧文件分轮升级时，务必保证只有未进入 `deleting`/`deleted` 的同路径记录才允许合并。
- **必写回归测试**：
  - `TestEnqueueUpgradeCleanups_DriftedOldFileNotQueued`（对应 GPT P0-02）：入队前将旧路径文件替换为无关新文件，断言未入队、新文件未删；
  - `TestMarkEpisodeVerified_NewPathZeroSizeClearsOldSize`：升级新路径但驱动未报大小时，断言 `landed_size == 0` 而非旧文件大小；
  - `TestOfflineUpgrade_UsesActualLandedQuality`：候选标题虚标 4K、实际落盘 720p 时，断言不触发洗版删旧。

---

### T5.5 排期逻辑、作品身份匹配与分享过滤修补（`R5-09`、`R5-10`、`R5-11`）

- **对应编号**：`R5-09`、`R5-10`、`R5-11`
- **涉及文件**：
  - `internal/sub/engine.go:611-733, 1557, 1872, 2281-2385`
  - `internal/sub/types.go:577`
- **精确修改方案**：
  1. **T2.3 排期逻辑运算符修复（`engine.go:1872`）**：
     - 将 `if startedYear && (s.ManualTotalEpisode || !hasScheduleOv || !hasLiveSchedule)` 修正为：
       `if startedYear && (s.ManualTotalEpisode || (!hasScheduleOv && !hasLiveSchedule))`。
  2. **T2.1 `isDedicatedSubDir` 与 `matchSeriesIdentity` 全面纠偏（`engine.go:611-733`）**：
     - `isDedicatedSubDir`：
       - 若 `base` 是通用季/画质目录（如 `Season 01`、`S02`、`4K`），允许向上回溯检查一级父目录（如 `/tv/Planet Earth (2020)/Season 01` → `Planet Earth (2020)`）；
       - 检查与其他订阅路径重叠时**必须同时比对 `StorageID`**（不同云盘同名目录不互判冲突），且**不得跳过 `completed` 订阅**（防历史旧剧残留文件被新订阅错认）。
     - `reVersionOrTagSubdir`：收紧为纯标签/版本目录特征匹配（去除无锚点宽泛匹配），确保包含明显其他剧名的子目录（如 `Breaking.Bad.S01.1080p.WEB-DL/01.mkv`）在专属目录内仍被严格拒绝。
     - 区分本地/云盘共享目录与**分享包内路径**：对分享包（`dstRoot="/"`、`isDedicated=false`）场景，当文件名或某层子目录已精确命中本剧名与年份时，允许跳过位于命中层**之上**的归档/发布者顶层目录（如 `/群主分享/Planet.Earth.S01E01.mkv`、`/HBO/Game.of.Thrones.S01E01.mkv`），但严禁命中层**之下**的异剧子目录放行。
     - 单视频（`movie`/`adult`）：放宽 `mediaContextText` 以兼容 `/movies/沙丘 (2021)/BDMV/STREAM/00001.m2ts` 深层目录；避免将上层归档年份目录（如 `/2024收藏/沙丘/movie.mkv`）误判为影片发行年份冲突；`matchTitleBoundary`（`types.go:577`）允许单字片名在**完整精确相等**时命中。
  3. **T2.4 `ADD-04` 无显式集号合集分享包彻底闭环（`engine.go:2281-2385`）**：
     - 在剧集分享遍历中新增 `sawParsedEpFile := false`：每当某个合法视频解析出有效集号（`len(entEps) > 0`），置 `sawParsedEpFile = true`。
     - 遍历结束后若 `len(missingSet) == 0 && len(packEpsSet) == 0 && !isSingleVideoMediaType(s.MediaType)` 且 `sawParsedEpFile == true`，**直接返回错误拒绝转存，严禁掉入 `else { fileIDs = allVideoIDs }`**。
     - `engine.go:2340` 判断单文件是否可升级时，改用单文件实测 `choice.prio`/`choice.qr`/`choice.zh` 调用 `canUpgradeEpisode`。
- **避坑要点**：
  - 严禁放宽“专属目录内出现显式异剧子目录”的拦截底线；
  - 分享包顶层放行仅针对命中层**之上**的非他剧通用/来源目录，若顶层目录本身含明显其他剧名且未匹配当前订阅则仍须拒绝或仅选命中文件。
- **必写回归测试**：
  - `TestComputeMissing_LiveTMDBWithoutOverrideNotAllMissing`：有 `TMDBID` + API Key 且无 `ScheduleOverrideJSON` 的在播剧，未定档集数不得提前进入 `missing`；
  - `TestMatchSeriesIdentity_DedicatedRejectsForeignQualitySubdir`：专属目录 `/tv/Planet Earth` 下 `Breaking.Bad.S01.1080p.WEB-DL/01.mkv` 必须返回 `false`；
  - `TestMatchSeriesIdentity_SeasonSubdirAndShareWrapperDir`：验证 `/tv/Planet Earth (2020)/Season 01` 下 `01.mkv` 与分享包 `/群主分享/Planet.Earth.S01E01.mkv` 均正常命中；
  - `TestExecuteCandidate_PackWithoutExplicitEpsAllOwnedNoSave`：无显式集号合集包内所有集数均已入库且不可升级时，断言 `SaveShare` 调用次数为 `0`。

---

### T5.6 队头阻塞、盘库对账、双盘镜像与边缘解析收尾（`R5-12`、`R5-13`、`R5-14`）

- **对应编号**：`R5-12`、`R5-13`、`R5-14`
- **涉及文件**：
  - `internal/sub/engine.go:1309, 1362, 1441-1464, 2166-2184, 2683-2739, 2885-2886, 3411-3425`
  - `internal/engine/meta_ai.go:657-662`
  - `internal/sub/tg_public.go:240-349`
  - `internal/sub/types.go:73, 93, 343-358, 444-466, 655`
  - `internal/store/schema.sql` 与 `internal/store/db.go`（如需持久化 `missing_strikes`）
  - `web/src/views/subscriptions/SubCard.tsx:143-147`
  - `web/src/views/subscriptions/SubDetailDialog.tsx:142`
- **精确修改方案**：
  1. **单视频队头阻塞修复（`engine.go:2683-2739`）**：
     - `pendingEpsByFP` 与 `execEpsByFP` 在构建集合前均对 `hc.Episodes` 调用 `normalizeCandidateEpisodes(s, hc.Episodes)`，确保电影/成人单视频空集号统一归一化为 `[1]`。
  2. **`reconcileDisk` 回退机制加固（`engine.go:1309-1464`）**：
     - 回退调用 `MarkEpisodeMissingAfterVerify` 时传入原始记录 `ep.SeasonNum` 而非归一化后的 `season`（修复 `season_num=0` 记录永久无法回退）。
     - 在 `subscription_episodes` 增加 `missing_strikes` 连续缺失计数（幂等迁移）：文件首次确认为缺失先累加计数（默认需连续 2 轮确认缺失才回退 `missing`，并在日志说明），若中途文件重新出现立即清零；同时避免无 `MountGuard` 的空挂载点或云盘瞬时空列表单轮误清零整剧。
     - 调整顺序：先核验旧 `verified` 记录是否消失并执行回退（按计数规则），再对盘上现存文件做认领，解决“删高换低”同轮误判 `missing`。
     - 将 `completeByStorage` key 改为 `(storageID, dstPath)`；局部子目录深度超限仅标记受限分支而不一刀切关闭整盘回退。
  3. **双盘镜像 3 处故障修复**：
     - `engine.go:2166-2184`：跨驱动 `ResolveOffline` 返回非 `ErrNotSupported` 错误时置 `skipSecondary = true` 并跳过 `CreateOfflineTask`。
     - `engine.go:3411-3425`：`PollOfflineJobs` 区分主盘任务与副盘镜像任务（`j.StorageID != s.PrimaryStorageID`）：副盘镜像只要在目标目录检测到对应视频文件落盘即直接归档 `archived` 并记录副盘镜像成功状态，不与主盘已 `verified` 的分集争抢 `canUpgradeEpisode` 导致 10 分钟后误报 `failed`。
     - `SubCard.tsx` / `SubDetailDialog.tsx`：展示副盘最近一次镜像结果状态（成功/失败/跨品牌跳过）。
  4. **T2.5 边缘解析与 AI/TG 修复**：
     - `meta_ai.go:657-662`：对输入 `candTitle` 转义 `<` / `>`（或剥离闭合标签）并采用随机边界 nonce 包裹，阻止提示词注入逃逸。
     - `engine.go:2885-2886`：将规则组原始 ID 列表展开为可读规则名称/关键条件摘要写入 `ruleSummary`。
     - `tg_public.go:240-349`：突发翻页期间遇中间页网络错误或达页数上限时，禁止跨页推进水位线（仅推进到连续成功页的最小/安全边界，避免永久丢消息）；仅在命中真实直链或明确网络错误时覆写 `last_error`，无链接公告/空页不清空已有 Bot 跳转提示。
     - `types.go`：
       - `:73` `reZhCNKeywords` 补加 `(?i)` 标志；
       - `:343-358` `SeasonCovers` 只要存在显式季号（即使等于范围端点 `s1`/`s2`）就仅返回该显式季号；同时收紧 `reSeasonParenShort` 避免将 `"(1-6) 4K"` 集数范围误判为季数范围；
       - `:444-466` `reEpUpdateTo` 排除数字后紧跟小数点 `.`（`10.5GB`、`2.4G`）及 `WxH` 分辨率（`1280x720`）；
       - `:655` `ComputeConfidence` 统一改用 `isSingleVideoMediaType(sub.MediaType)`。
- **必写回归测试**：
  - `TestPassesGates_SingleVideoPendingNotHeadOfLineBlocked`；
  - `TestReconcileDisk_SeasonZeroAndMissingStrikes`；
  - `TestOfflineMirror_SkipOnResolveErrAndSecondaryArchivesCleanly`；
  - `TestTGPublicPoll_MidPageFailureDoesNotAdvanceWatermark`；
  - `TestTypes_SeasonCoversEndpointAndReEpUpdateToDecimalAndRes`。

---

## 五、批次 P5.3：暂停、巡检、密码与安全边界补全

### T5.7 密码一致化、Webhook 暂停过滤与媒体库巡检修复（`R5-15`、`R5-16`、`R5-17`）

- **对应编号**：`R5-15`、`R5-16`、`R5-17`
- **涉及文件**：
  - `internal/api/server.go:689-703, 2729`
  - `internal/api/server_ext.go:348`
  - `web/src/views/settings/BackupSettingsPanel.tsx:140`
  - `internal/engine/runner.go:356-364, 2846, 2875`
  - `internal/engine/audit_cloud.go:364-368, 557-559`
  - `internal/store/repos.go:2194-2205`
  - `internal/store/db.go:1638`
  - `web/src/data/moduleCatalog.ts:87`
  - `web/src/views/files/LibraryAuditPanel.tsx:83-164, 218`
- **精确修改方案**：
  1. **密码前后一致性修复（`R5-15`）**：
     - 移除 `internal/api/server.go:2729` 的 `in.AdminPassword = strings.TrimSpace(in.AdminPassword)`（前后端统一不 trim；保留空串与脱敏占位符判定）；
     - 清理 `web/src/views/settings/BackupSettingsPanel.tsx:140` 的 `adminPassDraft.trim() !== ''`。
  2. **暂停过滤覆盖 `webhook:*`（`R5-16`）**：
     - `internal/engine/runner.go:356-364` `isAutoTriggerSource` 改为标准化小写后同时匹配 `s == "webhook" || strings.HasPrefix(s, "webhook:")`（覆盖 `webhook:a_task`、`webhook:qas_strm`/`cs_strm`、`webhook:web_save`、`webhook:cd2`、`webhook:moviepilot` 全部 5 大适配器）。
  3. **媒体库巡检全面收口（`R5-17`）**：
     - `internal/engine/audit_cloud.go:557-559`：删除 BFS 循环末尾的 `if scanIncomplete { break }`（仅在 `scanned >= maxItems` 时 `break`），让单个子目录失败或某个分支触及深度 6 时继续遍历其余兄弟分支并汇总完整 `failedDirs` 与 `incompleteReason`（如“部分子目录超过最大深度 6”），同时仍坚持 `scanIncomplete == true` 不覆盖原快照。
     - `internal/engine/runner.go:2846, 2875`：本地巡检 `ParseSeasonDirName` 与 `IsVersionGroupDir` 同步阻断 `seriesDir` 上移退化至扫描根目录或通用分类目录。
     - `internal/store/repos.go:2194-2205`：修复 Linux 本地根目录 `/` 经 `TrimRight` 变 `""` 触发全表删除的隐患（仅限定清理非 `st_id:` 形式的本地记录，且改用分批删除替代全表拉取逐行 `DELETE`）。
     - `internal/api/server.go:689-703`：非 human 调用 MCP `library.audit` 时同步脱敏 `out.ScannedRoot` 与 `out.FailedDirs`。
     - 后端新增或补齐 `GET /api/v2/library/assets?storageId=...` 过滤参数；`LibraryAuditPanel.tsx`：① 切换存储时按当前存储过滤 `mediaAssets` 与统计；② `res.scanIncomplete === true` 时禁止用不完整扫描结果覆写现有 `auditStats` / `mediaAssets`；③ 正确展示非 `failedDirs` 导致的截断/超深度原因；④ 清理 `db.go:1638`、`moduleCatalog.ts:87`、`LibraryAuditPanel.tsx:218` 残留的“本地/STRM”文案。
- **必写回归测试**：
  - `TestAdminPassword_LeadingTrailingSpacesRoundTrip`：设置含首尾空格密码后调用登录接口验证成功；
  - `TestRunner_PausedTaskBlocksAllWebhookPrefixes`：逐一覆盖 `webhook:a_task`、`webhook:cd2`、`webhook:moviepilot`、`webhook:web_save`、`webhook:qas_strm`；
  - `TestAuditCloud_Depth6AndFailedSubdirContinueBFS`：构造成员包含深度 6 与失败子目录的树，断言浅层兄弟目录仍被完整扫描并准确上报 `failedDirs`/`incompleteReason`；
  - `TestStore_ReplaceAssetsLinuxRootDoesNotWipeCloud`：模拟本地 `/` 巡检替换，断言云盘 `st_id:` 记录完好保留。

---

### T5.8 SSRF 拨号边界与备份恢复维护期收口（`R5-18`、`R5-19`）

- **对应编号**：`R5-18`、`R5-19`
- **涉及文件**：
  - `internal/slots/storage/remote.go:39-53, 508-523, 657-661, 1152-1190`
  - `internal/store/proxy.go:207-263`
  - `internal/sub/tg_client.go:53`
  - `internal/sub/cf_solver.go:191-199`
  - `internal/api/server_ext.go:96, 572-580`
  - `internal/api/server.go:774-782, 1246`
  - `internal/engine/runner.go:2470`
  - `cmd/cirro/main.go:363-388`
  - `internal/store/repos.go:2821`
- **精确修改方案**：
  1. **统一安全拨号器与直链校验（`R5-18`）**：
     - 抽出公共 helper `NewSafeDialContext(allowPrivate bool)`：解析 DNS 全部 IP → 逐个校验黑名单（`169.254.169.254`/保留地址；`allowPrivate == false` 时一并拦截内网/回环）→ **DNS 解析失败 fail-closed 报错** → 按顺序遍历全部 IP 拨号（支持 IPv6/IPv4 双栈回退并保留 IPv6 Zone）。
     - `OpenListDriver.ResolveDirectURL`（`remote.go:657-661`）：移除 `strings.Contains(verr.Error(), "元数据")` 字符串过滤，改为参照 `pan123`/`guangya` 按存储自身地址是否私网计算 `allowLocal`，严格执行 `ValidateDirectURL(ctx, resp.Data.RawURL, allowLocal)`。
     - `streamHTTPClient`、`WebDAV` `probeClient` 统一安装安全 `DialContext` 与安全重定向校验；WebDAV `direct` 模式默认不再直接拼接明文 `user:pass@host` 直链返回（走代理或仅在明确开启高危选项且脱敏日志时放行）。
     - `ApplyProxyToTransport`（`proxy.go:207-263`）：`proxyURL == ""` 时亦安装安全 `DialContext`；HTTP 代理与 SOCKS5 分支均接入公共安全拨号器（SOCKS5 对代理自身域名同样执行 DNS 校验）；`TGBridgeClient`（`tg_client.go:53`）切用该拨号器。
     - `SolveCloudflare`（`cf_solver.go:191-199`）：DNS 解析失败 fail-closed，并禁止目标 URL 解析至回环或内网地址。
  2. **备份恢复维护期与 MCP 配额（`R5-19`）**：
     - `internal/api/server_ext.go:96`：维护期拦截列表补充 `GET /api/v2/bootstrap`（或使 `resolveAutoMediaWarp` 在 `s.restoring.Load() == true` 时只读跳过 `SaveMediaWarpSettings`）。
     - `internal/engine/runner.go:2470`：在 `VerifyAndDeleteCleanupContext` 入口增加维护/恢复门控检查，防止 Bus/MCP 在 `WaitActiveCleanups` 返回后并发启动清理写库。
     - `cmd/cirro/main.go:363-388`：`stopServerQuietly` 补调 `engine.WaitActiveCleanups`。
     - `internal/api/server.go:774-782` + `repos.go:2821`：MCP/AI 触发的 `backup.create` 使用独立前缀（如 `ai-`）与单独数量上限（最多保留 3 份），避免轮转挤出管理员最近 20 份有效历史备份。
- **必写回归测试**：
  - `TestOpenList_ResolveDirectURLBlocksPrivateAndLoopback`；
  - `TestSafeDialContext_DualStackFallbackAndDNSFailClosed`；
  - `TestMaintenanceMode_BlocksBootstrapWriteAndBusCleanup`；
  - `TestBackupCreate_AIQuotaDoesNotEvictAdminBackups`。

---

### T5.9 MediaWarp 缓存追踪、设置错误传播与订阅引擎锁完整性（`R5-20`）

- **对应编号**：`R5-20`
- **涉及文件**：
  - `internal/mediawarp/mediawarp.go:419-443, 980-1007, 1089-1091, 2968-2970`
  - `internal/api/server.go:2759`
  - `internal/api/server_ext.go:2036`
  - `internal/sub/engine.go:52, 152-190` 及全部读访问点
  - `internal/sub/magnet_activity.go:866`
- **精确修改方案**：
  1. **MediaWarp 引用计数与 `cacheSF` `Forget`**：
     - `activeSFKeys` 与 `activeRedir` 改为 `map[string]int` 引用计数：进入时 `+1`，退出 `defer` `-1`，仅当计数归零时 `delete`，防止旧请求退出误删新请求键导致二次失效漏 `Forget`。
     - `ClearCache` 与 `ConfigureCaches`（`mediawarp.go:419-443`）同步追踪并 `Forget` 在途 `s.cacheSF` key（避免清空缓存期间并发请求搭便车收到旧图/旧字幕）。
  2. **`SyncExtZhAIFallback` 错误不再吞掉**：
     - `internal/api/server.go:2759` 与 `internal/api/server_ext.go:2036` 捕获返回错误，记录明确告警日志并向调用方返回错误或结构化警告（绝不返回静默假成功）。
  3. **订阅引擎 `cfgMu` 全量覆盖**：
     - 新增只读快照 helper（`e.getProviders()`、`e.getRegistry()`、`e.getNotifier()`），内部加 `e.cfgMu.RLock()` 返回拷贝或快照引用。
     - 替换 `internal/sub/engine.go` 中全部 20+ 处无锁直接读点（`124, 237, 240, 294, 327, 345, 363, 1533, 2104, 2555, 2642, 2812, 2819, 2832, 2855, 2947, 2956, 2972, 3471, 3664, 3688, 3713, 3756, 3824, 3855, 4009, 4016, 4029`）以及 `internal/sub/magnet_activity.go:866`。
- **必写回归测试**：
  - `TestMediaWarp_DoubleInvalidateWithRefCountAndClearCacheForgetsSF`；
  - `TestSaveSystemSettings_PropagatesCorruptExtZhError`；
  - `TestSubEngine_ConcurrentProviderAndNotifierMutationsRace`（`-race` 下零竞态）。

---

## 六、批次 P5.4：CI、Docker 升级兼容性与 UI/仓库卫生收尾

### T5.10 干净环境 CI 流水线与 Docker 非 Root 升级兼容（`R5-21`、`R5-22`）

- **对应编号**：`R5-21`、`R5-22`
- **涉及文件**：
  - `.github/workflows/docker-build.yml:47-63, 78, 118, 124`
  - `Dockerfile:2-36`
  - `docker-compose.yml:22`
  - `docker-entrypoint.sh`（新增，或内联写入 `Dockerfile` 镜像）
- **精确修改方案**：
  1. **`.github/workflows/docker-build.yml`**：
     - `verify` job 调整执行顺序为：**先 `npm --prefix web ci` + `tsc --noEmit` + `npm --prefix web run build`（生成 `web/dist`），再执行 `go vet -mod=readonly ./...`、`go test -mod=readonly -count=1 -timeout 180s ./...`、`go test -mod=readonly -race -count=1 -timeout 240s ./...`**。
     - `cache-to` 改为条件表达式：仅在非 `pull_request`（或具备写权限）时启用 `type=gha,mode=max`，避免外部 Fork PR 报缓存写权限失败。
     - `docker` job 读取 `web/package.json` 版本时显式 `setup-node` 或使用纯 POSIX/Python/grep 解析，不隐式依赖 runner 预装 `node`。
  2. **`Dockerfile` 跨平台原生编译与平滑降权兼容**：
     - `web-builder` 与 `go-builder` 声明 `FROM --platform=$BUILDPLATFORM ...`，`go-builder` 使用 `ARG TARGETOS` / `ARG TARGETARCH` 进行原生交叉编译，消除 QEMU 模拟 ARM64 编译 Node/Go 的极慢超时隐患。
     - 兼容老部署升级权限冲突：安装轻量级 `su-exec`，提供最小 entrypoint 脚本：
       - 支持环境变量 `PUID`/`PGID`（未设置时沿用镜像固定 `cirro` 非特权 UID/GID，如 `1000:1000`）；
       - 若当前进程以 root 启动且检测到 `/data`（含 `cirro.db`/WAL、`backups/`、MediaWarp L2 缓存目录）属主与目标 `PUID:PGID` 不一致时，自动修正属主后立刻 `exec su-exec "${PUID}:${PGID}" /usr/local/bin/cirro "$@"` 降权运行；若本就是非 root 运行则直接 `exec /usr/local/bin/cirro "$@"`。
  3. **`docker-compose.yml:22`**：
     - 将健康检查 `timeout: 3s` 统一调整为 `timeout: 5s`（与 `Dockerfile:36` 对齐，为内部 3s HTTP client 超时留出进程拉起余量）。
- **避坑要点**：
  - `su-exec` entrypoint 切勿对庞大的外部 `/media` 挂载点做递归 `chown -R`（只处理 `/data` 内部，避免启动卡死与破坏宿主机媒体权限）。

---

### T5.11 清理队列 UI 中间态与仓库卫生收尾（`R5-23`、`R5-24`）

- **对应编号**：`R5-23`、`R5-24`
- **涉及文件**：
  - `web/src/data/types.ts:264`
  - `web/src/views/LogsView.tsx:433-434, 792-822`
  - `.gitignore`
  - `web/tsconfig.tsbuildinfo`
  - `internal/mcp/server.go:50`
- **精确修改方案**：
  1. **`CleanupItem.status` 类型与 UI 中间态**：
     - `web/src/data/types.ts:264` 扩展为 `'ready' | 'verifying' | 'deleting' | 'blocked'`；
     - `web/src/views/LogsView.tsx:433-434` 精确区分展示：`verifying` → 「核验中」（`info`）、`deleting` → 「删除中」（`warn`）、`ready` → 到期为「可清理」（`ok`）/ 未到期为「待到期」（`info`）、`blocked` → 「已拦截」（`warn`）；
     - `LogsView.tsx:792-822`：当 `status === 'deleting'` 时隐藏或禁用「忽略」按钮（`verifying` 保留取消忽略能力并明确提示正在取消）。
  2. **仓库卫生与版本统一**：
     - `.gitignore` 追加 `*.tsbuildinfo`；执行 `git rm --cached web/tsconfig.tsbuildinfo` 将其移出版本控制；
     - `internal/mcp/server.go:50` 默认构造版本改为引用共享变量或由调用方显式注入（消除硬编码 `"v0.1.0"`）；
     - 在 README 或 CI 注释中明确 `refs/tags/v*` 与 `workflow_dispatch` 的镜像 tag 推送策略。

---

## 七、统一验收门禁（Phase 5 完成判定标准）

全部 4 个批次完成后，执行会话必须逐项跑通并记录退出码与关键输出：

1. **干净源码副本 CI 模拟验证**（模拟不含 `web/dist` 的干净 checkout）：
   ```powershell
   # 用 git archive 或独立临时目录导出不含 web/dist 的源码副本后，按调整后的 CI 顺序执行：
   npm --prefix web ci
   npx --prefix web tsc --noEmit -p web
   npm --prefix web run build
   go vet -mod=readonly ./...
   go test -mod=readonly -count=1 -timeout 180s ./...
   go test -mod=readonly -race -count=1 -timeout 240s ./...
   ```
   预期：全部退出码 `0`，且 `npm --prefix web run build` 主 chunk `< 500 kB` 无告警。

2. **两代外部复现证据包双过**：
   - 第一代 `Cirro-review-evidence.zip`：`19/19` 全部通过；
   - 第二代 `Cirro-recheck.zip`：`6/6`（原 4 失败 + 2 对照）全部通过；
   - Phase 5 新增仓内回归测试（覆盖 `T5.1` ~ `T5.11`）：`100%` 通过且 `-race` 零竞态。

3. **工作区格式与卫生检查**：
   ```powershell
   git diff --check
   git status --short
   ```
   预期：`git diff --check` 退出码 `0`，无 `web/tsconfig.tsbuildinfo` 脏改动。

4. **实机/容器验收清单（Docker 环境执行）**：
   - 构建 `linux/amd64`（及按需 `linux/arm64`）镜像并核验构建耗时；
   - 模拟旧版本 `root` 属主 `./v2-data`（含 `cirro.db`、`0o700` `backups/` 与 `0o700` MediaWarp L2 缓存目录）挂载启动，确认容器自动修正 `/data` 权限并降权运行、健康检查稳定为 `healthy`；
   - 端到端验证至少 1 条真实 123/光鸭嵌套新目录同步、1 条光鸭清源核验与 1 条 `webhook:*` 暂停拦截。

---

## 八、执行完成状态回填区（供执行会话更新）

| 批次 | 状态 | 执行日期 | 验证命令退出码 / 备注 |
| --- | --- | --- | --- |
| P5.1（`T5.1` ~ `T5.3`） | 已完成 | 2027-01-02 | `go vet` exit 0；`-race`（`storage`/`guangya`/`pan123`/`store`/`engine`）全部 PASS（`P51_RACE=OK`） |
| P5.2（`T5.4` ~ `T5.6`） | 已完成 | 2027-01-02 | `go vet` exit 0；`-race`（`store`/`sub`）全部 PASS（`P52_RACE=OK`） |
| P5.3（`T5.7` ~ `T5.9`） | 已完成 | 2027-01-02 | `go vet` exit 0；`-race`（`api`/`mediawarp`/`engine`/`sub`/`store`/`storage`）全部 PASS（含 `TestPhase5MaintenanceBlocksBootstrapAndAIQuota` 转绿） |
| P5.4（`T5.10` ~ `T5.11`） | 已完成 | 2027-01-02 | `docker-entrypoint.sh` 纯 LF（`HAS_CR=False`）、`web/tsconfig.tsbuildinfo` 已移出索引并入 `.gitignore`、`git diff --check` exit 0 |
| 干净副本 CI + 双证据包复跑 | 已完成 | 2027-01-02 | 干净副本 CI exit 0（`npm ci`、`tsc`、`vite build` 主 JS `185.77 kB / gzip 56.70 kB`、`go vet`、`go test` 13/13、`-race` 13/13）；`Cirro-review-evidence.zip` **19/19 PASS**（exit 0）；`Cirro-recheck.zip` **6/6 PASS**（exit 0）；本机无 Docker CLI，容器实机项待具备 Docker Daemon 环境验证 |

---

## 九、第六阶段收敛入口

第五阶段初版交付后，经 GPT 第三代独立复验（`Phase5-recheck.md`、`Cirro-phase5-recheck.zip`）与二次全库深度源码审计确认：干净环境 CI、第一代 `19/19` 与第二代 `6/6` 证据包全部通过，但仍新暴露出阻断项与 Phase 5 新引入回归：

- **GPT 第三代复验（0 误报）**：3 个 P0（OpenList 回查指向替换文件仍删源、洗版新文件身份快照被重 `Stat` 覆写、OpenList/WebDAV 上传失败回滚误删并发写入者文件）、3 个 P1（OpenList HTML 错误页判成功、删除阶段 panic 后 DB 滞留 `deleting`、缺集计数 `Stat` 存在未清零）以及 2 项容器入口脚本静态风险。
- **二次全库深度审计新增**：6 个 P0 级严重缺陷/回归（订阅引擎 `cfgMu` 递归 `RLock` 死锁、MediaWarp 并发引用计数永不归零泄漏、STRM 跳过已有文件盲写归属劫持外部 `.strm`、光鸭 `RemoveByID` 漏等异步任务导致假删除、裸 `httpClient` + `streamHTTPClient` 放行内网 SSRF 与 `169.254.0.0/16`、本地大文件清源 20s 硬超时与非原子还原竞态）及 9 组 P1 缺口。

后续收敛修复统一按 **[07-phase6-convergence-plan.md](./07-phase6-convergence-plan.md)**（`R6-01` ~ `R6-22`，任务卡 `T6.1` ~ `T6.8`）分批执行并验收。
