# CloudGather V2 架构与 AI-MCP 统一能力总线规范

> **状态**：设计基线（分支 `feat/v2-go-mcp`）
> **目标**：以 **纯 Go 单二进制微内核** 重构 CloudGather，**以 AI-MCP 为第一公民**，**100% 吸收并超越 SmartStrm 全部能力**，并内置面向未来影库治理的 **MediaAssetGraph 媒体资产图谱**。
> **兼容性承诺**：完全隔离 V1 生产分支与飞牛 NAS 现网服务；提供幂等自动迁移器，无损导入 V1 `config/*.json` 与 `cloudgather.db`。

---

## 1. 技术选型裁定（全程 AI 开发视角）

| 层级 | 选型 | 决策依据 |
| --- | --- | --- |
| **后端微内核** | **Go 1.23+**（`CGO_ENABLED=0` 纯静态编译） | 强静态类型 + `< 1s` `go build` / `go test -race` 反馈闭环；原生协程适合高并发 302 代理与流式上传；与 OpenList / Rclone 同源 |
| **数据库引擎** | **`modernc.org/sqlite`**（纯 Go 无 CGO，开启 WAL + FTS5） | 零 C 交叉编译依赖，单文件便携；支持全文检索、事务原子性与高并发读写分离 |
| **HTTP & 302 网关** | `net/http` (Go 1.22+ ServeMux) + `httputil.ReverseProxy` + `singleflight` | 标准库零臃肿依赖；原生支持 `Range` 断点续传、HTTP/2、WebSocket 透传与请求合并防风控 |
| **MCP 协议层** | `stdio` JSON-RPC 2.0 + **Streamable HTTP `/mcp`** | 同时兼容本地桌面 AI 客户端（Claude / Cursor / Antigravity）与远程 NAS Agent 接入 |
| **前端控制台** | **Vite 6 + Vue 3.5 + TypeScript 5**（产物经 `embed.FS` 内嵌进单二进制） | 强类型对接后端生成的 OpenAPI/TS 类型；零外部 CDN；离线内网即开即用 |
| **定时与文件监听** | `robfig/cron/v3` + `fsnotify/fsnotify` | 精确 5/6 段 Cron 与错峰随机生成；跨平台本地文件事件防抖监听 |
| **分发产物** | 单二进制（~20 MB） / 多架构 Docker 镜像（`amd64` + `arm64`, ~22 MB） / 飞牛 `.fpk` | 内存常驻约 `25–40 MB`，冷启动 `< 30 ms` |

---

## 2. Go 单二进制工程目录树

