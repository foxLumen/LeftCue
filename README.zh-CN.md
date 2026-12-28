# LeftCue

[English](README.md) · **简体中文**

LeftCue 是一款面向多 Coding Agent 用户的**本地只读**用量分析与账号资源看板。

不开代理、不劫持流量、不改现有 Agent 配置，也不依赖 Electron 桌面壳或云端服务。LeftCue 坚持**精简、独立、专注**的路线，只做好两件事：本机深度用量复盘，以及统一账号额度与余额管理。

[快速开始](#快速开始) · [核心优势](#核心优势) · [支持范围](#支持范围) · [进阶使用指南](guide.zh-CN.md)

![LeftCue 用量分析总览：多维度筛选、趋势图与构成拆分](images/usage-overview.png)

本文截图均使用合成演示数据。

## 核心优势

市面上的 AI 用量工具大多分为三类：面向单一工具的 CLI 统计脚本、需要修改 Base URL 的侵入式代理网关，或只看剩余进度的菜单栏小工具。LeftCue 专注于补齐这三者之间的空白：

- **多自由度交叉维度分析**：在 **工作目录 × 完整模型配置（含推理档位与 Fast 标记）× 执行 Agent × 计费 Provider** 之间任意组合两维交叉拆解；支持时/日/周/月/季/年多时间粒度、折线/柱状趋势图、扇形/环形/条形构成图，以及缓存命中率与响应性能（TTFT / 输出 TPS）。
- **精细付费归属（执行方与计费方解耦）**：将「实际执行请求的 Agent」与「实际承担费用的 Provider（订阅 vs API）」彻底分开统计。自动处理 Orca 调起 Codex/Pi、Pi 桥接 Cursor、Cursor 与 Grok 订阅切换分界以及历史 CSV 账单去重；缺少计费证据时如实标为「未识别」，绝不靠猜。
- **项目与工作目录历史管理**：自动将 Git worktree 与多工作区合并回主项目目录，支持目录搬迁或改名后的历史用量续接，并清晰区分已删除目录与无路径调用，让按项目长期复盘不断档。
- **统一账号与资源视图**：将分散在各客户端与官网中的**订阅额度**（周期剩余、重置倒计时、重置卡、续费日）和**多平台 API 余额**（分币种、现金/赠金拆分与有效期）汇总到一个本机页面，按需只读刷新，不修改原客户端登录与配置。

![按 Provider 与 Agent 交叉分析：日粒度折线趋势图、条形构成图与用量明细](images/usage-dimensions.png)

![统一账号资源视图：订阅额度、重置倒计时与多币种 API 余额](images/accounts-overview.png)

## 与同类工具的场景区分

| 主要诉求 | 推荐方向 |
| --- | --- |
| 在终端快速估算一两个 CLI 工具的 Token 与大致开销 | 轻量 CLI 用量脚本 |
| 团队级集中路由、限流、统一 API Key 成本分摊 | 自托管 API 代理 / LLM 网关 |
| 只在菜单栏扫一眼当前剩余额度，不做历史拆解 | 菜单栏额度小工具 |
| **零侵入只读采集、多维度深度复盘、精细付费与项目归属、订阅与 API 资源统一管理** | **LeftCue** |

## 支持范围

### 本机用量分析（只读采集）

| 来源 | 支持方式 |
| --- | --- |
| **Codex / ChatGPT Work** | 读取当前及归档 JSONL / Zstandard 会话日志，支持逐笔用量、缓存与计时 |
| **Antigravity / Antigravity CLI** | 桌面端和 CLI 合并为 Antigravity，保留原始来源，按本机方式归入 Google 订阅 |
| **Pi** | 读取多个本机配置目录会话，自动区分订阅与 API 计费来源 |
| **Cursor / Grok Build / Grok Bot** | 自动去重 Pi 桥接记录，并支持手动导入官网逐笔 Grok / Cursor 用量 CSV |
| **DeepSeek Harness** | 读取普通及压缩会话日志，按记录区分订阅与 API |
| **Gemini CLI** | 计入 Gemini，优先读取消息与会话计费标记，支持登记已核实的 API 记录 |
| **Grok API** | 读取 Pi 日志及可选的本机 Responses 用量 JSONL 回执 |

### 账号额度与 API 余额（可选、按需刷新）

- **订阅额度**：ChatGPT（复用本机 Codex 登录）、Google AI（支持 Antigravity 状态栏回调或按需 CLI 读取 + 可选 Google Play 续费日期）、Cursor / Grok Premium（复用本机登录或可选隔离官网读取）。
- **API 余额**：DeepSeek（直连余额接口，区分 CNY / USD）、智谱开放平台（直连账户报表）、Gemini API（支持手填账单数据或复用 Google 账单会话）。

## 快速开始

### Docker Web 版（推荐）

在 macOS 或 Linux 上安装 Docker Desktop，或使用 Docker Engine 28+ 和 Compose v2。进入 [master 源码](https://github.com/foxLumen/LeftCue/tree/master)根目录。v0.1.0 压缩包尚未包含 Docker 启动脚本。

容器默认只读挂载已有的[会话目录](guide.zh-CN.md#docker)，能读取其中的全部文件，包括对话。请先在本机运行 `./leftcue-docker config` 检查挂载，分享输出前遮盖宿主机路径和设备名。只需导入账单时，先运行 `export LEFTCUE_IMPORT_ONLY=1` 跳过挂载。

```sh
docker build -t leftcue:local .
LEFTCUE_IMAGE=leftcue:local ./leftcue-docker up -d --pull never
```

打开 [LeftCue](http://127.0.0.1:18426/)。执行 `./leftcue-docker down` 停止并保留数据卷。待发行版提供公开镜像 `ghcr.io/foxlumen/leftcue:latest` 后，Linux AMD64 和 ARM64 环境可直接运行 `./leftcue-docker`。

### 原生部署（可选）

需要 macOS 钥匙串、桌面客户端登录和官网账号同步时选择原生方式。

在 macOS 14 及以上环境，准备 Go 1.25+、Node.js 22.12+（含 npm）与 Xcode Command Line Tools：

```sh
make build
./bin/leftcue
```

在浏览器打开 [http://127.0.0.1:18426/](http://127.0.0.1:18426/)，前台按 `Ctrl+C` 停止。

也可以双击 `LeftCue.command`，在当前 macOS 登录会话中以带账号同步的后台模式启动（不会安装系统登录项），或在终端控制：

```sh
./LeftCue.command start    # 后台启动
./LeftCue.command status   # 查看状态
./LeftCue.command stop     # 停止后台服务
```

- 直接运行 `./bin/leftcue` 默认仅扫描本机用量文件，不发起对外账号或余额请求；传入 `-account-sync`（`LeftCue.command` 会默认开启）后，才会按需或后台向已配置/已连接的服务商查询订阅额度与 API 余额。
- 启动器另启用 `-price-sync`，每日更新公开模型价格和欧洲央行汇率。请求不发送用量、凭据或模型选择。详见[数据与隐私](PRIVACY.md)。
- 支持 `-data-dir <目录>` 指定独立数据目录，`-no-scan` 仅查看本地缓存。
- 前端资源已内嵌进单个二进制文件，日常运行无需 Node.js。

## 隐私与本机边界

原生服务和默认 Compose 仅向本机提供访问，地址为 `127.0.0.1`，不加载外部字体、CDN 或统计脚本；直接运行 `./bin/leftcue` 为纯本机扫描，`LeftCue.command` 会启用 `-account-sync` 以只读查询对应服务商的额度与余额。启动器和 Docker 默认每天联网查询公开价表与汇率。SQLite 不保存会话正文、提示词与完整 API 密钥；邮箱与平台账号 ID（以及自动快照的显示名）采用本地 AES-256-GCM 加密，手填 API 密钥仅存入 macOS 本机钥匙串，手填别名/标签与归档的 Grok CSV 原件以明文保存在本机。详见 [PRIVACY.md](PRIVACY.md)。

## 开发与测试

```sh
make build
make test
```

后端采用 Go + 纯 Go SQLite 并内嵌 Vue 3 + TypeScript + ECharts 前端；macOS 构建同时编译 Swift 本机助手，用于隔离的 WebKit 官网读取与系统钥匙串授权提示。

---

[进阶使用指南](guide.zh-CN.md) · [隐私边界](PRIVACY.md) · [安全报告](SECURITY.md) · [MIT 许可证](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.md)
