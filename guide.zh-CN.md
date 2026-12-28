# 进阶使用指南

[首页](README.zh-CN.md) · [English](guide.md)

## Docker

`./leftcue-docker` 在本地 Docker 引擎运行预构建 Web 版，默认打开价格同步。它使用宿主机时区和设备名，按当前非 root 用户的 UID 和 GID 运行，只读挂载下列已存在且不是符号链接的目录。容器可读目录内全部文件，首次运行前可用 `./leftcue-docker config` 检查路径。

- Codex — `~/.codex/sessions`, `~/.codex/archived_sessions`
- Pi — `~/.pi/agent/sessions`
- DeepSeek Harness — `~/.dsh/sessions`
- Gemini CLI — `~/.gemini/tmp`
- Antigravity — `~/.gemini/antigravity/conversations`, `~/.gemini/antigravity-cli/conversations`

需要显示其他名称时点击页头设备。若系统检测不准，可设置 `TZ=Asia/Shanghai`、`LEFTCUE_DEVICE_NAME=Studio` 和 `LEFTCUE_PORT=18426`。改端口时浏览器也使用新端口和 `127.0.0.1`。用 `LEFTCUE_PRICE_SYNC=false` 关闭每日联网查价。设置 `LEFTCUE_IMPORT_ONLY=1` 停用日志挂载。导入模式也请使用同一启动脚本。手动执行 Compose 时需设置与首次启动相同的 `LEFTCUE_USER=UID:GID`，以便读取私有卷。环境变量在每次启动时传入。

更新镜像执行 `./leftcue-docker pull` 和 `./leftcue-docker up -d`，可将 `LEFTCUE_IMAGE` 指向指定版本的镜像。镜像不可用时可以在源码目录运行 `docker build -t leftcue:local .`，再执行 `LEFTCUE_IMAGE=leftcue:local ./leftcue-docker up -d --pull never`。

`./leftcue-docker down` 保留 `leftcue_data` 卷及其 `/data/LeftCue` 数据库、密钥文件和账单。备份时先停服务并保存整个卷。不要加 `-v`，它会删除数据。现有原生数据库独立保留。容器不会访问宿主钥匙串、浏览器登录、工作区 Git 文件或桌面应用的登录数据库。完整账号刷新、工作树识别与登录复用请用原生版。服务无独立登录，保持宿主端口绑定回环地址，不使用主机网络。

## 命令行参数

```sh
./bin/leftcue [参数]
```

| 参数 | 说明 |
| --- | --- |
| `-port <端口>` | 仅监听 `127.0.0.1` 的端口（默认 `18426`） |
| `-data-dir <目录>` | 指定独立数据目录（默认 `~/Library/Application Support/LeftCue`） |
| `-account-sync` | 启用按需本机账号、直连 API 余额与已连接官网核对 |
| `-price-sync` | 每天检查一次公开模型价表和汇率。启动器默认开启，`-no-scan` 时关闭 |
| `-no-scan` | 仅查看本地缓存，停用文件扫描、导入与实时账号查询 |
| `-grok-dir <目录>` | 指定额外的 Grok 原始 CSV 扫描目录 |
| `-directory-move-before YYYY-MM-DD <旧路径> <新路径>` | 登记项目目录搬迁前的历史归属（改名时附加 `-allow-directory-rename`） |
| `-confirm-gemini-api <事件标识 ...>` | 将外部已核实、原日志无计费标记的 Gemini CLI 记录逐笔登记为 Gemini API |

## 用量分析细节

点击页头「最近更新」左侧的设备名即可编辑或恢复默认。名称只保存在当前数据库，最长 64 个字符。恢复默认时重新读取设备名，优先使用 `LEFTCUE_DEVICE_NAME`，其次为 macOS 电脑名称及主机名。

