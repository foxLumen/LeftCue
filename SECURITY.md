# Security · 安全报告

Report suspected security problems privately to [harry.ran](mailto:cchr01@proton.me). Include the release version, host OS and deployment mode, expected behavior, observed result, and a minimal **synthetic** case. Do not include credentials, API keys, session logs, personal emails, internal paths, or unredacted screenshots in public issues.

Native LeftCue listens on `127.0.0.1`. Compose publishes to the same loopback address. The container listens on its bridge network and has no application login. Do not use host networking or share that network with untrusted containers. Do not expose or reverse-proxy its port outside your local machine, and protect your data directory, including `leftcue.sqlite`, `leftcue.sqlite.account-key`, and any archived Grok CSV originals.

发现安全问题请先通过邮件私下报告，附带版本、运行环境、预期与实际行为及最小**合成**复现案例。请勿在公开 Issue 中提交密钥、会话日志、真实邮箱、本机路径或未脱敏截图。原生服务监听本机回环地址。Compose 仅向宿主回环地址发布端口。容器在桥接网络内监听且无应用登录保护，请勿启用主机网络或共享给不受信任的容器，请勿将端口转发至局域网或公网，并妥善保管本机数据目录，其中包括数据库、密钥文件与 Grok 原始账单。
