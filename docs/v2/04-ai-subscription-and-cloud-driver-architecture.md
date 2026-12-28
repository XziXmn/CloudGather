# Cirro V2 AI 原生连载订阅、双云盘驱动升级与 TG/hgeme 多源寻源架构规范

> **状态**：架构设计基线（供下一开发会话直接按稿实施）
> **宿主项目**：`C:\Home\Workspace\UGit\CloudGather`（Cirro V2，Go 1.26 + SQLite WAL + React + Streamable HTTP `/mcp`）
> **覆盖范围**：123 云盘与光鸭云盘双驱动升级、TG 资源搜索（`tgcli` 桥接）、家宽 `hgeme` 观影插件、老源增量追更、按播出更新时间动态触发调度、AI-MCP 统一总线控制面与下游 STRM/刮削/刷新闭环。

---

## 1. 总体定位、设计铁律与部署拓扑

### 1.1 架构定位
Cirro V2 已经具备完整的**下游媒体入库闭环**（同步 → STRM 生成 → STRM 重命名 → TMDB/Bangumi 刮削 → 飞牛影视/Emby 刷新 → MediaWarp 302 播放）以及 AI 原生控制面（`internal/bus` + `internal/mcp` + `undo_journal`）。本架构在 Cirro V2 原地扩展**上游自动订阅与双云盘转存闭环**，不另起孤立服务，不重构既有核心接口。

### 1.2 核心职责分界（确定性后端 vs AI 管理层）
- **Go 后端确定性执行（0 Token、24/7 常驻、不休眠、不触发 LLM 拒答）**：播出日历刷新、动态窗口轮询、老源快照 diff、TG/hgeme 多源检索与链接提取、规则打分、网盘增量转存、磁力离线异步追踪、入库实盘对账、洗版入队以及下游 STRM/刮削/刷新联动。
- **AI 管理层（Muse 或外部 Agent，通过 `/mcp` 或 `cirro cli` 接入）**：自然语言建单与改规则、灰区候选裁决（多字幕组/合集拆分/疑似假资源）、洗版审批、老源失效异常归因、按需向主人汇报结果。

### 1.3 三节点部署拓扑

```mermaid
flowchart LR
  subgraph AI["AI 管理层"]
    Muse["Muse / 外部 Agent"]
  end

  subgraph TC["腾讯云常驻节点 (Tailscale)"]
    Mihomo["mihomo 代理 (7890)"]
    Tgcli["单一常驻 tgcli sync --follow"]
    TgBridge["tg-search-bridge (Tailscale-only HTTP)"]
    NotifyHub["muse-auto-approve (通知出口)"]
    Mihomo --> Tgcli --> TgBridge
  end

  subgraph NAS["NAS 家宽节点 (Cirro V2 主体)"]
    CirroAPI["Cirro V2 REST / SSE / Streamable HTTP /mcp"]
    SubEngine["订阅引擎 + 动态播出日历调度器"]
    DB[("SQLite WAL (cirro.db)")]
    Hgeme["家宽本地 hgeme_search.py (--json)"]
    Drivers["升级版双云盘驱动 (光鸭 api_full / 123 OpenAPI+Share)"]
    Downstream["既有下游流水线 (STRM / 重命名 / 刮削 / 飞牛刷新)"]
    CirroAPI <--> SubEngine
    SubEngine <--> DB
    SubEngine --> Hgeme
    SubEngine --> Drivers
    SubEngine --> Downstream
  end

  subgraph Drives["外部云盘与数据源"]
    Guangya["光鸭云盘 (api.guangyapan.com / openapi)"]
    Pan123["123 云盘 (open-api.123pan.com / Web 分享通道)"]
    TMDB["TMDB / Bangumi 播出日历"]
  end

  Muse -- "Streamable HTTP /mcp" --> CirroAPI
  SubEngine -- "Pull 搜索 / 频道列表" --> TgBridge
  TgBridge -. "可选 Push: /api/v2/subscriptions/ingest/tg" .-> CirroAPI
  SubEngine -- "出站静默原则通知" --> NotifyHub
  SubEngine --> TMDB
  Drivers <--> Guangya
  Drivers <--> Pan123
```

### 1.4 五条安全与流量红线
1. **绝不自动实传耗流量**：光鸭高速上传额度约 1TB/月，仅允许走「分享增量转存（0 流量）→ 秒传命中探测（0 流量）→ 离线任务（需 M0 实测确认额度规则）」；全部未命中则进缺集重试队列，绝不自动本地实传。
2. **单一 TG 会话防风控**：全网只复用腾讯云已登录的 `tgcli sync --follow` 会话与 `mihomo` 代理，NAS 不得再登录同一 TG 账号。
3. **实盘对账防撞单**：每次寻源和转存前必须先 `List` 目标目录，识别已被人工、MoviePilot、其他 bot 或历史同步落盘的集数，直接标 `verified`，禁止重复转存或重复离线。
4. **删除必须走延迟防误删队列**：洗版替换成功后，旧文件仅写入既有 `deletion_queue`（走复核与延迟机制），禁止在订阅流程中直接硬删。
5. **凭据零泄漏**：光鸭令牌、123 密钥与可选 Web 分享令牌、`X-Bridge-Token`、`hgeme` Cookie 仅存 SQLite 脱敏字段或 `0600` 文件，API/MCP/日志/审计与对话中一律掩码或省略。

---

## 2. 双云盘驱动升级架构（光鸭云盘 + 123 云盘）

### 2.1 非破坏性可选能力接口（`internal/slots/storage/capabilities.go`）
保留 `internal/slots/storage/driver.go` 中既有 `Driver` 接口不变，新增可选接口并通过类型断言探测能力：

```go
package storage

import (
	"context"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

type Capabilities struct {
	CanWrite       bool `json:"canWrite"`
	CanShare       bool `json:"canShare"`
	CanOffline     bool `json:"canOffline"`
	CanQuota       bool `json:"canQuota"`
	CanRapidUpload bool `json:"canRapidUpload"`
	Mode           string `json:"mode,omitempty"` // 如 openapi_readonly | api_full | openapi_plus_web_share
}

type ShareRef struct {
	Provider  string `json:"provider"`  // guangya | pan123
	RawURL    string `json:"rawUrl"`
	ShareID   string `json:"shareId"`
	PassCode  string `json:"passCode,omitempty"`
	ShareCode string `json:"shareCode,omitempty"`
}

type ShareEntry struct {
	FileID   string `json:"fileId"`
	ParentID string `json:"parentId,omitempty"`
	Name     string `json:"name"`
	RelPath  string `json:"relPath"`
	IsDir    bool   `json:"isDir"`
	SizeByte int64  `json:"sizeBytes"`
	Mtime    string `json:"mtime,omitempty"`
}

type ShareListOptions struct {
	ParentID string `json:"parentId,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
	PageSize int    `json:"pageSize,omitempty"`
	MaxDepth int    `json:"maxDepth,omitempty"`
	MaxItems int    `json:"maxItems,omitempty"`
}

type ShareListResult struct {
	Entries    []ShareEntry `json:"entries"`
	NextCursor string       `json:"nextCursor,omitempty"`
	Truncated  bool         `json:"truncated,omitempty"`
}

type ShareSaveResult struct {
	TaskID     string   `json:"taskId,omitempty"`
	SavedCount int      `json:"savedCount"`
	RenamedMap map[string]string `json:"renamedMap,omitempty"`
	Completed  bool     `json:"completed"`
}

type ShareDriver interface {
	ParseShareURL(rawURL, passCode string) (ShareRef, error)
	ListShare(ctx context.Context, ref ShareRef, opts ShareListOptions) (ShareListResult, error)
	SearchShare(ctx context.Context, ref ShareRef, keyword string, page, pageSize int) ([]ShareEntry, bool, error)
	SaveShare(ctx context.Context, ref ShareRef, fileIDs []string, dstDirRel string) (ShareSaveResult, error)
}

