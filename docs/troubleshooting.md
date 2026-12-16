# Troubleshooting

[简体中文](troubleshooting.zh-CN.md) · [Back to README](../README.md)

## Quick health check

Before debugging an MCP client, verify the Origin Bridge directly from PowerShell:

```powershell
.\origin-mcp.exe doctor
.\origin-mcp.exe doctor --ping-origin
```

A healthy OriginPro 2027 baseline reports `origin_pid`, `origin_version`, `python_version`, `native_init.loaded: true`, `baseline_verified: true`, and a populated `capabilities` list.

## Common error codes

### `bridge_unavailable` or `lease_expired`

Open Origin, dismiss blocking dialogs and check `%LOCALAPPDATA%\OriginPlotRelay\runtime\startup.log`. Verify that `[Config]` in the user’s `Origin.ini` contains a single `OgsN=OriginPlotRelay` entry with a numeric N. See [OriginLab startup events](https://docs.originlab.com/labtalk/guide/on-starting-origin/). Scripted launches with `-rs` skip the desktop hook.

### `bridge_update_required`

Check `native_init` and capabilities in `doctor --ping-origin`. Close Origin and clients, rebuild and run the installation script from the same checkout to update in place.

### `path_denied`

By default, on first file use, review or edit the directory in the MCP elicitation form. Access covers that directory and its descendants for this stdio session. Reconnect to change directories. If the form is unavailable or fails with `unexpected end of JSON input`, use `"args": ["stdio", "--scene", "plot", "--workspace-root", "D:/project"]` in a trusted client and reconnect. This grants read/write access to one existing local directory and its descendants on every launch until you remove the flag and reconnect. Drive roots are rejected.

### `overwrite_required`

- **Cause:** The target PNG already exists and the export call passed `overwrite: false`.
- **Fix:** Choose a new output filename, or explicitly ask the agent to allow overwrite if replacing the file is intentional. Note that earlier steps in a multi-step workflow (such as creating a worksheet or graph page) may remain in the Origin project even if export is stopped.

### `outcome_unknown` or connection dropped mid-write

- **Cause:** The TCP call to the Bridge timed out or disconnected after a mutating command was sent.
- **Fix:** Do not blindly retry a write. Call `inspect_state` (scope `project` or `windows`) or check the OriginPro window directly first to see what was already created, then decide whether to continue or clean up.

### `origin_unavailable` (in MCP client)
Check that every client uses the same installed program with `stdio --scene plot`. Verify the executable path of the listener on port 8765. Startup leaves occupied ports alone.

### `permission_denied` or `permission_expired` (native exploratory actions)

- **Cause:** A supported exploratory native operation (`native_preview` -> `native_execute`) was declined or exceeded its 90-second local approval window.
- **Fix:** Re-run preview and approve within 90 seconds only in a trusted temporary project. Remember that arbitrary Python or LabTalk scripts are never auto-executed; they are written to `.review.json` for manual inspection.

## Non-2027 OriginPro versions

OriginPro 2027 (`10.4.x`, embedded Python 3.14) is the only version tested on real hardware. Other OriginPro versions (`9.8+` with embedded Python `3.10+`) are unlocked for installation and startup, but are untested and unguaranteed.

If you run another OriginPro release:

1. Check `.\origin-mcp.exe doctor --ping-origin` to inspect `origin_version`, `python_version`, `originpro_version`, `native_init`, and `compatibility_note`.
2. If `native_init.loaded` is `false`, Origin C compilation of `relay_11.c` failed on that Origin release; basic operations may still work, while native styling and source-column readback capabilities will be unavailable.
3. Share your environment output (with local paths redacted) in a [Compatibility Report](../.github/ISSUE_TEMPLATE/origin_compatibility.yml).
