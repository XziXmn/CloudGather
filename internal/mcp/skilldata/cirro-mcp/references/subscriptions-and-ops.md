# 订阅追更、TG 搜索、媒体库巡检与撤销排障

仅在管理订阅追更、裁决灰区候选、搜索 TG/资源站、巡检媒体库、处理清理队列或排障回滚时读取本文件。

## 订阅范围铁律

Cirro 订阅**仅限云盘三通道**（分享转存 / 磁力离线 / 秒传），不包含 PT 下载器操作。

## 订阅与灰区候选闭环

### 创建与日常维护
1. 查识别信息：`fs_identify` + `fs_identify_detail` 获取 `tmdbId`/`bgmId`、年份、总集数与别名。
2. 查规则组与默认模板：`sub_rules_list`、`sub_defaults_get`（更新用 `sub_rules_save` / `sub_defaults_save`，需要试算标题匹配得分时用 `sub_rules_test`）。
3. **一步创建并执行**：直接调 `sub_create(title, mediaType, tmdbId?, seasonNum?, checkNow=true)`（未传 `primaryStorageId`/`primaryDstPath` 时自动套用对应类型的默认订阅规则；创建后立即同步播出日历并执行首轮筛选入盘与统一 5 步入库，原分享源失效当轮自动顺延尝试备用候选）。
4. 跟踪统一入库进度：调用 `storage_post_jobs(storageId)` 或 `storage_post_job_get(storageId, jobId, refresh=true)` 查看「入盘 → 识别 → 归档至 `/nas/<分类>` → 混合 STRM/刮削 → 刷新媒体库」5 步状态与最终 `finalDir`。
5. 日常维护：立即检查 `sub_check_now`；刷新播出日历 `sub_refresh_schedule`；查详情与进度 `sub_list`、`sub_get`、`sub_episodes`、`sub_tmdb_episode_groups`；启停追更 `sub_pause` / `sub_resume`；批量操作 `sub_batch`；重置/归档 `sub_reset` / `sub_complete` / `sub_history_*`。

### 灰区候选裁决
1. 读取 `cirro://subscriptions/active` 与 `cirro://subscriptions/candidates`（或 `sub_candidates`）。
2. 调用 `sub_rules_list` 核对当前生效规则组。
3. 可先调用 `ai_review_candidate(candidateId, apply=false)` 参考内置 AI 裁决，或结合规则与画质直接调用：
   - 通过：`sub_approve_candidate`
   - 拒绝：`sub_reject_candidate`
   （确认符合「仅云盘三通道」与画质优先级，秒传未命中绝不触发实传。）

### 离线任务与老源管理
- 查离线进度：`sub_offline_jobs`；重试失败离线：`sub_retry_offline`。
- 老源管理：`sub_sources`、`sub_bind_source`、`sub_unbind_source`（支持 `audit_undo`）。

## 资源搜索、站点签到与 Telegram 频道

- 探测健康与冷却：`tg_health`、`sub_providers_list`（单站调试用 `sub_test_provider`）。
- 并发搜索：`sub_search_resources(keyword, sites?, kind?, limit?)`（订阅候选专用：`sub_search_sources`）。
- **站点每日签到**：`sub_checkin_provider(providerId)`（如 `zy4k`，幂等安全，当日已签到返回 `already: true` 不报错）。新增内置站点 **`zy4k`（臻影4K）** 支持光鸭/123盘资源搜索、免费预览 `pan_files` 与每日自动签到；默认 `autoUnlock: false` 严禁普通搜索乱扣积分，且 AI 护栏禁止篡改 `autoUnlock` / `maxUnlockPoints`。
- TG 频道检索与维护：`tg_search`、`tg_poll_now`（立即增量拉取）、`tg_channels_list`、`tg_channels_presets`、`tg_channels_upsert` / `tg_channels_delete`（均支持 `audit_undo`）、`tg_channels_import_presets`。
- **Skill 读取工具**：不支持 MCP resources 的客户端可直接调 `mcp_skill_get(file?)` 获取本 Skill 入口、3 份参考或 `manifest`。

## 媒体库巡检、清源与排障

- **媒体库检查**：`library_audit(storageId?, dir?)` 扫描缺集、重片、死链 STRM 与未识别项（对 AI 会自动脱敏路径前缀，仅返基名）。
- **延迟清源队列**：先 `cleanup_list` 复核待清理源文件；确认保留调 `cleanup_dismiss`，确认无误且经用户授权后调 `cleanup_execute`（`clean` 权限）。
- **日志与健康**：`system_health`、`runs_list`、`logs_list`（仅在确认清理显示时用 `logs_clear`）、`webhook_test`（仅模拟，不真实执行任务）。
- **插件配置**：`plugins_list`、`plugins_update`（`config` 权限）。
- **备份与快照**：`backup_list`、`backup_verify`（只读校验）、`backup_create`（创建热备份）。

## 撤销（`audit_undo`）与 `HumanOnly` 边界

先查 `audit_list` 获取可撤销记录 ID，再调用 `audit_undo`（按原操作权限校验）。支持一键撤销的主要操作：

- `pipeline_delete`、`storage_delete`、`fs_rename_apply`、`metadata_nfo_patch`
- `sub_create`、`sub_update`、`sub_delete`、`sub_bind_source`、`sub_unbind_source`、`sub_rules_delete`
- `tg_channels_upsert`、`tg_channels_delete`
- `pipeline_rewrite_strm`（本身为 `HumanOnly`）

以下 4 项为 **`HumanOnly`**（仅限人类管理员在 Web UI / 管理员会话操作，AI 不可调用）：

1. `backup_delete`
2. `backup_restore`
3. `pipeline_rewrite_strm`
4. `media_servers_save`