type OfflineFileItem struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"sizeBytes"`
}

type OfflineResolveResult struct {
	ResolvedURL      string            `json:"resolvedUrl"`
	ResType          string            `json:"resType,omitempty"`
	Title            string            `json:"title,omitempty"`
	Files            []OfflineFileItem `json:"files,omitempty"`
	RecommendIndexes []int             `json:"recommendIndexes,omitempty"`
}

type OfflineTask struct {
	TaskID     string `json:"taskId"`
	Name       string `json:"name"`
	URL        string `json:"url,omitempty"`
	Status     string `json:"status"` // pending|running|completed|failed|deleted
	Progress   int    `json:"progress"`
	FileID     string `json:"fileId,omitempty"`
	ParentID   string `json:"parentId,omitempty"`
	ErrorMsg   string `json:"errorMsg,omitempty"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

type OfflineCreateRequest struct {
	URL         string `json:"url"`
	ResType     string `json:"resType,omitempty"`
	DstDirRel   string `json:"dstDirRel"`
	NewName     string `json:"newName,omitempty"`
	FileIndexes []int  `json:"fileIndexes,omitempty"`
}

type OfflineDriver interface {
	ResolveOffline(ctx context.Context, rawURL string) (OfflineResolveResult, error)
	CreateOfflineTask(ctx context.Context, req OfflineCreateRequest) (OfflineTask, error)
	ListOfflineTasks(ctx context.Context, page, pageSize int) ([]OfflineTask, bool, error)
	GetOfflineTask(ctx context.Context, taskID string) (OfflineTask, error)
	DeleteOfflineTask(ctx context.Context, taskIDs []string, deleteFiles bool) error
}

type QuotaInfo struct {
	TotalBytes      int64  `json:"totalBytes"`
	UsedBytes       int64  `json:"usedBytes"`
	FreeBytes       int64  `json:"freeBytes"`
	UploadLimitNote string `json:"uploadLimitNote,omitempty"`
	CheckedAt       time.Time `json:"checkedAt"`
}

type QuotaDriver interface {
	GetQuota(ctx context.Context) (QuotaInfo, error)
}

type RapidUploadProbe struct {
	Name      string `json:"name"`
	SizeByte  int64  `json:"sizeBytes"`
	MD5       string `json:"md5,omitempty"`
	GCID      string `json:"gcid,omitempty"`
	CID       string `json:"cid,omitempty"`
	DstDirRel string `json:"dstDirRel"`
}

type RapidUploadResult struct {
	Matched bool   `json:"matched"`
	FileID  string `json:"fileId,omitempty"`
}

type RapidUploadDriver interface {
	// CheckRapidUpload 只做秒传探测与秒传落盘，未命中时严禁触发本地分片实传。
	CheckRapidUpload(ctx context.Context, probe RapidUploadProbe) (RapidUploadResult, error)
}

// DriverCapabilities 替代写死的 IsReadOnlyDriver，供 API、MCP 和前端展示真实能力矩阵。
func DriverCapabilities(s store.Storage) Capabilities { ... }
```

改造 `internal/slots/storage/driver.go`：
- 保留 `IsReadOnlyDriver(driverType)` 兼容旧调用方，但在有 `store.Storage` 实例处统一改用 `DriverCapabilities(s)`（`guangya` 在 `auth_mode == "api_full"` 时 `CanWrite=true, CanShare=true, CanOffline=true, CanQuota=true, CanRapidUpload=true`，默认 `openapi_readonly` 维持只读兼容旧库）。
- 在 `ListDrivers()` 的 `Schema` 中补充 `guangya` 和 `pan123` / `pan123_oauth` 的新增可选配置项。

### 2.2 光鸭云盘驱动升级（`internal/slots/storage/remote.go` L1484–L1770）
- **现状**：仅接入 `https://openapi.guangyapan.com`，`Mkdir`/`Rename`/`Move`/`Remove`/`WriteStream` 均返回“仅支持只读访问”。
- **升级设计（双模式共存）**：
  - 在 `StorageConfig.Extra` 新增：
    - `auth_mode`：`openapi_readonly`（默认，兼容历史配置）或 `api_full`（完整读写 + 分享 + 离线）；
    - `api_base`：默认 `https://api.guangyapan.com`；
    - `account_base`：默认 `https://account.guangyapan.com`；
    - `refresh_token`、`client_id`：可选，用于自动续期并回写持久化（通过回调函数落回 `storages.config_json`，参考 `Pan123Driver.tokenMu` 防并发重复刷新）。
  - **已从腾讯云 `/opt/yunwei/private-tools/guangyapan/scripts/gyp.py` 核实的精确端点映射**：
    - **鉴权与配额**：
      - `POST {account_base}/v1/auth/token`（令牌续期）
      - `POST {api_base}/v1/user/me`（账号校验）
      - `POST {api_base}/nd.bizassets.s/v1/get_user_rights`（会员/空间/权益信息）
    - **目录读写与任务查询**：
      - `POST {api_base}/userres/v1/file/get_file_list`（列表）
      - `POST {api_base}/userres/v1/file/get_info_by_file_id`（文件详情）
      - `POST {api_base}/userres/v1/file/search_files`（网盘内检索）
      - `POST {api_base}/nd.bizuserres.s/v1/file/create_dir`（`Mkdir`）
      - `POST {api_base}/nd.bizuserres.s/v1/file/move_file`（`Move`）
      - `POST {api_base}/nd.bizuserres.s/v1/file/copy_file`（复制）
      - `POST {api_base}/nd.bizuserres.s/v1/file/rename`（`Rename`）
      - `POST {api_base}/nd.bizuserres.s/v1/file/recycle_file`（`Remove` 优先入回收站）
      - `POST {api_base}/nd.bizuserres.s/v1/get_task_status`（异步操作结果轮询）
      - `POST {api_base}/nd.bizuserres.s/v1/file/get_info_by_task_id`（转存落盘后反查文件 ID）
      - `POST {api_base}/userres/v1/get_res_download_url`（直链解析）
    - **分享追更与增量转存（`ShareDriver`）**：
      - `POST {api_base}/userres/v1/get_share_access_token`（入参 `shareId`, `code` → 返回 `accessToken`）
      - `POST {api_base}/userres/v1/get_share_page_files_list`（入参 `accessToken`, 整数 `cursor`, `pageSize`, `parentId`, `orderBy=0`, `sortType=0`）
      - `POST {api_base}/userres/v1/share_page_search_files`（入参 `accessToken`, `keyword`, `page`, `pageSize`）
      - `POST {api_base}/userres/v1/restore_share`（入参 `accessToken`, `fileIds`, `parentId`, `shareCode`）
    - **磁力/种子云添加（`OfflineDriver`）**：
      - `POST {api_base}/cloudcollection/v1/resolve_res`（入参 `url` → 返回 `url`, `resType`, `files`, `recommendIndexes`）
      - `POST {api_base}/cloudcollection/v1/resolve_torrent`（本地 `.torrent` 表单上传，上限 10 MiB）
      - `POST {api_base}/cloudcollection/v1/create_task`（入参 `url`, `parentId`, `fileIndexes`, `newName`, `resType`）
      - `POST {api_base}/cloudcollection/v2/delete_task`（入参 `taskIds`, `deleteFile`）
      - 云任务列表分页接口：M0 从 `gyp.py` 依赖客户端 `cloud_task_list` 抓包补齐确切路径并写入常量。
    - **秒传探测（`RapidUploadDriver`）**：
      - `POST {api_base}/userres/v1/check_can_flash_upload`（仅用于检测命中，未命中直接放弃）。
  - **关键边界与容错坑位**：
    - `code=204`：不能转存当前账号自己创建的分享，直接标记该源为 `self_share` 并跳过重试；
    - `code=166`：文件名包含敏感词被拦截时，执行温和改名策略（去非法字符 → 插入 `_` 拆词保留可读性 → 兜底编号），并在候选/日志记录「原名 → 新名」对照；
    - 单次 `restore_share` 超过 100 个文件 ID 时自动按 100 项分批转存；
    - 保留 `traceparent` W3C 请求头（复用 `newTraceparent()`）。
- **1:1 纯 Go 移植原则**：
  - 直接对照第 2.5 节列出的开源实现 1:1 移植为纯 Go 独立组件，**禁止长期依赖外部 Python 子进程**（保持 Cirro V2 单二进制零外部运行时依赖）；
  - 腾讯云现成的 `gyp.py` 仅用作 M0 协议核对与字段级对拍基线，不作为长期生产运行时依赖。

