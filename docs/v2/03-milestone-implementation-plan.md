# CloudGather V2 (Go + AI-MCP 核心) 分阶段实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use `subagent-driven-development` (recommended) or `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在独立分支 `feat/v2-go-mcp` 上构建纯 Go 单二进制微内核 + MCP-First 统一能力总线 + SmartStrm 全量超越能力 + 精密零误差 Studio Console 前端，经飞牛 NAS 灰度验证后平滑替代 V1。

**Architecture:** `internal/bus` 作为唯一能力真源，同源投影为 MCP（`stdio` + Streamable HTTP `/mcp`）、REST/SSE API 与 CLI；存储/加工/触发/媒体库/元数据五大正交插槽通过强类型接口与 JSON Schema 解耦；前端采用 Vite + Vue 3 + TypeScript + 12 个 `36px` 密封原子组件经 `embed.FS` 内嵌打包。

**Tech Stack:** Go 1.23+ (`CGO_ENABLED=0`), `modernc.org/sqlite` (WAL+FTS5), `robfig/cron/v3`, `fsnotify/fsnotify`, `golang.org/x/sync/singleflight`, Vite 6, Vue 3.5, TypeScript 5, Playwright (像素几何门禁)。

---

## 里程碑 M0：工程脚手架、密封原子组件库与像素门禁

### Task M0.1：安装 Go 1.23+ 工具链并初始化 Go 模块
- **Files:** Create `go.mod`, `cmd/cloudgather/main.go`, `Makefile`
- [ ] **Step 1:** 通过 `winget install GoLang.Go` 安装 Go 工具链并确认 `go version >= 1.23`。
- [ ] **Step 2:** 创建 `go.mod`（模块 `github.com/XziXmn/CloudGather/v2`），写入 `serve | mcp | cli | migrate | doctor` 子命令骨架。
- [ ] **Step 3:** 运行 `go build ./cmd/cloudgather && go test ./...`，期望退出码 `0`。
- [ ] **Step 4:** 提交 `chore(v2): 初始化 Go 单二进制工程脚手架`。

### Task M0.2：搭建前端 `web/`（Vite + Vue 3 + TS）与正交 CSS Tokens
- **Files:** Create `web/package.json`, `web/vite.config.ts`, `web/src/styles/tokens.css`, `web/src/styles/reset.css`, `web/embed.go`
- [ ] **Step 1:** 写入 `tokens.css`（完整复制 `02-ui-design-system-and-frontend-spec.md` 第 2 节冻结几何层与 `theme-cobalt` / `theme-ink` 双皮肤层）。
- [ ] **Step 2:** 配置 ESLint 规则：禁止 `src/views/**` 出现原生 `<select>` 与外部 CDN URL。
- [ ] **Step 3:** 运行 `npm run build && npm run lint`，确认零警告且输出至 `web/dist/`。
- [ ] **Step 4:** 提交 `feat(web): 初始化 V2 前端工程与正交设计 Tokens`。

### Task M0.3：实现 12 个 `36px` 密封原子组件库
- **Files:** Create `web/src/ui/{UiButton,UiIconButton,UiInput,UiSelect,UiSegmented,UiSwitch,UiSwitchBox,UiField,UiFieldGrid,UiToolbar,UiDrawer,UiModal,UiBadge,UiProgress,UiSchemaForm}.vue`, `web/src/ui/index.ts`
- [ ] **Step 1:** 按组件契约逐个实现，确保 `<UiSelect>` 为完整键盘无障碍 Popover、`<UiDrawer>` 固定 `100dvh` 四段锁定、`<UiButton>` 内置无宽度抖动 `loading` 态。
- [ ] **Step 2:** 编写组件规范展示页 `web/src/views/SpecSheetView.vue` 并内置「激光基线标尺」叠加层。
- [ ] **Step 3:** 运行 `npm run build`，期望零 TS 错误。
- [ ] **Step 4:** 提交 `feat(web): 实现 12 个 36px 密封 UI 原子组件与规范检视页`。

