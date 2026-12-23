# Privacy · 数据与隐私边界

## English

LeftCue runs as a local HTTP service whose inbound listener binds only to `127.0.0.1`. All UI assets are embedded into the binary; the dashboard loads no third-party CDN, web fonts, or analytics scripts.

- **Launch modes & outbound network boundary**:
  - Direct launch (`./bin/leftcue`) does **not** enable `-account-sync`: it reads local files only and makes no outbound account or balance requests.
  - Launching via `LeftCue.command` (or passing `-account-sync`) enables account sync: when configured or connected, LeftCue can send on-demand or background read-only requests to the corresponding provider endpoints to refresh subscription quotas or direct API balances.
- **Read-only local collection**: Usage adapters only read known local session logs, metadata, and user-selected CSV/JSONL imports. LeftCue never installs a proxy, injects into running agents, or modifies agent configuration files.
- **Local Grok CSV archives**: Successfully uploaded Grok usage CSVs are saved in full under `<data-dir>/imports/grok/` for later historical backfill. Local Grok CSVs may also be copied there during partial-history scans. These original CSV files are unencrypted and may contain account information, so protect them when copying or backing up the data directory.
- **What stays out of SQLite**: Conversation text, tool payloads, raw prompts, full working directory paths in usage rows, and full API keys are not stored in `leftcue.sqlite`.
- **Encrypted vs. plaintext local account fields**: Automatic account snapshots encrypt emails, display names, and platform account IDs locally using AES-256-GCM with the sibling key file `leftcue.sqlite.account-key` (`0600`). Manually saved account records encrypt emails and platform account IDs, while user-entered aliases, tags, and wallet project labels remain plaintext in `leftcue.sqlite`. Back up the database and key file together when migrating machines.
- **API keys and optional website sync**: Manually saved API keys are stored in the macOS Keychain, never in plaintext files. Selecting an existing local config key stores only a reference. Optional website sync (`-account-sync`) uses an isolated macOS WebKit website data store and only queries sites you explicitly connect.
- **Local trust boundary**: Binding to `127.0.0.1` restricts inbound access to the local machine; the dashboard has no separate login screen. Do not forward or expose its loopback port (`18426`) to a LAN or public network.

[Security reporting](SECURITY.md)

## 简体中文

LeftCue 作为本机 HTTP 服务运行，入站仅监听回环地址 `127.0.0.1`。前端资源已全部内嵌到可执行文件中，看板不加载任何外部 CDN、网络字体或统计脚本。

- **启动方式与出站联网边界**：
  - 直接运行 `./bin/leftcue` 默认**不启用** `-account-sync`，仅扫描本机文件，不发起对外账号额度或余额查询。
  - 双击或运行 `LeftCue.command`（或手动传入 `-account-sync`）会启用账号同步：在满足条件且账号已配置或已连接时，可在前台按需或后台定期向对应服务商发起只读请求，用于刷新订阅额度或直连 API 余额。
- **只读本机采集**：用量适配器仅读取已知的本机日志、元数据和用户主动导入的 CSV / JSONL 文件。不开代理、不做进程注入、不修改任何 Agent 配置文件。
- **Grok 原始账单归档**：成功上传的 Grok 用量 CSV 会完整保存在 `<数据目录>/imports/grok/`，便于日后补齐历史用量。扫描部分历史时也可能将本机 Grok CSV 复制到该目录。原件是未加密的 CSV 文件，可能含账号信息，复制或备份数据目录时请妥善保管。
- **不入库的内容**：会话正文、提示词、工具调用参数、用量明细中的完整目录路径以及完整 API 密钥，均不会保存在 `leftcue.sqlite` 中。
- **本机账号字段的加密与明文范围**：自动采集的账号快照会将邮箱、账号显示名与平台账号 ID 使用 AES-256-GCM 加密存储，密钥保存在同目录的 `leftcue.sqlite.account-key`（权限 `0600`）。手填账号资料会加密邮箱与平台账号 ID，但别名、标签及钱包项目标签仍以明文保存在 `leftcue.sqlite` 中。迁移或备份时需同时保管数据库与密钥文件。
- **密钥与可选官网同步**：手动添加的 API 密钥仅存入 macOS 本机钥匙串，不落盘明文；选用已有本机配置文件中的密钥时仅保存引用。可选官网同步（`-account-sync`）使用独立的 macOS WebKit 站点存储，仅查询用户显式连接的站点。
- **本机信任边界**：监听 `127.0.0.1` 仅限定入站访问范围，服务本身不提供独立登录鉴权，请勿将回环端口（默认 `18426`）转发或暴露到局域网或公网。

[安全报告](SECURITY.md)