### 2.3 123 云盘驱动升级（`internal/slots/storage/remote.go` L1022–L1483）
- **现状**：已完整实现 `https://open-api.123pan.com` 的令牌自动刷新、`List`、`Mkdir`、`Rename`、`Move`、`Remove`、`Stat`、`OpenRead`、`ResolveDirectURL`。
- **升级设计（明确区分官方 OpenAPI 与可选 Web 分享通道）**：
  - **官方 OpenAPI 直接补齐**：
    - `OfflineDriver`：
      - `POST /api/v1/offline/download`（提交磁力或 HTTP/HTTPS 直链到目标 `dirID`）
      - `GET /api/v1/offline/download/process?taskID=<id>`（轮询状态与进度百分比）
      - 说明：官方 OpenAPI 若未开放任务列表枚举接口，则由 Cirro 本地 `subscription_offline_jobs` 表维护全部活跃任务 ID，通过 `GetOfflineTask` 逐个追踪。
    - `QuotaDriver`：
      - `GET /api/v1/user/info`（读取总容量与已用容量）
    - `RapidUploadDriver`：
      - `POST /upload/v1/file/create`（仅读取 `reuse=true` 秒传落盘结果，未命中直接返回 `Matched=false`，绝不继续发起分片上传）。
  - **123 分享追更与增量转存（`ShareDriver`）双通道设计**：
    - 原因：123 云盘官方开放平台对公开分享页列目录与转存存在接口限制，不能假设仅凭 OpenAPI `client_id/client_secret` 即可完成所有公开分享转存。
    - 主通道（`share_mode = "web_token"`）：在 `StorageConfig.Extra` 新增可选 `web_auth_token`（与 OpenAPI 令牌完全隔离存储、单独做 6 小时健康探活与脱敏），实现 `ParseShareURL`（支持 `123pan.com/s/...`、`123pan.cn/s/...`、`123684.com/s/...`、`123865.com/s/...`、`123912.com/s/...`）、`ListShare`、`SaveShare`（精确传选定 `fileIds` 到目标 `parentFileId`）。
    - 备选通道（`share_mode = "external_adapter"`）：支持通过 HTTP 回调对接外部转存适配器或 OpenList。
    - 降级保障（`share_mode = "disabled"`，默认）：未配置分享通道时 `DriverCapabilities` 明确返回 `CanShare=false`，系统捕获 123 分享链接后自动写入候选池（`pending_approval`）并推送给主人手动一键转存，或改走磁力离线，绝不抛错中断整条调度。
  - **123 令牌刷新增强**：当前 `Pan123Driver` 仅在内存中缓存新 `accessToken`，升级时增加 `onTokenRefreshed` 回调写回 SQLite，重启免重取。

### 2.4 双云盘目标路由策略
每部订阅在 `subscriptions` 中支持主备双目标存储：
- `primary_storage_id` + `primary_dst_path`（推荐规范：`/nas/<分类>/<剧名> (<年份>) [tmdbid=N]/Season XX`）
- `secondary_storage_id` + `secondary_dst_path`（可选，例如主存光鸭、备存 123 盘）
- `routing_policy`：
  - `prefer_primary`（默认）：优先写入主盘；仅当主盘无法处理（如 123 分享无光鸭源且主盘为光鸭）时才回退备盘或磁力离线；
  - `match_source_drive`：光鸭源存光鸭，123 源存 123，各自落盘免跨盘搬运；
  - `mirror_both`：双盘都尝试保存（仅在双盘均存在对应零流量源或离线能力时执行）。

### 2.5 现成开源驱动参考、1:1 Go 组件移植规范与低耦合可拆卸设计

**严禁从零抓包逆向协议**。所有双云盘接口一律对照下列成熟开源实现 1:1 移植为纯 Go 组件（与 Cirro V2 的 AGPL-3.0 协议兼容，移植文件头须保留上游仓库来源与版权声明）：

- **光鸭云盘开源参考**：
  - `OpenListTeam/OpenList`（`drivers/guangyapan`，Go，AGPL-3.0）：目录读写、短信登录与离线下载 Go 原生实现参考；
  - `DDSRem-Dev/guangyaclient`（MIT）：腾讯云 `/opt/yunwei/private-tools/guangyapan/scripts/vendor/guangyaclient/` 已有完整源码（含 `share-ls`/`share-save`、`cloud-add`、Token 续期与 GCID+CID 秒传），用作 1:1 协议对拍基线；
  - `ChenyangGao/guangyapan`（Python）：C 端补充接口参考。
- **123 云盘开源参考**：
  - `okatu-loli/go-123pan`（Go）：123 官方 OpenAPI 全量 SDK（含离线下载与进度轮询 `examples/offline`、Token 并发安全刷新、429 指数退避、秒传），可直接 `go get` 引入或按需抽取核心客户端；
  - `OpenListTeam/OpenList`（`drivers/123`、`drivers/123_open`、`drivers/123_share`，Go，AGPL-3.0）：公开分享链接解析与目录遍历现成 Go 实现；
  - `ChenyangGao/p123client`（Python）：123 Web/App 分享精准转存（官方 OpenAPI 未覆盖部分）1:1 移植参考。

**低耦合与可拆卸（Pluggable & Detachable）硬约束**：
1. **独立子包物理隔离（零反向依赖）**：
   - 光鸭驱动独立为 `internal/slots/storage/providers/guangya/`（拆分 `client.go`、`share.go`、`offline.go`、`rapid.go`、`driver.go`、`driver_test.go`）；
   - 123 驱动独立为 `internal/slots/storage/providers/pan123/`（拆分 `openapi.go`、`share.go`、`offline.go`、`rapid.go`、`driver.go`、`driver_test.go`）；
   - 两个子包**禁止** import `internal/store`、`internal/engine`、`internal/sub`、`internal/api`，仅依赖 `internal/slots/storage` 导出的窄接口与配置结构体，外部持久化（如 Token 刷新回写）和自定义 HTTP 客户端一律通过 `TokenPersistFunc` / `HTTPClient` 函数选项注入。如此每个驱动都能原封不动拆出复用到任意 Go 项目。
2. **工厂自注册表替代硬编码 `switch`**：
   - 新增 `internal/slots/storage/registry.go`，提供 `RegisterDriverFactory(id string, desc DriverDescriptor, factory DriverFactory)`，让 `OpenDriver`、`ListDrivers` 与 `DriverCapabilities` 全部从注册表动态驱动；
   - 新增统一装配文件 `internal/slots/storage/register_builtin.go` 与带 Go build tag 的独立注册文件（`//go:build !no_guangya`、`//go:build !no_pan123`）。
   - **可拆卸验收**：去掉一行匿名 import 或编译时传入 `-tags no_guangya` / `-tags no_pan123`，主内核必须无报错照常编译运行，订阅引擎仅通过 `DriverCapabilities` 探测到能力缺失并自动优雅降级。
3. **1:1 协议保真与离线对拍**：
   - 逐接口按上游开源实现 1:1 复刻（请求方法、路径、Header、分页游标、光鸭 `code=204`/`166` 与 100 项分批转存、123 429 指数退避与并发刷新锁）；
   - 每个驱动子包自带 `httptest.NewServer` 模拟测试，与上游请求/响应字段逐一回归对拍，确保零 Python 运行时依赖。

---

## 3. 多源资源发现层（老源追更 + TG 资源搜索 + 家宽 hgeme）

### 3.1 统一候选数据结构与评分规则（`internal/sub/types.go`）

