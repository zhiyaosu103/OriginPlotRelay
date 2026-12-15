#requires -Version 7.0
param([string]$Output = (Join-Path (Split-Path $PSScriptRoot) 'release'))
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot
$null = New-Item -ItemType Directory -Path $Output -Force
$id = 'OriginPlotRelay-v11.0.0-windows-amd64'
$folder = Join-Path $Output ($id + '-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path "$folder\bridge_py","$folder\tools","$folder\docs" -Force
Push-Location $repo
try {
    if ((go env GOOS) -ne 'windows' -or (go env GOARCH) -ne 'amd64') {throw 'Build on Windows x64.'}
    go build -trimpath -buildvcs=false -ldflags '-s -w' -o "$folder\origin-mcp.exe" ./cmd/origin-mcp
    if ($LASTEXITCODE) { throw 'Go build failed' }
    Copy-Item -LiteralPath 'tools\OriginStartup.ps1' -Destination "$folder\tools"
    Copy-Item -LiteralPath LICENSE,THIRD_PARTY_NOTICES.md,SECURITY.md,README.md,README.zh-CN.md -Destination $folder
    $null = New-Item -ItemType Directory -Path "$folder\examples\plots","$folder\docs\assets" -Force
    Copy-Item -LiteralPath 'examples\README.md' -Destination "$folder\examples"
    foreach ($example in 'raman','electrochem','stdev','uv-vis') {
        Copy-Item -LiteralPath "examples\$example.csv" -Destination "$folder\examples"
        Copy-Item -LiteralPath "examples\plots\$example.png" -Destination "$folder\examples\plots"
    }
    Copy-Item -LiteralPath 'docs\assets\architecture-light.svg','docs\assets\architecture-dark.svg' -Destination "$folder\docs\assets"
    Copy-Item -Path 'docs\troubleshooting*.md' -Destination "$folder\docs"
    Copy-Item -LiteralPath 'bridge_py\distribution\upstream-LICENSE','bridge_py\distribution\upstream-NOTICE' -Destination $folder
    $hashes = [ordered]@{'origin-mcp.exe'=(Get-FileHash -LiteralPath "$folder\origin-mcp.exe").Hash}
    foreach ($file in 'autostart.py','server.py','operations.py','excel.py','l2.py','native_origin.py','relay_11.c') {
        Copy-Item -LiteralPath "bridge_py\$file" -Destination "$folder\bridge_py"
        $hashes[$file] = (Get-FileHash -LiteralPath "$folder\bridge_py\$file").Hash
    }
    $hashes | ConvertTo-Json | Set-Content "$folder\runtime-sha256.json" -Encoding utf8
    $zip = Join-Path (Split-Path $folder) "$id.zip"
    Compress-Archive -Path "$folder\*" -DestinationPath $zip -Force
    $hash = (Get-FileHash -LiteralPath $zip).Hash
    "$hash  $id.zip" | Set-Content -LiteralPath "$zip.sha256" -Encoding ascii
    [pscustomobject]@{Path=$zip; SHA256=$hash; Stage=$folder}
} finally { Pop-Location }
