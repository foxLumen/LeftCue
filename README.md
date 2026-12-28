# LeftCue

**English** · [简体中文](README.zh-CN.md)

LeftCue is a **local, read-only dashboard** for multi-agent developers to analyze coding-agent usage and manage AI subscription quotas and API balances in one place.

No proxy, no traffic interception, no agent config rewrites, no Electron shell, and no cloud backend. LeftCue stays **lean, independent, and focused** on two things: deep local usage analysis and unified account resource visibility.

[Quick start](#quick-start) · [Why LeftCue](#why-leftcue) · [Supported sources](#supported-sources) · [Usage guide](guide.md)

![LeftCue usage overview with multi-dimensional filters, trend chart, and composition breakdown](images/usage-overview.png)

All screenshots use synthetic demo data.

## Why LeftCue

Most coding-agent trackers either watch a single tool from the CLI, require routing requests through an invasive proxy gateway, or only show remaining subscription bars in a menu bar. LeftCue takes a different route:

- **Multi-dimensional cross-analysis**: Pick any two axes across **Working Directory × Model Configuration (including reasoning effort and Fast mode) × Executing Agent × Billing Provider**. Switch between hourly/daily/weekly/monthly/quarterly/yearly views, line or bar trends, pie/ring/bar composition charts, cache hit rate, and response performance (TTFT and output TPS).
- **Evidence-based billing attribution**: Decouples *who ran the request* (Agent) from *who paid for it* (subscription vs. API Provider). Handles multi-tool orchestration (such as Orca invoking Codex or Pi), Pi-to-Cursor bridges, Cursor/Grok subscription cutoff boundaries, and CSV receipt deduplication. When logs lack billing evidence, LeftCue labels usage as **Unidentified** rather than guessing.
- **Project & directory history management**: Automatically folds Git worktrees and linked workspaces back into their parent project directory, preserves history across directory moves or renames, and cleanly separates deleted directories and pathless calls.
- **Unified account & resource visibility**: Brings **subscription quotas** (remaining windows, reset countdowns, reset cards, renewal dates) and **API balances** (multi-currency cash, grants, and grant expiry dates) into one local view—refreshed on demand without replacing or modifying native clients.

![Cross-dimensional breakdown by Provider and Agent with daily line trend, bar composition charts, and detail ledger](images/usage-dimensions.png)

![Unified subscription quotas and multi-currency API balances view](images/accounts-overview.png)

## When to choose LeftCue

| Primary need | Consider |
| --- | --- |
| Quick terminal token & cost estimate for one or two CLI agents | Lightweight CLI usage scripts |
| Centralized team routing, rate limiting, and spend caps across API keys | Self-hosted API proxy / LLM gateway |
| Glanceable menu-bar quota meters without historical cross-analysis | Native menu-bar quota widgets |
| **Zero-intrusion local cross-dimensional analysis, exact billing/project attribution, and unified subscription + API resource tracking** | **LeftCue** |

## Supported sources

### Local usage analysis (read-only)

| Source | What LeftCue reads |
| --- | --- |
| **Codex / ChatGPT Work** | Current and archived JSONL / Zstandard session logs, per-turn counts, cache metrics, and timing |
| **Antigravity / Antigravity CLI** | Desktop and CLI usage count toward Antigravity under Google subscription. The original source is retained. |
| **Pi** | Multi-profile local sessions across subscription and API providers |
| **Cursor / Grok Build / Grok Bot** | Deduplicated Pi-bridged records plus optional user-imported Grok/Cursor usage CSVs |
| **DeepSeek Harness** | Standard and compressed session logs distinguishing subscription and API routes |
| **Gemini CLI** | Listed as Gemini. Billing follows message and session markers or explicitly verified API records. |
| **Grok API** | Pi logs and optional local Responses usage JSONL receipts |

### Account quotas & API balances (optional, on-demand)

- **Subscriptions**: ChatGPT (via local Codex login), Google AI (via Antigravity statusLine callback or on-demand CLI check + optional Google Play billing date), Cursor / Grok Premium (via local login or optional isolated website check).
- **API balances**: DeepSeek (direct API balance check, CNY/USD), BigModel / Zhipu (direct account report), and Gemini API (manual billing snapshots or optional linked billing sync).

## Quick start

### Docker Web app (recommended)

On macOS or Linux, install Docker Desktop or Docker Engine 28+ with Compose v2. Open the root of the [master source tree](https://github.com/foxLumen/LeftCue/tree/master). The v0.1.0 archive predates the Docker launcher.

By default the container can read entire [journal folders](guide.md#docker), including conversations. Review the mounts locally with `./leftcue-docker config`. Redact host paths and the device name before sharing its output. To skip these mounts, run `export LEFTCUE_IMPORT_ONLY=1` before starting.

```sh
docker build -t leftcue:local .
LEFTCUE_IMAGE=leftcue:local ./leftcue-docker up -d --pull never
```

Open [LeftCue](http://127.0.0.1:18426/). Stop with `./leftcue-docker down` to keep the data volume. For a release with a public `ghcr.io/foxlumen/leftcue:latest` image, run `./leftcue-docker` directly on Linux AMD64 or ARM64.

### Native deployment (optional)

Use the native Mac build for Keychain, desktop sign-in and website account sync.

Build on macOS 14 or later with Go 1.25+, Node.js 22.12+ (with npm), and Xcode Command Line Tools.

```sh
make build
./bin/leftcue
```

Open [http://127.0.0.1:18426/](http://127.0.0.1:18426/) in your browser. Press `Ctrl+C` to stop the foreground process.

To run as a background service for the current macOS login session (no login item installed) with optional account sync enabled, double-click `LeftCue.command` or run:

```sh
./LeftCue.command start    # start in background
./LeftCue.command status   # check status
./LeftCue.command stop     # stop background service
```

- Foreground `./bin/leftcue` scans local usage files only and makes no outbound account or balance requests. Passing `-account-sync` (which `LeftCue.command` enables automatically) allows on-demand and background read-only quota or API balance checks for configured/connected providers.
- The launcher also enables `-price-sync` for daily public model rates and ECB reference rates. No usage data, credentials or model selection are sent. See [Privacy](PRIVACY.md).
- Pass `-data-dir <path>` to use an isolated data directory, or `-no-scan` to view cached data only.
- The frontend is embedded into `./bin/leftcue`; Node.js is only required at build time.

## Privacy & local boundary

Native LeftCue and the included Compose configuration limit host access to `127.0.0.1` and load no external fonts, CDNs, or analytics. Direct `./bin/leftcue` runs offline against local files, whereas `LeftCue.command` enables `-account-sync` for read-only provider quota and API balance queries. Both the launcher and Docker enable daily requests for public prices and exchange rates by default. SQLite never stores conversation text, prompts, or full API keys. Emails and platform account IDs (plus detected display names) are encrypted locally with AES-256-GCM, manually saved API keys live in the macOS Keychain, and manual aliases/tags and archived Grok CSVs stay plaintext on disk. See [PRIVACY.md](PRIVACY.md) for full details.

## Development

```sh
make build
make test
```

The Go backend embeds the Vue 3 + TypeScript + ECharts dashboard and pure-Go SQLite storage. On macOS, `make build` also compiles the Swift helper for isolated WebKit billing checks and native Keychain prompts.

---

[Usage guide](guide.md) · [Privacy](PRIVACY.md) · [Security](SECURITY.md) · [MIT License](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
