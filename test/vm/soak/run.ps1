# Soak test on DMSTEST: a steady mix of work for -Hours, with the engine's resources logged every minute.
#   powershell -ExecutionPolicy Bypass -Command "& test\vm\soak\run.ps1 -Hours 6 -Url <big file>,<another host> -Magnet <magnet> -FolderUrl <zip> `
#       -Adapter Ethernet2 -ResolveUrl <per-IP page> -Tunnel <iface id> -TunnelConf C:\dmst\tun.conf"
#   ... -SummarizeOnly soak.csv   only prints the summary of an earlier CSV (works anywhere, no VM needed)
# Writes soak-<start>.csv and soak-<start>.summary.txt next to this script. See README.md.
param(
    [double]$Hours = 6,
    [string[]]$Url,                  # big files, taken in turn: several hosts spread the load, as one speed-test host rate-limits hours of it
    [string]$Magnet, [string]$FolderUrl, [string]$ResolveUrl,
    [int]$HttpCount = 3,              # HTTP downloads kept running at once
    [int]$Connections = 0,            # requests per download (defaultConnections); 0 = keep. Fewer keep a speed-test host from blocking the IP
    [long]$Limit = 4MB,               # bytes per second for all downloads: enough to keep every part busy, gentle on the hosts; 0 = no limit
    [string]$Adapter,                 # flipped off and on every 10-20 minutes; never the ssh one
    [string]$Tunnel, [string]$TunnelConf, # restarted every hour: removed and imported again
    [int]$IntervalSec = 60,
    [string]$OutDir = $PSScriptRoot,
    [string]$SummarizeOnly
)
$ErrorActionPreference = 'Stop'
$cols = 'minutes', 'workingSetMB', 'privateMB', 'cpuPct', 'handles', 'threads', 'goroutines', 'firefoxMB'

# Summary: start, peak and end of each value and its slope per hour (least squares over the minutes).
function Get-Summary([string]$Csv) {
    $rows = @(Import-Csv $Csv)
    $out = foreach ($c in $cols | Select-Object -Skip 1) {
        $x = @($rows | ForEach-Object { [double]$_.minutes / 60 }); $y = @($rows | ForEach-Object { if ($_.$c -ne '') { [double]$_.$c } else { 0 } })
        $n = $x.Count; $sx = ($x | Measure-Object -Sum).Sum; $sy = ($y | Measure-Object -Sum).Sum
        $sxy = 0; $sxx = 0; for ($i = 0; $i -lt $n; $i++) { $sxy += $x[$i] * $y[$i]; $sxx += $x[$i] * $x[$i] }
        $den = $n * $sxx - $sx * $sx
        [pscustomobject]@{ Value = $c; Start = $y[0]; Peak = ($y | Measure-Object -Maximum).Maximum; End = $y[-1]; SlopePerHour = $(if ($n -gt 1 -and $den -ne 0) { [math]::Round(($n * $sxy - $sx * $sy) / $den, 2) } else { 0 }) }
    }
    ($out | Format-Table -AutoSize | Out-String)
}
if ($SummarizeOnly) { Get-Summary $SummarizeOnly; return }

. (Join-Path $PSScriptRoot '..\common.ps1')
. Import-VmLib # dot-sourced: lib.ps1's Call must land in this script's scope
Assert-Adapters @($Adapter)
New-Item -ItemType Directory -Force $OutDir | Out-Null
$stamp = Get-Date -Format 'yyyyMMdd-HHmm'
$csv = Join-Path $OutDir "soak-$stamp.csv"; $sum = Join-Path $OutDir "soak-$stamp.summary.txt"
($cols -join ',') | Set-Content $csv
$start = Get-Date; $end = $start.AddHours($Hours)

