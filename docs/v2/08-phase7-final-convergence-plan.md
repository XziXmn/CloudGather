# Cirro V2 第七阶段（Phase 7）终局收敛与自审自查执行规格

> **文档状态**：待执行（终局收敛基线 Phase 7，内嵌强制 12 条自审自查关门闸门）  
> **前置规格**：[07-phase6-convergence-plan.md](./07-phase6-convergence-plan.md)  
> **编制日期**：2027-01-02  
> **审查来源**：
> 1. GPT 第六阶段独立复验报告：`C:/Users/moo/.codex/visualizations/2027/01/01/01a2d17c-4e96-7940-a1c8-b2635cf72c32/p6-1798859880849/Phase6-review.md` 与复跑日志 `recheck-1798867107922/current.log`（第四代专项 15 场景：**8 通过 / 7 失败**，按根因归为 3 个 P0 + 3 个 P1，全部经源码实锤 **0 误报**）。
> 2. 全库深度终审独立发现：1 个 Alpine BusyBox 容器实机必炸 P0（`find -quit` 静默失效、`mkdir` 先于白名单、`HEALTHCHECK` 非 root 失败）、9 组 P1 生产/安全/状态机缺口，以及 6 处虚假通过或浅层替代的 Phase 6 回归测试。  
> **追踪条目**：`R7-01` ~ `R7-18`（共 18 项），拆分 2 个批次、6 张高内聚任务卡（`T7.1` ~ `T7.6`）。

> [!CAUTION]
> **上线警戒**：在 Phase 7 全部收敛并通过第四代 `15/15` 全绿与强制 12 条自审自查关门闸门前，仍**严禁**开启无人值守自动清源（`GlobalCleanup`）与重要目标自动覆盖。**注意**：关闭自动清源无法阻止 OpenList 覆盖期间丢失旧目标（`R7-01` / `R7-02`）。

---

## 一、五条架构级系统不变量（终结“边修边漏”循环的铁律）

本阶段不再头痛医头做零散补丁，每一行改动必须同时满足以下 5 条不可妥协的工程不变量：

1. **不变量 #1（外部写入与覆盖：先验临时对象 → 条件绑定提交 → 验最终对象 → 最后删旧备份）**
   - 绝不在确认最终路径对象正确之前删除旧备份 `.cirro-bak-*`；
   - 绝不对明确未创建（如 `412`）或归属不明的对象发送 `DELETE`；
   - 绝不对非幂等远端操作（OpenList `/api/fs/rename`、`/api/fs/remove`、`/api/fs/move`，WebDAV `MOVE`、`DELETE`）自动重试；
   - 条件覆盖（`!forceOverwrite`）必须将决策绑定到初始目标版本，提交前目标已变化一律拒覆；
   - 明确内容不符禁止登记 `OK` / `SYNCED`，绝不入队清源。

2. **不变量 #2（上传与清源：入队与删前双端同算法摘要锁死）**
   - `copyStreamWithBinding` 与清理隔离复核两端均须校验源与目标**同一份数据的同算法内容摘要**（涵盖 `gcid`、`sha256`、`sha1`、`md5`）；
   - 即使源文件在预读与实际上传窗口内被篡改再恢复（`changedAndRestored`），也绝不可能通过双端摘要核验误删源文件。

3. **不变量 #3（协议与状态机：严入严出、失败不越界）**
   - WebDAV `207 Multi-Status` 必解析 XML 明细，含任意非 `2xx` 或解析失败均报错；
   - 光鸭响应拒绝任何无 `code` 或 `bizCode==0` 的非成功消息（如 `{"msg":"access denied"}`、`{"message":"blocked"}`）；
   - TG 续翻遇 `callbackFailed` 严格优先于 `backfillIncomplete`，绝不跳过未处理批次推进游标；
   - 两轮缺失确认覆盖 `allTargetEpisodesVerified`，防止固定间隔订阅提前归档；
   - `defer recover()` 具名返回值显式置位；锁外操作后必须复检 `stopping || restoring`。

4. **不变量 #4（真实容器与局域网环境零违和）**
   - Alpine 镜像脚本只用 BusyBox POSIX 兼容语法（严禁 GNU 专有 `-quit`），白名单校验必须早于任何 `mkdir`，`HEALTHCHECK` 兼容 `--user` 非 root 启动与动态 `PUID`/`PGID`；
   - 管理员显式配置的自托管内网/Docker 服务名存储（如 `http://openlist:5244`、`http://nas.local:5005`）可用，同时**永禁 `169.254.0.0/16` 云元数据段与公网重定向穿透私网**。

5. **不变量 #5（反虚假通过 / 反浅层测试自审门禁）**
   - 所有 Mock HTTP 回归测试必须断言**真实目标端点命中次数 `> 0`** 与**精准错误原因**（严禁落入 `default:` 或在前序 `Stat` 阶段报错即混过）；
   - 核心修复必须执行一次**负向验证**（临时移除保护逻辑时对应新测试必 FAIL）；
   - 严禁仅调用内部 helper 冒充端到端测试。

---

## 二、全局问题总览与编号映射表（18 项）

