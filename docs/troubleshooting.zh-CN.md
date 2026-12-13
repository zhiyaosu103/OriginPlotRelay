# 故障排查指南

[English](troubleshooting.md) · [返回首页](../README.zh-CN.md)

## 快速自检

排查 MCP 客户端问题前，先在 PowerShell 中直接检测 Origin Bridge 状态：

```powershell
.\origin-mcp.exe status
.\origin-mcp.exe doctor --ping-origin
```

在已验证的 OriginPro 2027 基线上，正常输出会包含 `origin_pid`、`origin_version`、`python_version`、`native_init.loaded: true`、`baseline_verified: true` 以及完整的 `capabilities` 列表。

## 常见错误码与处理方式

### `bridge_unavailable` 或 `lease_expired`

- **原因**：Origin 进程内 Bridge 尚未启动、OriginPro 被弹窗阻塞，或 `%LOCALAPPDATA%\origin-mcp\bridge.json` 中的租约心跳已过期。
- **处理**：
  1. 切回 OriginPro 窗口，关闭所有模态对话框。
  2. 在 Apps 面板点击 **Origin MCP v2 Bridge Start Relay**。
  3. 重新运行 `.\origin-mcp.exe doctor --ping-origin` 确认恢复。

### `bridge_update_required`

- **原因**：当前运行中的 Bridge 未上报该操作所需的能力（例如安装的是旧版 App、`native_origin.c` 编译加载失败，或 Origin 版本低于 `10.4` 未开启 `native_clone_csv`）。
- **处理**：
  1. 运行 `.\origin-mcp.exe doctor --ping-origin`，查看 `native_init` 与 `capabilities` 字段。
  2. 如果你刚用最新源码重新编译了 `origin-mcp.exe`，请先停止 Bridge 并关闭 OriginPro，再卸载并重装 App：
     ```powershell
     .\origin-mcp.exe uninstall-origin-app --origin-exe $origin --app-suffix Relay
     .\origin-mcp.exe install-origin-app --origin-exe $origin --app-suffix Relay
     ```

### `path_denied`

- **原因**：传入路径不是本地绝对路径、属于 UNC 网络共享路径或符号链接逃逸、含非法字符，或不在 `ORIGIN_MCP_ALLOWED_ROOTS` 允许目录内。
- **处理**：
  1. 在启动 `.\origin-mcp.exe daemon` 的**同一个终端**中设置 `ORIGIN_MCP_ALLOWED_ROOTS`（Windows 下多目录用英文分号 `;` 分隔）。
  2. 修改环境变量后重启 `.\origin-mcp.exe daemon`。
  3. 确保 Prompt 或工具调用传入的是允许目录内的本地绝对路径。

### `overwrite_required`

- **原因**：目标 PNG 文件已存在，且导出请求显式设置了 `overwrite: false`。
- **处理**：改用新的输出文件名，或在确认需要替换原文件时明确允许覆写。注意：如果该错误发生在多步工作流的最后一步，前面已创建的工作表或图页仍可能保留在当前 Origin 工程中。

### `outcome_unknown` 或写入中途断开

- **原因**：写操作指令发往 Bridge 后连接超时或意外中断，服务端无法确认 Origin 内部是否已完成变更。
- **处理**：切勿盲目重复提交写入。先调用 `inspect_state`（`scope: "project"` 或 `"windows"`）或直接查看 OriginPro 窗口，确认工程当前状态后再决定继续或清理。

### MCP 客户端提示 `Cannot reach the local Origin MCP daemon`

- **原因**：客户端启动的 stdio 代理（`origin-mcp daemon --scene <场景>`）无法连接到本地 `127.0.0.1:8765`（或你自定义的 `--daemon` 地址）。
- **处理**：确认启动 `.\origin-mcp.exe daemon` 的 PowerShell 窗口仍在运行，且监听端口与客户端配置一致。

### `permission_denied` 或 `permission_expired`（原生探索操作）

- **原因**：受支持的原生探索操作（`native_preview` -> `native_execute`）被拒绝，或超过 90 秒本机确认有效期。
- **处理**：仅在可信临时工程中重新预览并在 90 秒内确认。自定义 Python / LabTalk 脚本永远不会自动执行，只会落盘为 `.review.json` 供人工审阅。

## 非 OriginPro 2027 版本排查

当前仅在 OriginPro 2027（`10.4.x`，内嵌 Python 3.14）上完成过实机验证。其他 OriginPro 版本（`9.8+` 且内嵌 Python `3.10+`）已解除安装与启动锁死，但未做实测，不保证完全兼容。

如果你在其他版本上试用：

1. 先运行 `.\origin-mcp.exe doctor --ping-origin`，查看 `origin_version`、`python_version`、`originpro_version`、`native_init` 和 `compatibility_note`。
2. 若 `native_init.loaded` 为 `false`，说明 `native_origin.c` 在该版本编译失败：基础操作可能仍可用，但原生样式与曲线源列回读能力将不可用。
3. 欢迎隐去本机路径后，通过 [OriginPro 版本兼容性反馈表](../.github/ISSUE_TEMPLATE/origin_compatibility.yml) 提交实测结果。

## 彻底重装 Bridge App

1. 在运行 `origin-mcp.exe daemon` 的终端按 `Ctrl+C` 停止服务。
2. 在 OriginPro 中点击 **Origin MCP v2 Bridge Stop Relay**，然后完全关闭 OriginPro。
3. 重新卸载并注册：
   ```powershell
   .\origin-mcp.exe uninstall-origin-app --origin-exe $origin --app-suffix Relay
   .\origin-mcp.exe install-origin-app --origin-exe $origin --app-suffix Relay
   ```
