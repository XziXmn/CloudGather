# 云盘三通道与 Workflow v2 编排

仅在操作云盘分享转存、离线任务、秒传导入/导出，或编排长期工作流任务时读取本文件。

## 存储能力探测与护额边界

操作云盘前先调 `storage_list`、`storage_drivers`（查看驱动清单）、`storage_capabilities(id)` 和（遇异常时）`storage_test(id)`。查看系统全局配置用 `settings_get`。

- `storage_capabilities` 返回驱动实时能力矩阵（`canWrite`、`canShare`、`canOffline`、`canQuota`、`canRapidUpload`）以及实时上传开关与限额字段 `realUploadEnabled`、`uploadLimitNote`。
- **存储维护**：创建/更新非敏配置用 `storage_save`（`config` 权限，AI 不可篡改 `allow_upload`/`auth_mode`/`share_mode` 与出站地址）；删除文件/目录用 `fs_remove`（`clean` 权限，删除前须经用户确认）。
- **重要差异与额度限制**：光鸭（`guangya`）在 `api_full` 模式下**默认开放上传**（`allow_upload` 默认为 `true`，用户可在存储高级设置中手动关闭为 `false`），但有约 **1TB/月高速上传额度**限制。大体积视频仍应优先走分享转存、离线下载或零流量秒传；若用户显式关闭了 `allow_upload`，未命中秒传的实传会被拒绝报错。

## 云盘三通道操作规范

### 1. 分享转存（自动隔离中转 + 统一 5 步入库）
1. `storage_share_list(storageId, url, passCode?, parentId?, maxDepth?, maxItems?)` 预览分享内容。
2. 精准转存选定文件：`storage_share_save(storageId, url, fileIds, dstDirRel, passCode?)`。
3. 快速转存视频/字幕：`storage_share_quick_save(storageId, url, dstDirRel, passCode?)`（留空或传 `/分享` 时自动落入 `/分享/_处理中/` 隔离区，识别后自动归档至 `/nas/<分类>` 并触发本地 STRM/刮削与 Emby 刷新）。
4. 追踪入库进度：`storage_post_jobs(storageId)` / `storage_post_job_get(storageId, jobId, refresh=true)`。

### 2. 磁力 / HTTP 离线
1. 先解析子文件：`storage_offline_resolve(storageId, url)`。
2. 投递任务：`storage_offline_add(storageId, url, dstDirRel, newName?, fileIndexes?)`（默认隔离在 `/分享/_处理中/`，下载完成后自动推进统一 5 步入库）。
3. 跟进进度：`storage_offline_tasks(storageId, page?, pageSize?)` 与 `storage_post_job_get(storageId, postJobId, refresh=true)`。
4. 清理任务：`storage_offline_delete(storageId, taskIds, deleteFiles?)`（`clean` 权限；`deleteFiles=true` 前须确认）。

### 3. 零流量秒传
- **导出清单**：`storage_rapid_export(storageId, dirPath?, paths?, recursive?)` 生成 `.cas` JSON 与哈希文本。
- **导入清单**：`storage_rapid_import(storageId, dstDirRel, manifest, conflictPolicy?)`，`conflictPolicy` 支持 `skip` / `rename` / `overwrite`。
- **本地文件秒传**：`storage_rapid_upload_local(storageId, srcStorageId, srcPath, dstDirRel, allowRealUpload?)`。**注意安全护栏**：服务端对非人类（AI/MCP）调用强制锁定 `allowRealUpload = false`——即便传 `true` 也会被降级为**仅零流量秒传探测**，未命中绝不触发实传；如需实传必须由用户在 Web UI 触发。
- **三条限制**：
  1. 秒传仅限同云盘生态，跨盘无法直接秒传；
  2. 光鸭秒传强制需要 **32 位 MD5**（仅含 40 位 GCID 的条目无法命中秒传）；
  3. 刚刚在本地刮削生成的 `.nfo` / 海报 / Logo 在云盘无历史副本，秒传必然 `missed`。

## Workflow v2 工作流编排

### 何时创建工作流 vs 何时直接调工具
- **该建工作流**：需要定时/监听/Webhook 长期运行，或需要多节点串联（例如 `strm_gen` → `metadata_scrape(input.mode="prev")` → `media_refresh`）。
- **禁建工作流**：一次性给某部电影刮削、补缺、汉化、重命名或单次复制。直接调用对应专用工具，不要用 `pipeline_create` 制造临时任务。

### 编排流程
1. 先调 `workflow_schema`（以及按需 `modules_list`）获取最新节点契约与挂件定义，不要凭记忆手拼配置。
2. 当前支持的 **6 种合法节点**：`file_sync`、`strm_gen`、`metadata_scrape`、`metadata_complete`、`metadata_zh`、`media_refresh`。
3. 当前支持的 **9 种挂件（`modifiers`）**：`sidecar_sync`、`cover_extract`、`strm_rename`、`strm_rewrite`、`iso_compat`、`filename_fix`、`keyword_filter`、`rate_limit`、`source_cleanup`。
4. 节点 I/O 规则：
   - 推荐 `strm_gen`（云盘 → 本地）作为第 1 节点，后续 `metadata_scrape` 与 `media_refresh` 使用 `input: {"mode": "prev"}` 承接本地输出；
   - 避免把 `file_sync` 的输出指向光鸭目录用来同步本地元数据（白耗约 1TB/月额度；若 `allow_upload=false` 还会直接失败）。
5. 创建/更新：`pipeline_create`（`config` 权限）；启停：`pipeline_toggle`；删除：`pipeline_delete`（支持 `audit_undo`）；清空输出：`pipeline_clear_output`（`clean` 权限，须确认）。

### 异步运行与排障闭环
1. 触发运行：`pipeline_run(id, subpath?, forceOverwrite?)`——对 AI 强制异步执行。
2. 轮询结果：`runs_list` 查看该任务最新 `runId` 与 `status`。
3. **一旦失败/部分失败，立即调 `logs_list` 读取该 `runId` 的具体错误行**，根据根因修正，禁止盲目覆盖工作流连续重试。
4. 如需中止卡住的任务：调 `pipeline_stop(id)`。
5. 调整本地 STRM 归属索引可用 `pipeline_reconstruct_cache`；批量重写 STRM 内容（`pipeline_rewrite_strm`）为 `HumanOnly`。