| ID | 来源 | 级别 | 模块 | 核心缺陷摘要 | 关键代码位置 | 任务卡 |
| --- | --- | --- | --- | --- | --- | --- |
| `R7-01` | GPT P0-01 | P0 | OpenList 覆盖 | `overwrite=true` 在最终路径核验前即删 `.cirro-bak-*`（`corruptOverwrite`、`unknownCommit` 均丢旧备份并返 `ok`）；引擎遇内容不符仅阻清源仍记 `OK`/`SYNCED` | `internal/slots/storage/remote.go:761-800`, `internal/engine/runner.go:337-389`, `internal/engine/workflow_v2.go:462-503, 534-536` | T7.1 |
| `R7-02` | GPT P0-02 | P0 | 条件覆盖 | 条件覆盖（仅 `ifSizeDiff`/`ifNewer`）只在上传开始前检查，上传期间他端更新目标（`newerDuringUpload`）仍被覆盖并删备份，未绑定原始目标版本 | `internal/engine/sync_decision.go:28-56`, `internal/slots/storage/remote.go:677-688, 760-775` | T7.1 |
| `R7-03` | GPT P1-01/P1-02 | P1 | WebDAV 协议 | `MOVE` 返回 `207 Multi-Status` 含 `423 Locked` 明细仍判成功；临时 `PUT` 带 `If-None-Match: *` 返回 `412`（未创建临时对象）仍发 `DELETE` | `internal/slots/storage/remote.go:1318-1380` | T7.1 |
| `R7-04` | 二次深审 | P1 | 非幂等重试 | OpenList `postJSON` 对非幂等 `/api/fs/rename`/`remove`/`move` 遇超时自动重试 2 次可致三步替换丢失原文件至 `.cirro-bak-*`；`cleanupTmp` 用无超时 `context.Background()` | `internal/slots/storage/remote.go:292-335, 695, 1320` | T7.1 |
| `R7-05` | GPT P0-03 + 深化 | P0 | 快速路径摘要 | 预读与驱动读 `*os.File` 窗口篡改再恢复（`changedAndRestored`）时，`HashAlg=="gcid"` 未比对同一批数据对应的源 GCID，且删前隔离复核未校 `targetHashAlg` 摘要，导致误删源文件 | `internal/engine/runner.go:268-284, 323-336, 374-381, 2899-2908`, `internal/slots/storage/providers/guangya/upload.go:576-589, 612-622` | T7.2 |
| `R7-06` | 二次深审 | P1 | 云盘/本地校验 | `guangya` `multipartUploadOSS` 未累计校验 `totalUploaded==fileSize`；`pan123` `uploadPart` 未校验 S3 `ETag`、`overwrite=false` 并发副本查验 fail-open、`List`/`Stat` 漏填 `HashAlg:"md5"`；`local.go` 写临时文件未限长防写爆盘 | `internal/slots/storage/providers/guangya/upload.go:261-318`, `internal/slots/storage/providers/pan123/upload.go:191, 263-269, 378`, `internal/slots/storage/providers/pan123/web_client.go:426`, `internal/slots/storage/providers/pan123/openapi.go:715`, `internal/slots/storage/local.go:524-536` | T7.2 |
| `R7-07` | 二次深审 | P1 | 分页/响应 | `pan123/web_client.go:441` 仍执行 `rawFetched += len(resp.Data.InfoList)` 未用去重计数，部分重叠页绕过截断检测；`guangya/client.go` 对无 `code` 的 `{"msg":"access denied"}`、`{"message":"blocked"}` 误判成功 | `internal/slots/storage/providers/pan123/web_client.go:441`, `internal/slots/storage/providers/guangya/client.go:585-596, 631-670` | T7.2 |
| `R7-08` | 二次深审 | P1 | 清理状态机 | 删后空父目录清理 panic 时 `case "deleted": return` 具名返回值 `deleted` 仍为 `false`；`quarantineAndVerifyDeleteLocal` 取消时 `restore()` 失败仍返 `cancelled=true` 可致孤儿误标 `deleted`；`sub_upgrade` 3 处 `Stat` 漏包 `rpcCtx` 且删除 25s 与光鸭 58s 窗口冲突；`RemoveSingleFile` 未接入与死代码清理 | `internal/engine/runner.go:433-476, 2243-2246, 2418, 2422-2492, 2485, 2545, 2942-2944, 3035`, `internal/slots/storage/local.go:446` | T7.3 |
| `R7-09` | 二次深审 | P1 | 暂停/链接 | `runLoop` 暂停排空提升 `manual` 锁外操作后未复检 `r.stopping \|\| r.restoring`，`GetPipeline` 失败遗弃剩余队列；`tryAtomicLocalLink` 对未建父目录路径 `EvalSymlinks` 失败 | `internal/engine/runner.go:70-76, 1027-1080` | T7.3 |
| `R7-10` | GPT P1-03 + 深化 | P1 | TG 续翻 | `backfillIncomplete && callbackFailed` 同时成立时吞掉回调失败，提前落盘 `backfill_before_id` 导致下轮衔接后水位推过未处理消息造成永久丢失 | `internal/sub/tg_public.go:295-402` | T7.4 |
| `R7-11` | 二次深审 | P1 | 订阅调度 | `allTargetEpisodesVerified` 漏判 `MissingStrikes > 0`，固定间隔订阅首轮缺集确认期被提前标 `COMPLETED` 归档停更；`:472-478` 未按季与目标集范围过滤 | `internal/sub/schedule.go:382-424, 472-478` | T7.4 |
| `R7-12` | 二次深审 | P1 | 洗版/匹配 | 离线 Priority 2 快照差分 3 处 fail-open（截断存 `"{}"` 跳过差分、`RetryOfflineJob` 丢快照、快照深度 2 < 扫描深度 3）；单字片名目录上下文空格拼接仍 100% 失败；`season_num==0` 其余入库/排期入口仍造双行冲突；副盘离线异步失败未更新 `last_mirror_status`；`mergeUpgradeMeta` 同路径二次升级不更新指纹 | `internal/sub/engine.go:761, 885, 1286, 2566-2573, 3628-3640, 3926-3961`, `internal/store/subscriptions.go:1357-1379` | T7.4 |
| `R7-13` | 二次深审 | P0 | Docker/BusyBox | `docker-entrypoint.sh:34` 使用 GNU `find -quit` 在 Alpine 3.21 BusyBox 容器中 100% 静默失效；`:25` `mkdir -p "$DATA_DIR"` 在白名单前执行；`Dockerfile:41` & `docker-compose.yml:22` `HEALTHCHECK` 硬编码 `su-exec 1000:1000` 致 `--user` 非 root 启动持续 `unhealthy` | `docker-entrypoint.sh:24-37`, `Dockerfile:22, 40-41`, `docker-compose.yml:22` | T7.5 |
| `R7-14` | 二次深审 | P1 | SSRF/内网兼容 | `isPrivateOrLoopbackHost` 阻断 Docker 服务名（`http://openlist:5244`）与局域网域名（`http://nas.local:5005`）；`safeRedirectCheckFor` 未拦 `HTTPS->HTTP` 降级；WebDAV `ResolveDirectURL` 漏拦协议相对重定向 `//169.254.169.254`；HTTP 代理分支漏目标域名 DNS 元数据校验；`safe_http.go` 存在 `HTTP_PROXY` 时跳过直链 DNS 校验 | `internal/slots/storage/remote.go:25-39, 102-116, 1427-1444`, `internal/store/proxy.go:116-135, 278-281`, `internal/slots/storage/safe_http.go:118-120` | T7.5 |
| `R7-15` | 二次深审 | P1/P2 | 巡检/脱敏 | MCP `library.audit` 脱敏在 Linux 下对 `C:\` 盘符根返 `"C:"`、含 `:/` 路径泄露父目录及反斜杠未归一化；`LibraryAuditPanel.tsx` 切换存储未递增 `reqSeqRef` 致慢响应覆写；已删除云盘历史巡检资产混入 `local` 视图 | `internal/api/server.go:704-725`, `web/src/views/files/LibraryAuditPanel.tsx:76-128`, `internal/store/repos.go:2441-2459` | T7.5 |
| `R7-16` | 二次深审 | P1 | 虚假通过测试 | 3 处 Phase 6 回归测试未真正命中目标路径：`phase6_guangya_test.go`（错用 `code:200` 与错路由）、`phase6_pan123_test.go`（错路由 `/upload/request`）、`phase6_cleanup_strm_test.go:342-347`（`forceOverwrite`/`syncMode` 参数传反） | `internal/slots/storage/providers/guangya/phase6_guangya_test.go:19-30`, `internal/slots/storage/providers/pan123/phase6_pan123_test.go:14-49`, `internal/engine/phase6_cleanup_strm_test.go:342-347` | T7.6 |
| `R7-17` | 二次深审 + GPT | P1 | 浅层替代测试 | 重写补真 3+ 处浅层测试：`phase6_security_test.go:22`、`phase6_cache_test.go:8`、`phase6_cleanup_strm_test.go:356-370`、`phase6_sub_test.go:100, 275, 329` | `internal/api/phase6_security_test.go:22`, `internal/mediawarp/phase6_cache_test.go:8`, `internal/engine/phase6_cleanup_strm_test.go:356-370`, `internal/sub/phase6_sub_test.go:100, 275, 329` | T7.6 |
| `R7-18` | GPT + 二次深审 | P1 | 第四代抗压 | 新增仓内端到端抗压测试集，完整覆盖第四代全部 15 场景及回滚失败/重启恢复/BusyBox 入口脚本模拟 | 新增 `phase7_*_test.go`（各对应包） | T7.6 |

---

## 三、批次 P7.1：写入/覆盖/摘要/协议/清理状态机彻底闭环

### T7.1 OpenList/WebDAV 写入、条件覆盖与多状态协议闭环（`R7-01` ~ `R7-04`）

- **对应编号**：`R7-01`、`R7-02`、`R7-03`、`R7-04`
- **涉及文件**：
  - `internal/slots/storage/driver.go`
  - `internal/slots/storage/remote.go:292-335, 677-805, 1318-1390`
  - `internal/engine/sync_decision.go:28-56`
  - `internal/engine/runner.go:337-389`
  - `internal/engine/workflow_v2.go:462-503, 534-536`
- **精确修改方案**：
  1. **引入写入前置条件与预期内容校验**：
     - 在 `internal/slots/storage/driver.go` 定义 `WritePrecondition`（通过 `context` 或可选接口 `ConditionalWriteStream(ctx, relPath, size, r, overwrite, precond)` 透传）：
       - `ExpectTargetVersion bool`
       - `ExpectedFileID string`、`ExpectedSize int64`、`ExpectedMtimeNs int64`、`ExpectedHash string`
       - `VerifyContent func(Entry) error`（目标返回可比摘要且与本次上传流不匹配时必须返回 `ErrContentMismatch`）
     - 新增哨兵错误 `ErrContentMismatch`、`ErrPreconditionFailed`。
     - `decideSyncAction`（`sync_decision.go:28-56`）同时返回决策时读取到的 `dstEntry storage.Entry`；当 `!forceOverwrite && act == syncOverwrite` 时，将 `dstEntry` 绑定进 `WritePrecondition` 传入 `copyStreamWithBinding` → 驱动层。
  2. **OpenList `WriteStream` 严格执行“先验临时对象 → 条件校验 → 备份 → 提交 → 验最终对象 → 最后删备份”**：
     - `postJSON` 新增 `idempotent bool` 参数（或提供 `postJSONNoRetry`）：`/api/fs/rename`、`/api/fs/remove`、`/api/fs/move` **严禁自动重试**；`cleanupTmp` / `cleanupBak` 统一使用 `context.WithTimeout(context.Background(), 10*time.Second)`。
     - **Step A（验临时对象）**：上传 `tmpRel` 完成后、动任何旧目标之前，先 `Stat(ctx, tmpRel)` 校验临时对象存在、非目录、`SizeByte == written`；若返回 `hash_info` 且 `precond.VerifyContent(tmpSt)` 返回 `ErrContentMismatch`（`corruptOverwrite`），立即清理 `tmpRel` 并返回 `ErrContentMismatch`，**原目标毫发无损**。
     - **Step B（条件覆盖前置版本核对）**：若 `precond.ExpectTargetVersion == true`，在备份旧目标前重新 `Stat(ctx, cleanRel)` 核对 `FileID`/`SizeByte`/`MtimeNs`/`Hash` 与 `precond` 完全一致；一旦目标已被他端变更（如 `newerDuringUpload` 从 3B 变为 8B），立即清理 `tmpRel` 并返回 `ErrPreconditionFailed`（引擎记为冲突跳过并告警，绝不覆盖并发写入者，也绝不清源）。
     - **Step C（三步替换与先验最终后删备份）**：
       1. `Rename(cleanRel, bakName)` 备份旧目标；
       2. `Rename(tmpRel, targetName)` 提交新目标；若失败则尝试 `Rename(bakRel, targetName)` 还原旧备份、清理 `tmpRel` 并返回错误（若还原也失败，保留 `bakRel` 并在错误信息中明确恢复路径）；
       3. **删除 `bakRel` 之前，必须 `Stat(ctx, cleanRel)` 核验最终路径**：要求 `stErr == nil && !st.IsDir && st.SizeByte == written` 且通过 `precond.VerifyContent(st)`；
          - 若最终路径不存在（`unknownCommit`）、`Stat` 失败、大小不符或内容哈希不符（`corruptOverwrite`）：**严禁删除 `bakRel`！** 若最终路径存在坏文件先移走为 `.cirro-bad-<rand>.tmp`，再尝试 `Rename(bakRel, targetName)` 恢复旧备份（回滚失败则保留 `bakRel` 写明恢复线索），返回明确错误；
          - **仅当 Step 3 全部通过后**，才调用带 10s 超时的 `Remove(bakRel)`。
     - 新写/非覆写路径提交后同样要求 `Stat(ctx, cleanRel)` 核验最终路径存在且通过 `VerifyContent`，失败返回错误而非 `nil`。
     - 引擎侧（`runner.go` & `workflow_v2.go`）：若 `copyStreamWithBinding` 检出明确内容摘要不匹配或驱动返回 `ErrContentMismatch`，必须记为**失败（`failCnt++`）**、绝不登记 `SYNCED`、绝不入队清源。
  3. **WebDAV `WriteStream` 严格状态码与临时冲突处理**：
     - 临时 `PUT` 带 `If-None-Match: *` 返回 `412 Precondition Failed`（及任何明确未创建对象的 `4xx`）时，**严禁调用 `cleanupTmp()`**（禁止向冲突临时名发 `DELETE`），可直接报错返回（或换新随机名重试一次）。
     - `MOVE` 响应严格状态机：
       - 仅 `201 Created` 与 `204 No Content` 直接视为成功；
       - 遇 `207 Multi-Status` 必须解析 XML `<multistatus><response><status>` 明细：含任意非 `2xx` 状态（如 `423 Locked`）或 XML 解析失败均报错；
       - 其他 `2xx`（如 `200`/`202`）不得盲判落盘成功，须 `Stat` 核验或按未知结果报错；
       - 条件覆盖在 `MOVE` 前复核目标版本（强 ETag 时附 `If-Match` 头 + 提交前 `Stat` 版本核对），变化即清理 `tmpRel` 返回 `ErrPreconditionFailed`。
- **避坑要点**：
  - `unknownCommit` 场景下最终路径无对象且旧备份仍存在时，回滚 `Rename(bakRel, targetName)` 不应误删新上传临时文件前就放弃恢复线索；若回滚失败务必把 `bakRel` 路径记录在错误日志中。
- **必写回归测试（均断言端点命中次数）**：
  - `TestOpenList_CorruptOverwriteAndUnknownCommitPreserveBackup`（覆盖 `corruptOverwrite`、`unknownCommit`、`rollbackAlsoFails`，断言 `rename`/`stat`/`delete` 调用时序与旧备份未提前删除、任务状态非 `ok`、未写 `SYNCED`）；
  - `TestOpenList_ConditionalOverwriteRejectsNewerDuringUpload`（断言 `newerDuringUpload` 返 `ErrPreconditionFailed`，目标保持 `newowner`、未动备份、未清源）；
  - `TestWebDAV_MultiStatus423RejectedAndTempConflict412NoDelete`（断言 `moveHits == 1`、`deleteHits == 0`）。

---

### T7.2 快速路径端到端内容一致性、云盘校验与分页响应闭环（`R7-05` ~ `R7-07`）

- **对应编号**：`R7-05`、`R7-06`、`R7-07`
- **涉及文件**：
  - `internal/engine/runner.go:268-284, 323-336, 374-381, 2899-2908`
  - `internal/slots/storage/providers/guangya/upload.go:261-318, 576-589, 612-622`
  - `internal/slots/storage/providers/guangya/client.go:585-596, 631-670`
  - `internal/slots/storage/providers/pan123/upload.go:191, 263-269, 378`
  - `internal/slots/storage/providers/pan123/web_client.go:426, 441`
  - `internal/slots/storage/providers/pan123/openapi.go:715`
  - `internal/slots/storage/local.go:524-536`
- **精确修改方案**：
  1. **彻底根治 `changedAndRestored`（入队 + 删前双端同算法摘要锁死）**：
     - `copyStreamWithBinding`（`runner.go:255-390`）在预读 `*os.File` 的同一遍读取中同步计算 `sha256`、`sha1`、`md5` 以及（目标为光鸭时）`gcid`（复用 `storage.CalculateFileHashesContext` 规则）。
     - `case "gcid":` 强制校验 `srcGCID != "" && gotH != "" && strings.EqualFold(gotH, srcGCID)`（废除仅查非空 + `FileID` + `Size` 放行）。
     - 删前隔离复核（`quarantineAndVerifyDeleteLocal` 与 `verifyOneCleanupItem`）：除复核源文件 SHA-256 外，当 `item.TargetHashAlg` 为 `"gcid"` / `"md5"` / `"sha1"` 时，在**同一遍读取隔离文件流**中同时计算该算法摘要并断言等于 `item.TargetHash` 与实时 `remoteEntry.Hash`。
  2. **补齐 `guangya`、`pan123`、`local` 校验与分页/响应闭环**：
     - `guangya/upload.go:261-318`（`multipartUploadOSS`）：累计 `totalUploaded += int64(n)`，结束前断言 `totalUploaded == fileSize`（不等则清理僵尸任务并报错）。
     - `pan123/upload.go:263-269`（`uploadPart`）：对每个分片同步计算 MD5 并校验 S3 PUT 响应头 `ETag` 非空合法且与分片 MD5 一致；`:191, :378` `overwrite=false` 并发副本查验改为 **fail-closed**（`webGetFileInfoByID` 失败或空 `FileName` 时报错拒绝返回假原路径，并记录清理副本失败错误）；`pan123/web_client.go:426` 与 `openapi.go:715` 补填 `HashAlg: "md5"`。
     - `pan123/web_client.go:441`：修正为 `rawFetched += rawNewCount`（真正使用去重计数）。
     - `guangya/client.go:585-596, 631-670`：`parseGuangyaJSONStatus` 同步将 `status.Message` 纳入 `rawMsg`；`postOpenAPI` / `postAPIRaw` / `postPublic` 统一拦截：当无显式 `code` 或 `bizCode == 0` 且存在非空非成功语义的 `rawMsg`（如 `"access denied"`、`"blocked"`，非 `"ok"`/`"success"`/`"成功"`）时一律报错拒绝。
     - `local.go:524-536`：`WriteStream` 在 `size >= 0` 时使用 `newStrictSizeReader(r, size)` 包裹读取，超长流读到第 `size+1` 字节立即报错中止，避免写爆临时盘。
- **必写回归测试**：
  - `TestFastPath_ChangedAndRestoredBlockedByGCID`（复现 GPT `changedAndRestored`，断言 `queued=0` 或删前 `blocked`、源文件完好保留）；
  - `TestGuangya_RejectsMsgDeniedAndMessageBlocked`（断言命中目标路由且精准报错）；
  - `TestPan123_OverlapPageRawNewCountAndUploadPartETag`（99 重复 + 1 新条 `Total=200` 必须报截断；缺失/错误 S3 ETag 必失败）；
  - `TestLocalWriteStream_OversizedAbortsWithoutWritingFullTemp`。

---

### T7.3 清理状态机与暂停队列边角闭环（`R7-08` ~ `R7-09`）

- **对应编号**：`R7-08`、`R7-09`
- **涉及文件**：
  - `internal/engine/runner.go:70-76, 433-476, 1027-1080, 2243-2246, 2418, 2422-2492, 2485, 2545, 2942-2944, 3035`
  - `internal/slots/storage/local.go:446`
- **精确修改方案**：
  1. **`defer recover()` 返回值修复（`runner.go:2243-2246`）**：命中 `case "deleted":` 时显式赋值 `deleted = true; blocked = false; return`。
  2. **`quarantineAndVerifyDeleteLocal` 还原失败不返 `cancelled=true`（`runner.go:433-476`）**：
     - `restore()` 改为返回 `(restored bool, msg string)`；
     - 取消时仅当 `restored == true` 才返回 `cancelled = true` 退回 `ready`；若 `restore()` 失败（原路径被占或 FUSE/exFAT 不支持硬链），必须返回 `cancelled = false` 转 `blocked` 并在 reason 明确记录隔离文件路径 `.cirro-del-*.tmp`，防止下轮误标 `deleted` 留下孤儿；
     - Windows 分支精确区分 `os.ErrNotExist` 与权限/IO 错误。
  3. **`sub_upgrade` 超时与死代码清理**：
     - `runner.go:2418, 2485, 2545` 全部补包 `rpcCtx(ctx)`；
     - 单次异步删除 RPC（`RemoveByID`/`Remove`）使用独立 `deleteRPCCtx(ctx, 65*time.Second)` 覆盖光鸭 `waitTaskDone` 58s 窗口；
     - 清理 `runner.go:2422-2492` 被 `:2501` 拦截的冗余 legacy fallback；对本地单文件清理接入 `LocalDriver.RemoveSingleFile`。
  4. **`runLoop` 暂停排空提升 `manual` 锁安全（`runner.go:1027-1080`）**：
     - 锁外执行 `FinishRun`/`GetPipeline` 后重新加锁时必须复检 `r.stopping || r.restoring`，若进入停机/维护则安全取消 `promoted` 与全部剩余队列项；
     - `GetPipeline` 失败时一并清理 `r.queues[p.ID]` 中剩余排队项，防止永久孤儿化。
  5. **`tryAtomicLocalLink`（`runner.go:70-76`）**：改用公共 `resolvePathWithExistingAncestor` 解析尚未创建父目录时的祖先符号链接。
- **必写回归测试**：
  - `TestCleanup_PostDeleteParentPanicReturnsDeletedTrue`；
  - `TestQuarantineLocal_CancelWithFailedRestoreMarksBlocked`；
  - `TestRunLoop_PausedDrainStopsOnMaintenanceAndCleansQueueOnErr`。

---

## 四、批次 P7.2：TG 续翻、订阅闭环、容器 P0、安全与测试补真

### T7.4 TG 续翻无漏状态机与订阅边缘闭环（`R7-10` ~ `R7-12`）

- **对应编号**：`R7-10`、`R7-11`、`R7-12`
- **涉及文件**：
  - `internal/sub/tg_public.go:295-402`
  - `internal/sub/schedule.go:382-424, 472-478`
  - `internal/sub/engine.go:761, 885, 1286, 2566-2573, 3628-3640, 3926-3961`
  - `internal/store/subscriptions.go:1357-1379`
- **精确修改方案**：
  1. **TG 续翻回调失败严格优先（`tg_public.go:295-402`）**：
     - 调整分支优先级为 **`if callbackFailed` 严格优先于 `else if backfillIncomplete`**：
       - 若本轮任意回调失败（`callbackFailed == true`）或中途翻页网络失败（`merr != nil`）：
         - `!resuming`（首轮顶部抓页）：**绝不落盘 `backfill_before_id = curBefore`**，保持原 `cursor` 与空续翻状态，下轮从顶部重拉重放（配合 `onMessage` 幂等）；
         - `resuming`（补翻旧页）：保留 `ch.BackfillBeforeID` 与 `ch.BackfillHighID` 原值不变，绝不推进主水位；
       - 仅当本轮拉页无网络错误且全部回调成功（`!callbackFailed`）时，若 `backfillIncomplete` 才保存 `backfill_before_id = curBefore`、`backfill_high_id = pendingHigh`；若已衔接 `lastID` 则推进主水位至 `pendingHigh` 并清空续翻字段。
  2. **固定间隔订阅不提前归档（`schedule.go:382-424, 472-478`）**：
     - `allTargetEpisodesVerified` 增加判断：凡 `e.MissingStrikes > 0` 一律返回 `false`；
     - `:472-478` 检查 `MissingStrikes > 0` 时同步按 `e.SeasonNum` 与 `inSubTargetRange(s, e.EpisodeNum)` 过滤。
  3. **离线洗版 Priority 2、单字片名、`season_num == 0` 与镜像状态**：
     - 离线洗版（`sub/engine.go:1286, 2566-2573, 3628-3640, 3926-3961`）：① `snapshotDirEntries` 深度统一为 `3`（与 `scanStorageDirForEpisodes` 对齐）；② `snapTrunc == true` 时写入截断哨兵 `{"__truncated__":true}`，`PollOfflineJobs` 遇哨兵禁止跳过差分直接触发洗版删旧；③ `RetryOfflineJob` 重投前重新拍摄目录快照（失败则继承原 `job.PreSnapshotJSON`）。
     - 单字片名（`sub/engine.go:761, 885`）：对 `filtered` 路径段与剥离扩展名的 `fileName` 逐段调用 `matchMovieTitle(seg, s)`（不再用空格拼接整串）。
     - `season_num == 0` 写入清理：在写入 `season > 0` 且同 `(subscription_id, episode_num)` 存在旧 `season_num == 0` 行时，同事务清理/迁移旧 `season_num == 0` 行消除双行冲突；`PollOfflineJobs` 副盘离线异步失败或超时未落盘时补调 `UpdateSubscriptionMirrorStatus(s.ID, "failed", ...)`；`mergeUpgradeMeta` 同路径二次升级时同步刷新 `FileID`/`Hash`/`Size`；`enqueueUpgradeCleanups` 循环校验所有 `grp.refs[i]` 均具备有效指纹。
- **必写回归测试**：
  - `TestTGPublic_CallbackFailedDuringFirstBatchZeroLoss`（复现 GPT 35 条消息第 15 号失败一次场景 + 重启续翻，断言最终 34/34 全部送达）；
  - `TestSchedule_SearchIntervalWithMissingStrikeNotCompleted`；
  - `TestOfflineUpgrade_Priority2TruncatedRetryAndDepth3`。

---

### T7.5 容器实机必炸 P0、局域网/Docker 域名兼容与安全边角（`R7-13` ~ `R7-15`）

- **对应编号**：`R7-13`、`R7-14`、`R7-15`
- **涉及文件**：
  - `docker-entrypoint.sh:24-37`
  - `Dockerfile:22, 40-41`
  - `docker-compose.yml:22`
  - `internal/slots/storage/remote.go:25-39, 102-116, 1427-1444`
  - `internal/store/proxy.go:116-135, 278-281`
  - `internal/slots/storage/safe_http.go:118-120`
  - `internal/api/server.go:704-725`
  - `web/src/views/files/LibraryAuditPanel.tsx:76-128`
  - `internal/store/repos.go:2441-2459`
- **精确修改方案**：
  1. **`docker-entrypoint.sh` 兼容 Alpine BusyBox（P0）**：
     - 移除 GNU `-quit`，改用 BusyBox POSIX 兼容检测：`if [ -n "$(find "$REAL_DATA" -xdev ! -type l \( ! -user "$PUID" -o ! -group "$PGID" \) -print 2>/dev/null | head -n 1)" ]; then ...`；
     - **先校验路径白名单再 `mkdir -p`**（拒绝含 `..` 段且非 `/data` 或 `/data/*` 的 `DATA_DIR`，校验通过后再创建目录并对 `readlink -f "$DATA_DIR"` 做二次确认，绝不向外部 `/media` 建目录）。
  2. **`Dockerfile:41` & `docker-compose.yml:22` `HEALTHCHECK` 兼容非 root 与动态 `PUID`/`PGID`**：
     - 改为 `CMD-SHELL`：`if [ "$(id -u)" = "0" ]; then exec su-exec "${PUID:-1000}:${PGID:-1000}" /usr/local/bin/cirro healthcheck; else exec /usr/local/bin/cirro healthcheck; fi`。
  3. **Docker/NAS 内网服务名兼容 + SSRF 边角补齐**：
     - 区分管理员显式配置的存储 `Host`（如 `http://openlist:5244`、`http://nas.local:5005`：对 `Host` 自身域名允许解析到 RFC1918 私网，但**永禁 `169.254.0.0/16` 与保留地址**；若 `Host` 实际解析为公网 IP，则其 302 重定向/直链严格禁止指向私网/回环）；
     - `safeRedirectCheckFor` 补拦 `HTTPS -> HTTP` 降级；`WebDAVDriver.ResolveDirectURL` 用 `req.URL.Parse(loc)` 解析相对及协议相对重定向（如 `//169.254.169.254/...`）并全部经 `ValidateDirectURL` 校验；
     - `proxy.go:116-135, 278-281` HTTP/HTTPS 代理分支对非字面量目标域名同样做 DNS 元数据校验；`safe_http.go:118-120` 宿主机配 `HTTP_PROXY` 时也不跳过直链云元数据校验。
  4. **巡检、MCP 脱敏与前端竞态**：
     - `server.go:704-725`：先统一 `\`→`/`，Windows 盘符根（`C:/`）脱敏为 `/`（绝不返 `"C:"`），虚拟存储判断要求 `:` 前缀不含 `/` 与 `\`；
     - `LibraryAuditPanel.tsx:76-128`：切换存储立即递增 `reqSeqRef.current++` 丢弃慢速旧存储晚到响应；
     - `repos.go:2441-2459`：`ListMediaAssetsByStorage("local", ...)` 复用 `splitVirtualScope` 口径，不让已删除云盘历史记录混入 `local`。
- **必写回归测试**：
  - `TestEntrypointScript_BusyBoxCompatAndWhitelistBeforeMkdir`（断言无 `-quit`、`mkdir -p` 位于白名单之后、`HEALTHCHECK` 支持非 root）；
  - `TestRemoteSSRF_BlocksHTTPSDowngradeAndProtocolRelativeRedirect`；
  - `TestMCPAuditSanitize_WindowsDriveRootAndLinuxColonPath`。

---

### T7.6 重写补真 6 处虚假通过/浅层测试 + 第四代全部 15 场景端到端覆盖（`R7-16` ~ `R7-18`）

- **对应编号**：`R7-16`、`R7-17`、`R7-18`
- **涉及文件**：
  - `internal/slots/storage/providers/guangya/phase6_guangya_test.go`
  - `internal/slots/storage/providers/pan123/phase6_pan123_test.go`
  - `internal/engine/phase6_cleanup_strm_test.go`
  - `internal/api/phase6_security_test.go`
  - `internal/mediawarp/phase6_cache_test.go`
  - `internal/sub/phase6_sub_test.go`
  - 新增 `phase7_*_test.go`（覆盖第四代 15 场景对应测试与补充边缘场景）
- **精确修改方案**：
  1. **逐一补真 6 处测试（全部强制断言目标端点命中次数 `> 0` 与精准错误子串）**：
     - `phase6_guangya_test.go`：修正 `/userres/v1/file/get_file_list`、`/nd.bizuserres.s/v1/file/delete_file` 与成功码 `0`，断言 `deleteHits == 1 && taskStatusHits >= 1`；
     - `phase6_pan123_test.go`：修正真实路由 `/b/api/file/upload_request`，独立测部分重叠分页拦截与 `FileId==0` 拦截并断言 `uploadReqHits == 1`；
     - `phase6_cleanup_strm_test.go:342 & 360`：修正 `RunWithOverrides` 参数顺序为 `(..., false, true, nil)`（不强制覆盖 + 同步执行），并在阻塞任务后真排入 `[cron, manual]` 验证暂停后跳过 `cron` 并完整执行 `manual`；
     - `phase6_security_test.go:22`：传入 `metaAiTranslateEnabled: true` 真实触发 `SyncExtZhAIFallback` 返回 500，再断言旧会话已踢出且响应含新 `Set-Cookie`；
     - `phase6_cache_test.go:8`：改为通过真实并发调用 `resolveCachedURLHit` 与 `followFinalRedirectWithUA`（含并发 Range）断言 `len(activeSFKeys) == 0 && len(activeRedir) == 0`；
     - `phase6_sub_test.go:100, 275, 329`：补真调用 `PollOfflineJobs` 验证 Priority 2 快照差分、覆盖 TG 7 页积压回调失败 + 重启恢复 + 新增消息全处理、调用真实 `matchSeriesIdentity` 覆盖 `"/movies/她/movie.mkv"`。
  2. **新增第四代全场景仓内抗压测试集**：完整覆盖 `corruptOverwrite`、`unknownCommit`、`rollbackAlsoFails`、`newerDuringUpload`、`equalExisting`、`WebDAV 207+423`、`WebDAV 412 tempConflict`、`guangya changedAndRestored`、`TG errorDuringFirstBatch`、`schedule SearchIntervalHours missing_strikes=1` 及 BusyBox `find` 无 `-quit` 模拟校验。

---

## 五、强制「自审自查 12 条关门闸门（Self-Audit Checklist）」

执行会话在汇报完工前，**必须逐条自检并贴出对应命令/代码证据；任一项未验证不得宣称完工**：

1. **端点命中验证**：所有新建及重写 Mock HTTP 测试均断言了真实目标路由命中次数 `> 0`，无一例靠 `default:` 或前序 `Stat` 报错虚假通过。
2. **负向突变抽检**：对 4 项关键修复（① OpenList 先验后删备份、② 条件覆盖版本绑定、③ 光鸭 `changedAndRestored` GCID 双端比对、④ TG `callbackFailed` 优先）各做一次负向验证（确认临时移除保护时新测试必 FAIL）。
3. **非幂等禁重试审查**：检查 `git diff` 确认 OpenList `/api/fs/rename`/`remove`/`move` 与 WebDAV `MOVE`/`DELETE` 均不自动重试。
4. **先验后删次序审查**：确认 OpenList 任何 `Remove(bakRel)` 都在 `Stat(cleanRel)` + 内容核验通过之后；任何 `412` 未创建临时对象均不发 `DELETE`。
5. **异常与取消状态审查**：确认 `verifyOneCleanupItem` 的 `defer recover()` 在 `phase="deleted"` 时显式置 `deleted=true, blocked=false`；确认 `quarantineAndVerifyDeleteLocal` 还原失败绝不返 `cancelled=true`。
6. **锁与停机/维护互斥审查**：确认 `runLoop` 暂停排空提升 `manual` 锁内已复检 `stopping || restoring` 且失败清理全部剩余队列。
7. **协议状态码严审**：确认 WebDAV `207 Multi-Status` 解析 XML 明细，光鸭拒绝 `{"msg":"access denied"}` / `{"message":"blocked"}`，`pan123` 使用去重计数 `rawNewCount`。
8. **Alpine BusyBox 兼容性审查**：确认 `docker-entrypoint.sh` 零 GNU 专有参数（无 `-quit`），先检白名单再 `mkdir -p`，纯 LF 且 `sh -n` 通过；`Dockerfile` / `docker-compose.yml` `HEALTHCHECK` 支持非 root `--user` 与动态 `PUID`/`PGID`。
9. **干净源码副本 CI 6 步全绿**：`npm ci` → `tsc --noEmit` → `vite build`（主 JS `< 500 kB`）→ `go vet` → `go test`（13/13）→ `go test -race`（13/13 零竞态）。
10. **四代外部复现证据包全量实跑对账**：第一代 `19/19 PASS`、第二代 `6/6 PASS`、第三代 `9/10 PASS`（仅 `valid` 无 rename 预期拒绝）、**第四代 `15/15 PASS`**（全部 7 个失败场景转绿）。
11. **双架构交叉编译与双版本注入核验**：`linux/amd64` 与 `linux/arm64` 零 CGO 编译成功且均命中 `api.AppVersion` 与 `mcp.DefaultServerVersion`。
12. **工作区洁净检查**：`git diff --check` 退出码 `0`，无临时测试文件、`tsbuildinfo` 或调试产物残留。

---

## 六、执行完成与自审自查回填区（供执行会话更新）

| 批次 / 门禁 | 状态 | 执行日期 | 验证命令退出码 / 证据备注 |
| --- | --- | --- | --- |
| P7.1（`T7.1` ~ `T7.3`） | 已完成 | 2027-01-02 | OpenList 先验临时对象→条件绑定→备份→提交→验最终对象→删旧备份、`WebDAV` `207`/`412`、光鸭/123 校验、`local` 限长、清理 panic/还原失败与 `drainNext`/`runLoop` 锁复检全部落盘并经 `-race` 验证 |
| P7.2（`T7.4` ~ `T7.6`） | 已完成 | 2027-01-02 | TG 续翻回调失败优先、固定间隔缺集不归档、离线快照深度 3/`__truncated__` 哨兵/List 失败 fail-closed、单字片名逐段匹配、`season_num==0` 清理、`docker-entrypoint.sh` BusyBox 兼容、`HEALTHCHECK` 非 root、自托管域名 SSRF 收口、`sanitizeMCPAuditPath`、`LibraryAuditPanel` 竞态、6 个 `phase6` 补真与 7 个 `phase7` 新增测试全绿 |
| 干净副本 CI 6 步全绿 | 已完成 | 2027-01-02 | `npm ci` 0 漏洞、`tsc --noEmit` 0 错、`vite build` 主 JS `185.77 kB / gzip 56.71 kB`、`go vet` exit 0、`go test` 13/13 全绿、`go test -race` 13/13 零竞态 |
| 四代证据包全量对账（含第四代 `15/15`） | 已完成 | 2027-01-02 | 第一代 `GEN1_EXIT=0`（19/19，含顶层 22 PASS）、第二代 `GEN2_EXIT=0`（6/6，含顶层 8 PASS）、第三代 `9/10 PASS`（仅旧夹具 `TestProofOpenList/valid` 无 rename 预期安全拒绝）、第四代 `GEN4_EXIT=0`（**15/15 全绿**，`TestReviewSixOpenList` 8/8、`WebDAV` 3/3、`Fast` 2/2、`TG` 2/2） |
| 双架构交叉编译与双版本注入 | 已完成 | 2027-01-02 | `linux/amd64` `19.78MB`（`VER_HITS=2`）、`linux/arm64` `18.25MB`（`VER_HITS=2`），均注入 `api.AppVersion` 与 `mcp.DefaultServerVersion` |
| Docker 实机混合属主与非 root 验收 | 待实机验收 | 2027-01-02 | 本机无 Docker CLI；已完成静态审查、`docker-entrypoint.sh` 纯 LF（`HAS_CR=False`）、`sh -n`（exit 0）及 `TestEntrypointScript_BusyBoxCompatAndWhitelistBeforeMkdir` 单测，待 Docker Daemon 实机验收 |

### 12 条自审自查勾选清单

- [x] 1. 所有新建/重写 Mock 测试均断言目标端点命中次数 `> 0`（`guangya`/`pan123`/`storage`/`api`/`sub`/`mediawarp` 全覆盖）
- [x] 2. 4 项核心修复完成负向突变抽检（OpenList 先验后删备份、条件覆盖 Step B 版本绑定、光鸭 `changedAndRestored` GCID 双端比对、TG `callbackFailed` 优先：4/4 移除保护 `MUT_EXIT=1` FAIL，原样还原 `RESTORED_EXIT=0` PASS）
- [x] 3. 非幂等 `rename`/`remove`/`move`/`DELETE` 零自动重试（OpenList `postJSONOpts(..., false)` 与 WebDAV 直连均禁自动重试）
- [x] 4. OpenList 先验最终后删备份；WebDAV `412` 零误删（`TestOpenList_CorruptOverwriteAndUnknownCommitPreserveBackup`、`TestWebDAV_MultiStatus423RejectedAndTempConflict412NoDelete` 及第四代实测均 PASS）
- [x] 5. `phase="deleted"` panic 显式置 `deleted=true`；还原失败绝不返 `cancelled=true`（均经包内测试钩子真实注入并通过 `-race` 验证）
- [x] 6. `runLoop` 与 `drainNext` 提升 `manual` 锁内复检 `stopping || restoring` 且失败清全队
- [x] 7. WebDAV `207` 明细解析、光鸭无 `code` 错误拦截、`pan123` `rawNewCount` 去重
- [x] 8. `docker-entrypoint.sh` 零 GNU `-quit`、白名单早于 `mkdir`、`HEALTHCHECK` 支持非 root（纯 LF，`sh -n` exit 0；待 Docker Daemon 实机验收）
- [x] 9. 干净副本 CI 6 步全绿且 13/13 包 `-race` 零竞态
- [x] 10. 四代证据包对账（`19/19` + `6/6` + `9/10` 冻结基线 + **`15/15`**）
- [x] 11. `linux/amd64` & `linux/arm64` 交叉编译双版本注入命中（均为 `VER_HITS=2`）
- [x] 12. `git diff --check` 退出码 `0`，工作区无残留临时文件（`tsbuildinfo`/临时目录/外部只读目录均洁净）