```text
cloudgather-v2/
├── cmd/
│   └── cloudgather/
│       └── main.go                 # 子命令: serve | mcp | cli | migrate | doctor
├── internal/
│   ├── bus/                        # 统一能力总线 (Unified Capability Bus)
│   │   ├── registry.go             # Operation 注册表与风险分级 (L0/L1/L2)
│   │   ├── schema.go               # Go struct tag → JSON Schema 反射生成器
│   │   ├── ticket.go               # Two-Phase Dry-Run ApprovalTicket 票据管理器
│   │   └── journal.go              # UndoJournal 撤销账本与回滚执行器
│   ├── mcp/                        # AI-MCP 协议投影层
│   │   ├── server.go               # MCP 2025-03-26 核心协议处理器
│   │   ├── stdio.go                # 标准输入输出传输
│   │   ├── http.go                 # Streamable HTTP /mcp 传输
│   │   ├── resources.go            # 6 个低 Token 摘要型 MCP Resources
│   │   └── prompts.go              # 4 个内置运维/影库治理 MCP Prompts
│   ├── api/                        # Web REST + SSE 投影层 (同源调用 bus)
│   │   ├── router.go               # 由 bus 自动挂载 /api/v2/* 路由与 OpenAPI JSON
│   │   ├── sse.go                  # 全局状态脉搏与任务实时日志 SSE
│   │   └── auth.go                 # 管理口令 Session + Bot/Agent Bearer Scope 鉴权
│   ├── store/                      # 数据持久层 (modernc.org/sqlite WAL + FTS5)
│   │   ├── db.go                   # 连接池、WAL pragma、版本化迁移
│   │   ├── schema.sql              # 完整 DDL
│   │   ├── repos.go                # Pipeline / Storage / Run / Graph / Journal 仓储
│   │   └── migrate_v1.go           # V1 tasks.json/strm_tasks.json/openlist.json 无损导入
│   ├── slots/                      # 四大正交插槽契约与内置实现
│   │   ├── storage/                # StorageDriver 接口 + 分层驱动
│   │   │   ├── driver.go
│   │   │   ├── local.go            # 含 mountinfo/marker 断挂指纹保护
│   │   │   ├── openlist.go         # OpenList 万能网关 (直传 + 302 + 分页保护)
│   │   │   ├── webdav.go           # 标准 WebDAV (同源重定向 + MKCOL + MOVE)
│   │   │   ├── pan123_open.go      # 123 云盘官方 OpenAPI (open-api.123pan.com)
│   │   │   ├── guangya_open.go     # 光鸭云盘 OpenAPI (openapi.guangyapan.com)
│   │   │   └── ext/                # 隔离扩展驱动插槽 (quark / open115 / cloud189 / xunlei)
│   │   ├── pipeline/               # PipelineMiddleware 9 大加工插槽
│   │   ├── trigger/                # Cron / 内部级联 / fsnotify / Webhook 适配器
│   │   ├── mediaserver/            # 飞牛影视 / Emby / Jellyfin / Plex 定向刷新与联动
│   │   └── metadata/               # TMDB / Bangumi 识别源、魔法模板引擎
│   ├── engine/                     # 核心执行引擎
│   │   ├── pool.go                 # 按存储隔离的并发执行池 + 熔断与心跳看门狗
│   │   ├── syncer.go               # 流式直传、动态读超时、UNCERTAIN_COMMIT 对账
│   │   ├── strmgen.go              # 增量 STRM 生成、目录级 mtime 剪枝、全目录资产同步
│   │   ├── verifier.go             # 可复核延迟清源引擎 (本地哈希 + 远端大小复核)
│   │   ├── renamer.go              # 魔法模板 / 正则 / 序列 / TMDB 批量重命名事务
│   │   └── graph_auditor.go        # 缺集、重片(洗版)、未识别、死链巡检器
│   ├── gateway302/                 # 内置增强型 302 直链流媒体网关
│   │   ├── server.go               # /strm/... 与 /strm/fid/... + HMAC 签名 + TTL 缓存
│   │   └── proxy.go                # 可选媒体库前置反代 (:8097 PlaybackInfo 加速/WS 透传)
│   └── backup/                     # 在线一致性快照备份、SHA-256 校验与安全恢复
├── web/                            # Vite + Vue 3 + TS 前端源码与密封 UI 原子库
│   └── embed.go                    # //go:embed dist/*
├── Dockerfile                      # 多阶段 CGO_ENABLED=0 → scratch/alpine (~22 MB)
└── docs/v2/                        # 设计与实施规范基线
```

---

## 3. MCP-First 统一能力总线（Unified Capability Bus）

### 3.1 设计铁律
**全系统只有一个能力真源（Single Source of Truth）**。任何功能只需在 `bus.Registry` 注册一次 `OperationSpec[In, Out]`，即自动获得：
1. **MCP Tool**（经 `stdio` 与 Streamable HTTP `/mcp` 暴露，强类型 JSON Schema）
2. **Web REST Endpoint**（`/api/v2/...` 与 `/openapi.json` 自动生成）
3. **CLI Subcommand**（`cloudgather cli <domain> <action> --json`）
4. **统一鉴权、限流、幂等键、审计日志、Dry-Run 票据与撤销账本**

### 3.2 核心 Go 类型定义

```go
package bus

import (
	"context"
	"encoding/json"
	"time"
)

// RiskLevel 定义操作风险等级，决定是否触发两阶段确认票据与 Undo 账本。
type RiskLevel string

const (
	RiskRead        RiskLevel = "L0_READ"        // 只读查询，免票据，可并发缓存
	RiskMutate      RiskLevel = "L1_MUTATE"      // 安全状态变更（新建/修改/触发增量运行）
	RiskDestructive RiskLevel = "L2_DESTRUCTIVE" // 破坏性变更（清源删除/批量重命名/覆盖/恢复快照）
)

// AutonomyMode 定义 AI Agent 对 L2 操作的执行策略。
type AutonomyMode string

const (
	AutonomySupervised AutonomyMode = "SUPERVISED" // L2 必须先 dry_run 生成票据，由人类一键审批后方可执行
	AutonomyAutonomous AutonomyMode = "AUTONOMOUS" // L2 仍必须先 dry_run，但允许持有对应 Scope 的 Agent 自携票据执行并写 UndoJournal
)

type Principal struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"` // "admin_ui" | "ai_agent" | "webhook" | "cli"
	Name         string   `json:"name"`
	Scopes       []string `json:"scopes"`
	AllowedTasks []string `json:"allowed_task_ids"`
	Autonomy     AutonomyMode `json:"autonomy"`
}

