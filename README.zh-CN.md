# OriginPlotRelay

[English](README.md)

通过 MCP 在 Windows 上操作 OriginPro，导入数据、绘制可编辑的图并导出 PNG。Agent 按需查询操作参数。服务在执行前检查参数、文件访问范围和 Origin 会话。

## 从源码运行

需要 Go 1.27 和内嵌 Python 3.14 的 OriginPro 2027。关闭 Origin，在 PowerShell 中将安装路径改为本机路径，编译并注册一次 Bridge。

```powershell
go build -o origin-mcp.exe ./cmd/origin-mcp
$origin = 'C:\Program Files\OriginLab\Origin2027\Origin64.exe'
.\origin-mcp.exe install-origin-app --origin-exe $origin --app-suffix Relay
```

打开 Origin，在 Apps 中点击 **Origin MCP v2 Bridge Start Relay**。运行以下命令并保持终端打开。

```powershell
.\origin-mcp.exe doctor --ping-origin
$env:ORIGIN_MCP_ALLOWED_ROOTS = (Resolve-Path .\examples).Path
.\origin-mcp.exe daemon
```

在 MCP 客户端添加 stdio 服务，将下方路径换成本机编译出的程序路径。

```json
{
  "mcpServers": {
    "OriginPlotRelay": {
      "command": "C:/tools/OriginPlotRelay/origin-mcp.exe",
      "args": ["daemon", "--scene", "plot"]
    }
  }
}
```

## 试画一张光谱

把下面的路径换成 [raman.csv](examples/raman.csv) 的实际绝对路径。

> 在 Origin 中读入 C:/tools/OriginPlotRelay/examples/raman.csv，第一列作 X，第二列作 Y，画折线图。横轴标为 Raman shift (cm⁻¹)，纵轴标为 Normalized intensity。在同一目录导出 raman.png，保留已有文件。

![MoS₂ 拉曼光谱](examples/plots/raman.png)

## 示例

| 输入数据 | Origin 导出图 | 画法 |
| --- | --- | --- |
| [拉曼](examples/raman.csv) | [单条光谱](examples/plots/raman.png) | 第一列为拉曼位移，第二列为归一化强度 |
| [紫外可见吸收](examples/uv-vis.csv) | [多条光谱](examples/plots/uv-vis.png) | B、C、D 列共用 A 列波长 |
| [电化学](examples/electrochem.csv) | [三组曲线](examples/plots/electrochem.png) | 每两列为一组 XY，保留采集顺序 |
| [电流密度与标准差](examples/stdev.csv) | [纵向误差棒](examples/plots/stdev.png) | 每三列依次为电位、电流密度和电流密度标准差 |

[数据来源和列选择](examples/README.md)。四个工程在 OriginPro 2027 中重新打开后，曲线仍绑定到对应数据列，重新导出的 PNG 与首次导出的图像像素一致。

## Agent 如何操作 Origin

**渐进式披露**。客户端按场景加载工具。上面的 `plot` 配置支持绘图，也能在工作流中导入文件。另有 `core`、`data` 和 `analysis` 场景。画图时读取一次 `origin://contracts/plot/figure_spec`，再调用 `run_batch.figure`。需要查找其他操作时，用 `lookup_contract` 获取参数说明。多步任务可通过 `run_batch.workflow` 一次提交，省去反复截图和点击菜单。

**执行检查**。服务先核对工具、参数和文件范围，再检查 Bridge 会话与所需能力。上面的设置只允许在示例目录导入和导出文件。如果目标文件已存在且未允许覆盖，导出返回 `overwrite_required`。之前创建的图可能仍在工程中。

**结果核对**。需要详情时，用 `inspect_state` 查看状态和图层数据来源。写入时若断开连接，先检查工程，再决定是否重试。数据绑定正确与否可以核对，选列和拟合是否合理仍需使用者判断。

**原生操作**。受支持的探索操作可以预览，执行需在本机单次批准。仅在可信的临时工程中使用。Origin 进程拥有当前用户的文件权限。脚本提案只写入审阅文件。

## 停止与卸载

按 Ctrl+C 停止服务，在 Origin 中点击 **Origin MCP v2 Bridge Stop Relay**。如需卸载，关闭 Origin 后在原终端执行 `./origin-mcp.exe uninstall-origin-app --origin-exe $origin --app-suffix Relay`。

## 开发

运行 `go test ./...` 和 `go vet ./...`。仓库已包含 SQLite 目录。使用新文件名运行 `go run ./cmd/build-catalog -output rebuilt.sqlite` 可离线重建。测试会将重建结果与内嵌目录逐字节比较。

本项目使用了 [Ge-Shun/origin-mcp](https://github.com/Ge-Shun/origin-mcp) 的工具定义、样式元数据、文档索引和 Bridge 资源。详见[第三方说明](THIRD_PARTY_NOTICES.md)。

[MIT 许可证](LICENSE) · [数据许可](examples/README.md)
