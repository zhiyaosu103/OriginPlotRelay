#requires -Version 7.0
# Run from a checkout with a matching, freshly built origin-mcp.exe.
[CmdletBinding()]
param(
    [string]$UserFiles = (Join-Path ([Environment]::GetFolderPath('MyDocuments')) 'OriginLab\User Files'),
    [switch]$Disable,
    [switch]$Apply
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot
$ini = (Resolve-Path -LiteralPath (Join-Path $UserFiles 'Origin.ini')).Path
$eventFile = Join-Path $UserFiles 'OriginPlotRelay.ogs'
$Runtime = Join-Path $env:LOCALAPPDATA 'OriginPlotRelay\runtime'
$exe = Join-Path $Runtime 'origin-mcp.exe'
$marker = '// Managed by OriginPlotRelay OriginStartup.ps1'
if ((Test-Path -LiteralPath $eventFile) -and (Get-Content -LiteralPath $eventFile -TotalCount 1) -ne $marker) {
    throw "Unmanaged event handler at $eventFile"
}
$bytes = [IO.File]::ReadAllBytes($ini)
# Keep the BOM and all unrelated bytes, including legacy ANSI text.
$encoding = if ($bytes[0] -eq 255 -and $bytes[1] -eq 254) {
    [Text.Encoding]::Unicode
} elseif ($bytes[0] -eq 254 -and $bytes[1] -eq 255) {
    [Text.Encoding]::BigEndianUnicode
} else { [Text.Encoding]::GetEncoding(28591) }
$content = $encoding.GetString($bytes)
$section = [regex]::Match($content, '(?im)^(?:\uFEFF|\xEF\xBB\xBF)?\[Config\][ \t]*\r?\n')
if (!$section.Success) { throw "Missing [Config] in $ini" }
$start = $section.Index + $section.Length
$body = ($content.Substring($start) -split '(?m)^\[',2)[0]
$owned = '(?im)^[ \t]*Ogs\d+[ \t]*=[ \t]*OriginPlotRelay[ \t]*(?:\r?\n|$)'
$updated = $content
if ($Disable) {
    $updated = $content.Remove($start,$body.Length).Insert($start,($body -replace $owned,''))
} elseif ($body -notmatch $owned) {
    $slot = 1
    while ($body -match "(?im)^[ \t]*Ogs$slot[ \t]*=") { $slot++ }
    $updated = $content.Insert($start, "Ogs$slot=OriginPlotRelay" + [regex]::Match($section.Value, '\r?\n').Value)
}
$changed = $updated -cne $content
$backup = $null
$base = Split-Path $Runtime
$names = @('origin-mcp.exe','autostart.py','server.py','operations.py','excel.py','l2.py','native_origin.py','relay_11.c')
$hashes = [ordered]@{}
$files = @{}
$update = $false
$script = $marker + [Environment]::NewLine + '[AfterCompileSystem]' + [Environment]::NewLine +
    'run -pyf "' + $Runtime + '\autostart.py";' + [Environment]::NewLine
$hookChange = if ($Disable) { Test-Path -LiteralPath $eventFile } else {
    !(Test-Path -LiteralPath $eventFile) -or [IO.File]::ReadAllText($eventFile) -cne $script
}
if (!$Disable) {
    if ($Runtime -match '["%$;\r\n]') { throw 'Unsupported LabTalk path characters' }
    $manifest = Join-Path $repo 'runtime-sha256.json'
    if (Test-Path -LiteralPath $manifest) { $expected = Get-Content -LiteralPath $manifest -Raw | ConvertFrom-Json -AsHashtable }
    foreach ($name in $names) {
        $src = if ($name -eq 'origin-mcp.exe') { Join-Path $repo $name } else { Join-Path $repo "bridge_py\$name" }
        $files[$name] = $src
        $hashes[$name] = (Get-FileHash -LiteralPath $src).Hash
        if ($expected -and $expected[$name] -ne $hashes[$name]) { throw "Package checksum mismatch for $name" }
        $dest = Join-Path $Runtime $name
        if (!(Test-Path -LiteralPath $dest) -or (Get-FileHash -LiteralPath $dest).Hash -ne $hashes[$name]) { $update = $true }
    }
    if (Test-Path -LiteralPath (Join-Path $Runtime 'native_origin.c')) { $update = $true }
}
$action = if ($Disable) {'disable'} elseif (!(Test-Path -LiteralPath $exe)) {'install'} elseif ($update) {'update'} elseif ($changed -or $hookChange) {'repair'} else {'unchanged'}
if ($Apply -and ($changed -or $hookChange -or $update)) {
    if (Get-Process -Name Origin64 -ErrorAction SilentlyContinue) { throw 'Close Origin before changing startup settings.' }
    foreach ($d in $base,$Runtime,$eventFile,$ini) {
        if ((Test-Path -LiteralPath $d) -and (Get-Item -LiteralPath $d).LinkType) { throw "Unexpected link at $d" }
    }
    $stage = Join-Path $base ([guid]::NewGuid().ToString('N'))
    $previous = "$stage.previous"
    $hadRuntime = Test-Path -LiteralPath $Runtime
    $swapped = $false
    $committed = $false
    $oldHook = if (Test-Path -LiteralPath $eventFile) { [IO.File]::ReadAllBytes($eventFile) }
    $wasRunning = $false
    $lock = [Threading.Mutex]::new($false, 'Local\OriginPlotRelay-Update')
    if (!$lock.WaitOne(0)) { throw 'Another installation is in progress.' }
    try {
        if ($update) {
            $null = New-Item -ItemType Directory -Path $stage -Force
            foreach ($name in $names) {
                $dest = Join-Path $stage $name
                Copy-Item -LiteralPath $files[$name] -Destination $dest
                if ((Get-FileHash -LiteralPath $dest).Hash -ne $hashes[$name]) { throw "Staging failed for $name" }
            }
            if ($hadRuntime) {
                $allowed = $names + @('startup.log','__pycache__','native_origin.c')
                foreach ($item in Get-ChildItem -Force -LiteralPath $Runtime) {
                    if ($item.Name -notin $allowed -or $item.LinkType -or ($item.PSIsContainer -and $item.Name -ne '__pycache__')) {
                        throw "Unexpected file in managed installation $($item.FullName)"
                    }
                }
                $log = Join-Path $Runtime 'startup.log'
                if (Test-Path -LiteralPath $log) { Copy-Item -LiteralPath $log -Destination $stage }
                $running = @(Get-CimInstance Win32_Process -Filter "Name='origin-mcp.exe'" | Where-Object ExecutablePath -eq $exe)
                foreach ($proc in $running) {
                    if ($proc.CommandLine -notmatch '^(?:"[^"]+"|\S+)\s+daemon(?:\s+--listen\s+127\.0\.0\.1:8765)?\s*$') {
                        throw 'Close clients using this installation before updating.'
                    }
                }
                foreach ($proc in $running) {
                    $p = Get-Process -Id $proc.ProcessId
                    if ($p.Path -ne $exe) { throw 'Daemon changed during update.' }
                    Stop-Process -InputObject $p
                    if (!$p.WaitForExit(5000)) { throw 'Daemon did not exit.' }
                    $wasRunning = $true
                }
                [IO.Directory]::Move($Runtime,$previous)
            }
            [IO.Directory]::Move($stage,$Runtime)
            $swapped = $true
        }
        if ($hookChange) {
            if ($Disable) { Remove-Item -LiteralPath $eventFile }
            else { [IO.File]::WriteAllText($eventFile,$script,[Text.UTF8Encoding]::new($script -cmatch '[^\x00-\x7f]')) }
        }
        if ($changed) {
            $backup = "$ini.relay-$([guid]::NewGuid().ToString('N')).bak"
            $temp = "$backup.tmp"
            [IO.File]::WriteAllBytes($temp,$encoding.GetBytes($updated))
            [IO.File]::Replace($temp,$ini,$backup)
        }
        $committed = $true
    } catch {
        if ($swapped) { [IO.Directory]::Move($Runtime,$stage) }
        if (Test-Path -LiteralPath $previous) { [IO.Directory]::Move($previous,$Runtime) }
        if ($hookChange) {
            if ($null -ne $oldHook) { [IO.File]::WriteAllBytes($eventFile,$oldHook) }
            elseif (Test-Path -LiteralPath $eventFile) { Remove-Item -LiteralPath $eventFile }
        }
        throw
    } finally {
        $lock.ReleaseMutex()
        $lock.Dispose()
        if ($wasRunning -and (Test-Path -LiteralPath $exe)) {
            Start-Process -FilePath $exe -ArgumentList 'daemon' -WorkingDirectory $Runtime -WindowStyle Hidden
        }
        foreach ($dir in $stage,$previous) {
            if ($dir -eq $previous -and !$committed) { continue }
            if (Test-Path -LiteralPath $dir) {
                $entry = Get-Item -LiteralPath $dir
                if ($entry.Parent.FullName -ne $base -or $entry.Name -notmatch '^[a-f0-9]{32}(\.previous)?$' -or $entry.LinkType) { throw 'Unexpected staging path' }
                Remove-Item -LiteralPath $entry.FullName -Recurse -Force
            }
        }
    }
}
[pscustomobject]@{ Action=$action; Applied=[bool]$Apply; EnabledTarget=!$Disable; IniChange=$changed; Ini=$ini; Backup=$backup; Exe=$exe; SHA256=$hashes['origin-mcp.exe']; Args=@('stdio','--scene','plot') }