type ExecMeta struct {
	Principal      Principal `json:"principal"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	DryRun         bool      `json:"dry_run"`
	ApprovalTicket string    `json:"approval_ticket,omitempty"`
	Reason         string    `json:"reason,omitempty"`
}

type DryRunDiff struct {
	Summary       string         `json:"summary"`
	AffectedCount int            `json:"affected_count"`
	SampleItems   []DiffItem     `json:"sample_items"` // 最多返回 50 条摘要，防止爆 AI 上下文
	FullArtifact  string         `json:"full_artifact,omitempty"`
	RiskFlags     []string       `json:"risk_flags,omitempty"`
}

type DiffItem struct {
	Action string `json:"action"` // "CREATE" | "UPDATE" | "MOVE" | "RENAME" | "DELETE" | "RESTORE"
	Target string `json:"target"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type UndoEntry struct {
	JournalID   string          `json:"journal_id"`
	OperationID string          `json:"operation_id"`
	Reversible  bool            `json:"reversible"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
}

type OperationResult[Out any] struct {
	Data           Out            `json:"data,omitempty"`
	DryRun         bool           `json:"dry_run,omitempty"`
	Diff           *DryRunDiff    `json:"diff,omitempty"`
	ApprovalTicket string         `json:"approval_ticket,omitempty"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
	UndoID         string         `json:"undo_id,omitempty"`
	Warnings       []string       `json:"warnings,omitempty"`
}

type OperationSpec[In, Out any] struct {
	ID          string   // 例: "pipeline.create" (对应 MCP Tool "pipeline_create")
	Domain      string   // 例: "pipeline"
	HTTPMethod  string   // "GET" | "POST" | "PUT" | "DELETE"
	HTTPPath    string   // 例: "/api/v2/pipelines"
	Summary     string   // 供人类 UI / MCP description 共用
	Scope       string   // 例: "pipelines:write"
	Risk        RiskLevel
	Idempotent  bool
	DryRunFn    func(ctx context.Context, meta ExecMeta, in In) (*DryRunDiff, error)
	Handler     func(ctx context.Context, meta ExecMeta, in In) (Out, *UndoEntry, error)
	RollbackFn  func(ctx context.Context, meta ExecMeta, entry UndoEntry) error
}
```

### 3.3 两阶段预览票据与可回滚账本流程

```mermaid
sequenceDiagram
  participant AI as AI Agent (MCP)
  participant Bus as Unified Capability Bus
  participant DB as SQLite (Tickets & Journal)
  participant Eng as Core Engine
  AI->>Bus: call rename_apply({batch_id}, dry_run=true)
  Bus->>Eng: 计算精确 Diff（零物理改动）
  Eng-->>Bus: AffectedCount=24, SampleItems[...]
  Bus->>DB: 写入 approval_ticket (TTL 10min, 参数哈希绑定)
  Bus-->>AI: 返回 Diff 摘要 + approval_ticket
  alt SUPERVISED 档位
    Note over AI,DB: 推送至 UI「待审批队列」，用户一键批准
  end
  AI->>Bus: call rename_apply({batch_id}, approval_ticket="tk_...")
  Bus->>DB: 校验票据未过期 + 参数 SHA-256 完全一致 + 消费票据
  Bus->>Eng: 执行事务变更
  Eng-->>Bus: 生成逆向映射 UndoEntry
  Bus->>DB: 持久化 undo_journal (reversible=true)
  Bus-->>AI: 返回结果 + undo_id（随时可调 audit_undo 回滚）
```

### 3.4 全量 46 个标准 Operations 清单（Web API 与 MCP Tool 1:1 同源）

| 域 | Operation ID | Risk | 方法 / 路径 | 说明 |
| --- | --- | --- | --- | --- |
| **system** | `system.health` | L0 | `GET /api/v2/system/health` | 服务、执行池、302 网关、存储健康快照 |
| | `system.settings.get` | L0 | `GET /api/v2/system/settings` | 获取系统/STRM/网关/媒体库/AI 自治设置 |
| | `system.settings.update` | L1 | `PUT /api/v2/system/settings` | 原子校验更新系统配置 |
| | `system.scheduler.set` | L1 | `POST /api/v2/system/scheduler` | 启动/暂停全局调度器 |
| | `system.diagnostics.export` | L0 | `GET /api/v2/system/diagnostics` | 导出脱敏诊断包 |
| **storage** | `storage.drivers.list` | L0 | `GET /api/v2/storages/drivers` | 列出全部驱动及反射 JSON Schema 表单 |
| | `storage.list` | L0 | `GET /api/v2/storages` | 列出已配置存储及容量/连接状态 |
| | `storage.create` | L1 | `POST /api/v2/storages` | 添加存储连接 |
| | `storage.update` | L1 | `PUT /api/v2/storages/{id}` | 修改存储连接 |
| | `storage.delete` | L2 | `DELETE /api/v2/storages/{id}` | 移除存储（校验任务引用并写撤销记录） |
| | `storage.test` | L0 | `POST /api/v2/storages/{id}/test` | 测试连通性与延时 |
| | `storage.auth.qr_start` | L1 | `POST /api/v2/storages/auth/qr` | 发起网盘扫码登录会话 |
| | `storage.auth.qr_poll` | L0 | `GET /api/v2/storages/auth/qr/{sid}` | 轮询扫码授权状态 |
| **fs** | `fs.list` | L0 | `GET /api/v2/fs/{storage}/list` | 列目录（分页、排序、过滤、可选缩略图） |
| | `fs.mkdir` | L1 | `POST /api/v2/fs/{storage}/mkdir` | 创建目录 |
| | `fs.rename` | L2 | `POST /api/v2/fs/{storage}/rename` | 单项重命名（写 UndoJournal） |
| | `fs.move` | L2 | `POST /api/v2/fs/{storage}/move` | 移动文件/目录（写 UndoJournal） |
| | `fs.remove` | L2 | `POST /api/v2/fs/{storage}/remove` | 删除文件/目录（强制 Dry-Run） |
| | `fs.direct_url` | L0 | `POST /api/v2/fs/{storage}/direct-url` | 获取签名 302 地址或临时直链 |
| **pipeline** | `pipeline.list` | L0 | `GET /api/v2/pipelines` | 列出全部流水线（备份 / STRM / 级联） |
| | `pipeline.get` | L0 | `GET /api/v2/pipelines/{id}` | 获取流水线详规与最近运行摘要 |
| | `pipeline.create` | L1 | `POST /api/v2/pipelines` | 创建流水线 |
| | `pipeline.update` | L1 | `PUT /api/v2/pipelines/{id}` | 原子更新流水线 |
| | `pipeline.delete` | L2 | `DELETE /api/v2/pipelines/{id}` | 删除流水线配置（保留文件，写 UndoJournal） |
| | `pipeline.toggle` | L1 | `POST /api/v2/pipelines/{id}/toggle` | 启用/停用流水线 |
| | `pipeline.run` | L1 | `POST /api/v2/pipelines/{id}/run` | 触发运行（支持 `subpath` 局部路径触发） |
| | `pipeline.tool.rewrite_strm` | L2 | `POST /api/v2/pipelines/{id}/rewrite-strm` | 批量正则替换 STRM 内容（Dry-Run + Undo） |
| | `pipeline.tool.overwrite` | L2 | `POST /api/v2/pipelines/{id}/overwrite` | 忽略缓存全量覆写运行 |
| | `pipeline.tool.clear_output` | L2 | `POST /api/v2/pipelines/{id}/clear-output` | 清空任务输出目录（强制 Dry-Run） |
| **run** | `run.list` | L0 | `GET /api/v2/runs` | 运行历史查询（支持状态过滤、折叠空跑） |
| | `run.get` | L0 | `GET /api/v2/runs/{id}` | 单次运行详情与错误码 |
| | `run.cancel` | L1 | `POST /api/v2/runs/{id}/cancel` | 取消排队或协作中断运行中任务 |
| | `run.logs` | L0 | `GET /api/v2/runs/{id}/logs` | 分页/关键词读取结构化日志 |
| **cleanup** | `cleanup.preview` | L0 | `GET /api/v2/cleanup/preview` | 预览可复核延迟清源队列及判定原因 |
| | `cleanup.dismiss` | L1 | `POST /api/v2/cleanup/{id}/dismiss` | 忽略单条清源候选 |
| | `cleanup.execute` | L2 | `POST /api/v2/cleanup/execute` | 执行复核通过的清源（实时哈希+远端校验） |
| **slot** | `slot.plugins.list` | L0 | `GET /api/v2/slots/plugins` | 列出全部插槽插件与反射配置 Schema |
| | `slot.plugins.update` | L1 | `PUT /api/v2/slots/plugins/{id}` | 更新插件全局配置 |
| | `slot.webhook.reset_token` | L2 | `POST /api/v2/slots/webhook/reset-token` | 重置外部 Webhook Token |
| | `slot.gateway.status` | L0 | `GET /api/v2/slots/gateway/status` | 查询 302 网关与前置反代状态及缓存命中率 |
| **library** | `library.identify` | L0 | `POST /api/v2/library/identify` | TMDB/Bangumi 识别目录或文件并预览命名 |
| | `library.rename_preview` | L0 | `POST /api/v2/library/rename/preview` | 魔法模板/正则/序列/TMDB 批量重命名 Diff 预览 |
| | `library.rename_apply` | L2 | `POST /api/v2/library/rename/apply` | 事务执行批量重命名（带 `undo_id`） |
| | `library.audit` | L0 | `GET /api/v2/library/audit` | 巡检缺集、多版本重片、未识别项、死链 STRM |
| | `library.refresh_server` | L1 | `POST /api/v2/library/refresh` | 触发飞牛影视/Emby/Jellyfin 定向路径扫库 |
| **audit** | `audit.approvals.list` | L0 | `GET /api/v2/audit/approvals` | 查看待人工审批的 AI L2 票据队列 |
| | `audit.approvals.resolve` | L2 | `POST /api/v2/audit/approvals/{tid}` | 批准或拒绝 AI 发起的 L2 票据 |
| | `audit.journal.list` | L0 | `GET /api/v2/audit/journal` | 查询操作审计与可回滚账本 |
| | `audit.undo` | L2 | `POST /api/v2/audit/undo/{journal_id}` | 按撤销账本一键回滚重命名/移动/配置变更 |
| **backup** | `backup.create` / `list` / `verify` / `restore` | L1/L0/L0/L2 | `/api/v2/backups*` | 在线一致性备份、SHA-256 校验、安全恢复 |

*(说明：以上实际按原子动作计数共 52 个注册项，MCP 工具名统一将 `.` 替换为 `_`，例如 `library_rename_apply`、`cleanup_execute`、`audit_undo`。)*

### 3.5 6 个低 Token 摘要型 MCP Resources 与 4 个内置 Prompts
- **Resources**：
  1. `cg://overview/pulse` — 当前活跃任务、传输速率、存储健康、302 命中率（`< 300 tokens`）
  2. `cg://storages/pool` — 已连接存储、剩余容量、限流/熔断状态
  3. `cg://pipelines/issues` — 异常 / `NEEDS_RECONCILE` 流水线及原因摘要
  4. `cg://library/unmatched` — 未能匹配 TMDB 的媒体目录前 50 项
  5. `cg://library/duplicates` — 疑似 1080p/4K 重复片源分组摘要
  6. `cg://audit/pending-approvals` — 待人工审批的 L2 票据队列
- **Prompts**：
  1. `diagnose_failed_runs` — 自动读取异常运行与错误码并给出最小修复建议
  2. `plan_library_cleanup` — 检查重片与过期下载源，产出带 Dry-Run 票据的瘦身方案
  3. `organize_messy_directory` — 识别乱名番剧/特典并给出魔法模板重命名预览
  4. `setup_cascade_pipeline` — 引导构建「本地 → 网盘 → STRM → 飞牛影视」全链路级联

---

## 4. 四大正交插槽 Go `interface` 契约

### 4.1 `StorageDriver`（分层存储插槽）
```go
package storage

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

type Capability uint32

const (
	CapList      Capability = 1 << iota
	CapUpload
	CapDirectURL
	CapFileID
	CapMkdir
	CapMove
	CapRename
	CapDelete
	CapThumb
	CapQRAuth
	CapOAuth
	CapWatchFS
)

type Entry struct {
	FileID   string    `json:"file_id"`
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	IsDir    bool      `json:"is_dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Created  time.Time `json:"created"`
	Hash     string    `json:"hash,omitempty"`
	ThumbURL string    `json:"thumb_url,omitempty"`
}