```go
type Candidate struct {
	ID             string            `json:"id"`
	SubscriptionID string            `json:"subscriptionId"`
	Origin         string            `json:"origin"`     // old_share|old_detail|tg|hgeme
	OriginRef      string            `json:"originRef"`  // 如 tg:duck_pan:12345 或 hgeme:/mv/yMX0J
	Kind           string            `json:"kind"`       // share_guangya|share_123|magnet
	Title          string            `json:"title"`
	URL            string            `json:"url"`
	PassCode       string            `json:"passCode,omitempty"`
	InfoHash       string            `json:"infoHash,omitempty"`
	ShareFileIDs   []string          `json:"shareFileIds,omitempty"`
	Episodes       []int             `json:"episodes,omitempty"`     // 解析出的集号，空代表合集或电影
	SeasonHint     int               `json:"seasonHint,omitempty"`
	HasChineseSub  bool              `json:"hasChineseSub"`
	QualityRank    int               `json:"qualityRank"`            // 0=4K 1=1080P/高码/蓝光 2=720P 3=其他
	SizeBytes      int64             `json:"sizeBytes,omitempty"`
	Seeds          int               `json:"seeds"`                  // 磁力做种数，-1 未知
	ActivityLabel  string            `json:"activityLabel,omitempty"`// 极活跃|高活跃|中活跃|低活跃|无做种|活跃度未知
	Confidence     float64           `json:"confidence"`             // 0..1 标题/年份/季集匹配度
	Score          float64           `json:"score"`                  // 综合排序分
	RawMeta        map[string]any    `json:"rawMeta,omitempty"`
	DiscoveredAt   string            `json:"discoveredAt"`
}
```

**统一打分优先级**（复用 `hgeme_search.py` 已验证规则）：
1. **命中当前缺集且季数一致**（硬门槛）；
2. **订阅画质与字幕偏好**（`zh_only`、`min_quality`、`min_seeds`）；
3. **中文字幕/双字/国粤语优先**（英文 `CHT`/`CHS`/`CHI` 使用词边界正则防误伤）；
4. **通道成本优先**：老源增量分享 > 新光鸭/123 分享 > 磁力离线；
5. **清晰度优先**：`4K/2160P > 1080P/高码/蓝光/REMUX > 720P > 其他`；
6. **活跃度优先**（磁力）：`极活跃(>=100) > 高活跃(>=20) > 中活跃(>=5) > 低活跃(>=1)`。

### 3.2 优先级 ①：老源追更器（复查上次订阅链接与磁力）
- **老光鸭 / 老 123 分享**：
  - 调用对应驱动 `ShareDriver.ListShare`，递归限制 `MaxDepth=5`、`MaxItems=2000`，防止大包扫爆接口；
  - 过滤广告/推广/安装包/样本小文件（复用既有视频后缀白名单与最小体积门槛）；
  - 复用 Cirro 现有剧集识别正则（对齐 `internal/engine/meta_match.go`、`strm.go` 中的 `SxxExx` / `1x01` / `E01` / `第N集` / `第N期` 解析逻辑）把文件映射到季集；
  - 与 `subscription_sources.snapshot_json`（上次已见 `fileId` 集合）和 `subscription_episodes`（已到账集数）求差集，**只提取缺集的新 `fileId`**；
  - 若链接过期、失效、被取消或连续 2 次返回访问失败，将源状态置为 `expired`，自动降级到优先级 ② / ③ 寻找新源；若返回 `code=204`（自建分享），置为 `disabled_self_share`。
- **老 hgeme 详情页与老磁力集合**：
  - 直查 `subscription_sources` 中已绑定的详情页 URL（如 `https://www.hgeme.com/mv/yMX0J`），不走关键词重搜，直接对比新出现的网盘分享 URL 和新的磁力 `infohash`（兼容新出的更高规格中字版洗版）。

### 3.3 优先级 ②：TG 资源搜索层（腾讯云 `tg-search-bridge` + 多频道池）
**设计原则**：全网只用腾讯云常驻的单例 `tgcli sync --follow` 会话（已走 `mihomo`），在腾讯云外包一层极薄的 Tailscale-only HTTP 桥接服务（建议放腾讯云 `/opt/yunwei/private-tools/tg-search-bridge/`，监听 `100.123.104.75:<port>`，强制校验 `X-Bridge-Token`）。

**桥接服务接口契约**（严格对齐实测 `tgcli --help` 子命令）：

| 方法与路径 | 底层 `tgcli` 调用 | 说明 |
| --- | --- | --- |
| `GET /api/tg/health` | `tgcli doctor --json` + 进程存活检查 | 检查 `tgcli sync --follow` 与代理连通性 |
| `GET /api/tg/channels` | `tgcli channels list --json` | 返回已同步频道清单，供前端/AI 添加到资源池 |
| `GET /api/tg/search?q=<kw>&chats=<c1,c2>&after=<iso>&limit=30` | 对每个频道执行 `tgcli messages search --query <kw> --chat <c> --source both --after <iso> --limit 30 --json` | 并发限制 ≤ 2，单次超时 20s，聚合去重返回 |
| `GET /api/tg/messages?chat=<c>&after=<iso>&limit=50` | `tgcli messages list --chat <c> --source both --after <iso> --limit 50 --json` | 增量游标拉取频道最新帖子 |

**Pull + Push 双模式**：
- **Pull（主流程，零额外状态）**：订阅到期时，Cirro 对 `tg_source_channels` 中所有 `enabled=1` 的频道（按 `priority` 升序，例如 `duck_pan` 优先，支持随时扩充 123 盘频道、光鸭频道、综合影视频道）依次按剧名 + 别名调用 `/api/tg/search`，时间过滤 `after = last_checked_at - 2h`（首次默认回溯 14 天）。
- **Push（可选增强，分钟级追新）**：腾讯云轻量 Watcher 每 2 分钟调用一次 `tgcli messages list --source live` 拉取资源池频道新消息；仅当文本中包含网盘/磁力特征链接时，POST 到 Cirro `POST /api/v2/subscriptions/ingest/tg`（带独立密钥）。Cirro 与所有 `airing` 订阅的标题/别名匹配，命中即立刻唤醒该剧触发评估/转存。

**TG 帖子多链接抽取器（`internal/sub/tg_parser.go`）**：
单条 TG 消息常见结构混杂多个网盘链接、提取码和更新说明，解析规则如下：
1. **链接识别**：
   - 光鸭：`https?://(?:www\.)?guangyapan\.com/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`
   - 123 盘：`https?://(?:[a-z0-9-]+\.)?(?:123pan\.(?:com|cn)|123684\.com|123865\.com|123912\.com)/s/[A-Za-z0-9_-]+(?:\?[^\s"'<>]*)?`
   - 磁力：`magnet:\?xt=urn:btih:[A-Za-z0-9]{32,40}[^\s"'<>]*`
2. **提取码绑定**：先解析 URL query 中的 `code` / `pwd`；缺失时在链接同行及下一行内匹配 `(?:提取码|访问码|密码|pwd|code)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`。
3. **集数范围与标签提取**：识别 `更至\s*(\d+)`、`更新至\s*(\d+)`、`EP?\s*(\d+)\s*[-~至到]\s*(\d+)`、`S(\d{1,2})E(\d{1,3})`、`全\s*(\d+)\s*[集期]`；同步提取 `4K/2160P/1080P/720P`、`中字/简中/繁中/双语/特效字幕/国粤语`。
4. **幂等去重**：以 `tg:<chat_id>:<msg_id>:<hash(url)>` 作为唯一来源指纹，重复扫描不会产生重复候选。
5. **自动绑定新老源**：一旦某条 TG 分享链接被成功转存且验证包含目标剧集，自动将其写入 `subscription_sources`（`source_type = "share_guangya"` / `"share_123"`），下集更新直接走优先级 ① 增量追更，无需等 TG 重发。

### 3.4 优先级 ③：观影插件 `hgeme`（NAS 家宽原生执行）
- 在 NAS 上将已升级的 `hgeme_search.py`（v4 模板 + `--json` + 无 `PLUGIN_NOTE`）作为本地子进程运行：`python3 <hgeme_path> <kw> --json --pan guangya,123,magnet --kind <kind> --limit 5`。
- **防风控护栏**：
  - 进程级互斥锁（并发强制 = 1），请求间隔 ≥ 3 秒；
  - 捕获 `stderr` 或退出码 `2` 中的 `anti_bot` / `rate_limited` 时立刻触发熔断器（默认冷却 30 分钟，连续触发升级 60 分钟），告警一次后本轮直接跳过 `hgeme`，绝不死循环重试。
