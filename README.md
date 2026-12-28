# LeftCue

**English** · [简体中文](README.zh-CN.md)

LeftCue is a local dashboard for AI coding agents. Track **sessions, questions, tokens and estimated costs** by project, model, agent or billing provider. Check subscription quotas and API balances on a separate account page. Usage collection reads local records without a proxy or changes to your agent settings.

[Quick start](#quick-start) · [Usage analysis](#usage-analysis) · [Supported sources](#supported-sources) · [Usage guide](guide.md) · [Latest release](https://github.com/foxLumen/LeftCue/releases/latest)

## Usage analysis

In this real 30-day sample, LeftCue identified **495 sessions and 2,097 user questions** alongside **62,876 metered records**. One question can trigger several model calls. Some billing records have no corresponding prompt data, so the dashboard marks session and question counts as partial.

The screenshots show the Simplified Chinese interface. Both usage charts preserve daily totals and shares. Dates have been shifted together, and the device name, directory names and local service label have been replaced. **Costs use public rates. Check your provider’s bill for actual charges.**

![Daily token usage over 30 days, session and question counts, cache hit rate, and shares by directory and agent](images/usage-overview.png)

### Which projects used the most tokens?

Projects 06 and 20 each account for about 24% of the tokens. Grouping by directory and agent shows that nearly all of Project 20’s tokens came from Codex, while Project 06 used both Antigravity and Codex.

- **Compare two dimensions.** Pair any two of working directory, model configuration, executing agent and billing provider. Model configurations retain reasoning effort and Fast mode. Select a single configuration to see time to first token and output speed where timing data exists.
- **Follow a project over time.** Group verified Git worktrees under the main directory and reconnect usage history after a move or rename.
- **Count user activity.** A session that spans time buckets or models counts once in the total. Identifiable subagents and automated tasks are excluded from user questions. Hover over a metric or tap a detail value to see averages where coverage allows.

### How much would that usage cost?

Select **Estimated cost** to plot daily estimates in CNY or USD. The pricing summary shows three unpriced records and identifies how many used average or reference rates. Expand it to check the models involved. LeftCue applies public rates to subscription usage too, so you can compare it with API usage.

The bars below the trend show **token shares**. The table lists estimated costs by billing provider and executing agent. If the records do not establish who billed a request, LeftCue marks the provider as unidentified.

![Daily cost estimates, pricing coverage, and a breakdown of sessions, questions, tokens and estimated costs by provider and agent](images/usage-dimensions.png)

### Subscription quotas and API balances

The account page shows quota resets, renewal dates and balances. Where the provider supplies a breakdown, you can see paid credits and grants separately. **All accounts, plans, quotas, dates and balances below are fictional** and independent of the usage sample above.

![Demo accounts showing subscription limits, reset timers, balances in CNY and USD, and grant expiry dates](images/accounts-overview.png)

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

On macOS or Linux, install Docker Desktop or Docker Engine 28+ with Compose v2. Extract the [v0.2.0 source archive](https://github.com/foxLumen/LeftCue/releases/download/v0.2.0/LeftCue-0.2.0.zip) and open the directory containing `leftcue-docker`.

The default read-only mounts give the container access to entire [journal folders](guide.md#docker), including conversations. Inspect the mounts locally with `./leftcue-docker config`. Redact host paths and the device name before sharing its output. For imports only, run `export LEFTCUE_IMPORT_ONLY=1` first.

```sh
./leftcue-docker
```

The launcher defaults to the [public GHCR image](https://github.com/foxLumen/LeftCue/pkgs/container/leftcue) tagged `latest` for Linux AMD64 and ARM64. To pin the release, set `export LEFTCUE_IMAGE=ghcr.io/foxlumen/leftcue:v0.2.0` before the first launch and subsequent commands.

Open [LeftCue](http://127.0.0.1:18426/). Stop with `./leftcue-docker down` to keep the data volume. See [updates and local builds](guide.md#docker).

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