- **会话数与提问次数**按用户发起的轮次统计。会话跨模型或时段只在合计中计一次。可识别的子 Agent 和自动任务不算提问。仅含账单的来源可能显示「—」。悬停指标或点按明细可看每会话提问数、每次提问 Token 及两种平均费用。用量记录只在明细统计去重后有 Token 的笔数。
- **临时调用**优先采用执行端的计量。Codex CLI 文本回执的已知数计入未拆分用量，不包含缓存读取，也不估费用。
- **估算费用**按厂商 API 或平台公开单价逐笔折算，默认人民币，日期旁可切换美元。已记录的价格区间按当时价格计算，更早的历史用同模型同档最新可用价回推。缺价时标明覆盖范围，金额仅供参考。点击费用卡，展开趋势图下的「计价明细」查看未计价型号和均价笔数。无法识别实际模型的订阅路由，Cursor 取 Composer 2.5 与 Grok 4.6 的均价，Grok 取 Grok 4.6 与 4.7 的均价。按单笔输入长度选择标准档，缓存写入按普通输入计价。本地 Qwen 按百炼北京同型号折算，旧版 Composer 2 及 Fast 采用历史缓存读取参考价。ChatGPT 登录的自动审批免费且不占额度，页面仅按 GPT-5.4 近似衡量其 Token 价值。
- **增量采集与历史补齐**：首次安装采集最近 7 天并构建 SQLite 小时汇总；在日历选择更早范围（如最近 30 天或全部日期）时自动从可读的本机来源补齐。后台在每轮扫描完成 30 分钟后自动检查新增。
- **响应性能（TTFT / TPS）**：在顶部筛选中明确选定单个完整模型配置后，趋势图可切换查看 TTFT 与输出速度 TPS；混合多个模型或 Provider 时不强行计算均值。
- **工作目录归属**：已核实的 Git worktree 与多工作区会自动合并回主目录；确认已删除的本机目录统一归入「已删除」且保留原始记录，目录恢复后点刷新即可重新单列。

## 历史计费归属与账单导入

在任意页面点击右上角「账号设置 → Grok」，按需展开：

- **Cursor 与 Grok 归属**：按北京时间设置切换分界点，将原先未识别的历史记录分别归属到 Cursor 订阅 / Grok 订阅（以及 Cursor / Grok Build），保存后按请求时间重算，无需重新导入。
- **导入用量账单**：支持导入 Grok 官网逐笔用量 CSV（单文件上限 64 MiB / 25 万行）与旧版 Cursor 用量 CSV（单文件上限 8 MiB / 5 万行），重叠条目自动去重。上传的 Grok CSV 原件保留在 `<数据目录>/imports/grok/` 用于日后补齐历史用量，可能含账号信息，详见 [隐私边界](PRIVACY.md)。
- **本机 API 回执**：可将仅含用量字段的 xAI Responses JSONL 放入 `<数据目录>/imports/grok-api/*.jsonl`（请勿包含提示词、正文或认证信息）。

## 账号额度与 API 余额

- **API Key 管理**：可在「账号设置」按服务商保存多把密钥，手填密钥仅存入 macOS 本机钥匙串；选用本机已有客户端配置文件中的密钥时仅保存引用，不复制明文入库。
- **可选官网同步**：ChatGPT、Google Play 与 Grok 的订阅续费日期可在账号设置中主动连接，使用隔离的 macOS WebKit 站点存储；日常后台检查不弹出登录窗或钥匙串授权窗。
- **可选 Antigravity 状态栏转发**：使用默认状态栏时，可通过以下一次性参数在活跃会话中被动同步额度（退出会话即恢复）：

```sh
agy --settings '{"statusLine":{"type":"command","enabled":true,"stack_with_default":true,"command":"\"$HOME/Library/Application Support/LeftCue/runtime/leftcue\" --agy-forward"}}'
```

转发助手仅通过用户私有 Unix 套接字传递账号摘要、会员等级、额度与重置时刻，不保存原始输入。
