# 进阶使用指南

[首页](README.zh-CN.md) · [English](guide.md)

## 命令行参数

```sh
./bin/leftcue [参数]
```

| 参数 | 说明 |
| --- | --- |
| `-port <端口>` | 仅监听 `127.0.0.1` 的端口（默认 `18426`） |
| `-data-dir <目录>` | 指定独立数据目录（默认 `~/Library/Application Support/LeftCue`） |
| `-account-sync` | 启用按需本机账号、直连 API 余额与已连接官网核对 |
| `-no-scan` | 仅查看本地缓存，停用文件扫描、导入与实时账号查询 |
| `-grok-dir <目录>` | 指定额外的 Grok 原始 CSV 扫描目录 |
| `-directory-move-before YYYY-MM-DD <旧路径> <新路径>` | 登记项目目录搬迁前的历史归属（改名时附加 `-allow-directory-rename`） |
| `-confirm-gemini-api <事件标识 ...>` | 将外部已核实、原日志无计费标记的 Gemini CLI 记录逐笔登记为 Gemini API |

## 用量分析细节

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
