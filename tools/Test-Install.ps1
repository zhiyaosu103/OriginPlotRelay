#requires -Version 7.0
param([Parameter(Mandatory)][string]$Package)
$ErrorActionPreference = 'Stop'
$old = $env:LOCALAPPDATA
$test = Join-Path ([IO.Path]::GetTempPath()) ('RelayInstall-' + [guid]::NewGuid().ToString('N'))
$env:LOCALAPPDATA = Join-Path $test 'Local'
try {
    Expand-Archive -LiteralPath $Package -DestinationPath "$test\pkg"
    $script = "$test\pkg\tools\OriginStartup.ps1"
    $ini = "$test\Origin.ini"
    $original = "[Config]" + [Environment]::NewLine + "Ogs1=MyEvents" + [Environment]::NewLine + "[Settings]" + [Environment]::NewLine
    [IO.File]::WriteAllText($ini,$original,[Text.Encoding]::Unicode)
    $digest = (Get-FileHash $ini).Hash
    $plan = & $script -UserFiles $test
    if ($plan.Action -ne 'install' -or (Test-Path $plan.Exe)) {throw 'Dry-run changed the runtime'}
    $first = & $script -UserFiles $test -Apply
    if ((Get-FileHash $first.Exe).Hash -ne $plan.SHA256 -or [IO.File]::ReadAllText($ini) -notmatch 'Ogs2=OriginPlotRelay') {throw 'Install failed'}
    if ((& $script -UserFiles $test -Apply).Action -ne 'unchanged') {throw 'Repeated install changed files'}
    $runtime = Split-Path $first.Exe
    Set-Content "$runtime\operations.py" 'damaged'
    Set-Content "$runtime\native_origin.c" 'obsolete'
    if ((& $script -UserFiles $test -Apply).Action -ne 'update' -or (Test-Path "$runtime\native_origin.c")) {throw 'Upgrade failed'}
    if ((& $script -UserFiles $test).Action -ne 'unchanged') {throw 'File repair failed'}
    Set-Content "$test\pkg\bridge_py\operations.py" 'damaged'
    try { & $script -UserFiles $test -Apply; throw 'Accepted damaged package' }
    catch { if ($_.Exception.Message -notlike 'Package checksum mismatch*') { throw } }
    $null = & $script -UserFiles $test -Disable -Apply
    if ((Get-FileHash $ini).Hash -ne $digest -or (Test-Path "$test\OriginPlotRelay.ogs")) {throw 'Disable changed unrelated settings'}
    Write-Output 'Install, idempotence, repair, obsolete file cleanup, checksum refusal and disable passed.'
} finally {
    $env:LOCALAPPDATA = $old
    $entry = Get-Item -LiteralPath $test
    if ($entry.Parent.FullName -eq [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\') -and
        !$entry.LinkType -and $entry.Name -match '^RelayInstall-[a-f0-9]{32}$') {
        Remove-Item -LiteralPath $entry.FullName -Recurse -Force
    }
}
