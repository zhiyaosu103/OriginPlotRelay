# OriginPlotRelay

[![Windows CI](https://github.com/zhiyaosu103/OriginPlotRelay/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/zhiyaosu103/OriginPlotRelay/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform: Windows x64](https://img.shields.io/badge/Platform-Windows%20x64-0078D6.svg)](#compatibility-and-baseline)
[![Baseline: OriginPro 2027](https://img.shields.io/badge/Baseline-OriginPro%202027-C2410C.svg)](#compatibility-and-baseline)
[![Protocol: MCP](https://img.shields.io/badge/Protocol-MCP%20(stdio%20%2B%20HTTP)-0F766E.svg)](#architecture)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8.svg)](go.mod)

[简体中文](README.zh-CN.md) · [Troubleshooting](docs/troubleshooting.md) · [Security](SECURITY.md)

OriginPlotRelay connects a Model Context Protocol (MCP) client to OriginPro on Windows. Your agent imports local CSV or Excel files, builds editable OriginPro graphs, runs bounded analyses, and exports PNG and SVG figures and editable OPJU project copies. A standalone Go control plane checks arguments, file boundaries, overwrite flags, and the live Origin session before sending any command to Origin's in-process Bridge.

## Architecture

OriginPlotRelay separates the MCP control plane (`origin-mcp daemon`) from the in-process OriginPro Bridge (`bridge_py` running inside `Origin64.exe`). Clients connect through a lightweight stdio proxy scoped to one scene, look up contracts on demand from a bundled SQLite catalog, and pass through four fail-closed execution gates before Origin executes a write.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-light.svg">
    <img src="docs/assets/architecture-light.svg" alt="OriginPlotRelay architecture diagram showing three separated processes: MCP Host with progressive SQLite catalog, Go control plane with 4-layer fail-closed execution gate, and OriginPro in-process Bridge with native readback" width="1200">
  </picture>
</p>

## Compatibility and baseline

- **Verified baseline:** Windows x64, **OriginPro 2027** (`10.400131`, embedded Python 3.14, `originpro` 1.1.15), and Go 1.27. The bundled SQLite catalog ([origin-2027.sqlite](catalog/data/origin-2027.sqlite)) and style metadata were captured on this environment.
- **Other OriginPro versions:** Installation and Bridge startup do not lock you to OriginPro 2027. The installer targets Origin `9.8+` (OriginPro 2021 and newer) and the Bridge requires embedded Python `3.10+` running in-process inside `Origin64.exe`. Because the maintainer only has OriginPro 2027 installed locally, **other OriginPro versions are untested and come with no compatibility guarantee**.
- **Runtime check:** Running `origin-mcp doctor --ping-origin` reports `baseline_verified: true` on the tested OriginPro 2027 baseline and returns a non-blocking `compatibility_note` on other versions. The Data Connector clone capability (`native_clone_csv`) is enabled on Origin `10.4+`. If you test another OriginPro release, please share the result via the [compatibility report form](.github/ISSUE_TEMPLATE/origin_compatibility.yml).

## Installation and updates

Download the Windows x64 ZIP from [GitHub Releases](https://github.com/zhiyaosu103/OriginPlotRelay/releases/latest), check the supplied SHA-256 digest and extract it. Close Origin and MCP clients. When migrating to v11, remove previous Start and Stop Apps and client-specific installations. All clients share one runtime.

Set the user variable `ORIGIN_MCP_ALLOWED_ROOTS` to your working directories, separated by semicolons. File access is denied by default. Restart clients, Origin and the daemon after changing this setting.

Run the following command in PowerShell 7. Omit `-Apply` to preview. The installer verifies files and updates the runtime in place. For source builds, first use Go 1.27 to run `go build -trimpath -o origin-mcp.exe ./cmd/origin-mcp`.

```powershell
.\tools\OriginStartup.ps1 -Apply
```

The script registers a startup event in the user’s `Origin.ini` and backs up the file before changing it. Opening Origin starts the Bridge on the UI thread and a background daemon on `127.0.0.1:8765`. A client opened first can start the same daemon and list tools. Open Origin to work with a project. When several instances run, the first one to acquire the lock serves requests.

Use the absolute `Exe` path printed by the script for every MCP client.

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

Available scenes are `core`, `data`, `plot`, and `analysis`. Origin checks the daemon about every 10 seconds. The proxy can renew expired sessions. Refresh project references after reconnecting and inspect the project before retrying any write whose outcome is unknown.

## Plot and export in one call

Pass this to `run_batch` for an XY plot of the first two CSV columns. No contract lookup is needed. Optional fields include zero-based `x` and `y`, plus `x_title` and `y_title`. Add `"dry_run": true` alongside `quick` to validate first.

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

For an existing graph call `export_figure` with `{"graph_name":"Graph1","paths":["C:/plots/figure.svg"]}`. Omit the name for OPJU alone. OPJU copies the entire open project including unrelated sheets and graphs, preserving the original save path. Width and DPI apply only to PNG. Specify at most one path per format. Overwriting is off by default. After an interruption, inspect the receipt for completed outputs.

Run the installed `origin-mcp.exe doctor` to check the daemon, Bridge and number of allowed directories. Use `doctor --ping-origin` for a direct Origin runtime check.

## Try a spectrum

Replace the file path below with the absolute path to [raman.csv](examples/raman.csv) on your machine:

> Plot the second column of C:/tools/OriginPlotRelay/examples/raman.csv against the first as a line in Origin. Label the axes Raman shift (cm⁻¹) and Normalized intensity. Export raman.png in the same folder without overwriting existing files.

<details>
<summary>Sample receipt and overwrite-gate rejection (actual response shapes)</summary>

After executing a figure workflow, the daemon returns a compact receipt with a session state URI, pre/post window diff summary, and PNG artifact inspection (`examples/plots/raman.png` metadata shown below):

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

If the agent tries to export to an existing file with `overwrite: false`, Layer 2 rejects the request before calling Origin:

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

## Example gallery

All four figures below were produced in OriginPro from public scientific datasets. After reopening each `.opju` project in OriginPro 2027, we verified that every curve remained bound to its source worksheet columns and re-exported each graph; the re-exported PNG pixels matched the original exports. See [examples/README.md](examples/README.md) for dataset citations, licenses, and column selections.

| [MoS₂ Raman spectrum](examples/raman.csv) | [In situ UV–Vis absorption (3 potentials)](examples/uv-vis.csv) |
| :---: | :---: |
| ![MoS₂ Raman spectrum](examples/plots/raman.png) | ![In situ UV–Vis absorption spectra](examples/plots/uv-vis.png) |
| Raman shift in A, normalized intensity in B | Columns B, C, and D share wavelength in A |

| [Electrochemistry CV sweeps (pH 12.2–14.0)](examples/electrochem.csv) | [Current density with vertical error bars](examples/stdev.csv) |
| :---: | :---: |
| ![Electrochemistry cyclic voltammetry sweeps](examples/plots/electrochem.png) | ![Current density with standard deviation error bars](examples/plots/stdev.png) |
| Three XY pairs preserving acquisition order for the return sweep | Triplets of potential, current density, and vertical SD |

## Scenes and capabilities

Every scene exposes 4 shared tools (`lookup_contract`, `inspect_state`, `run_batch`, `inspect_visual`) plus scene-specific actions so clients stay within 4 to 7 tools per session:

| Scene | Extra tools | Typical tasks |
| --- | --- | --- |
| `core` | *(shared 4 only)* | Bridge health checks, project snapshots, catalog lookups, and batch workflows |
| `data` | `import_ref`, `transform_ref`, `matrix_io` | Local CSV/Excel import, workbook clone import (`10.4+`), row filtering, bounded worksheet/matrix writes |
| `plot` | `compile_figure`, `plot_quick`, `export_figure` | Declarative `FigureSpec` dry-run compilation, multi-step figure workflows, quick XY plots, guarded PNG export |
| `analysis` | `run_analysis`, `run_script`, `manage_task` | Linear fit, nonlinear fit (including `ShirleyVoigt` peak groups), peak finding, safe scalar LabTalk queries, queued tasks |

## How the agent works with Origin

- **Progressive disclosure:** Rather than loading every Origin operation upfront, the client loads one scene. For figures, it reads `origin://contracts/plot/figure_spec` once and calls `run_batch.figure`. For other actions, it calls `lookup_contract` to retrieve executable routes, schemas, styles, or Origin documentation on demand.
- **Four-layer execution gate:** Before any command reaches Origin, the Go daemon checks (1) scene routing, strict JSON Schema, size limits, and LabTalk injection characters; (2) canonical paths inside `ORIGIN_MCP_ALLOWED_ROOTS` and explicit overwrite flags; (3) the owner-ACL `bridge.json` lease, PID, and live Bridge capabilities; and (4) for supported exploratory native operations, a `native_preview` SHA-256 digest plus one-time local confirmation (90 s expiry). Custom Python or LabTalk proposals never execute automatically and are saved as `.review.json` files for manual review.
- **Verification and readback:** Writes capture pre/post window snapshots (`pkg/diff`), exported PNGs run through dimension/DPI/clipping/SHA-256 checks (`pkg/qa`), and Origin C reads back exact curve `source_range` bindings. If a write disconnects mid-flight, call `inspect_state` before retrying. Readback confirms column bindings, while scientific choices such as column selection and fit models remain yours.

## Relation to Ge-Shun/origin-mcp

OriginPlotRelay reuses tool definitions, style metadata, documentation references, and Bridge icons/notices from [Ge-Shun/origin-mcp](https://github.com/Ge-Shun/origin-mcp) (see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)). On top of those assets, OriginPlotRelay introduces a separated Go control-plane daemon with scene-based stdio proxying, progressive contract disclosure from a bundled SQLite catalog, a four-layer execution gate (schema, path allowlist, lease/capability, and local native-operation approval), declarative batch figure compilation, and native Origin C source-column readback.

## Disable and troubleshoot

The daemon stays up when Origin exits. To disable startup, close clients and Origin, run `.\tools\OriginStartup.ps1 -Disable -Apply`, remove the client entries and stop the daemon from this installation. To uninstall, then delete `%LOCALAPPDATA%\OriginPlotRelay\runtime`.

For common errors (`bridge_unavailable`, `path_denied`, `overwrite_required`, `bridge_update_required`, non-2027 OriginPro behavior, or interrupted writes), see [docs/troubleshooting.md](docs/troubleshooting.md).

## Development

Run the Go unit tests and static checks (no OriginPro installation required for non-integration tests):

```powershell
go test -count=1 ./...
go vet ./...
```

The SQLite catalog is bundled in [catalog/data/origin-2027.sqlite](catalog/data/origin-2027.sqlite). To regenerate it offline from the included sources, run `go run ./cmd/build-catalog -output rebuilt.sqlite` with a new output filename. The catalog tests compare regenerated bytes against the bundled file.

[MIT License](LICENSE) · [Data licenses](examples/README.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)
