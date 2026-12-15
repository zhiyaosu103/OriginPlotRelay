# 故障排查指南

[English](troubleshooting.md) · [返回首页](../README.zh-CN.md)

## 快速自检

排查 MCP 客户端问题前，先在 PowerShell 中直接检测 Origin Bridge 状态：

```powershell
.\origin-mcp.exe doctor
.\origin-mcp.exe doctor --ping-origin
```

在已验证的 OriginPro 2027 基线上，正常输出会包含 `origin_pid`、`origin_version`、`python_version`、`native_init.loaded: true`、`baseline_verified: true` 以及完整的 `capabilities` 列表。

## 常见错误码与处理方式

### `bridge_unavailable` 或 `lease_expired`

打开 Origin，关闭阻塞的对话框，检查 `%LOCALAPPDATA%\OriginPlotRelay\runtime\startup.log`。确认用户文件夹中 `Origin.ini` 的 `[Config]` 有一条 `OgsN=OriginPlotRelay`，N 为数字。启动事件参见 [OriginLab 文档](https://docs.originlab.com/labtalk/guide/on-starting-origin/)。带 `-rs` 的脚本实例不接管日常会话。

### `bridge_update_required`

检查 `doctor --ping-origin` 的 `native_init` 和能力列表。更新时关闭 Origin、所有客户端和 daemon，用同一份源码重新编译并在原位置执行安装脚本。

### `path_denied`

将用户环境变量 `ORIGIN_MCP_ALLOWED_ROOTS` 设为允许的本地工作目录，多个目录用分号分隔。退出客户端、Origin 及常驻 daemon，重新启动以加载新值。

### `overwrite_required`

- **原因**：目标 PNG 文件已存在，且导出请求显式设置了 `overwrite: false`。
- **处理**：改用新的输出文件名，或在确认需要替换原文件时明确允许覆写。注意：如果该错误发生在多步工作流的最后一步，前面已创建的工作表或图页仍可能保留在当前 Origin 工程中。

### `outcome_unknown` 或写入中途断开

- **原因**：写操作指令发往 Bridge 后连接超时或意外中断，服务端无法确认 Origin 内部是否已完成变更。
- **处理**：切勿盲目重复提交写入。先调用 `inspect_state`（`scope: "project"` 或 `"windows"`）或直接查看 OriginPro 窗口，确认工程当前状态后再决定继续或清理。

### MCP 客户端提示 `Cannot reach the local Origin MCP daemon`
检查各客户端的命令是否均指向安装脚本输出的同一程序，参数应为 `stdio --scene plot`。核对 8765 的监听进程和安装路径。若端口已被其他程序占用，服务不会替换它。

### `permission_denied` 或 `permission_expired`（原生探索操作）

- **原因**：受支持的原生探索操作（`native_preview` -> `native_execute`）被拒绝，或超过 90 秒本机确认有效期。
- **处理**：仅在可信临时工程中重新预览并在 90 秒内确认。自定义 Python / LabTalk 脚本永远不会自动执行，只会落盘为 `.review.json` 供人工审阅。

## 非 OriginPro 2027 版本排查

当前仅在 OriginPro 2027（`10.4.x`，内嵌 Python 3.14）上完成过实机验证。其他 OriginPro 版本（`9.8+` 且内嵌 Python `3.10+`）已解除安装与启动锁死，但未做实测，不保证完全兼容。

如果你在其他版本上试用：

1. 先运行 `.\origin-mcp.exe doctor --ping-origin`，查看 `origin_version`、`python_version`、`originpro_version`、`native_init` 和 `compatibility_note`。
2. 若 `native_init.loaded` 为 `false`，说明 `relay_11.c` 在该版本编译失败：基础操作可能仍可用，但原生样式与曲线源列回读能力将不可用。
3. 欢迎隐去本机路径后，通过 [OriginPro 版本兼容性反馈表](../.github/ISSUE_TEMPLATE/origin_compatibility.yml) 提交实测结果。
