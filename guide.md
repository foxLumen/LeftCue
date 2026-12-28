# Usage Guide

[Overview](README.md) · [简体中文](guide.zh-CN.md)

## Docker

Run `./leftcue-docker` against a local Docker engine. The launcher uses the host time zone, device name and non-root UID/GID. It enables daily pricing and mounts only the following existing, non-symlink folders read-only. The container can read everything under these paths. Review them with `./leftcue-docker config` first.

- Codex — `~/.codex/sessions`, `~/.codex/archived_sessions`
- Pi — `~/.pi/agent/sessions`
- DeepSeek Harness — `~/.dsh/sessions`
- Gemini CLI — `~/.gemini/tmp`
- Antigravity — `~/.gemini/antigravity/conversations`, `~/.gemini/antigravity-cli/conversations`

Click the device name in the header to rename it. Override detection with `TZ=Asia/Shanghai`, `LEFTCUE_DEVICE_NAME=Studio`, or `LEFTCUE_PORT=18426`. Use the same port and `127.0.0.1` in the browser. Set `LEFTCUE_PRICE_SYNC=false` for offline pricing, or `LEFTCUE_IMPORT_ONLY=1` to skip journal mounts. Keep using the launcher for imports. If invoking Compose directly, set `LEFTCUE_USER=UID:GID` to match the original volume owner. Pass overrides on each launch.

Update with `./leftcue-docker pull` followed by `./leftcue-docker up -d`. Set `LEFTCUE_IMAGE` to pin a version. If a prebuilt image is unavailable, build from source with `docker build -t leftcue:local .` and run `LEFTCUE_IMAGE=leftcue:local ./leftcue-docker up -d --pull never`.

`./leftcue-docker down` preserves the database, key and imports under `/data/LeftCue` on the `leftcue_data` volume. Stop before backing up the entire volume. Avoid `-v`, which deletes data. The native database stays separate. Containers have no access to host Keychain, browser sessions, workspace Git files or desktop login databases. Use native deployment for full account refresh, worktree detection and login reuse. Keep the host port bound to loopback. The app has no login barrier. Never enable host networking.

## Command-line flags

```sh
./bin/leftcue [flags]
```

| Flag | Purpose |
| --- | --- |
| `-port <port>` | Loopback port on `127.0.0.1` (default `18426`) |
| `-data-dir <dir>` | Custom data directory (default `~/Library/Application Support/LeftCue`) |
| `-account-sync` | Enable on-demand local account, direct API balance, and connected website checks |
| `-price-sync` | Check public model and FX rates daily. Enabled by the launcher and disabled by `-no-scan` |
| `-no-scan` | Read cached data only; disables file scanning, imports, and live account checks |
| `-grok-dir <dir>` | Optional extra directory for raw Grok usage CSV files |
| `-directory-move-before YYYY-MM-DD <old> <new>` | Merge historical usage before a date when a project directory moved (add `-allow-directory-rename` if renamed) |
| `-confirm-gemini-api <event-id ...>` | Explicitly register externally verified, unmarked Gemini CLI records as Gemini API |

## Usage analysis details

Select the device name to the left of the last update time to rename it or restore the default. An override of up to 64 characters stays in the local database. Reset checks `LEFTCUE_DEVICE_NAME`, the macOS computer name, then the hostname.

- **Sessions and questions** count distinct conversations with a user prompt and the number of user turns. Totals deduplicate sessions across time and models. Identifiable sub-agents and automatic tasks are excluded. Bills with no prompt evidence show a dash. Hover or tap the detail values for averages per question or session. Metered records count only deduplicated positive-token events in the table.
- **Temporary calls** use native usage when available. Text receipts from Codex CLI contribute the reported count to unsplit usage. This count excludes cache reads and has no cost estimate.
- **Estimated cost** uses public vendor or platform prices per request. Select CNY (default) or USD next to the date. Recorded intervals keep their prices. Earlier requests use the latest available matching rate. Coverage excludes unpriced records. Estimates may differ from bills. Select the cost card and expand the breakdown under the chart to see missing prices and estimated routes. For opaque subscription routes, Cursor averages Composer 2.5 and Grok 4.6, while Grok averages Grok 4.6 and 4.7. Each uses standard rates for the request length, with cache writes counted as ordinary input. Reference values use matching Beijing Model Studio rates for local Qwen and historical cache-read rates for Composer 2 and its Fast variant. ChatGPT auto-review is free and consumes no plan quota. Its displayed token value uses GPT-5.4 as an approximation.
- **Incremental collection**: First launch scans the last 7 days and builds hourly rollups in SQLite. Selecting an earlier range (e.g. Last 30 days or All dates) automatically backfills available local logs. Background checks run every 30 minutes after the last scan finishes.
- **Performance metrics (TTFT & TPS)**: Select a single concrete model configuration at the top to unlock TTFT and TPS trend lines. Mixed-model or multi-provider aggregates intentionally hide mean performance to avoid misleading averages.
- **Directory attribution**: Git worktrees and linked workspaces resolve back to their parent repository when verified. Deleted local directories are grouped under **Deleted** without discarding raw events; restoring the directory brings it back on the next refresh.

## Historical billing & CSV / JSONL imports

Open **Account Settings → Grok** to expand:

- **Cursor / Grok attribution**: Set optional cutoff timestamps to separate historical Cursor subscription vs. Grok subscription billing (and Cursor vs. Grok Build client attribution) for previously unidentified records.
- **Usage CSV import**: Import per-request Grok usage CSV exports (up to 64 MiB / 250,000 rows each) or legacy Cursor usage CSV files (up to 8 MiB / 50,000 rows). Overlapping billing entries are deduplicated automatically. Uploaded Grok CSV originals are retained under `<data-dir>/imports/grok/` for later historical backfill and may contain account information. See [Privacy](PRIVACY.md).
- **Local Grok API receipts**: Place usage-only xAI Responses JSONL records in `<data-dir>/imports/grok-api/*.jsonl` (no prompts, outputs, or credentials).

## Account quotas & API balances

- **API keys**: Add keys per provider inside **Account Settings**. Manually entered keys are stored in the macOS Keychain; existing keys detected from local agent configs are referenced without copying secrets into SQLite.
- **Optional website sync**: ChatGPT, Google Play, and Grok billing dates can be synced on demand using an isolated macOS WebKit website store. Ordinary background refreshes never pop up login or Keychain prompts.
- **Optional Antigravity statusLine forwarding**: If you run `agy` with default settings and want passive quota updates during active sessions, start a session with:

```sh
agy --settings '{"statusLine":{"type":"command","enabled":true,"stack_with_default":true,"command":"\"$HOME/Library/Application Support/LeftCue/runtime/leftcue\" --agy-forward"}}'
```

The helper forwards only account hash, tier, quota percentages, and reset timestamps over a user-private Unix socket.
