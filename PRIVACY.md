# Privacy · 数据与隐私边界

## English

Native LeftCue listens on `127.0.0.1`. Docker Compose publishes only on that host address. The image listens on its container network. Keep other containers off that network and never use host networking. All UI assets are embedded into the binary; the dashboard loads no third-party CDN, web fonts, or analytics scripts.

- **Launch modes & outbound network boundary**:
  - Docker uses a dedicated volume, with daily price checks enabled and live account checks disabled by default. The launcher mounts existing [journal directories](guide.md#docker) read-only. The container can read **all** files in each mounted folder, including conversations. Inspect mounts with `./leftcue-docker config`. Use `LEFTCUE_IMPORT_ONLY=1` to mount none. Keep the data volume private to LeftCue. Never share the Docker socket, your full home directory or credentials.
  - Direct launch (`./bin/leftcue`) does **not** enable `-account-sync`: it reads local files only and makes no outbound account or balance requests.
  - Launching via `LeftCue.command` (or passing `-account-sync`) enables account sync: when configured or connected, LeftCue can send on-demand or background read-only requests to the corresponding provider endpoints to refresh subscription quotas or direct API balances.
  - The launcher separately enables `-price-sync`. It makes daily anonymous GET requests to fixed public rate documents for OpenAI, Google AI Studio, Grok, Grok Build, Anthropic, Alibaba Cloud Model Studio, DeepSeek, BigModel, Z.ai and the European Central Bank. These sites can see the network address. No API keys, usage data, model selections or local paths are sent. `-no-scan` disables these requests.
- **Read-only local collection**: Usage adapters only read known local session logs, metadata, and user-selected CSV/JSONL imports. LeftCue never installs a proxy, injects into running agents, or modifies agent configuration files.
- **Caller evidence** can come from Codex thread history and Antigravity tool results. LeftCue checks matching commands and their output locally, including comparing Pi prompts in memory. It retains usage, hashed identifiers and verified caller metadata. Raw commands, prompts and outputs stay out of the usage database. Default Docker mounts omit the Codex thread databases.
- **Local Grok CSV archives**: Successfully uploaded Grok usage CSVs are saved in full under `<data-dir>/imports/grok/` for later historical backfill. Local Grok CSVs may also be copied there during partial-history scans. These original CSV files are unencrypted and may contain account information, so protect them when copying or backing up the data directory.
- **Device name** — The dashboard shows the machine name by default. It may contain your real name. Rename or hide it before sharing screenshots. A custom name is stored locally in plaintext and leaves the system name unchanged. The random device ID stays in the database and is never returned to the browser.
- **What stays out of SQLite**: Conversation text, tool payloads, raw prompts, full working directory paths in usage rows, and full API keys are not stored in `leftcue.sqlite`.
- **Encrypted vs. plaintext local account fields**: Automatic account snapshots encrypt emails, display names, and platform account IDs locally using AES-256-GCM with the sibling key file `leftcue.sqlite.account-key` (`0600`). Manually saved account records encrypt emails and platform account IDs, while user-entered aliases, tags, and wallet project labels remain plaintext in `leftcue.sqlite`. Back up the database and key file together when migrating machines.
- **API keys and optional website sync**: Manually saved API keys are stored in the macOS Keychain, never in plaintext files. Selecting an existing local config key stores only a reference. Optional website sync (`-account-sync`) uses an isolated macOS WebKit website data store and only queries sites you explicitly connect.
- **Local trust boundary**: Binding to `127.0.0.1` restricts inbound access to the local machine; the dashboard has no separate login screen. Do not forward or expose its loopback port (`18426`) to a LAN or public network.

[Security reporting](SECURITY.md)

## 简体中文

原生服务仅监听回环地址 `127.0.0.1`。Compose 仅向该宿主机地址发布端口。镜像在容器网络内监听，勿使用主机网络或与不受信任的服务共享网络。前端资源已全部内嵌到可执行文件中，看板不加载任何外部 CDN、网络字体或统计脚本。

- **启动方式与出站联网边界**：
  - Docker 使用独立数据卷，默认每天更新价格，不启用实时账号查询。启动脚本只读挂载已有的[日志目录](guide.zh-CN.md#docker)。容器能读取挂载目录中的**全部文件**，可能包含对话。用 `./leftcue-docker config` 核对路径，设置 `LEFTCUE_IMPORT_ONLY=1` 可关闭日志挂载。不要与其他容器共享数据卷，不要挂载 Docker 套接字、整个用户目录或凭据。
  - 直接运行 `./bin/leftcue` 默认**不启用** `-account-sync`，仅扫描本机文件，不发起对外账号额度或余额查询。
  - 双击或运行 `LeftCue.command`（或手动传入 `-account-sync`）会启用账号同步：在满足条件且账号已配置或已连接时，可在前台按需或后台定期向对应服务商发起只读请求，用于刷新订阅额度或直连 API 余额。
  - 启动器还会独立启用 `-price-sync`，每天匿名读取 OpenAI、Google AI Studio、Grok、Grok Build、Anthropic、阿里云百炼、DeepSeek、智谱、Z.ai 与欧洲央行的公开价表和汇率。站点会看到网络地址。访问固定网址，不发送密钥、用量、模型选择或本机路径。`-no-scan` 停用这些请求。
- **只读本机采集**：用量适配器仅读取已知的本机日志、元数据和用户主动导入的 CSV / JSONL 文件。不开代理、不做进程注入、不修改任何 Agent 配置文件。
- **跨产品调用**可使用 Codex 线程历史和 Antigravity 工具结果核对命令与回执。核对 Pi 的提示词仅在内存中进行。只保留计量、标识摘要与可确认的调用信息，原始命令、提示词和输出不写入用量库。默认 Docker 挂载不含 Codex 线程数据库。
- **Grok 原始账单归档**：成功上传的 Grok 用量 CSV 会完整保存在 `<数据目录>/imports/grok/`，便于日后补齐历史用量。扫描部分历史时也可能将本机 Grok CSV 复制到该目录。原件是未加密的 CSV 文件，可能含账号信息，复制或备份数据目录时请妥善保管。
- **设备名**默认使用本机名称，可能含真实姓名。分享截图前请改名或遮盖。自定义名称以明文保存在本机，改名不会修改系统设置。设备来源标识随机生成，仅保存在当前数据库，不返回给浏览器。
- **不入库的内容**：会话正文、提示词、工具调用参数、用量明细中的完整目录路径以及完整 API 密钥，均不会保存在 `leftcue.sqlite` 中。
- **本机账号字段的加密与明文范围**：自动采集的账号快照会将邮箱、账号显示名与平台账号 ID 使用 AES-256-GCM 加密存储，密钥保存在同目录的 `leftcue.sqlite.account-key`（权限 `0600`）。手填账号资料会加密邮箱与平台账号 ID，但别名、标签及钱包项目标签仍以明文保存在 `leftcue.sqlite` 中。迁移或备份时需同时保管数据库与密钥文件。
- **密钥与可选官网同步**：手动添加的 API 密钥仅存入 macOS 本机钥匙串，不落盘明文；选用已有本机配置文件中的密钥时仅保存引用。可选官网同步（`-account-sync`）使用独立的 macOS WebKit 站点存储，仅查询用户显式连接的站点。
- **本机信任边界**：监听 `127.0.0.1` 仅限定入站访问范围，服务本身不提供独立登录鉴权，请勿将回环端口（默认 `18426`）转发或暴露到局域网或公网。

[安全报告](SECURITY.md)