function Get-Goroutines {
    $j = @((Call getState @{}).downloads) | Select-Object -First 1
    if (-not $j) { return '' }
    if ((Call diagnostics @{ id = $j.id }) -match 'Engine: (\d+) goroutines') { $Matches[1] } else { '' }
}
function Add-Work { # the HTTP downloads come from Keep-Work
    $s = @{ maxParallel = 5; downloadLimit = $Limit }; if ($Connections) { $s.defaultConnections = $Connections }
    Call setSettings $s | Out-Null # all of the mix at once: the HTTP downloads, the torrent, the folder
    if ($Magnet) { Call add @{ url = $Magnet } | Out-Null }          # downloads, then seeds
    if ($FolderUrl) { Call add @{ url = $FolderUrl; folder = $true } | Out-Null }
}
function Keep-Work { # three soak-*.bin downloads at all times: finished and failed ones are removed with their bytes, or hours of load fill the disk
    $soak = @((Call getState @{}).downloads | Where-Object { $_.filename -like 'soak-*.bin' })
    $soak | Where-Object { $_.status -in 'completed', 'failed' } | ForEach-Object { Call remove @{ id = $_.id; deleteFile = $true } | Out-Null }
    $live = @($soak | Where-Object { $_.status -notin 'completed', 'failed' }).Count
    if ($Url) { for ($i = $live; $i -lt $HttpCount; $i++) { $script:nextUrl++; Call add @{ url = $Url[$script:nextUrl % $Url.Count]; filename = "soak-$([guid]::NewGuid().ToString('N').Substring(0,8)).bin" } | Out-Null } }
}
function Answer-Torrent { # the soak's torrent asks for its files and VPN as the user would see it: all files, no VPN
    (Call getState @{}).downloads | Where-Object { $_.kind -eq 'torrent' -and $_.status -eq 'choosing' -and $_.fileCount -gt 0 -and [datetimeoffset]$_.added -ge $start } |
        ForEach-Object { Call chooseFiles @{ id = $_.id; files = @(1..$_.fileCount | ForEach-Object { $true }); dir = ''; vpn = 'off' } | Out-Null }
}

Add-Work
$prev = $null; $prevAt = $start
$nextResolve = $start.AddMinutes(30); $nextFlip = $start.AddMinutes((Get-Random -Min 10 -Max 21)); $nextTunnel = $start.AddHours(1); $nextPopup = $start.AddMinutes(5)
$flipOff = $false
try {
    while ((Get-Date) -lt $end) {
        $now = Get-Date
        $p = Get-Process dms-engine -ErrorAction SilentlyContinue
        if ($p) {
            $cpu = if ($prev) { [math]::Round(($p.TotalProcessorTime - $prev).TotalSeconds / (($now - $prevAt).TotalSeconds * [Environment]::ProcessorCount) * 100, 1) } else { 0 }
            $prev = $p.TotalProcessorTime; $prevAt = $now
            $ff = [math]::Round((Get-Process firefox -ErrorAction SilentlyContinue | Measure-Object WorkingSet64 -Sum).Sum / 1MB)
            $row = [math]::Round(($now - $start).TotalMinutes, 1), [math]::Round($p.WorkingSet64 / 1MB, 1), [math]::Round($p.PrivateMemorySize64 / 1MB, 1), $cpu, $p.HandleCount, $p.Threads.Count, (Get-Goroutines), $ff
            ($row -join ',') | Add-Content $csv
        } else { "$([math]::Round(($now - $start).TotalMinutes, 1)),,,,,,," | Add-Content $csv; Write-Warning 'the engine is not running' }
        Keep-Work
        if ($Magnet) { Answer-Torrent }
        if ($ResolveUrl -and $now -ge $nextResolve) { Call add @{ url = $ResolveUrl; pageUrl = $ResolveUrl } | Out-Null; $nextResolve = $now.AddMinutes(30) }
        if ($Adapter -and $now -ge $nextFlip) {
            if ($flipOff) { Enable-NetAdapter $Adapter -Confirm:$false } else { Disable-NetAdapter $Adapter -Confirm:$false }
            $flipOff = -not $flipOff
            $nextFlip = $now.AddMinutes((Get-Random -Min 10 -Max 21)) # an off adapter comes back after one more wait
        }
        if ($Tunnel -and $TunnelConf -and $now -ge $nextTunnel) { Call removeTunnel @{ iface = $Tunnel } | Out-Null; Call importTunnel @{ iface = $Tunnel; conf = (Get-Content -Raw $TunnelConf) } | Out-Null; $nextTunnel = $now.AddHours(1) }
        if ($now -ge $nextPopup) { Call openManager @{} | Out-Null; $nextPopup = $now.AddMinutes(5) } # the engine's Downloads window stands in for the popup
        Start-Sleep $IntervalSec
    }
} finally {
    if ($Adapter -and $flipOff) { Enable-NetAdapter $Adapter -Confirm:$false }
    Get-Summary $csv | Tee-Object $sum
}