- **可扩展寻源槽位**：定义 `SearchProvider` 接口（`Name()`, `Search(ctx, query)`, `Health(ctx)`），内置 `TGSearchProvider` 与 `HgemeSearchProvider`，后续可零侵入接入 `pan_search`、自建索引站或 MoviePilot API。

---

## 4. 播出日历与「按更新时间启动」动态调度引擎

### 4.1 排期数据源（复用 `internal/engine/meta_providers.go`）
- **TMDB**：直接复用 `fetchTMDBSeasonRaw`（已返回 `RichSeasonMeta.Episodes[n].AirDate`），并扩展 `fetchTMDBShowStatus` 拉取 `status`（`Returning Series` / `Ended` / `Canceled`）、`next_episode_to_air`、`number_of_episodes`。
- **Bangumi**：复用 `bgmRequest` 调 `/v0/episodes?subject_id=<id>&type=0` 读取分集 `airdate` 与 `ep`。
- **手工排期覆写（`schedule_override_json`）**：针对国产综艺、网剧、短剧 TMDB 更新滞后的场景，支持显式指定规则，例如：
  ```json
  {
    "days": [5, 6],
    "time": "12:00",
    "tz": "Asia/Shanghai",
    "delay_min": 30,
    "max_episode": 12
  }
  ```

### 4.2 订阅状态机与阶梯加密探测策略

```mermaid
stateDiagram-v2
  [*] --> UPCOMING: 建单并拉取播出日历
  UPCOMING --> WINDOW_ACTIVE: 到达 air_date + delay_min
  WINDOW_ACTIVE --> WINDOW_ACTIVE: 未找齐新集，阶梯退避 (+30m/+2h/+6h/+12h/+24h/+48h)
  WINDOW_ACTIVE --> CAUGHT_UP: 当期集数已全部入库验真
  WINDOW_ACTIVE --> MISSING_ALERT: 超过 48h 仍未命中，推送缺集提醒并转低频每日重试
  MISSING_ALERT --> CAUGHT_UP: 后续重试命中或外部落盘对账成功
  CAUGHT_UP --> WINDOW_ACTIVE: 下一集到达播出时间
  CAUGHT_UP --> COMPLETED: 全季完结且所有已播集均 verified
  UPCOMING --> PAUSED: 人工/AI 暂停
  WINDOW_ACTIVE --> PAUSED: 人工/AI 暂停
  PAUSED --> UPCOMING: 人工/AI 恢复
```

### 4.3 调度器集成（扩展 `internal/engine/scheduler.go`）
在 `Scheduler.reloadLocked()` 中新增 3 个轻量定时任务（全部尊重全局 `SchedulerRunning` 开关）：
1. **到期检查 Ticker（`*/10 * * * *`）**：查询 `subscriptions WHERE status IN ('airing') AND next_check_at <= now`，受单并发池（默认并发 2，按驱动独立锁）控制触发 `SubEngine.CheckOne(ctx, subID, "schedule")`；
2. **离线任务轮询（`*/3 * * * *`）**：扫描 `subscription_offline_jobs WHERE status IN ('pending','running')`，分别调光鸭/123 `OfflineDriver.GetOfflineTask` 刷新进度；完成后执行归档移动、实盘验真并级联下游流水线；
3. **每日排期同步（`30 4 * * *`）**：对所有 `airing` 订阅刷新 TMDB/Bangumi 播出日历，补齐新增 `subscription_episodes` 并重算 `next_check_at`。

---

## 5. 端到端追更执行闭环、防撞单、洗版与下游联动

```mermaid
flowchart TD
  Start["触发检查 (定时到点 / TG Push / 人工或 AI check_now)"] --> Reconcile["1. 实盘对账: List 目标目录识别已有集数"]
  Reconcile --> Missing{"2. 有已播出的缺集或待洗版集?"}
  Missing -- "否" --> NextTime["更新 next_check_at 并静默结束"]
  Missing -- "是" --> OldSrc["3a. 优先级①: 复查老光鸭/123分享与老 hgeme 详情页"]
  OldSrc --> DiffOK{"已覆盖全部缺集?"}
  DiffOK -- "否" --> NewSrc["3b. 优先级②+③: 并行查 TG 资源池 + 家宽 hgeme"]
  DiffOK -- "是" --> Rank
  NewSrc --> Rank["4. 统一过滤(广告/画质/中字/做种)与评分排序"]
  Rank --> Policy{"5. auto_mode 与置信度判定"}
  Policy -- "auto 且置信度>=0.85" --> Exec["6. 按路由执行转存或磁力离线"]
  Policy -- "灰区(0.5~0.85) 或多版本冲突" --> AIReview["写 subscription_candidates(needs_ai_review) 并通知 AI"]
  Policy -- "ask_first 或无写/分享能力" --> HumanAsk["写 subscription_candidates(pending_approval) 并通知主人"]
  Exec --> Verify["6b. 落地验真/按需重命名/旧版入 deletion_queue"]
  Verify --> Cascade["7. 调用 Runner.Run 触发 STRM/重命名/刮削/飞牛刷新"]
  Cascade --> Notify["静默原则汇报新集到账"]
```

关键工程细节：
- **防重复锁**：按 `subscription_id` 加进程内运行锁，同一部剧同时只允许一轮检查（防止 TG Push 与定时 Ticker 撞车）。
- **洗版安全规则**：仅当 `allow_upgrade=1` 且新候选规格严格高于账本 `current_quality_rank`（如从 720P 升级为 1080P 中字，或无中字升级为中字）时才触发；**新版本必须先落盘且大小校验通过，旧文件才允许写入 `deletion_queue`**。
- **下游自动级联**：每条订阅可绑定 `linked_pipeline_id`（指向 Cirro 既有 `pipelines` 表的某条 STRM/刮削/刷新工作流）；新集验真完成后直接调用 `Runner.Run(ctx, linkedPipelineID, "subscription", subpath, false, nil)`，做到「刚转存到账 → 几秒后飞牛影视/Emby 自动刷出海报与可播 STRM」。
- **零失败吞没**：任何源报错、令牌失效、分享过期、离线失败均记录到 `subscription_sources.last_error` 与 `run_logs`，并按策略通知。

---

## 6. SQLite WAL 完整数据库 Schema（追加至 `internal/store/schema.sql`）

