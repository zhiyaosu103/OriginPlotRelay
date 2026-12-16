# Security Policy

## Trust boundaries and threat model

OriginPlotRelay is designed for **local, single-user Windows workstations**:

- **Loopback only:** Both the Go daemon (`127.0.0.1:8765`, with `Host` and `Origin` checks) and the Origin Bridge TCP listener bind strictly to loopback. Do not expose the daemon port to a LAN or public network.
- **File access.** By default, on first file use, review or edit the directory in the MCP elicitation form. Access covers that directory and its descendants for this stdio session. Reconnect to change directories. If the form is unavailable or fails with `unexpected end of JSON input`, use `"args": ["stdio", "--scene", "plot", "--workspace-root", "D:/project"]` in a trusted client and reconnect. This grants read/write access to one existing local directory and its descendants on every launch until you remove the flag and reconnect. Drive roots are rejected. Use trusted clients. Each session enforces canonical local paths. Sessions share the open Origin project and OPJU exports include the entire project.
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