### Task M0.4：建立 Playwright 像素几何门禁测试
- **Files:** Create `web/tests/geometry.spec.ts`
- [ ] **Step 1:** 编写覆盖 `1440×900`、`1280×720`、`390×844` 的等高共线、`Δmidline <= 0.5px`、主题切换 `Δrect === 0px`、抽屉切页签 `Δrect === 0px`、无横向溢出断言。
- [ ] **Step 2:** 对 `SpecSheetView` 执行 `npx playwright test`，确认全部通过。
- [ ] **Step 3:** 提交 `test(web): 建立 CI 零误差像素几何门禁`。

---

## 里程碑 M1：SQLite WAL 底座、V1 迁移器与 MCP-First 统一能力总线

### Task M1.1：实现 `internal/store`（纯 Go SQLite WAL + FTS5 + 迁移）
- **Files:** Create `internal/store/schema.sql`, `internal/store/db.go`, `internal/store/repos.go`, `internal/store/db_test.go`
- [ ] **Step 1:** 编写 DDL 初始化、并发读写 WAL 压力测试与 FTS5 搜索测试（先红灯）。
- [ ] **Step 2:** 实现 `store.Open(path)`（自动建表、执行 `schema_migrations`）及各表 CRUD 仓储。
- [ ] **Step 3:** 运行 `go test -race ./internal/store/...`，期望全绿。
- [ ] **Step 4:** 提交 `feat(store): 实现纯 Go SQLite WAL+FTS5 存储引擎`。

### Task M1.2：实现 `internal/store/migrate_v1.go`（V1 无损幂等迁移）
- **Files:** Create `internal/store/migrate_v1.go`, `internal/store/migrate_v1_test.go`
- [ ] **Step 1:** 准备覆盖 `v0.1`～`v1.0` 的 `tasks.json`、`strm_tasks.json`、`openlist.json`、`webdav.json`、`delete_queue.json` 测试样本。
- [ ] **Step 2:** 实现冷备快照 + 幂等导入 + 旧 `delete_queue` 自动标为 `v1_legacy_frozen` + 对账单输出。
- [ ] **Step 3:** 运行 `go test -race ./internal/store/...`，验证二次执行零重复写入、原文件 SHA-256 不变。
- [ ] **Step 4:** 提交 `feat(migrate): 实现 V1 配置无损幂等迁移器`。

### Task M1.3：实现 `internal/bus`（反射 Schema + Dry-Run 票据 + UndoJournal）
- **Files:** Create `internal/bus/registry.go`, `internal/bus/schema.go`, `internal/bus/ticket.go`, `internal/bus/journal.go`, `internal/bus/bus_test.go`
- [ ] **Step 1:** 编写测试用例验证：L2 操作无票据调用必被拒绝且提示先 `dry_run=true`；票据参数哈希被篡改必被拒绝；票据过期必被拒绝；`SUPERVISED` 模式必须人工批准后方可执行；执行后调用 `Rollback` 完整还原状态。
- [ ] **Step 2:** 实现 `OperationSpec[In, Out]` 泛型注册、JSON Schema 反射器、`ApprovalTicket` 与 `UndoJournal`。
- [ ] **Step 3:** 运行 `go test -race ./internal/bus/...`，期望全绿。
- [ ] **Step 4:** 提交 `feat(bus): 实现统一能力总线、两阶段审批票据与撤销账本`。

