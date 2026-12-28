# Cirro V2（原 CloudGather）

<div align="center">

**面向个人影音库的 Go + SQLite 嵌入式单二进制自动化中枢**

集可视化工作流、SmartStrm 完整 STRM 生成与重命名、MediaWarp 302 播放反代、13 款内置插件与 AI 原生 MCP 能力于一体。

[![Version](https://img.shields.io/badge/version-v2.0.0--beta.5-55B7F5)](https://github.com/XziXmn/CloudGather)
[![License](https://img.shields.io/badge/license-AGPL--3.0-orange)](LICENSE)

</div>

---

## 核心架构

- **后端**：Go 1.26 + SQLite WAL（零 CGO 纯 Go 单二进制），内嵌 `web/dist` 前端静态资源，启动即用。
- **前端**：React + Vite + Tailwind + Radix UI + Tabler Icons，支持 4 套高对比配色（晴空 / 莫兰迪 / 中式 / 暗夜）与桌面、平板、手机三视口自适应，通过 WAI-ARIA 键盘无障碍与 WCAG 2.1 对比度全矩阵实机验收。
- **AI 原生**：内置 MCP 服务端（支持 Stdio 与 Streamable HTTP `/mcp`），开放 **51 项**系统工具与 5 个只读资源，具备 4 级细粒度权限与可撤销审计账本。

## 核心能力

### 1. Workflow v2 可视化工作流引擎
- 以「动作节点 + 挂载规则挂件」自由编排任务（如：`文件同步 → STRM 生成(+元数据下载/STRM重命名) → 自动刷新`）。
- 与 MCP `pipeline_create` / `workflow_schema` 同构，支持 **JSON 导出 / 导入**，方便外部 AI 直接编排工作流。
- 内置**挂载守卫（防掉盘写穿）**、**五重防误删保护**、全局并发槽位限流（`MaxTasks`）及有界并发扫描（`scanConc`）。

### 2. SmartStrm 完整 STRM 生成与重命名
- 支持多种链接模式（`fileid` / `path` / `direct` / 自定义前缀）、目录时间增量检查、BDMV 原盘合并与平铺/目录树输出。
- 内置「STRM 重命名」插件，完整支持中文/纯英文片名缩短、独立词边界保护、年份片名保留、`S00` 特典、多集联播（`S01E01-E02`）、`1x01` 格式、多版本自动消歧以及多语言字幕与 `-poster.jpg` 精准对齐。
- 支持 `strm_rewrite` 批量替换、归属索引重建、以及文件工作台批量重命名（影片匹配 / 模板 / 正则 / 顺序命名）与一键撤销。

### 3. MediaWarp 302 直链转发与多端口播放反代
- **302 直链转发**：支持 HMAC 签名、有效期控制、局域网免签放行（自动识别反代头防绕过）及预跟随最终 CDN 直链。
- **多端口播放反代**：可同时为多台 Emby / Jellyfin / 飞牛影视分配独立反代端口，支持配置签名增量热重载、防转码改写、详情页预热、Infuse ISO 兼容与播放器过滤。
- **二级缓存与动态字幕转码**：海报/图片与字幕内存 + 硬盘 LRU 二级缓存（无锁两阶段淘汰）；SRT/VTT 动态转 ASS（UTF-16 无 BOM 识别与 OOM 防护）。

### 4. 13 款内置插件与健康巡检
- **媒体识别与增强（4 款）**：健康巡检、媒体刮削（TMDB / Bangumi）、刮削补全、元数据汉化。
- **STRM 与同步规则（9 款）**：STRM 内容替换、非法文件名修正、飞牛影视刷新（带防抖）、Infuse ISO 兼容、文件名关键词过滤、STRM 重命名、任务请求延时、高级扫描过滤设置、提取视频封面。

### 5. Webhook 对接
- 兼容 **CloudDrive2**、**MoviePilot**、**Quark-Auto-Save (QAS)**、**CloudSaver**（含预填地址的油猴脚本下载）与高风险 **Emby 删除同步**。
- 支持路径映射、合并等待防抖、延迟执行与在线模拟测试。

### 6. 存储驱动支持
- **本地存储**（含防掉盘标识文件守卫）
- **OpenList**（支持账号密码自动登录与 401 刷新）
- **WebDAV**（流式 XML 大目录解析与 `PROPFIND Depth: 0` 元数据识别）
- **123 云盘**（第三方挂载 / 开发者模式）
- **光鸭云盘**（只读）

---

## 快速开始

### 方式一：Docker Compose（推荐）

```bash
docker compose up -d --build
```

启动后访问 `http://localhost:8086`。默认数据保存在 `./v2-data`，容器内健康检查通过 `cirro healthcheck` 自动探测 `/api/v2/health`。

### 方式二：源码编译单二进制

```bash
# 1. 构建前端
cd web && npm ci && npm run build && cd ..

# 2. 编译零 CGO 嵌入式单二进制
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/cirro ./cmd/cirro

# 3. 启动服务
./bin/cirro serve --addr 127.0.0.1:8086 --data v2-data
```

---

## CLI 子命令与环境变量

| 命令 | 说明 |
| --- | --- |
| `cirro serve [-addr] [-data]` | 启动 Web UI、REST API、Webhook 与 MediaWarp 反代（默认） |
| `cirro mcp [-data]` | 以 Stdio JSON-RPC 模式启动 MCP 服务端 |
| `cirro cli list` | 列出全部已注册的内部总线操作与权限级别 |
| `cirro cli [-data] <op.id> [json]` | 直接以管理员身份调用指定总线操作（如 `cirro cli system.health`） |
| `cirro migrate [-from config] [-data v2-data] [-dry-run]` | 无损事务化迁移 V1 JSON 配置至 SQLite WAL |
| `cirro doctor [-data]` | 自检数据目录可写性、SQLite `quick_check`、`ffmpeg` 可用性与系统状态 |
| `cirro healthcheck [-addr]` | 探测运行中的 `/api/v2/health`（供 Docker `HEALTHCHECK` 使用） |
| `cirro version` | 输出当前版本号 |

环境变量：`CIRRO_ADDR`（默认 `127.0.0.1:8086`）、`CIRRO_DATA`（默认 `v2-data`）。

---

## MCP 接入示例

### Stdio 模式（Claude Desktop / Cursor）

```json
{
  "mcpServers": {
    "cirro": {
      "command": "/path/to/cirro",
      "args": ["mcp", "-data", "/path/to/v2-data"]
    }
  }
}
```

### Streamable HTTP 模式

在「设置 → MCP」创建客户端访问密钥后，向 `http://<host>:8086/mcp` 发送带 `Authorization: Bearer <token>` 的 JSON-RPC 2.0 POST 请求。

---

## 从 V1 迁移

```bash
# 先预览，不写入任何数据
./bin/cirro migrate -from config -data v2-data -dry-run

# 确认无误后执行事务化幂等导入（原 V1 文件不会被修改，历史待删队列默认冻结）
./bin/cirro migrate -from config -data v2-data
```

---

## 许可证与致谢

本项目采用 **GNU Affero General Public License v3.0 (AGPL-3.0)** 开源协议，详见 [LICENSE](LICENSE)。

- 感谢 [AutoFilm](https://github.com/AkimioJR/AutoFilm)（AGPL-3.0）、SmartStrm 与 MediaWarp 社区的设计参考。
- 感谢开源生态提供的 Go、SQLite（`modernc.org/sqlite`）、React、Tailwind CSS、Radix UI 与 Tabler Icons。
