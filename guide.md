# Usage Guide

[Overview](README.md) · [简体中文](guide.zh-CN.md)

## Command-line flags

```sh
./bin/leftcue [flags]
```

| Flag | Purpose |
| --- | --- |
| `-port <port>` | Loopback port on `127.0.0.1` (default `18426`) |
| `-data-dir <dir>` | Custom data directory (default `~/Library/Application Support/LeftCue`) |
| `-account-sync` | Enable on-demand local account, direct API balance, and connected website checks |
| `-no-scan` | Read cached data only; disables file scanning, imports, and live account checks |
| `-grok-dir <dir>` | Optional extra directory for raw Grok usage CSV files |
| `-directory-move-before YYYY-MM-DD <old> <new>` | Merge historical usage before a date when a project directory moved (add `-allow-directory-rename` if renamed) |
| `-confirm-gemini-api <event-id ...>` | Explicitly register externally verified, unmarked Gemini CLI records as Gemini API |

## Usage analysis details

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
