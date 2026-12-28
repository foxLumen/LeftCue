# LeftCue

[English](README.md) · **简体中文**

LeftCue 在本机汇总多个 AI 编程助手的用量。按项目、模型、Agent 或计费来源查看**会话数、提问次数、Token 和估算费用**，也可以在账号页查看订阅额度与 API 余额。用量采集只读本地记录，无需代理或修改客户端配置。

[快速开始](#快速开始) · [用量分析](#用量分析) · [支持范围](#支持范围) · [使用指南](guide.zh-CN.md) · [下载发行版](https://github.com/foxLumen/LeftCue/releases/latest)

## 用量分析

下面是一段真实的 30 天用量样本。LeftCue 从中识别出 **495 个会话、2,097 次提问**，共统计 **62,876 笔用量记录**。一次提问可能触发多次模型调用，只有账单的来源也可能缺少提问信息，因此会话和提问均标为「部分覆盖」。

两张用量图保留了每日汇总和各项占比。日期已整体平移，设备名、目录名和本地服务标签已替换。图中金额按公开价折算，**实际扣费以服务商账单为准**。

![30 天用量总览，含会话、提问、Token、缓存命中率及按目录与 Agent 划分的占比](images/usage-overview.png)

### 哪个项目用得最多？

上图中，项目 06 和项目 20 各占约 24% 的 Token。按「工作目录 × Agent」分组后可以看到，项目 20 的用量几乎都来自 Codex，而项目 06 同时用到了 Antigravity 和 Codex。

- **交叉分析**。在工作目录、模型配置、执行 Agent 和计费来源中任选两项，查看组合明细。模型配置保留推理档位与 Fast 标记。选定单个完整配置后，可查看有计时记录的首 Token 等待时间和输出速度。
- **项目历史**。已核实的 Git worktree 可以合并到主目录。项目搬迁或改名后可手动续接历史用量。
- **会话和提问**。同一会话跨时段或模型时，合计只计一次。可识别的子 Agent 和自动任务不计入用户提问。悬停指标或点按明细可查看有足够数据的均值。

### 怎样看费用？

点击「估算费用」查看每日费用曲线，切换人民币或美元。「计价明细」摘要显示有 3 笔未计价，另有部分请求使用均价或参考价。展开后可核对涉及的模型。订阅用量也按公开价折算，便于和 API 用量比较。

下方条形图显示 **Token 占比**。明细表按计费来源（Provider）和执行方（Agent）分组，逐行列出估算费用。缺少计费证据时，来源显示为「未识别」。

![每日估算费用曲线、计价覆盖范围，以及按 Provider 和 Agent 分组的用量和费用明细](images/usage-dimensions.png)

### 订阅额度和 API 余额

账号页单独展示各服务的额度、重置时间、续费日期与余额。支持的服务可拆分现金和赠金，具体字段取决于数据来源。**下图的账号、套餐、额度、日期和金额全部为演示数据**，与上面的用量样本无关。

![演示账号的订阅额度、重置倒计时、人民币和美元余额及赠金有效期](images/accounts-overview.png)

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

在 macOS 或 Linux 上安装 Docker Desktop，或使用 Docker Engine 28+ 和 Compose v2。下载并解压 [v0.2.0 源码包](https://github.com/foxLumen/LeftCue/releases/download/v0.2.0/LeftCue-0.2.0.zip)，进入包含 `leftcue-docker` 的目录。

默认以只读方式挂载已有的[会话目录](guide.zh-CN.md#docker)。容器可读取目录内全部文件，包括对话。启动前用 `./leftcue-docker config` 在本机检查挂载，分享输出前遮盖路径和设备名。只需导入账单时，先执行 `export LEFTCUE_IMPORT_ONLY=1`。

```sh
./leftcue-docker
```

脚本默认拉取 [GHCR 公开镜像](https://github.com/foxLumen/LeftCue/pkgs/container/leftcue)的 `latest` 标签，支持 Linux AMD64 和 ARM64。要固定版本，首次启动及后续操作前设置 `export LEFTCUE_IMAGE=ghcr.io/foxlumen/leftcue:v0.2.0`。

打开 [LeftCue](http://127.0.0.1:18426/)。用 `./leftcue-docker down` 停止并保留数据卷。[更新与本地构建](guide.zh-CN.md#docker)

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
