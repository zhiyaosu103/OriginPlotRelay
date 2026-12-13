# Troubleshooting

[简体中文](troubleshooting.zh-CN.md) · [Back to README](../README.md)

## Quick health check

Before debugging an MCP client, verify the Origin Bridge directly from PowerShell:

```powershell
.\origin-mcp.exe status
.\origin-mcp.exe doctor --ping-origin
```

A healthy OriginPro 2027 baseline reports `origin_pid`, `origin_version`, `python_version`, `native_init.loaded: true`, `baseline_verified: true`, and a populated `capabilities` list.

## Common error codes

### `bridge_unavailable` or `lease_expired`

- **Cause:** The in-process Bridge is not running, OriginPro is blocked by an open modal dialog, or the lease heartbeat in `%LOCALAPPDATA%\origin-mcp\bridge.json` is stale.
- **Fix:**
  1. Bring OriginPro to the foreground and dismiss any modal dialogs.
  2. Click **Origin MCP v2 Bridge Start Relay** in the Apps gallery.
  3. Re-run `.\origin-mcp.exe doctor --ping-origin`.

### `bridge_update_required`

- **Cause:** The running Origin Bridge does not advertise a capability required by the requested action (for example, an older App build is installed, `native_origin.c` failed to load, or an Origin version below `10.4` does not enable `native_clone_csv`).
- **Fix:**
  1. Inspect `native_init` and `capabilities` in `.\origin-mcp.exe doctor --ping-origin`.
  2. If you rebuilt `origin-mcp.exe` from newer source, stop the Bridge, close OriginPro, uninstall and reinstall the Apps:
     ```powershell
     .\origin-mcp.exe uninstall-origin-app --origin-exe $origin --app-suffix Relay
     .\origin-mcp.exe install-origin-app --origin-exe $origin --app-suffix Relay
     ```

### `path_denied`

- **Cause:** The file path is not an absolute local path, uses a UNC share or symlink escaping the allowed root, contains disallowed characters, or sits outside `ORIGIN_MCP_ALLOWED_ROOTS`.
- **Fix:**
  1. Set `ORIGIN_MCP_ALLOWED_ROOTS` in the same terminal session that runs `.\origin-mcp.exe daemon` (semicolon-separated on Windows for multiple directories).
  2. Restart `.\origin-mcp.exe daemon` after changing `ORIGIN_MCP_ALLOWED_ROOTS`.
  3. Pass local absolute paths inside those directories.

### `overwrite_required`

- **Cause:** The target PNG already exists and the export call passed `overwrite: false`.
- **Fix:** Choose a new output filename, or explicitly ask the agent to allow overwrite if replacing the file is intentional. Note that earlier steps in a multi-step workflow (such as creating a worksheet or graph page) may remain in the Origin project even if export is stopped.

### `outcome_unknown` or connection dropped mid-write

- **Cause:** The TCP call to the Bridge timed out or disconnected after a mutating command was sent.
- **Fix:** Do not blindly retry a write. Call `inspect_state` (scope `project` or `windows`) or check the OriginPro window directly first to see what was already created, then decide whether to continue or clean up.

### `Cannot reach the local Origin MCP daemon` (in MCP client)

- **Cause:** The stdio proxy (`origin-mcp daemon --scene <name>`) cannot connect to `127.0.0.1:8765` (or your custom `--daemon` address).
- **Fix:** Make sure `.\origin-mcp.exe daemon` is running in a PowerShell window and listening on the same loopback address and port configured in your MCP client.

### `permission_denied` or `permission_expired` (native exploratory actions)

- **Cause:** A supported exploratory native operation (`native_preview` -> `native_execute`) was declined or exceeded its 90-second local approval window.
- **Fix:** Re-run preview and approve within 90 seconds only in a trusted temporary project. Remember that arbitrary Python or LabTalk scripts are never auto-executed; they are written to `.review.json` for manual inspection.

## Non-2027 OriginPro versions

OriginPro 2027 (`10.4.x`, embedded Python 3.14) is the only version tested on real hardware. Other OriginPro versions (`9.8+` with embedded Python `3.10+`) are unlocked for installation and startup, but are untested and unguaranteed.

If you run another OriginPro release:

1. Check `.\origin-mcp.exe doctor --ping-origin` to inspect `origin_version`, `python_version`, `originpro_version`, `native_init`, and `compatibility_note`.
2. If `native_init.loaded` is `false`, Origin C compilation of `native_origin.c` failed on that Origin release; basic operations may still work, while native styling and source-column readback capabilities will be unavailable.
3. Share your environment output (with local paths redacted) in a [Compatibility Report](../.github/ISSUE_TEMPLATE/origin_compatibility.yml).

## Clean reinstall

1. Stop `origin-mcp.exe daemon` with `Ctrl+C`.
2. Click **Origin MCP v2 Bridge Stop Relay** inside OriginPro, then close OriginPro completely.
3. Run:
   ```powershell
   .\origin-mcp.exe uninstall-origin-app --origin-exe $origin --app-suffix Relay
   .\origin-mcp.exe install-origin-app --origin-exe $origin --app-suffix Relay
   ```