```sql
-- 1. 订阅主表
CREATE TABLE IF NOT EXISTS subscriptions (
  id                     TEXT PRIMARY KEY,
  title                  TEXT NOT NULL,
  aliases_json           TEXT NOT NULL DEFAULT '[]',
  media_type             TEXT NOT NULL DEFAULT 'tv',       -- tv|anime|variety|movie
  year                   INTEGER NOT NULL DEFAULT 0,
  season_num             INTEGER NOT NULL DEFAULT 1,
  tmdb_id                INTEGER NOT NULL DEFAULT 0,
  bgm_id                 INTEGER NOT NULL DEFAULT 0,
  imdb_id                TEXT NOT NULL DEFAULT '',
  primary_storage_id     TEXT NOT NULL,
  primary_dst_path       TEXT NOT NULL,                    -- 如 /nas/电视剧/剧名 (2026) [tmdbid=123]/Season 01
  secondary_storage_id   TEXT NOT NULL DEFAULT '',
  secondary_dst_path     TEXT NOT NULL DEFAULT '',
  routing_policy         TEXT NOT NULL DEFAULT 'prefer_primary', -- prefer_primary|match_source_drive|mirror_both
  linked_pipeline_id     TEXT NOT NULL DEFAULT '',
  auto_mode              TEXT NOT NULL DEFAULT 'ask_first',      -- auto|ask_first
  zh_only                INTEGER NOT NULL DEFAULT 1,
  min_quality            TEXT NOT NULL DEFAULT '1080p',          -- all|4k|1080p|720p
  min_seeds              INTEGER NOT NULL DEFAULT 5,
  allow_upgrade          INTEGER NOT NULL DEFAULT 0,
  schedule_override_json TEXT NOT NULL DEFAULT '{}',
  status                 TEXT NOT NULL DEFAULT 'airing',         -- airing|completed|paused
  window_state           TEXT NOT NULL DEFAULT 'UPCOMING',       -- UPCOMING|WINDOW_ACTIVE|CAUGHT_UP|MISSING_ALERT|COMPLETED
  window_retry_count     INTEGER NOT NULL DEFAULT 0,
  last_check_at          TEXT NOT NULL DEFAULT '',
  next_check_at          TEXT NOT NULL DEFAULT '',
  last_error             TEXT NOT NULL DEFAULT '',
  created_at             TEXT NOT NULL,
  updated_at             TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_due ON subscriptions(status, next_check_at);

-- 2. 已绑定老源表（支持老光鸭/123分享快照与老 hgeme 详情页/磁力集合）
CREATE TABLE IF NOT EXISTS subscription_sources (
  id                 TEXT PRIMARY KEY,
  subscription_id    TEXT NOT NULL,
  source_type        TEXT NOT NULL,                 -- share_guangya|share_123|hgeme_detail|magnet_set
  source_url         TEXT NOT NULL,
  pass_code          TEXT NOT NULL DEFAULT '',
  label              TEXT NOT NULL DEFAULT '',
  snapshot_json      TEXT NOT NULL DEFAULT '{}',    -- 已知 fileId 或 infohash 集合与上次变更时间
  status             TEXT NOT NULL DEFAULT 'active',-- active|expired|disabled_self_share|manual_disabled
  fail_count         INTEGER NOT NULL DEFAULT 0,
  last_checked_at    TEXT NOT NULL DEFAULT '',
  last_new_item_at   TEXT NOT NULL DEFAULT '',
  last_error         TEXT NOT NULL DEFAULT '',
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  UNIQUE(subscription_id, source_type, source_url),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_sources_sub ON subscription_sources(subscription_id, status);

-- 3. 分集账本表
CREATE TABLE IF NOT EXISTS subscription_episodes (
  id                   TEXT PRIMARY KEY,
  subscription_id      TEXT NOT NULL,
  season_num           INTEGER NOT NULL,
  episode_num          INTEGER NOT NULL,
  title                TEXT NOT NULL DEFAULT '',
  air_date             TEXT NOT NULL DEFAULT '',    -- YYYY-MM-DD 或 RFC3339
  status               TEXT NOT NULL DEFAULT 'upcoming', -- upcoming|missing|offline_pending|saved|verified
  target_storage_id    TEXT NOT NULL DEFAULT '',
  landed_path          TEXT NOT NULL DEFAULT '',
  landed_file_id       TEXT NOT NULL DEFAULT '',
  landed_size          INTEGER NOT NULL DEFAULT 0,
  quality_rank         INTEGER NOT NULL DEFAULT 9,  -- 0=4K 1=1080P 2=720P 3=其他 9=未知
  has_zh_sub           INTEGER NOT NULL DEFAULT 0,
  source_origin        TEXT NOT NULL DEFAULT '',
  updated_at           TEXT NOT NULL,
  UNIQUE(subscription_id, season_num, episode_num),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_eps_lookup ON subscription_episodes(subscription_id, status, air_date);

-- 4. 候选资源池（待审批 / 待 AI 裁决 / 已执行 / 已忽略）
CREATE TABLE IF NOT EXISTS subscription_candidates (
  id                 TEXT PRIMARY KEY,
  subscription_id    TEXT NOT NULL,
  fingerprint        TEXT NOT NULL UNIQUE,          -- 如 tg:<chat>:<msg>:<hash> / share:<provider>:<id>:<fileHash> / mag:<btih>
  origin             TEXT NOT NULL,                 -- old_share|old_detail|tg|hgeme
  origin_ref         TEXT NOT NULL DEFAULT '',
  kind               TEXT NOT NULL,                 -- share_guangya|share_123|magnet
  title              TEXT NOT NULL,
  url                TEXT NOT NULL,
  pass_code          TEXT NOT NULL DEFAULT '',
  info_hash          TEXT NOT NULL DEFAULT '',
  share_file_ids_json TEXT NOT NULL DEFAULT '[]',
  episodes_json      TEXT NOT NULL DEFAULT '[]',
  has_zh_sub         INTEGER NOT NULL DEFAULT 0,
  quality_rank       INTEGER NOT NULL DEFAULT 3,
  size_bytes         INTEGER NOT NULL DEFAULT 0,
  seeds              INTEGER NOT NULL DEFAULT -1,
  activity_label     TEXT NOT NULL DEFAULT '',
  confidence         REAL NOT NULL DEFAULT 0,
  score              REAL NOT NULL DEFAULT 0,
  status             TEXT NOT NULL DEFAULT 'pending_approval', -- pending_approval|needs_ai_review|approved|executed|rejected|failed
  decision_note      TEXT NOT NULL DEFAULT '',
  raw_meta_json      TEXT NOT NULL DEFAULT '{}',
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_cand_sub ON subscription_candidates(subscription_id, status, score DESC);

-- 5. 磁力离线任务追踪表
CREATE TABLE IF NOT EXISTS subscription_offline_jobs (
  id                 TEXT PRIMARY KEY,
  subscription_id    TEXT NOT NULL,
  candidate_id       TEXT NOT NULL DEFAULT '',
  storage_id         TEXT NOT NULL,
  provider           TEXT NOT NULL,                 -- guangya|pan123
  remote_task_id     TEXT NOT NULL,
  magnet_url         TEXT NOT NULL,
  target_dir         TEXT NOT NULL,
  episodes_json      TEXT NOT NULL DEFAULT '[]',
  status             TEXT NOT NULL DEFAULT 'pending', -- pending|running|completed|failed|archived
  progress           INTEGER NOT NULL DEFAULT 0,
  last_error         TEXT NOT NULL DEFAULT '',
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_offline_active ON subscription_offline_jobs(status, updated_at);

-- 6. TG 资源频道池表
CREATE TABLE IF NOT EXISTS tg_source_channels (
  id                 TEXT PRIMARY KEY,
  chat_ref           TEXT NOT NULL UNIQUE,          -- 如 duck_pan 或 -100xxxx
  title              TEXT NOT NULL DEFAULT '',
  drive_tags_json    TEXT NOT NULL DEFAULT '["guangya","123","magnet"]',
  priority           INTEGER NOT NULL DEFAULT 100,
  enabled            INTEGER NOT NULL DEFAULT 1,
  last_cursor_iso    TEXT NOT NULL DEFAULT '',
  last_checked_at    TEXT NOT NULL DEFAULT '',
  last_error         TEXT NOT NULL DEFAULT '',
  updated_at         TEXT NOT NULL
);
```

在 `internal/store/db.go` 的 `runIncrementalMigrations()` 中补充：
- 幂等 `CREATE TABLE IF NOT EXISTS` 与索引保障（覆盖旧 `cirro.db` 平滑升级）；
- 启动崩溃恢复：将遗留处于瞬时过渡态的运行标志复位为空闲。

---

## 7. AI 原生能力总线与 MCP 工具契约（`internal/bus`）

所有工具注册在 `internal/bus.Registry`，自动同时投影为 Streamable HTTP `/mcp` Tool、REST `/api/v2/...` 与 `cirro cli` 子命令，严格遵守既有 4 级权限模型（`read` / `run` / `config` / `clean`）。