type ListOptions struct {
	Path      string
	Recursive bool
	Refresh   bool
	PageSize  int
	Cursor    string
}

type ListPage struct {
	Entries    []Entry
	NextCursor string
	Complete   bool
}

type StorageDriver interface {
	Type() string
	DisplayName() string
	Capabilities() Capability
	ConfigSchema() json.RawMessage // 驱动前端 <UiSchemaForm> 自动渲染表单
	Ping(ctx context.Context) (latencyMs int64, userSummary map[string]any, err error)
	List(ctx context.Context, opt ListOptions) (ListPage, error)
	Stat(ctx context.Context, path string, fileID string) (Entry, error)
	OpenStream(ctx context.Context, path string, fileID string, rangeHeader string) (io.ReadCloser, int64, error)
	PutStream(ctx context.Context, remotePath string, size int64, r io.Reader, overwrite bool) (Entry, error)
	Mkdir(ctx context.Context, path string) error
	Move(ctx context.Context, srcPath, dstDir string) error
	Rename(ctx context.Context, path, newName string) error
	Remove(ctx context.Context, paths []string) error
	ResolveDirectURL(ctx context.Context, path, fileID, ua, clientIP string) (url string, ttl time.Duration, hdr map[string]string, err error)
}
```

**分层接入原则**：
- **主力官方层（随内核默认内置）**：
  1. `local`（本地/挂载盘，含 Linux `mountinfo` + 标记文件断挂指纹保护与 `fsnotify`）
  2. `openlist`（万能网关，承接 40+ 网盘，含动态读超时与 `UNCERTAIN_COMMIT` 对账）
  3. `webdav`（标准 WebDAV，含同源重定向、`MKCOL` 与原子 `MOVE`）
  4. `pan123_open`（123 云盘官方 OpenAPI：`https://open-api.123pan.com`，`Platform: open_platform`，`/api/v1/access_token`、`/api/v2/file/list`、`/api/v1/file/download_info`、`/upload/v1/file/mkdir`、`/api/v1/file/move`、`/api/v1/file/rename`、`/api/v1/file/trash`）
  5. `guangya_open`（光鸭云盘 OpenAPI：`https://openapi.guangyapan.com`，`traceparent` + Bearer，`/openapi/v1/file/get_file_list`、`/get_file_detail`、`/create_dir`、`/move_file`、`/rename`、`/get_res_download_url`、`/get_vod_download_url`）
