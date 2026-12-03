# Upgrade test on DMSTEST: install release -From, make state, update to the new build, check nothing is lost.
# Start each run from a clean checkpoint of the VM. Needs internet for the old zip and the new build in dist\.
#   powershell -ExecutionPolicy Bypass -File test\vm\upgrade\run.ps1 -From v1.0.0 -ConfFile C:\dmst\test.conf
# -Via Zip       extract the new release zip over the install (the engine is quit first)
# -Via UpdateNow the engine's own Update now: needs the new build PUBLISHED as a newer GitHub release
param(
    [Parameter(Mandatory)][string]$From,
    [string]$NewZip,
    [ValidateSet('Zip', 'UpdateNow', 'Both')][string]$Via = 'Zip',
    [string]$InstallDir = "$env:ProgramFiles\downloadmanagersquared",
    [string]$ConfFile,       # a WireGuard .conf to import as the tunnel; skipped without it
    [string]$RecipeJson,     # {"host":"...","recipe":{...},"testUrl":"..."} recorded earlier; the learned-site check is skipped without it
    [string]$Magnet,         # a magnet link with live peers; the torrent seed is skipped without it
    [string]$BigUrl = 'https://proof.ovh.net/files/1Gb.dat',
    [string]$Results
)
# In a script with [Parameter()], PowerShell 5.1 binds defaults before $PSScriptRoot is set: the defaults that use it are filled here.
if (-not $NewZip) { $NewZip = Join-Path $PSScriptRoot '..\..\..\dist\downloadmanagersquared-windows.zip' }
if (-not $Results) { $Results = Join-Path $PSScriptRoot 'results.csv' }
. (Join-Path $PSScriptRoot '..\common.ps1')
. Import-VmLib # dot-sourced: lib.ps1's Call must land in this script's scope
$data = Join-Path $env:APPDATA 'downloadmanagersquared'
$work = Join-Path $env:TEMP 'dms-upgrade'
New-Item -ItemType Directory -Force $work | Out-Null

