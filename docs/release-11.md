## OriginPlotRelay 11.0.0 for Windows x64

Close Origin and MCP clients, extract the Windows ZIP and run `.\tools\OriginStartup.ps1 -Apply` in PowerShell 7. Use the printed executable path with `["stdio", "--scene", "plot"]` in each client. The installer verifies the runtime files before replacing the shared installation. Verify the ZIP against the attached SHA-256 file.

This is a breaking upgrade. Remove previous Start/Stop Apps and private client copies before installing. Set `ORIGIN_MCP_ALLOWED_ROOTS` to the local directories allowed for imports and exports. Restart applications after changing the setting.

- Origin starts the Bridge and a shared daemon automatically. Clients can start first and recover missing sessions.
- Run `origin-mcp.exe doctor` for separate daemon and Bridge diagnostics.
- Use `run_batch.quick` for CSV XY charts and `export_figure` for existing graphs. PNG, SVG and a whole-project OPJU copy can be written in one request. Existing files are protected by default.
- Verified on OriginPro 2027. See the [English guide](https://github.com/zhiyaosu103/OriginPlotRelay/blob/v11.0.0/README.md) or [中文说明](https://github.com/zhiyaosu103/OriginPlotRelay/blob/v11.0.0/README.zh-CN.md).
