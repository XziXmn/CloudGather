---
name: cirro-mcp
description: Operate Cirro (cloud drive STRM, MediaWarp 302 playback, metadata scraping/localization/NFO patching, batch renaming, Workflow v2 pipelines, and cloud-only subscriptions) through the Cirro MCP server. Use when interacting with Cirro MCP tools or resources; not for non-Cirro projects or PT/qBittorrent download clients.
---

# Cirro MCP Operator Guide

## 核心架构心智模型

Cirro 采用「**云盘存原片，本地落元数据与 STRM，媒体服务器走 302 播放**」模型：

- **云盘存储**（如 `123` / `guangya` / `openlist` / `webdav`）：存放大体积视频与原盘字幕；
- **本地存储**（通常 `local-default`）：存放轻量 `.strm`、`.nfo` 与海报/背景图，供 Emby / Jellyfin / 飞牛影视扫描；
- **光鸭上传与额度限制**：光鸭（`guangya`）在 `api_full` 模式下**默认开放上传**（除非用户显式将 `allow_upload` 设为 `false`），但有约 **1TB/月高速上传额度**限制。大体积视频仍应优先走分享转存/离线/秒传；Emby/Jellyfin 媒体库仍推荐「云盘存原片 + 本地落 `.strm` 与元数据」避免消耗月度额度与往返同步。调用 `storage_capabilities(id)` 可实时查看 `realUploadEnabled` 与 `uploadLimitNote`；注意 AI 调用 `storage_rapid_upload_local` 会被服务端强制 `allowRealUpload=false`，恒定仅做零流量秒传探测。

## 获取 / 更新本 Skill（4 通道）

- **MCP `initialize.instructions`**：建立会话时自动提示入口 URI 与工具。
- **MCP 原生 Resource**：读取 `cirro://skills/cirro-mcp`（入口）及下方 3 个子文档 URI：
  - `cirro://skills/cirro-mcp/media-and-strm`
  - `cirro://skills/cirro-mcp/cloud-and-workflows`
  - `cirro://skills/cirro-mcp/subscriptions-and-ops`
- **MCP 只读工具（兼容不支持 resources 的客户端）**：调用 `mcp_skill_get`（可选 `file`: 默认 `SKILL.md`、3 份 `references/*.md` 或 `manifest`）。
- **HTTP 直接下载（免鉴权只读）**：
  - `GET /api/v2/mcp/skill`（返回 `SKILL.md` 原文）
  - `GET /api/v2/mcp/skill?format=json`（返回版本、文件列表与下载链接清单）
  - `GET /api/v2/mcp/skill/bundle.zip`（下载完整 `cirro-mcp/` 目录压缩包）
  - `GET /api/v2/mcp/skill/references/<name>.md`（按需拉取单份参考）

## 先读再动协议

动手前优先读取低成本 `cirro://` resources 或轻量只读工具，禁止盲猜存储 ID、路径或工作流状态：

| Resource URI | 用途 |
| --- | --- |
| `cirro://overview/pulse` | 任务活跃数、存储健康与 MediaWarp 状态 |
| `cirro://storages/pool` | 已连接存储列表与延时（脱敏） |
| `cirro://pipelines/issues` | 离线与失败任务摘要 |
| `cirro://library/audit` | 缺集、重片与失效 STRM 摘要 |
| `cirro://mediawarp/stats` | 302 命中率、图片/字幕缓存与反代状态 |
| `cirro://subscriptions/active` | 活跃订阅摘要（仅云盘三通道） |
| `cirro://subscriptions/candidates` | 待人工/AI 裁决候选队列 |
| `cirro://ai/status` | 内置 AI 服务脱敏状态与场景开关 |

常用起手只读工具：`storage_list`、`pipeline_list`、`media_servers_list`、`fs_list`。

## 六条操作铁律

1. **一次性操作用专用工具，禁建临时工作流**  
   单次 STRM 生成/刮削/补全/汉化/NFO 修补/重命名直接调用 `strm_generate`、`metadata_scrape`、`metadata_complete`、`metadata_zh`、`metadata_nfo_patch`、`fs_rename_apply`。严禁用 `pipeline_create` 反复创建/覆盖临时工作流，以免留下孤儿失败任务。
2. **元数据与 STRM 优先落本地，注意光鸭月度上传额度**  
   跨盘刮削推荐 `metadata_scrape(storageId, path, outStorageId="local-default", outPath)`；跨盘单次 STRM 用 `strm_generate(storageId, path, outStorageId, outPath, scrapeLocal=true, refreshMedia=true)`。当云盘 `/nas` 已被本地 STRM 工作流覆盖时，统一入库管线会自动走混合模式（视频留云盘、`.strm` 与 NFO/海报直落本地目录，零云盘上传消耗）。光鸭默认允许上传，但有约 **1TB/月**高速上传额度。
3. **一句话订阅闭环与失败先读日志**  
   用户说「帮我订阅某剧/某综艺」时，只需 `fs_identify` + `sub_create(title, mediaType, tmdbId, seasonNum, checkNow=true)`（可省略已配默认规则的 `primaryStorageId`/`primaryDstPath`）；建完即同步日历、自动筛源入盘并走统一 5 步入库管线（`转存/离线 → 识别 → 归档至 /nas/<分类> → 混合 STRM/刮削 → 刷新媒体库`），原分享源失效当轮自动顺延换新源。用 `storage_post_jobs` / `storage_post_job_get` 追踪 5 步进度与 `finalDir`；排查 302/反代用 `mediawarp_stats` + `mediawarp_logs`；工作流失败先查 `runs_list` + `logs_list`。
4. **批量整理走「预览 → 确认 → 执行」**  
   用 `fs_rename_preview` 生成前后对比并确认后，再调 `fs_rename_apply`（支持 `audit_undo` 一键撤销），避免逐个手动 `fs_rename`。
5. **秒传三铁律**  
   ① 仅限同云盘生态；② 光鸭秒传强制要求 **32 位 MD5**（纯 40 位 GCID 无法秒传）；③ 新生成的 NFO/图片云盘无副本，秒传必未命中。
6. **权限与安全边界**  
   按需区分 `read` / `run` / `config` / `clean` 权限；删除/清空前须经用户确认。AI 调用 `storage_rapid_upload_local` 被服务端强制锁定 `allowRealUpload=false`（仅零流量秒传探测），且禁止篡改 `zy4k` 的 `autoUnlock` / `maxUnlockPoints`。以下 4 项为 **`HumanOnly`**（AI 不可调用）：`backup_delete`、`backup_restore`、`pipeline_rewrite_strm`、`media_servers_save`。AI 同时禁止经 `settings_update` 或 `mediawarp_update` 修改出站地址与代理。

## 按需加载参考（仅读当前任务相关的 1 份）

- **影视入库、STRM、刮削/汉化、NFO 修补、批量重命名与 302 播放**：读 [references/media-and-strm.md](references/media-and-strm.md)
- **云盘分享转存、离线、秒传与 Workflow v2 编排**：读 [references/cloud-and-workflows.md](references/cloud-and-workflows.md)
- **订阅追更、灰区候选裁决、TG/站点搜索、每日签到（`sub_checkin_provider`）、媒体库巡检与撤销排障**：读 [references/subscriptions-and-ops.md](references/subscriptions-and-ops.md)