### Task M1.4：实现 `internal/mcp`（`stdio` + `/mcp` HTTP）与 `internal/api`（自动 REST/SSE）
- **Files:** Create `internal/mcp/server.go`, `internal/mcp/stdio.go`, `internal/mcp/http.go`, `internal/mcp/resources.go`, `internal/mcp/prompts.go`, `internal/api/router.go`, `internal/api/sse.go`, `internal/api/auth.go`, `internal/mcp/mcp_test.go`
- [ ] **Step 1:** 编写 MCP `initialize`、`tools/list`、`tools/call`、`resources/list`、`prompts/list` 端到端契约测试及 REST 同源一致性测试。
- [ ] **Step 2:** 实现双传输 MCP 服务器、6 个摘要型 Resources、4 个 Prompts 与由 `bus` 自动生成的 `/api/v2/*` + `/openapi.json` + SSE。
- [ ] **Step 3:** 运行 `go test -race ./internal/mcp/... ./internal/api/...`，期望全绿。
- [ ] **Step 4:** 提交 `feat(mcp,api): 落地双传输 MCP 服务器与同源 REST/SSE 投影层`。

---

## 里程碑 M2：`StorageSlot` 与高可靠同步备份引擎

### Task M2.1：实现 `StorageDriver` 接口、注册表与断挂保护 `local` 驱动
- **Files:** Create `internal/slots/storage/driver.go`, `internal/slots/storage/local.go`, `internal/slots/storage/local_test.go`
- [ ] **Step 1:** 实现 `Capabilities` 位图、`ConfigSchema()` 与 Linux `mountinfo`/marker 身份校验（断挂立即熔断拒绝写入与删除）。
- [ ] **Step 2:** 运行 `go test -race ./internal/slots/storage/...`。
- [ ] **Step 3:** 提交 `feat(storage): 实现 StorageDriver 契约与带断挂保护的本地驱动`。

### Task M2.2：实现 `openlist` 与 `webdav` 驱动（含动态大文件读超时与断连探测）
- **Files:** Create `internal/slots/storage/openlist.go`, `internal/slots/storage/webdav.go`, `internal/slots/storage/*_test.go`
- [ ] **Step 1:** 用 `httptest.Server` 编写模拟 OpenList（ raw token 无 `Bearer`、分页失败保护、断连确证未落地自动重试）与 WebDAV（同源重定向、`MKCOL`、`MOVE`、`UNCERTAIN_COMMIT` 对账）测试。
- [ ] **Step 2:** 实现流式零内存膨胀上传与动态超时计算（按文件大小 `600s`～`14400s`）。
- [ ] **Step 3:** 运行 `go test -race ./internal/slots/storage/...`。
- [ ] **Step 4:** 提交 `feat(storage): 实现 OpenList 与 WebDAV 流式驱动`。

### Task M2.3：实现 `pan123_open` 与 `guangya_open` 官方 OpenAPI 驱动
- **Files:** Create `internal/slots/storage/pan123_open.go`, `internal/slots/storage/guangya_open.go`, `internal/slots/storage/openapi_test.go`
- [ ] **Step 1:** 按已核验的 `open-api.123pan.com`（`Platform: open_platform`）与 `openapi.guangyapan.com`（`traceparent` + OAuth Token 刷新）契约编写 mock 单元测试（凭据由用户自有应用或配置填入，严禁硬编码第三方 `client_id`）。
- [ ] **Step 2:** 实现列目录、建目录、重命名、移动、删除与 `ResolveDirectURL`。
- [ ] **Step 3:** 运行 `go test -race ./internal/slots/storage/...`。
- [ ] **Step 4:** 提交 `feat(storage): 实现 123 云盘与光鸭云盘官方 OpenAPI 驱动`。

### Task M2.4：实现 `internal/engine/{pool,syncer,verifier}` 并发执行池与可复核延迟清源
- **Files:** Create `internal/engine/pool.go`, `internal/engine/syncer.go`, `internal/engine/verifier.go`, `internal/engine/engine_test.go`
- [ ] **Step 1:** 覆盖故障矩阵测试：A 盘挂死 B 盘照常运行、同轮次单写入者、大文件响应超时标 `NEEDS_RECONCILE`、延迟期源文件被替换导致删除授权失效、远端哈希/大小不符拒绝清源。
- [ ] **Step 2:** 实现并发池熔断、实时文件/速率遥测事件推送与双校验 `verifier`。
- [ ] **Step 3:** 运行 `go test -race ./internal/engine/...`。
- [ ] **Step 4:** 提交 `feat(engine): 实现高可靠流式同步引擎与可复核延迟清源`。

