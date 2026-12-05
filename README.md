# codex-context-panel

Codex Context Monitor tracks token usage from local Codex session logs. Overview shows daily usage and ranks sessions by usage. Both Overview and Current session show cumulative cached input, uncached input, and output. The turn list shows each turn's cache hit rate. Expand a turn to see per-response usage and action labels. The Windows x64 package includes a native Go executable with an embedded React panel. It runs without Go, Node.js, or an API key.

## Install and update on Windows

1. Get the ZIP and its matching `.sha256` file. Run `Get-FileHash -Algorithm SHA256 <path-to-zip>` and compare the result with the checksum file.
2. Extract the ZIP to a permanent directory. Open PowerShell in the extracted directory that contains `.agents` and `plugins` and run the following commands.

   ```powershell
   codex plugin marketplace add .
   codex plugin add codex-context-panel@context-panel-local
   ```

3. Open Codex Context Monitor in a desktop host that supports MCP Apps. Both entry points offer Overview and Current session. The session ranking and picker show the chat title when available and use the thread ID otherwise. Hover over a ranking row's label to see its thread ID. In Current session, choose a session manually. If the host has yet to refresh its plugin list, check a new chat.

To update, close the panel, extract the new version into the same marketplace directory, and run the plugin install command again. The index lives separately from the installation cache. To uninstall, run `codex plugin remove codex-context-panel@context-panel-local`. You can rebuild the index from the original JSONL files after uninstalling.

## Data sources and metrics

- The plugin uses `CODEX_CONTEXT_LOG_ROOT` first, then `CODEX_HOME`, then `.codex` in your home directory. It scans `sessions` and `archived_sessions` under that root for `rollout-*.jsonl` and `rollout-*.jsonl.zst`. If both formats exist for a rollout, it uses the plain JSONL file. Set the log source in the host process environment.
- The plugin reads chat titles from `session_index.jsonl` in the same log root and keeps them in memory.
- The SQLite index lives at `codex-context-panel/usage.sqlite` under your system's user cache directory. Set `CODEX_CONTEXT_DATA` to use a separate index directory. The plugin detects appends with fsnotify and rescans every 30 seconds. It commits events and the last complete line's position in the same transaction.
- Latest request input is a single sample. Estimated context usage uses the effective window for that sample. A missing window displays as `—`. The cache hit rate is weighted by input tokens across responses that report both input and cached counts.
- Project filtering matches any part of the working directory's final name, ignoring case and surrounding spaces. Timestamps use a 24-hour clock, and the panel uses the system time zone for both display and daily filters.
- Recorded responses are counted once per unique response. Older logs that only contain cumulative totals show an opening balance and unassigned usage separately. Select **Include linked subagents** to count records with an explicit parent-child relationship.
- Cumulative snapshots supply a token breakdown when adjacent counters can be reconciled with detailed responses. Any remaining usage appears as Unclassified.
- Response action labels come from assistant replies and tool metadata linked to a response. The index backfills action metadata from readable rollouts on upgrade. Usage from existing indexes remains available when a source log is gone.
- The index stores selected event metadata. Queries return statistics to the current host. Prompts, tool arguments, and output bodies are excluded from the index. The normalized event format and response IDs can be reused for OpenTelemetry.

## Build and verify

On a Windows x64 development machine with Go 1.26.0 or later, Node.js 24, and PowerShell 7, run these commands from the project root.

```powershell
./scripts/package.ps1
go test ./...
node scripts/smoke.mjs dist/market/plugins/codex-context-panel/bin/codex-context-panel.exe
```

The packaging script builds the frontend, then Go embeds the generated HTML in the executable. The ZIP, SHA-256 file, and local marketplace directory are all in `dist`. CI tests on Go 1.26.0 with `GOTOOLCHAIN=local` and builds the Windows executable with GoReleaser. Version tags trigger a draft GitHub Release.

To check the panel interactively, run `node scripts/panel-check.mjs <path-to-installed-executable>` and open the loopback URL it prints. The test host serves two synthetic sessions. In Overview, click **Measure 100 appends** to measure the delay from writing a complete log line to seeing the updated total. Press Ctrl+C to stop the test host.

## Compatibility and verification

| Target | Installation and startup | Panel and session selection |
| --- | --- | --- |
| Windows x64 | Installed from a local marketplace. Codex CLI 0.169.0 App Server started the cached executable and discovered five query tools, two entry-point tools, and two HTML resources. | Rendering, session selection, turn details, and refresh passed in the in-app browser test host. Native navigation for both entry points still needs verification. Session selection is manual. |
| Windows arm64, macOS arm64/amd64, Linux arm64/amd64 | Native installation is pending verification. | Pending verification. |
| WSL2 | Log reading inside the distribution and startup from the Windows host are pending verification. | Pending verification. |

Windows x64 test results from December 2, 2026:

- Tests passed on Go 1.26.0 and 1.27.4. The sample session showed 4,950 tokens, two turns, and three responses. Expanding T1 showed both responses. The latest input was 1,500 tokens, estimated context usage was 18.75%, and the cache hit rate was 66.67%. The second session showed 500 tokens and two responses.
- Fixtures verified cumulative and mixed logs, opening balances, truncated files, partial-line appends, restart and archive replay, parent-child deduplication, and simulated OpenTelemetry response identity.
- With a warm index, two fixture logs, and five initial responses, the visible panel polled the revision once per second. After 100 appends, the global total rose from 5,450 to 5,550. The **95th-percentile display delay was 1,094 ms**. The test host forwarded MCP queries directly.
- Verified installation paths with Chinese characters and spaces, the MCP handshake from the installed executable, read-only queries, restart, and uninstall with an isolated configuration. A clean Windows image without development runtimes, a cross-version upgrade, and native session ID mapping across two chats remain unverified.