- **隔离扩展层（按需开启，单驱动熔断绝不拖垮主内核）**：`quark`、`open115`、`cloud189`、`yun139`、`xunlei` 等。

### 4.2 `PipelineMiddleware`（9 大流转与加工插槽，100% 吸收超越 SmartStrm）
```go
package pipeline

type Stage string

const (
	StageBeforeScan   Stage = "before_scan"
	StageFilterEntry  Stage = "filter_entry"
	StageBeforeWrite  Stage = "before_write"
	StageModifySTRM   Stage = "modify_strm"
	StageAfterSidecar Stage = "after_sidecar"
	StageAfterRun     Stage = "after_run"
)

type Middleware interface {
	ID() string
	DisplayName() string
	Version() string
	Stages() []Stage
	ConfigSchema() json.RawMessage
	Apply(ctx context.Context, stage Stage, pctx *PipeContext) error
}
```
内置 9 大中间件：
1. `dir_mtime_pruner`：目录级 `mtime` 增量剪枝 + `os.utime` 远端时间戳回写（大媒体库扫描提速 10 倍）。
2. `scan_filter`：媒体扩展名、最小/最大体积阈值（如过滤 `< 20MB` 样本广告视频）、正则忽略与关键词跳过。
3. `disk_image_resolver`：**BDMV 蓝光原盘主 `.m2ts` 合并** + **Infuse ISO 播放修复**。
4. `name_transformer`：文件名清洗修复（去除广告/非法字符）+ **自定义 STRM 命名模板**。
5. `content_rewriter`：STRM URL/内容正则替换 + URL 编码开关。
6. `sidecar_syncer`：按 `copy_ext` + 大小区间同步**同目录全部附属资产**（`tvshow.nfo`、`poster.jpg`、`fanart.jpg`、外挂字幕），配合 `keep_local_asset` 保护本地刮削产物。
7. `thumb_extractor`：可选调用系统 `ffmpeg` 抽取无缩略图视频的封面图。
8. `safety_gate`：五重 STRM 防误删（扫描完整度、部分失败拦截、扁平化重名冲突拦截、SQLite 历史归属核验、`threshold + 30% 比例 + 3 次宽限`）+ 本地哈希与远端大小双复核延迟清源。
9. `task_delay`：目录列举与请求间隔随机退避防网盘风控。