---

## 里程碑 M3：SmartStrm 全量吸收与超越

### Task M3.1：实现增量 `strmgen` 引擎与 9 大 `PipelineMiddleware` 插槽
- **Files:** Create `internal/engine/strmgen.go`, `internal/slots/pipeline/{middleware,dir_mtime,scan_filter,disk_image,name_transform,content_rewrite,sidecar_sync,thumb,safety_gate,task_delay}.go`, `internal/engine/strmgen_test.go`
- [ ] **Step 1:** 编写 TDD 用例验证：目录 `mtime` 未变跳过列举、远端时间戳回写 `utime`、全目录非同名 `tvshow.nfo`/`poster.jpg` 同步且保留本地刮削资产、BDMV 主 `.m2ts` 合并、五重防误删保护。
- [ ] **Step 2:** 实现 6 阶段钩子管线与全部 9 个内置中间件。
- [ ] **Step 3:** 运行 `go test -race ./internal/engine/... ./internal/slots/pipeline/...`。
- [ ] **Step 4:** 提交 `feat(strm): 完整吸收 SmartStrm 增量 STRM 与 9 大加工插槽`。

### Task M3.2：实现 `internal/gateway302` 增强型 302 直链网关与 `:8097` 前置反代
- **Files:** Create `internal/gateway302/server.go`, `internal/gateway302/proxy.go`, `internal/gateway302/gateway_test.go`
- [ ] **Step 1:** 编写并发 Range 请求 Singleflight 合并测试、HMAC 签名过期/篡改拒绝测试、内网免签放行测试及 FileID 模式路由测试。
- [ ] **Step 2:** 实现路径/FileID 双模式 302 转发、TTL 直链缓存与可选 `:8097` 媒体库前置反代（`PlaybackInfo` 异步预热 + WebSocket 透传）。
- [ ] **Step 3:** 运行 `go test -race ./internal/gateway302/...`。
- [ ] **Step 4:** 提交 `feat(gateway): 实现高性能 302 直链网关与媒体库前置反代`。

### Task M3.3：实现 `internal/slots/trigger` 与 `internal/slots/mediaserver` 全链路级联
- **Files:** Create `internal/slots/trigger/{cron,cascade,watcher,webhook}.go`, `internal/slots/mediaserver/{connector,fnos_video,emby}.go`, `internal/slots/trigger/trigger_test.go`
- [ ] **Step 1:** 验证 `BackupCompleted` 事件触发指定 `subpath` 增量 STRM 生成并调用模拟飞牛/Emby 刷新接口；验证 QAS / CloudSaver / CloudDrive2 / MoviePilot Webhook 路径映射。
- [ ] **Step 2:** 实现 `fsnotify` 5s 防抖监听器、错峰 Cron 生成器与受保护的 `emby_delete` 适配器。
- [ ] **Step 3:** 运行 `go test -race ./internal/slots/trigger/... ./internal/slots/mediaserver/...`。
- [ ] **Step 4:** 提交 `feat(trigger,media): 实现内部零延迟级联、Webhook 生态与飞牛/Emby 秒刷`。

---

## 里程碑 M4：影库资产图谱与元数据/批量重命名治理

### Task M4.1：实现 `internal/slots/metadata`（TMDB/Bangumi + 魔法模板引擎）
- **Files:** Create `internal/slots/metadata/{provider,tmdb,bangumi,template}.go`, `internal/slots/metadata/template_test.go`
- [ ] **Step 1:** 覆盖 `{前缀,变量名:补位长度,后缀}` 全部边界用例（如 `{episode:3}` → `001`、`{.,episode_name}` 空值不留孤点）。
- [ ] **Step 2:** 实现 TMDB/Bangumi 识别客户端（支持代理与缓存）及模板渲染器。
- [ ] **Step 3:** 运行 `go test -race ./internal/slots/metadata/...`。
- [ ] **Step 4:** 提交 `feat(metadata): 实现 TMDB/Bangumi 识别与魔法变量模板引擎`。