| 操作 ID | 权限 | REST 路径 | 核心作用与入参 | 写 `UndoJournal` |
| --- | --- | --- | --- | --- |
| `sub.list` | `read` | `GET /api/v2/subscriptions` | 列订阅摘要、下集更新时间、缺集数 | 否 |
| `sub.get` | `read` | `GET /api/v2/subscriptions/{id}` | 单剧详情（含老源、分集统计、最新候选） | 否 |
| `sub.create` | `config` | `POST /api/v2/subscriptions` | 新建订阅（自动校验 TMDB/Bangumi 并初始化分集表） | 是 |
| `sub.update` | `config` | `PATCH /api/v2/subscriptions/{id}` | 更新画质/字幕/路由/排期覆写/`auto_mode` | 是 |
| `sub.delete` | `config` | `DELETE /api/v2/subscriptions/{id}` | 删除订阅记录（绝不删云盘已落盘视频） | 是 |
| `sub.pause` / `sub.resume` | `run` | `POST /api/v2/subscriptions/{id}/pause` | 暂停或恢复自动检查 | 否 |
| `sub.episodes` | `read` | `GET /api/v2/subscriptions/{id}/episodes` | 分集账本与每集落盘状态 | 否 |
| `sub.refresh_schedule` | `run` | `POST /api/v2/subscriptions/{id}/refresh-schedule` | 立刻重拉 TMDB/Bangumi 播出日历 | 否 |
| `sub.sources` | `read` | `GET /api/v2/subscriptions/{id}/sources` | 列已绑定老源与失效计数 | 否 |
| `sub.bind_source` | `config` | `POST /api/v2/subscriptions/{id}/sources` | 绑定老光鸭/123 分享或 hgeme 详情页 | 是 |
| `sub.unbind_source` | `config` | `DELETE /api/v2/subscriptions/{id}/sources/{sid}` | 解绑或禁用老源 | 是 |
| `sub.check_now` | `run` | `POST /api/v2/subscriptions/{id}/check` | 立即跑一轮实盘对账 + 老源 diff + 寻新源 | 否 |
| `sub.candidates` | `read` | `GET /api/v2/subscriptions/{id}/candidates` | 查询待审批或待 AI 裁决候选 | 否 |
| `sub.approve_candidate` | `run` | `POST /api/v2/subscriptions/candidates/{cid}/approve` | 执行指定候选转存或离线 | 否 |
| `sub.reject_candidate` | `run` | `POST /api/v2/subscriptions/candidates/{cid}/reject` | 忽略候选并记原因 | 否 |
| `sub.search_sources` | `read` | `POST /api/v2/subscriptions/search` | 跨源（TG + 家宽 hgeme）即时统一搜索 | 否 |
| `sub.offline_jobs` | `read` | `GET /api/v2/subscriptions/offline-jobs` | 查磁力离线任务队列与进度 | 否 |
| `sub.retry_offline` | `run` | `POST /api/v2/subscriptions/offline-jobs/{jid}/retry` | 重试失败的离线任务 | 否 |
| `tg.channels.list` | `read` | `GET /api/v2/tg/channels` | 列 TG 资源频道池与游标 | 否 |
| `tg.channels.upsert` | `config` | `POST /api/v2/tg/channels` | 新增或更新 TG 资源频道优先级 | 是 |
| `tg.channels.delete` | `config` | `DELETE /api/v2/tg/channels/{id}` | 移除频道配置（不动 TG 账号本身） | 是 |
| `tg.search` | `read` | `GET /api/v2/tg/search` | 直搜腾讯云 `tg-search-bridge` 返回结构化解析结果 | 否 |
| `tg.health` | `read` | `GET /api/v2/tg/health` | 检查 `tgcli` 与桥接存活状态 | 否 |
| `storage.capabilities` | `read` | `GET /api/v2/storages/{id}/capabilities` | 查看光鸭/123 真实能力矩阵 | 否 |
| `storage.share_list` | `read` | `POST /api/v2/storages/{id}/share/list` | 列出光鸭或 123 分享目录 | 否 |
| `storage.share_save` | `run` | `POST /api/v2/storages/{id}/share/save` | 精准按 `fileIds` 转存到目标目录 | 否 |
| `storage.offline_add` | `run` | `POST /api/v2/storages/{id}/offline/add` | 提交磁力/URL 到云盘离线任务 | 否 |
| `storage.offline_tasks` | `read` | `GET /api/v2/storages/{id}/offline/tasks` | 查云盘离线任务列表 | 否 |

**AI 标准交互范例**：
1. 用户说：「帮我追《XXX》第二季，周五中午 12 点更，只要 1080P 中字，光鸭优先自动转存。」
   → AI 调 TMDB/Bangumi 核对 → 调 `sub.create`（设 `schedule_override_json`、`auto_mode=auto`）→ 若用户同时给了老链接，调 `sub.bind_source` → 调 `sub.check_now` 做首轮对账。
2. 系统遇到灰区候选（例如 2 个不同字幕组或疑似合集包）：
   → 后端标 `needs_ai_review` 并推摘要 → AI 调 `sub.candidates` 审阅 → 调 `sub.approve_candidate` 或 `sub.reject_candidate`。

---

## 8. 出站通知、健康巡检与风控护栏

- **出站通知器（`internal/notify/notifier.go`）**：
  - 现有 `internal/api/webhook.go` 仅支持入站接收，需新增轻量出站模块，支持：
    - 通用 Webhook（JSON POST，兼容 QQ bot / Bark / PushDeer / 自定义服务）；
    - Muse 侧聊直投（通过腾讯云 `muse-auto-approve` API 向指定常驻汇报侧聊推送）；
    - Telegram Bot（可选）。
  - **静默原则**：仅在新集到账、窗口超 48h 缺集、待拍板/待 AI 裁决、老源失效、凭据即将失效、反爬熔断 6 类事件触发通知；排版沿用简洁列表，不使用表格和破折号。
- **凭据与通道健康巡检（每 6 小时）**：
  - 分别探测：光鸭令牌、123 OpenAPI + 可选 Web 分享通道、`tg-search-bridge` + `tgcli sync --follow`、`hgeme` 登录态。
- **风控与限流**：
  - 每个数据源（光鸭 API、123 OpenAPI、123 Web、TG 桥、hgeme）独立令牌桶 + 失败指数退避；
  - `hgeme` 串行并发 = 1，命中 `anti_bot` / `429` 立即熔断冷却 30–60 分钟；
  - 离线任务与转存任务失败后最多重试 3 次，禁止无限循环。

---

## 9. Web UI 扩展规划（`web/src/views/`）

1. **改造 `web/src/views/StorageModal.tsx`**：
   - 光鸭表单支持切换 `openapi_readonly` / `api_full`，补齐 `api_base`、`refresh_token` 配置与实时能力测试；
   - 123 盘表单新增可选「分享转存通道」折叠区（`disabled` / `web_token` / `external_adapter`）；
   - 存储列表卡片展示真实能力标签：`读写`、`分享转存`、`磁力离线`、`秒传探测`。
2. **新增 `web/src/views/SubscriptionsView.tsx`**：
   - 顶部视图：今日/本周播出日历 + 活跃离线任务条 + TG/hgeme 通道健康灯；
   - 订阅卡片：剧名海报、分集进度格子（已验真/离线中/缺集/未播）、已绑定老源状态、快捷按钮（立即检查/暂停/编辑）；
   - 抽屉面板：候选资源列表（中字/画质/做种活跃度排序，一键转存/离线/忽略）；
   - 子页签「TG 频道池」：从 `/api/tg/channels` 一键勾选加入资源池并排序优先级。

---

## 10. 代码改动目录蓝图（精确到文件级）

**新增文件**：
- `internal/slots/storage/capabilities.go`：可选接口（`ShareDriver`/`OfflineDriver`/`QuotaDriver`/`RapidUploadDriver`）与 `Capabilities` 结构体
- `internal/slots/storage/registry.go`：可插拔驱动工厂自注册表（`RegisterDriverFactory`），替代硬编码 `switch`
- `internal/slots/storage/register_builtin.go`：内置驱动装配入口（配合 `!no_guangya` / `!no_pan123` build tags）
- `internal/slots/storage/providers/guangya/{client,share,offline,rapid,driver,driver_test}.go`：光鸭 `api_full` 独立可拆卸纯 Go 组件（零反向依赖）
- `internal/slots/storage/providers/pan123/{openapi,share,offline,rapid,driver,driver_test}.go`：123 云盘独立可拆卸纯 Go 组件（零反向依赖，含离线/配额/秒传与可选分享通道）
- `internal/sub/types.go`：统一 `Candidate` 与评分/排序/过滤函数
- `internal/sub/tg_client.go`：`tg-search-bridge` HTTP 客户端
- `internal/sub/tg_parser.go`：TG 帖子多链接（光鸭/123/磁力）、提取码与集数解析器
- `internal/sub/hgeme_provider.go`：家宽 `hgeme_search.py --json` 串行调用与熔断器
- `internal/sub/schedule.go`：TMDB/Bangumi 播出日历同步、覆写规则与阶梯窗口计算
- `internal/sub/engine.go`：7 步追更闭环（对账 → 老源 diff → 新源寻源 → 评分 → 路由转存/离线 → 验真洗版 → 级联下游）
- `internal/notify/notifier.go`：出站通知器（Webhook / Muse 侧聊 / TG）
- `internal/store/subscriptions.go`：6 张订阅表的 CRUD 仓储
- `internal/api/subscriptions.go`：注册 `sub.*`、`tg.*`、`storage.share_*`、`storage.offline_*` Bus 操作与 `/api/v2/subscriptions/ingest/tg`
- `web/src/views/SubscriptionsView.tsx`：订阅日历、分集进度、候选抽屉与 TG 频道池
- 腾讯云独立小服务：`/opt/yunwei/private-tools/tg-search-bridge/`（Tailscale-only 封装 `tgcli`）