### 4.3 `TriggerSource`（触发与内部零延迟级联插槽）
- **Cron 调度器**：标准 5 段 Crontab + 一键生成 `00:00–05:59` 错峰随机 Cron。
- **内部零延迟级联总线**：`backup.file_committed` → 直接把新增/变更子路径推入关联 STRM 流水线增量生成 → 触发 `mediaserver.refresh(subpaths)`。
- **本地实时监听**：`fsnotify` 防抖窗口（默认 `5s` 聚合合并写入事件，防止下载中触发半截文件）。
- **外部 Webhook 适配器**（统一 `/webhook/{token}/{adapter}`）：
  - `run`（通用子路径触发，兼容 QAS / CloudSaver / 油猴脚本）
  - `clouddrive2`（内置 `storage_mapping` 映射表 + 一键生成 TOML 配置模板）
  - `moviepilot`（整理完成本地路径 → 存储路径映射触发）
  - `emby_delete`（受 Dry-Run / 阈值熔断 / `strm_in_emby` 路径前缀校验保护的删除同步）

### 4.4 `MediaServerConnector` & `MetadataProvider`（预留插槽）
- **媒体库连接器**：`fnos_video`（飞牛影视定向路径刷新）、`emby`、`jellyfin`、`plex`——用于同步或生成 `.strm` 后自动通知外部播放器扫库。
- **元数据识别源（底层预留空插槽，前端不设独立媒体库页面）**：`tmdb` / `bangumi` 仅作为可按需启用的命名整理辅助与未来扩展契约预留；观影与海报墙交由飞牛影视 / Emby 承担。
- **魔法变量命名模板引擎**：完整兼容 `{前缀,变量名:补位长度,后缀}` 语法（支持 `title`、`title_original`、`year`、`season`、`episode`、`episode_name`、`episode_date`、`quality`、`ext`、`tmdbid`），如 `{title} ({year})/Season {season:2}/{title} S{season:2}E{episode:2}{.,episode_name}.{ext}`。