function Stop-Engine {
    try { Call quit @{} | Out-Null } catch {}
    for ($i = 0; $i -lt 30 -and (Get-Process dms-engine -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    Get-Process dms-engine, dms-host -ErrorAction SilentlyContinue | Stop-Process -Force
    # The engine's WebView2 and resolver browser outlive it for a moment and hold files in its data folder.
    Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -like "*$data*" } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
}
function Start-Engine {
    Start-Process (Join-Path $InstallDir 'dms-engine.exe')
    for ($i = 0; $i -lt 30; $i++) { Start-Sleep 1; try { Call version @{} | Out-Null; return } catch {} }
    throw 'the engine did not answer in 30 s'
}
# A running browser's extension relaunches dms-host and the engine, which then lock dms-engine.exe: close the browsers, stop again before each try.
function Install-Zip([string]$Zip) {
    Get-Process firefox, chrome, msedge -ErrorAction SilentlyContinue | Stop-Process -Force
    for ($i = 0; ; $i++) {
        Stop-Engine
        try { Expand-Archive -Force $Zip $InstallDir -ErrorAction Stop; return } catch { if ($i -ge 4) { throw }; Start-Sleep 2 }
    }
}
# A new build may add fields: every field the old one had must be unchanged.
function Test-Kept([string]$OldJson, [string]$NewJson) {
    $o = $OldJson | ConvertFrom-Json; $n = $NewJson | ConvertFrom-Json
    if ($o -isnot [pscustomobject]) { return $OldJson -eq $NewJson }
    foreach ($p in $o.PSObject.Properties) { if (($p.Value | ConvertTo-Json -Depth 20) -ne ($n.($p.Name) | ConvertTo-Json -Depth 20)) { throw "$($p.Name) changed" } }
    $true
}
function Get-Snapshot {
    $s = Call getState @{}
    [pscustomobject]@{
        Version  = (Call version @{})
        Settings = (Call getSettings @{} | ConvertTo-Json -Depth 20)
        Recipes  = (Call recipes @{} | ConvertTo-Json -Depth 20)
        Tunnels  = (@($s.interfaces | Where-Object tunnel | Select-Object id, name, of, provider, forwardedPort, enabled, upload, uploadLimit, downloadLimit) | ConvertTo-Json -Depth 20) # what the user set, not live speed, connections or state
        Jobs     = @($s.downloads | ForEach-Object { [pscustomobject]@{ Id = $_.id; Name = $_.filename; Status = $_.status; Done = $_.done } })
    }
}

# 1. the old release, clean data
$oldZip = Join-Path $work "old-$From.zip"
if (-not (Test-Path $oldZip)) { Invoke-WebRequest "https://github.com/unicrncndms/downloadmanagersquared/releases/download/$From/downloadmanagersquared-windows.zip" -OutFile $oldZip }
# The zip runs as the install: only with the SHA-256 GitHub lists for that release asset, as the engine's own update.
$asset = (Invoke-RestMethod "https://api.github.com/repos/unicrncndms/downloadmanagersquared/releases/tags/$From").assets | Where-Object name -eq 'downloadmanagersquared-windows.zip'
if (-not $asset.digest -or $asset.digest -ne "sha256:$(Get-Sha256 $oldZip)") { Remove-Item $oldZip; throw "old-$From.zip does not match the release's SHA-256 ($($asset.digest)): not installed" }
Stop-Engine
if (Test-Path $data) { Remove-Item -Recurse -Force $data }
Install-Zip $oldZip
Start-Engine
Check "old engine reports $From" { (Call version @{}) -like "*$($From.TrimStart('v'))*" }

# 2. state in every shape
$ids = @{}
Check 'seed: completed' { $ids.done = (Call add @{ url = 'https://proof.ovh.net/files/1Mb.dat' }).id; for ($i = 0; $i -lt 60; $i++) { Start-Sleep 2; if (@((Call getState @{}).downloads) | Where-Object { $_.id -eq $ids.done -and $_.status -eq 'completed' }) { return $true } }; $false } # first: behind the 1 GB one it waits in the queue
Check 'seed: running' { $ids.run = (Call add @{ url = $BigUrl }).id; $ids.run }
Check 'seed: paused' { $ids.pause = (Call add @{ url = $BigUrl; filename = 'paused.dat' }).id; Call pause @{ id = $ids.pause } | Out-Null; $true }
Check 'seed: failed' { $ids.fail = (Call add @{ url = 'https://example.invalid/none.bin' }).id; Start-Sleep 15; $true }
Check 'seed: Download as folder half done' { $ids.folder = (Call add @{ url = $BigUrl; filename = 'folder.zip'; folder = $true }).id; $true }
if ($Magnet) { Check 'seed: torrent' { $ids.tor = (Call add @{ url = $Magnet }).id; $true } }
if ($ConfFile) { Check 'seed: tunnel' { Call importTunnel @{ iface = @((Call getState @{}).interfaces | Where-Object isMain)[0].id; conf = (Get-Content -Raw $ConfFile) } | Out-Null; $true } }
if ($RecipeJson) { Check 'seed: learned site' { $r = Get-Content -Raw $RecipeJson | ConvertFrom-Json; Call setRecipe @{ host = $r.host; recipe = $r.recipe } | Out-Null; $true } }
Check 'seed: settings off their defaults' { Call setSettings @{ maxParallel = 3; seedRatio = 1.7; thresholdBytes = 7MB; tint = 30; logPrivacy = 'strict'; theme = 'dark'; folderRules = @(@{ match = '.iso'; dir = 'C:\dmst\isos' }) } | Out-Null; $true } # tint, log privacy, theme and a folder rule: what migrations touch most
Start-Sleep 20 # let some bytes land and the state files settle
$before = Get-Snapshot
Stop-Engine # state is written on quit; an update does the same

# 3. the update, then 4. the checks
$ways = @(if ($Via -eq 'Both') { 'Zip', 'UpdateNow' } else { $Via })
foreach ($way in $ways) {
    if ($way -eq 'Zip') { Install-Zip $NewZip; Start-Engine }
    else {
        Start-Engine
        Call installUpdate @{} | Out-Null
        for ($i = 0; $i -lt 120; $i++) { Start-Sleep 2; try { if ((Call version @{}) -ne $before.Version) { break } } catch {} }
    }
    Start-Sleep 10
    $after = Get-Snapshot
    Check "[$way] the version changed" { $after.Version -ne $before.Version }
    Check "[$way] settings unchanged" { Test-Kept $before.Settings $after.Settings }
    Check "[$way] tunnels unchanged" { Test-Kept $before.Tunnels $after.Tunnels }
    Check "[$way] recipes unchanged" { $after.Recipes -eq $before.Recipes }
    Check "[$way] every download is still there" { foreach ($j in $before.Jobs) { if (-not ($after.Jobs | Where-Object Id -eq $j.Id)) { throw "lost $($j.Name)" } } }
    Check "[$way] done and failed stay as they were" { foreach ($j in $before.Jobs | Where-Object { $_.Status -in 'completed', 'failed' }) { if (($after.Jobs | Where-Object Id -eq $j.Id).Status -ne $j.Status) { throw "$($j.Name) changed" } } }
    Check "[$way] the others resume or stay as they were" { foreach ($j in $before.Jobs | Where-Object { $_.Status -notin 'completed', 'failed' }) { $a = $after.Jobs | Where-Object Id -eq $j.Id; if ($a.Done -lt $j.Done) { throw "$($j.Name) went back from $($j.Done) to $($a.Done)" } } }
    if ($RecipeJson) { Check "[$way] the learned site replays" { $r = Get-Content -Raw $RecipeJson | ConvertFrom-Json; $null = Call add @{ url = $r.testUrl }; $true } }
    if ($way -ne $ways[-1]) { Stop-Engine; Install-Zip $oldZip }
}

# 5. version mix
Write-Host 'Not automated: the compatibility notice for old extension + new engine and new extension + old engine. Load each pair (test\vm\browsers) and read the popup; engine/internal/relver and extension/lib/version.js define it.'

Show-Results $Results