### Task M4.2：实现 `internal/engine/renamer.go`（事务批量重命名 + 一键撤销）
- **Files:** Create `internal/engine/renamer.go`, `internal/engine/renamer_test.go`
- [ ] **Step 1:** 编写重名冲突检测、`Dry-Run Diff`、部分失败回滚与 `audit_undo` 一键还原测试。
- [ ] **Step 2:** 实现 `magic` / `regex` / `sequence` / `tmdb` 四模式批量重命名事务并接入 `bus` L2 票据机制。
- [ ] **Step 3:** 运行 `go test -race ./internal/engine/...`。
- [ ] **Step 4:** 提交 `feat(renamer): 实现支持事务与一键回滚的批量重命名引擎`。

### Task M4.3：实现 `internal/engine/graph_auditor.go`（缺集/重片/未识别/死链巡检）
- **Files:** Create `internal/engine/graph_auditor.go`, `internal/engine/graph_auditor_test.go`
- [ ] **Step 1:** 构造含缺失第 4 集、同片 1080p+4K 双版本、无效 `.strm` 死链、未匹配 TMDB 目录的测试图谱，验证巡检输出与 MCP Resource `cg://library/*` 摘要格式。
- [ ] **Step 2:** 提交 `feat(library): 实现 MediaAssetGraph 巡检与 AI 摘要视图`。

---

## 里程碑 M5：全新 V2 控制台联调、构建分发与飞牛 NAS 灰度切换

### Task M5.1：实现 4 大核心工作区 Vue 3 视图与 SSE 实时绑定
- **Files:** Create `web/src/views/{PipelinesView,StorageView,DirectLinkRulesView,AssistantView}.vue`, `web/src/stores/app.ts`, `web/src/api/client.ts`
- **范围收敛：** 移除独立 `LibraryView.vue` 海报墙/媒体库页面；飞牛影视 / Emby 刷新联动归入 `DirectLinkRulesView`，网盘内命名整理归入 `StorageView`。
- [ ] **Step 1:** 视图接入 `/api/v2/*` 与 SSE 脉搏流，严格遵循用户最终选定的 V2 原创设计提案与移动端无横向滚动条规范。
- [ ] **Step 2:** 运行 `npm run lint && npm run build && npx playwright test`，确保全部像素几何断言 `PASS`、`0` 控制台报错。
- [ ] **Step 3:** 提交 `feat(web): 完成 V2 四大工作区前端联调并通过像素门禁`。

### Task M5.2：实现 `internal/backup` 热备份与多架构 Docker / `.fpk` 构建流水线
- **Files:** Create `internal/backup/backup.go`, `Dockerfile`, `.github/workflows/v2-build.yml`
- [ ] **Step 1:** 验证 `CGO_ENABLED=0` 交叉编译 `linux/amd64` 与 `linux/arm64` 单二进制（体积 `~20 MB`），镜像体积 `<= 30 MB`。
- [ ] **Step 2:** 提交 `ci(v2): 添加单二进制多架构 Docker 与在线热备份`。

### Task M5.3：飞牛 NAS 并行灰度验收与无缝接管
- [ ] **Step 1:** 在 `192.168.31.160` 临时端口（如 `3603`）启动 V2，导入 V1 配置副本执行 `dry_run` 对账与 302 起播实测。
- [ ] **Step 2:** 通过 Playwright 线上实测并由人工确认后，停用 V1 备份旧数据，切换 `3602` 至 V2 并保留 7 天一键回滚镜像。
- [ ] **Step 3:** 记录上线验收报告并合入发布分支。
