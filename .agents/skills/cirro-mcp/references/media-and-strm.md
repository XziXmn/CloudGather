# 影视入库、元数据管理、批量重命名与 302 播放

仅在执行文件整理、刮削/汉化、NFO 局部修补、STRM 生成或 302 播放核查时读取本文件。

## 场景 A：刚转存到云盘的电影/剧集标准入库（推荐）

目标：云盘保留原片，本地 `local-default` 落地 `.strm` + `.nfo` + 海报并刷新媒体服务器。

1. 先查 `storage_list` 确认云盘 `storageId` 与本地 STRM 存储 ID，用 `fs_list` 确认云盘文件已就绪。
2. 如需一次性直接生成 `.strm` 并顺手本地刮削 + 刷新媒体库（**禁建临时工作流**）：
   - 调用 `strm_generate`：
     ```json
     {
       "storageId": "<cloud_storage_id>",
       "path": "/nas/电影/某片 (2026) [tmdbid=12345]",
       "outStorageId": "<local_strm_storage_id>",
       "outPath": "/123盘/电影/某片 (2026) [tmdbid=12345]",
       "format": "fileid",
       "scrapeLocal": true,
       "refreshMedia": true
     }
     ```
   - 如仅需单独跨盘刮削，直接调用 `metadata_scrape(storageId, path, outStorageId, outPath, source="tmdb", lang="zh-CN", keepExisting=true)`。
   - 如需长期定时自动同步「生成 STRM → 本地刮削 → 刷新 Emby」，再按 [cloud-and-workflows.md](cloud-and-workflows.md) 创建长期 Workflow v2 任务（节点串联用 `input.mode: "prev"`）。
3. 核查结果并按需调用 `media_servers_refresh` 触发定向刷新；测试媒体服务器连通性用 `media_servers_test`（不要修改服务器配置，`media_servers_save` 为 `HumanOnly`）。

**常见错误反例**：
- 对大体积视频或整库新生成的 NFO/海报反复向光鸭原地写入或反向 `file_sync` 回传（若用户已关闭 `allow_upload` 会直接报错；即便默认开启也会白白消耗约 1TB/月高速上传额度）。

## 场景 B：乱名目录批量整理

优先走事务式批量重命名，保留 `auditId` 方便 `audit_undo` 回滚：

1. `fs_list` 浏览目标目录，拿到文件 `id` / `name` / `path`。
2. 识别影视身份：先用 `fs_identify`（TMDB/Bangumi/豆瓣）与 `fs_identify_detail`；乱名难以命中时辅以 `ai_identify_media`（`rawPath` / `title` / `mediaType`）。
3. 调用 `fs_rename_preview` 检查全部目标文件名与冲突（支持模板、正则、序号、识别名 4 模式），向用户确认无误。
4. 调用 `fs_rename_apply` 一次性执行（需要 `clean` 权限），记录返回的撤销凭证供必要时调用 `audit_undo`。
5. 如确需建目录与移动，可使用 `fs_mkdir`、`fs_move`；单文件微调用 `fs_rename`。

## 场景 C：一次性元数据工具差异

三项工具均需 `clean` 权限，且受全局对应插件开关约束（停用时会报错提示）：

| 工具 | 写入位置 | 适用场景 | 关键参数 |
| --- | --- | --- | --- |
| `metadata_scrape` | 可跨盘（`outStorageId`/`outPath`） | 首次完整刮削（四层 NFO + 海报/背景/Logo/剧照） | `storageId`, `path`, `outStorageId`, `outPath`, `source` (`tmdb`/`bangumi`/`douban`/`hybrid`), `lang`, `keepExisting`, `useAi` |
| `metadata_complete` | **仅原地** | 仅对可写本地目录补缺 NFO/图片/缺失字段 | `storageId`, `path`, `source`, `lang`, `fillNfo`, `fillPoster`, `fillMissingFields`, `useAi` |
| `metadata_zh` | **仅原地** | 仅对可写本地目录做多级中文回退/繁转简/AI 翻译 | `storageId`, `path`, `lang`, `translateTitle`, `translatePlot`, `translateGenre`, `translateTagline`, `onlyNonChinese`, `fallbackBangumi`, `useAi` |

需要手动查内置 AI 开关与可用性时，先读 `cirro://ai/status` 或调 `ai_status`；单段文本翻译可用 `ai_translate`（`text`, `kind`: `title`/`plot`/`tagline`）。如需清空 TMDB/Bangumi/豆瓣识别缓存，可调用 `metadata_cache_clear`（`clean` 权限）。

## 场景 D：单条 `.nfo` 精修（支持一键撤销）

1. 先调 `metadata_nfo_read(storageId, path)` 读取结构化元数据、`<lockdata>` 锁定状态与外部 ID（文件上限 2MB，仅允许 `.nfo` 后缀）。
2. 如确认需要修改，调 `metadata_nfo_patch(storageId, path, fields, translateGenres)`：
   - **允许修改的 11 个白名单字段**：`title`、`originaltitle`、`sorttitle`、`tagline`、`plot`、`outline`、`year`、`tmdbid`、`imdbid`、`tvdbid`、`bangumiid`（另可传 `translateGenres: true` 汉化类型）。
   - **锁定保护**：AI 调用强制尊重 `<lockdata>` 与 `<lockedfields>`，被锁定文件/字段会安全跳过或拒改。
   - 写回后返回 `auditId`，异常时可通过 `audit_undo` 恢复原文件内容。

## 场景 E：302 播放与 MediaWarp 诊断

- 获取播放/STRM 直链：调用 `fs_strm_url`（需 `run` 权限；对 AI 仅限视频文件后缀）。
- 查看 302 缓存命中率、图片/字幕缓存与反代运行态：读 `cirro://mediawarp/stats` 或调 `mediawarp_stats` / `mediawarp_get`。
- 查看最近 302 直链与播放反代请求日志（敏感参数已自动脱敏）：调 `mediawarp_logs(kind?, level?, query?, limit?)`，`kind` 支持 `all` / `302` / `proxy` / `alert`。
- 清理缓存：确认后调 `mediawarp_cache_clear`（需 `clean` 权限）。
- 修改配置：`mediawarp_update`（需 `config` 权限）仅允许调整安全参数，AI 不可篡改反代上游与对外地址。
