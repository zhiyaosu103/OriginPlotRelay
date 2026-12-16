# OriginPlotRelay

[![Windows CI](https://github.com/zhiyaosu103/OriginPlotRelay/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/zhiyaosu103/OriginPlotRelay/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform: Windows x64](https://img.shields.io/badge/Platform-Windows%20x64-0078D6.svg)](#兼容性与基线说明)
[![Baseline: OriginPro 2027](https://img.shields.io/badge/Baseline-OriginPro%202027-C2410C.svg)](#兼容性与基线说明)
[![Protocol: MCP](https://img.shields.io/badge/Protocol-MCP%20(stdio)-0F766E.svg)](#系统架构)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8.svg)](go.mod)

[English](README.md) · [故障排查](docs/troubleshooting.zh-CN.md) · [安全说明](SECURITY.md)

OriginPlotRelay 通过 Model Context Protocol (MCP) 在 Windows 上连接客户端与 OriginPro，用于导入本地 CSV/Excel 数据、绘制可继续编辑的原生科研图、执行有界分析并导出 PNG、SVG 和 OPJU 工程副本。独立的 Go 控制平面会在向 Origin 进程内 Bridge 下发任何指令前，逐层核验参数、文件目录边界、覆写策略与实时会话状态。

## 系统架构

每个 stdio 会话独立提供一组工具并校验工作区权限。Origin 启动进程内 Bridge 和本地 daemon，由 daemon 协调多个会话对工程的写入。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-light.svg">
    <img src="docs/assets/architecture-light.svg" alt="OriginPlotRelay 系统架构图：展示 MCP Host 与按需 SQLite 目录、Go 四层放行门禁控制平面，以及 OriginPro 进程内 Bridge 与源列回读闭环" width="1200">
  </picture>
</p>

## 兼容性与基线说明

- **已验证基线**：Windows x64、**OriginPro 2027**（`10.400131`，内嵌 Python 3.14，`originpro` 1.1.15）与 Go 1.27。仓库内置的 SQLite 目录（[origin-2027.sqlite](catalog/data/origin-2027.sqlite)）及样式元数据均采自该基线环境。
- **其他版本 OriginPro**：安装与 Bridge 启动**不写死为 OriginPro 2027**。安装器最低面向 Origin `9.8+`（OriginPro 2021 及以上），Bridge 要求 `Origin64.exe` 进程内嵌 Python `3.10+`。但因作者本地仅安装 OriginPro 2027，没有其他版本的测试机器，**其余 OriginPro 版本未经实测，不做兼容性保证**。
- **运行时自检**：执行 `origin-mcp doctor --ping-origin` 时，基线环境会返回 `baseline_verified: true`；其他版本不会阻断启动，但会返回 `compatibility_note` 提示。Data Connector 克隆导入能力（`native_clone_csv`）在 Origin `10.4+` 上开放。欢迎在其他版本实测后通过[版本兼容性反馈表](.github/ISSUE_TEMPLATE/origin_compatibility.yml)提交记录。

## 安装与更新

本项目仅提供源码。在 Windows x64 上安装 Go 1.27、Git 和 PowerShell 7。关闭 Origin 和 MCP 客户端。首次升级到 11 版时，先卸载旧 Start、Stop App 并清理各客户端的独立安装。

默认情况下，首次文件操作时，客户端通过 MCP 表单请求确认本地工作目录。检查或修改路径后提交。授权限当前 stdio 会话及该目录的子目录。切换目录需要重新连接 MCP。未授权时拒绝文件访问。

如果客户端不支持表单或报 `unexpected end of JSON input`，可在可信客户端中设置 `"args": ["stdio", "--scene", "plot", "--workspace-root", "D:/project"]` 并重连。请将示例路径替换为一个已存在的本地项目目录，不能使用盘符根目录。每次启动都会自动授予该目录及子目录的读写权限。删除参数并重连即可恢复表单确认。

首次安装时，在 PowerShell 7 中执行以下命令。更新时，在已有仓库中执行 `git pull --ff-only`，然后重新编译并运行安装脚本。省略 `-Apply` 可预览安装。

```powershell
git clone https://github.com/zhiyaosu103/OriginPlotRelay.git
Set-Location OriginPlotRelay
go build -trimpath -o origin-mcp.exe ./cmd/origin-mcp
if ($LASTEXITCODE) { throw "Go build failed" }
.\tools\OriginStartup.ps1 -Apply
```

安装脚本会备份 Origin.ini 并注册启动事件。打开 Origin 后自动启动 Bridge 和监听 127.0.0.1:8765 的 daemon。先打开客户端也能列出工具。当前提供服务的 Origin 进程退出时，daemon 随之退出。若还有其他 Origin 实例，会自动接管。

把脚本输出的 `Exe` 绝对路径填入每个 MCP 客户端。

```json
{
  "mcpServers": {
    "OriginPlotRelay": {
      "command": "C:/Users/USERNAME/AppData/Local/OriginPlotRelay/runtime/origin-mcp.exe",
      "args": ["stdio", "--scene", "plot"]
    }
  }
}
```

场景可选 `core`、`data`、`plot`、`analysis`。重连后请重新获取工程引用。若写入结果不明，先检查工程。

## 一次调用绘图并导出

把下面的参数传给 `run_batch`，可直接用 CSV 前两列画折线图，无需预先查询契约。列号从 0 开始，可选 `x`、`y`、`x_title` 和 `y_title`。加上与 `quick` 同级的 `"dry_run": true` 可以先校验。

```json
{
  "quick": {
    "csv": "C:/plots/raman.csv",
    "kind": "line",
    "paths": ["C:/plots/raman.png", "C:/plots/raman.svg", "C:/plots/raman.opju"],
    "width": 1600,
    "dpi": 300
  }
}
```

已有图可直接调用 `export_figure`，例如 `{"graph_name":"Graph1","paths":["C:/plots/figure.svg"]}`。仅导出 OPJU 时可省略图名。OPJU 包含当前整个工程，包括其他工作表和图页，不会改变当前保存路径。宽度和 DPI 仅用于 PNG。每种格式最多一个路径，默认不覆盖。执行中断时先检查回执中已生成的文件。

用 `origin-mcp.exe doctor` 检查 daemon 和 Bridge。通过 MCP 调用 `inspect_state` 的 `health` 查看本会话授权目录数量。

## 试画一张光谱

将下方路径替换为你本机 [raman.csv](examples/raman.csv) 的绝对路径：

> 在 Origin 中读入 C:/tools/OriginPlotRelay/examples/raman.csv，第一列作 X，第二列作 Y，画折线图。横轴标为 Raman shift (cm⁻¹)，纵轴标为 Normalized intensity。在同一目录导出 raman.png，保留已有文件。

<details>
<summary>查看真实回执结构与覆写门禁拦截示例</summary>

绘图工作流完成后，控制平面会返回精简回执，包含会话状态句柄、写入前后窗口变更摘要（`diff`）及导出 PNG 质检信息（以下图像指标取自仓库中的 `examples/plots/raman.png`）：

```json
{
  "status": "completed",
  "completed_count": 3,
  "uri": "origin://state/h_01...",
  "diff": {
    "coverage": "complete",
    "added": 2,
    "changed": 0,
    "removed": 0,
    "windows": ["wks:Book1", "graph:Graph1"]
  },
  "summary": {
    "figure": { "layers": 1, "plots": 1 }
  },
  "artifact": {
    "format": "png",
    "width": 2400,
    "height": 1701,
    "size_bytes": 37288,
    "dpi": 300,
    "sha256": "bbc28b5c399db2fe6b11d13227d3d69762c199ee497373395795d38707cceeaf"
  }
}
```

当目标路径已存在且未显式允许覆写（`overwrite: false`）时，第 2 层门禁会在调用 Origin 之前直接拒绝并返回下一步建议：

```json
{
  "error": {
    "code": "overwrite_required",
    "message": "The target already exists and overwrite is false.",
    "recoverable": false,
    "next_actions": ["choose a new filename or explicitly allow overwrite"],
    "contract": "origin://contracts/plot/export_graph"
  }
}
```

</details>

## 示例图集

以下四张图均由 OriginPro 基于公开科研数据集直接生成。我们在 OriginPro 2027 中重新打开全部四个工程，核对每条曲线仍绑定至原始工作表数据列，并重新导出 PNG，像素与首次导出完全一致。数据来源、许可与列映射详见 [examples/README.md](examples/README.md)。

| [MoS₂ 拉曼光谱](examples/raman.csv) | [原位紫外-可见吸收（三组电位）](examples/uv-vis.csv) |
| :---: | :---: |
| ![MoS₂ 拉曼光谱](examples/plots/raman.png) | ![原位紫外-可见吸收光谱](examples/plots/uv-vis.png) |
| A 列为拉曼位移，B 列为归一化强度 | B、C、D 列共用 A 列波长 |

| [电化学循环伏安（pH 12.2–14.0）](examples/electrochem.csv) | [电流密度与纵向标准差误差棒](examples/stdev.csv) |
| :---: | :---: |
| ![电化学循环伏安曲线](examples/plots/electrochem.png) | ![电流密度与标准差误差棒图](examples/plots/stdev.png) |
| 每两列为一组 XY，完整保留回扫采集顺序 | 每三列依次为电位、电流密度与标准差 |

## 场景与能力速览

每个场景默认提供 4 个基础工具（`lookup_contract`、`inspect_state`、`run_batch`、`inspect_visual`），并按场景增量加载对应动作，单个会话保持在 4 到 7 个工具以内：

| 场景 | 增量工具 | 适用任务 |
| --- | --- | --- |
| `core` | *（仅 4 个基础工具）* | Bridge 健康检查、工程状态快照、契约与文档检索、批量工作流 |
| `data` | `import_ref`、`transform_ref`、`matrix_io` | 本地 CSV/Excel 导入、工作簿克隆导入（`10.4+`）、条件筛选、有界工作表与矩阵读写 |
| `plot` | `compile_figure`、`plot_quick`、`export_figure` | 声明式 `FigureSpec` 预检编译（dry-run）、多步成图工作流、快速 XY 绘图、受控 PNG 导出 |
| `analysis` | `run_analysis`、`run_script`、`manage_task` | 线性拟合、非线性拟合（含 `ShirleyVoigt` 分峰）、寻峰、安全 LabTalk 标量查询、受控异步任务 |

## Agent 如何安全地操作 Origin

- **渐进式披露**：客户端按场景加载工具，避免一次性塞入过多定义。出图时只需读取一次 `origin://contracts/plot/figure_spec` 并提交 `run_batch.figure`；遇到其他操作时再调用 `lookup_contract` 按需查询可执行路由、参数 Schema、样式或官方文档。
- **四层放行门禁**：所有请求进入 Origin 前由 Go 控制平面依次把关：(1) 场景路由、严格 JSON Schema、规模上限与 LabTalk 注入字符拦截；(2) 工作区目录规范化校验与显式覆写控制；(3) 受 Windows ACL 保护的 `bridge.json` 租约心跳、PID 与实时能力集校验；(4) 受支持的原生探索操作需先经 `native_preview` 生成摘要，再由本机人工在 90 秒内单次确认。自定义 Python 或 LabTalk 脚本永不自动执行，只落盘 `.review.json` 供人工审阅。
- **结果核对与回读**：写操作前后自动对比窗口快照（`pkg/diff`），导出 PNG 自动检查分辨率、DPI、边缘裁剪与 SHA-256（`pkg/qa`），并由 Origin C 原生回读曲线绑定的 `source_range`。若写入中途断开，请先调用 `inspect_state` 检查工程再决定是否重试。回读可确认数据列绑定正确，但选列与拟合模型的科学合理性仍需研究者自行判断。

## 与 Ge-Shun/origin-mcp 的关系

本项目复用了 [Ge-Shun/origin-mcp](https://github.com/Ge-Shun/origin-mcp) 的工具定义、样式元数据、文档索引及 Bridge 图标与声明（详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)）。在此基础上，OriginPlotRelay 新增了前后端分离的 Go 控制平面与按场景 stdio 会话、内置 SQLite 目录的渐进式契约披露、四层执行门禁（参数、路径/覆写、会话租约、原生操作人工确认）、声明式批量成图编译以及 Origin C 曲线源列回读验证。

## 停用与故障排查

若要停用，关闭客户端和 Origin 后运行 `.\tools\OriginStartup.ps1 -Disable -Apply`，移除客户端配置。卸载时再删除 `%LOCALAPPDATA%\OriginPlotRelay\runtime`。

常见错误码（`bridge_unavailable`、`path_denied`、`overwrite_required`、`bridge_update_required`、非 2027 版本排查或写入中断恢复）请查阅 [docs/troubleshooting.zh-CN.md](docs/troubleshooting.zh-CN.md)。

## 开发与测试

在无需安装 OriginPro 的环境下即可运行 Go 单元测试与静态检查：

```powershell
go test -count=1 ./...
go vet ./...
```

仓库已内嵌 SQLite 目录（[catalog/data/origin-2027.sqlite](catalog/data/origin-2027.sqlite)）。如需离线重建，请使用新文件名运行 `go run ./cmd/build-catalog -output rebuilt.sqlite`，目录测试会将重建产物与内置文件逐字节比对。

[MIT 许可证](LICENSE) · [数据许可](examples/README.md) · [第三方说明](THIRD_PARTY_NOTICES.md)
