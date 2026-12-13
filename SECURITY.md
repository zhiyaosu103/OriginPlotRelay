# Security Policy

## Trust boundaries and threat model

OriginPlotRelay is designed for **local, single-user Windows workstations**:

- **Loopback only:** Both the Go daemon (`127.0.0.1:8765`, with `Host` and `Origin` checks) and the Origin Bridge TCP listener bind strictly to loopback. Do not expose the daemon port to a LAN or public network.
- **File boundaries:** File imports, exports, and handoff files are restricted to directories listed in `ORIGIN_MCP_ALLOWED_ROOTS` (canonicalized local paths, no UNC shares or symlink escapes). Keep `ORIGIN_MCP_ALLOWED_ROOTS` scoped to a dedicated working directory rather than a drive root or your entire user profile.
- **Process privileges:** `Origin64.exe` runs with your normal Windows user account permissions. Use a disposable or trusted temporary Origin project when testing exploratory native operations (`native_preview` / `native_execute`).
- **Credentials:** `%LOCALAPPDATA%\origin-mcp\bridge.json` stores the per-session Bridge token and lease metadata with an owner-only Windows ACL (`D:P(A;;FA;;;OW)`). Never paste or upload `bridge.json` in issues or logs.

## Before opening a public issue

Please redact the following before posting logs or screenshots:

- Any contents of `bridge.json` (tokens, lease IDs, generation IDs).
- Personal Windows usernames or sensitive local file paths.
- Proprietary or unpublished scientific datasets and `.opju` project files.

## Reporting a vulnerability

If you discover a security vulnerability (such as a path allowlist bypass, LabTalk injection bypass, or loopback/ACL weakness):

1. **Do not** open a public issue with exploit details.
2. Report it privately using GitHub's **Security Advisories** ("Report a vulnerability") on the [OriginPlotRelay repository](https://github.com/zhiyaosu103/OriginPlotRelay/security).
3. Include a minimal reproduction, affected commit or release version, and observed behavior.