**修改文件**：
- `internal/slots/storage/driver.go`：`OpenDriver`、`ListDrivers`、`DriverCapabilities` 改为委托 `registry.go` 动态查找
- `internal/slots/storage/remote.go`：保留 `OpenList`/`WebDAV` 不动，将原有 `Pan123Driver` 与 `GuangyaDriver` 平滑迁入 `providers/{pan123,guangya}`（保留旧导出类型别名保证向后兼容）
- `internal/engine/meta_providers.go`：补齐 TMDB 剧集 `status` / `next_episode_to_air` 与 Bangumi 分集播出日提取
- `internal/engine/scheduler.go`：挂载到期检查（10m）、离线追踪（3m）、排期同步（每日 04:30）
- `internal/store/schema.sql` 与 `internal/store/db.go`：追加 6 张表 DDL 与增量迁移
- `internal/api/server.go` / `server_ext.go`：挂载新路由与 `SubEngine` 优雅停机
- `web/src/views/StorageModal.tsx` 与 `web/src/App.tsx`：接入能力标签与订阅导航入口

---

## 11. 分阶段实施里程碑（M0–M5）与验收标准

| 阶段 | 工期估算 | 核心交付 | 退出验收标准 |
| --- | --- | --- | --- |
| **M0 协议探针实测** | 0.5 天 | 1) 实测光鸭 `cloud-add` 磁力离线是否耗月度上传额度；2) 从 `gyp.py` 补齐光鸭云任务列表确切路径；3) 实测 123 OpenAPI 离线下载接口与确认 123 分享通道方案；4) 核实腾讯云 `tgcli messages search --json` 返回字段 | 4 项实测结果全部有真实响应记录，无凭据泄漏 |
| **M1 双云盘驱动升级** | 1–2 天 | `capabilities.go` + `registry.go` + `providers/{guangya,pan123}` 1:1 纯 Go 移植 + build tag 拆卸隔离 + 单测 | `go test -race ./internal/slots/storage/...` 全过；`-tags no_guangya` 与 `-tags no_pan123` 均可无痛独立编译并通过主内核测试；光鸭与 123 各自完成一次列目录/创建目录/分享列目录与小文件增量转存实测 |
| **M2 数据层 + 排期 + 老源 MVP** | 1–2 天 | 6 张表 DDL + `schedule.go` + `SubscriptionTicker` + 老源 diff 增量转存 | 选 1–2 部剧跑通 `ask_first` 试运行，重启后状态完整保留，实盘已有集数不重复转存 |
| **M3 TG 桥 + 家宽 hgeme + 离线联动** | 1–2 天 | 腾讯云 `tg-search-bridge` + `tg_parser.go` + `hgeme_provider.go` + 离线任务异步归档 + 下游 STRM/刷新级联 | `duck_pan` 实搜能准确抽出光鸭/123/磁力与提取码；`hgeme` 熔断器单测通过；新集落地后自动触发下游流水线 |
| **M4 AI-MCP 总线 + 出站通知** | 1 天 | 注册全部 29 个新操作到 `internal/bus` + `notifier.go` + 联调 Muse `/mcp` | Muse 通过 `/mcp` 完成「建单 → 查候选 → 审批 → 到账通知」闭环，权限越级被拦截 |
| **M5 Web UI + 压测构建** | 1–2 天 | `SubscriptionsView.tsx` + `StorageModal.tsx` + Docker 单二进制构建 | `go test -race ./...` 全过，前端构建零报错，`cirro doctor` 自检 `ok: true` |

---

## 12. 交接给下一开发会话的快速启动包

### 12.1 下一会话必读的 8 个现有文件
1. `C:\Home\Workspace\UGit\CloudGather\internal\slots\storage\driver.go`
2. `C:\Home\Workspace\UGit\CloudGather\internal\slots\storage\remote.go`（L1020–L1796，`Pan123Driver` 与 `GuangyaDriver`）
3. `C:\Home\Workspace\UGit\CloudGather\internal\store\schema.sql`
4. `C:\Home\Workspace\UGit\CloudGather\internal\store\db.go`（`runIncrementalMigrations`）
5. `C:\Home\Workspace\UGit\CloudGather\internal\engine\meta_providers.go`（`fetchTMDBSeasonRaw` 与 `bgmRequest`）
6. `C:\Home\Workspace\UGit\CloudGather\internal\engine\scheduler.go`
7. `C:\Home\Workspace\UGit\CloudGather\internal\bus\registry.go`
8. `C:\Home\Workspace\UGit\CloudGather\internal\mcp\server.go`

另附外部开源参考与脚本（1:1 移植基线，禁止从零逆向）：
- 光鸭 Go 参考：`OpenListTeam/OpenList` 的 `drivers/guangyapan`（AGPL-3.0）
- 光鸭已实证协议参考：`DDSRem-Dev/guangyaclient`（MIT，腾讯云 `/opt/yunwei/private-tools/guangyapan/scripts/vendor/guangyaclient/` 与 `gyp.py`）
- 光鸭 C 端补充参考：`ChenyangGao/guangyapan`
- 123 官方 OpenAPI Go SDK：`okatu-loli/go-123pan`（含 `examples/offline` 离线下载）
- 123 分享解析 Go 参考：`OpenListTeam/OpenList` 的 `drivers/123`、`drivers/123_open`、`drivers/123_share`
- 123 分享转存参考：`ChenyangGao/p123client`
- 观影检索升级版：本地 [hgeme_search.py](file:///C:/Home/Workspace/UGit/muse/hgeme-search/hgeme_search.py) 与 NAS VM `~/workspace/hgeme-search/hgeme_search.py`

### 12.2 可直接复制给下一个开发会话的启动指令

```text
请先阅读 C:\Home\Workspace\UGit\CloudGather\docs\v2\04-ai-subscription-and-cloud-driver-architecture.md，
按第 11 章里程碑从 M0 协议探针实测开始推进（每完成一阶段跑对应测试并汇报实测证据）。
注意红线：
1. 绝不自动实传耗流量，绝不打印或提交任何真实 token/cookie/密码；
2. 复用 Cirro V2 既有 internal/bus、internal/mcp、deletion_queue 与下游 Runner，不另起孤立服务；
3. TG 资源搜索只复用腾讯云单例 tgcli 会话（通过 Tailscale-only 的 tg-search-bridge 暴露）；
4. 123 与光鸭驱动直接对照文档 2.5 节列出的开源项目 1:1 移植为纯 Go 低耦合可拆卸子包（internal/slots/storage/providers/{guangya,pan123}，零反向依赖 + registry 自注册 + build tag 隔离），禁止从零逆向抓包，禁止长期依赖外部 Python 进程，且需通过 -tags no_guangya / no_pan123 拆卸编译验收。
```

### 12.3 开工前需用户拍板的 4 个配置项
1. **123 云盘分享转存通道**：是否配置 `web_auth_token` 启用全自动 123 分享增量转存，还是先保持 `disabled`（遇 123 分享仅汇报提醒手动一键转存）？
2. **首批 TG 资源频道池**：除了 `duck_pan`，还希望把哪些已同步频道加入优先检索池？
3. **首批试跑剧目**：选哪 1–2 部连载剧/综艺做 M2 联调样本？
4. **默认入库策略**：默认 `ask_first`（先汇报再转存）跑稳一周再切 `auto`，还是按剧直接开 `auto`？