---

## 5. 增强型 302 直链流媒体网关（`gateway302`）

- **STRM 地址双模式**：
  - 路径模式：`${base}/strm/{storage_id}/{url_encoded_rel_path}?exp=...&sign=...`
  - FileID 模式（网盘改名/移动不失效）：`${base}/strm/fid/{storage_id}/{file_id}?exp=...&sign=...`
- **防盗链签名**：`HMAC-SHA256(secret, method + "|" + route + "|" + exp)` Base64URL 编码；支持内网 CIDR（`127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`）可选免签直通。
- **Singleflight + TTL 直链缓存**：以 `(storage_id, file_id_or_path, ua_class)` 为键缓存直链（TTL = 远端过期时间 × `0.7`，上限 `15 min`），同一时间拖动进度条触发的并发 `Range` 请求只打一次网盘 API，彻底规避 123/光鸭/115 并发风控。
- **可选媒体库前置反代（默认 `:8097`）**：拦截 `PlaybackInfo` 异步预热音视频编码信息（加速首播）、WebSocket 双向透传、可选注入外部播放器拉起脚本。

---

## 6. SQLite WAL + FTS5 完整 DDL 规范

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS schema_migrations (
  version     INTEGER PRIMARY KEY,
  applied_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS kv_config (
  namespace   TEXT NOT NULL,
  key         TEXT NOT NULL,
  value_json  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  PRIMARY KEY (namespace, key)
);

CREATE TABLE IF NOT EXISTS storages (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL UNIQUE,
  driver_type  TEXT NOT NULL,
  config_json  TEXT NOT NULL, -- 敏感字段支持 AES-256-GCM 信封加密
  enabled      INTEGER NOT NULL DEFAULT 1,
  health_state TEXT NOT NULL DEFAULT 'UNKNOWN',
  last_ping_ms INTEGER,
  last_error   TEXT,
  updated_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pipelines (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  kind            TEXT NOT NULL CHECK (kind IN ('SYNC','STRM','CASCADE')),
  enabled         INTEGER NOT NULL DEFAULT 1,
  revision        INTEGER NOT NULL DEFAULT 1,
  src_storage_id  TEXT NOT NULL REFERENCES storages(id),
  src_path        TEXT NOT NULL,
  dst_storage_id  TEXT REFERENCES storages(id),
  dst_path        TEXT NOT NULL,
  schedule_type   TEXT NOT NULL CHECK (schedule_type IN ('CRON','INTERVAL','MANUAL')),
  cron_expr       TEXT,
  interval_sec    INTEGER,
  options_json    TEXT NOT NULL, -- 规则/过滤/清源/STRM/级联参数
  plugins_json    TEXT NOT NULL, -- 任务级插槽覆盖配置
  next_run_at     TEXT,
  updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
  id             TEXT PRIMARY KEY,
  pipeline_id    TEXT NOT NULL REFERENCES pipelines(id) ON DELETE CASCADE,
  trigger_source TEXT NOT NULL, -- manual | cron | interval | cascade | webhook | watch | mcp
  subpath        TEXT,
  state          TEXT NOT NULL, -- QUEUED|RUNNING|SUCCEEDED|PARTIAL_FAILED|NEEDS_RECONCILE|FAILED|CANCELLED
  stats_json     TEXT,
  error_code     TEXT,
  error_message  TEXT,
  started_at     TEXT,
  finished_at    TEXT,
  created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_runs_pipeline_created ON runs(pipeline_id, created_at DESC);

CREATE TABLE IF NOT EXISTS file_states (
  pipeline_id   TEXT NOT NULL,
  rel_path      TEXT NOT NULL,
  remote_fid    TEXT,
  size          INTEGER NOT NULL,
  mtime_ns      INTEGER NOT NULL,
  content_hash  TEXT,
  status        TEXT NOT NULL, -- SYNCED|SKIPPED|UNCERTAIN|DELETED
  metadata_json TEXT,
  updated_at    TEXT NOT NULL,
  PRIMARY KEY (pipeline_id, rel_path)
);

CREATE TABLE IF NOT EXISTS deletion_queue (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  pipeline_id      TEXT NOT NULL,
  source_path      TEXT NOT NULL,
  target_ref       TEXT NOT NULL,
  expected_size    INTEGER NOT NULL,
  expected_hash    TEXT,
  due_at           TEXT NOT NULL,
  decision         TEXT NOT NULL, -- DEFER|ALLOW|KEEP|INVALIDATE|DELETED|DISMISSED
  reason           TEXT,
  origin           TEXT NOT NULL DEFAULT 'v2_verified', -- v1_legacy_frozen | v2_verified
  updated_at       TEXT NOT NULL
);

-- 统一媒体资产图谱 (MediaAssetGraph)
CREATE TABLE IF NOT EXISTS media_assets (
  id               TEXT PRIMARY KEY,
  media_type       TEXT NOT NULL CHECK (media_type IN ('movie','tv','episode','other')),
  tmdb_id          INTEGER,
  bangumi_id       INTEGER,
  title            TEXT NOT NULL,
  original_title   TEXT,
  year             INTEGER,
  season_num       INTEGER,
  episode_num      INTEGER,
  quality          TEXT,
  src_storage_id   TEXT,
  src_path         TEXT,
  remote_storage_id TEXT,
  remote_fid       TEXT,
  remote_path      TEXT,
  strm_local_path  TEXT,
  media_item_id    TEXT, -- 飞牛影视 / Emby ItemID
  state            TEXT NOT NULL, -- OK|UNMATCHED|DUPLICATE|DEAD_LINK|MISSING
  metadata_json    TEXT,
  updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_assets_tmdb ON media_assets(media_type, tmdb_id, season_num, episode_num);
CREATE INDEX IF NOT EXISTS idx_assets_state ON media_assets(state);

CREATE VIRTUAL TABLE IF NOT EXISTS media_assets_fts USING fts5(
  title, original_title, remote_path, content='media_assets', content_rowid='rowid'
);

-- AI-MCP 安全治理：Dry-Run 票据 + 可回滚账本 + 审计
CREATE TABLE IF NOT EXISTS approval_tickets (
  ticket_id      TEXT PRIMARY KEY,
  operation_id   TEXT NOT NULL,
  principal_id   TEXT NOT NULL,
  params_sha256  TEXT NOT NULL,
  diff_json      TEXT NOT NULL,
  status         TEXT NOT NULL CHECK (status IN ('PENDING','APPROVED','CONSUMED','REJECTED','EXPIRED')),
  expires_at     TEXT NOT NULL,
  resolved_by    TEXT,
  created_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS undo_journal (
  journal_id    TEXT PRIMARY KEY,
  operation_id  TEXT NOT NULL,
  principal_id  TEXT NOT NULL,
  reversible    INTEGER NOT NULL DEFAULT 0,
  payload_json  TEXT NOT NULL,
  undone_at     TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  principal_id    TEXT NOT NULL,
  principal_kind  TEXT NOT NULL,
  operation_id    TEXT NOT NULL,
  idempotency_key TEXT,
  ticket_id       TEXT,
  status_code     INTEGER NOT NULL,
  result_code     TEXT,
  detail          TEXT,
  created_at      TEXT NOT NULL
);
```

---

## 7. V1 → V2 无损幂等迁移规范

运行 `cloudgather migrate --from /app/config --to /app/v2-data`（或在首次启动检测旧配置自动提示）：
1. 自动创建带时间戳的 `v1_snapshot_<ts>/` 完整冷备；
2. 导入 `openlist.json` → `storages` 表 `id="openlist-default"`（保留原始令牌与 `public_url`）；
3. 导入 `webdav.json` → `storages` 表 `id="webdav-default"`；
4. 导入 `tasks.json` → `pipelines` 表 `kind="SYNC"`，若旧任务存在 `delete_queue.json` 记录则全部标为 `origin="v1_legacy_frozen"` 仅预览不自动删；
5. 导入 `strm_tasks.json` → `pipelines` 表 `kind="STRM"`，关联 `openlist-default`；
6. 若检测到旧 `bot_config.json` 凭据哈希，迁移为 `principal` 并默认保持 `AutonomySupervised` 安全档位；
7. 迁移完成后输出精确对账单（源任务数 = 目标流水线数、所有路径与 Cron 逐项一致），**绝不修改或删除 V1 任何原文件**。
