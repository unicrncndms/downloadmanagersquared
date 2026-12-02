# Fault-injection suite on DMSTEST: real downloads are broken on purpose; each case passes only if the
# download ends on its own, with no clicks, and the file's SHA-256 matches. See README.md.
#   powershell -ExecutionPolicy Bypass -File test\vm\fault\run.ps1 -Url <1-4 GB file with ranges> -Sha256 <hex> `
#       -Adapter Ethernet2 -AllAdapters Ethernet2,Ethernet3 -ZipUrl ... -ZipManifest ... -RarUrl ... -RarManifest ... -Tunnel dmstun
# Run as administrator (Disable-NetAdapter, VHD). Never list the adapter ssh uses in -Adapter or -AllAdapters.
param(
    [Parameter(Mandatory)][string]$Url,
    [Parameter(Mandatory)][string]$Sha256,
    [string]$Adapter,       # the one line that may be dropped
    [string[]]$AllAdapters,                       # every line DMS² uses that may be dropped together (case 2)
    [string]$ZipUrl, [string]$ZipManifest,        # case 4: a ZIP and {"relative\path":"sha256",...} of what it holds
    [string]$RarUrl, [string]$RarManifest,
    [string]$Tunnel,                              # case 7: the interface id of a WireGuard tunnel the download is pinned to
    [string]$Cases = '1,2,3,4,5,6,7',
    [string]$EnginePath = "$env:ProgramFiles\downloadmanagersquared\dms-engine.exe",
    [string]$Results,
    [int]$TimeoutMin = 40,
    [string]$DataDir,
    [long]$ArchiveLimit = 0
)
# In a script with [Parameter()], PowerShell 5.1 binds defaults before $PSScriptRoot is set: the defaults that use it are filled here.
if (-not $Results) { $Results = Join-Path $PSScriptRoot 'results.csv' }
. (Join-Path $PSScriptRoot '..\common.ps1')
. Import-VmLib # dot-sourced: lib.ps1's Call must land in this script's scope
Assert-Adapters (@($Adapter) + @($AllAdapters))
$want = $Cases -split ',' | ForEach-Object { [int]$_ }
if ((1 -in $want -or (2 -in $want -and -not $AllAdapters)) -and -not $Adapter) { throw 'Case 1 or 2 requires a test adapter' }
if (8 -in $want -and (-not $DataDir -or -not (Test-Path -LiteralPath (Join-Path $DataDir 'downloads') -PathType Container))) {
    throw 'Case 8 requires the test engine data directory'
}


function Get-Job1([string]$Id) { @((Call getState @{}).downloads) | Where-Object { $_.id -eq $Id } }
function Get-Frac([string]$Id) { $j = Get-Job1 $Id; if ($j.size -gt 0) { $j.done / $j.size } else { 0 } }
function Wait-Frac([string]$Id, [double]$F) { $end = (Get-Date).AddMinutes($TimeoutMin); while ((Get-Frac $Id) -lt $F) { if ((Get-Date) -gt $end) { throw "never reached $F" }; Start-Sleep 1 } }
function Wait-Done([string]$Id) {
    $end = (Get-Date).AddMinutes($TimeoutMin)
    while ($true) {
        $j = Get-Job1 $Id
        if ($j.status -eq 'completed') { return $j }
        if ($j.status -eq 'failed') { throw "failed: $($j.label) $($j.error)" }
        if ((Get-Date) -gt $end) { throw "not done in $TimeoutMin min; engine says: $($j.label)" }
        Start-Sleep 5
    }
}
function Get-Path1($j) { Join-Path $j.dir $j.filename }
function Test-Sha([string]$Id) { $j = Wait-Done $Id; $h = Get-Sha256 (Get-Path1 $j); if ($h -ne $Sha256.ToLower()) { throw "SHA-256 $h, wanted $Sha256" } }
function Add-Big { (Call add @{ url = $Url; checksum = $Sha256 }).id }
function Start-Engine { if (-not (Get-Process dms-engine -ErrorAction SilentlyContinue)) { Start-Process $EnginePath }; for ($i = 0; $i -lt 60; $i++) { try { Call version @{} | Out-Null; return } catch { Start-Sleep 1 } } throw 'engine does not answer' }
function Get-Label([string]$Id) { (Get-Job1 $Id).label }
function Get-FolderCheck([string]$Id, [string]$Manifest) {
    $j = Wait-Done $Id
    $root = Get-Path1 $j
    $m = Get-Content -Raw $Manifest | ConvertFrom-Json
    foreach ($p in $m.PSObject.Properties) { $f = Join-Path $root $p.Name; if (-not (Test-Path $f)) { throw "missing $($p.Name)" }; if ((Get-Sha256 $f) -ne $p.Value) { throw "wrong bytes in $($p.Name)" } }
}

Start-Engine

if (1 -in $want) {
    Check '1a one line drops at 30%, back at 60%' {
        $id = Add-Big; Wait-Frac $id 0.3; Disable-NetAdapter $Adapter -Confirm:$false
        try { Wait-Frac $id 0.6 } finally { Enable-NetAdapter $Adapter -Confirm:$false }
        Test-Sha $id
    }
    Check '1b one line left off' {
        $id = Add-Big; Wait-Frac $id 0.3; Disable-NetAdapter $Adapter -Confirm:$false
        try { Test-Sha $id } finally { Enable-NetAdapter $Adapter -Confirm:$false }
    }
}
if (2 -in $want) {
    Check '2 every line drops for 2 minutes' {
        $id = Add-Big; Wait-Frac $id 0.3
        $all = if ($AllAdapters) { $AllAdapters } else { , $Adapter }
        $all | ForEach-Object { Disable-NetAdapter $_ -Confirm:$false }
        try { Start-Sleep 120 } finally { $all | ForEach-Object { Enable-NetAdapter $_ -Confirm:$false } }
        Test-Sha $id
    }
}
if (3 -in $want) {
    Check '3 the engine is killed mid-download' {
        $id = Add-Big; Wait-Frac $id 0.4
        Get-Process dms-engine | Stop-Process -Force
        Start-Sleep 3; Start-Engine # dms-host starts it when the extension asks; the suite does it here
        Test-Sha $id
    }
}
if (4 -in $want) {
    foreach ($k in @(@('ZIP', $ZipUrl, $ZipManifest), @('RAR', $RarUrl, $RarManifest))) {
        if (-not $k[1]) { Write-Host "skip 4 $($k[0]): no URL"; continue }
        Check "4 $($k[0]) engine killed mid-extraction" {
            $id = $null
            $dest = Join-Path $env:TEMP "dms-fault-$([guid]::NewGuid().ToString('N'))"
            New-Item -ItemType Directory -Path $dest | Out-Null
            try {
                $id = (Call add @{ url = $k[1]; folder = $true; dir = $dest; vpn = 'off' }).id
                Call setFolder @{ id = $id; into = $dest; keep = 'untilExtracted' } | Out-Null
                if ($ArchiveLimit -gt 0) { Call setLimit @{ id = $id; limit = $ArchiveLimit } | Out-Null }
                $end = (Get-Date).AddMinutes($TimeoutMin)
                do {
                    $job = Get-Job1 $id
                    if ($job.status -in 'completed', 'failed' -or (Get-Date) -gt $end) { throw 'Did not observe an extraction in progress' }
                    if ($job.folder.files -gt 0) { break }
                    Start-Sleep -Milliseconds 100
                } while ($true)
                Get-Process dms-engine | Stop-Process -Force
                Start-Engine
                if ($k[2]) { Get-FolderCheck $id $k[2] } else { $null = Wait-Done $id }
                $j = Get-Job1 $id
                if ($j.folder.keeping -eq 'archive' -or (Test-Path (Join-Path $dest ([IO.Path]::GetFileName(([uri]$k[1]).LocalPath))))) { throw 'the archive is still there after extraction' }
            } finally {
                Start-Engine
                if ($id) { Call remove @{ id = $id; deleteFile = $true } | Out-Null }
                Remove-Item -LiteralPath $dest -ErrorAction SilentlyContinue
            }
        }
    }
}
if (5 -in $want) {
    Check '5 the disk fills, pauses with a status, resumes when space is freed' {
        $vhd = Join-Path $env:TEMP 'dms-fault.vhdx'
        if (Test-Path $vhd) { Remove-Item $vhd -Force }
        New-VHD -Path $vhd -SizeBytes 512MB -Fixed | Out-Null
        $disk = Mount-VHD -Path $vhd -Passthru | Get-Disk
        $part = $disk | Initialize-Disk -PartitionStyle GPT -PassThru | New-Partition -UseMaximumSize -AssignDriveLetter
        $part | Format-Volume -FileSystem NTFS -Confirm:$false | Out-Null
        $dir = "$($part.DriveLetter):\dl"; New-Item -ItemType Directory $dir | Out-Null
        $filler = "$($part.DriveLetter):\filler.bin"
        try {
            $id = (Call add @{ url = $Url; checksum = $Sha256; dir = $dir }).id
            $end = (Get-Date).AddMinutes(10)
            while ((Get-Job1 $id).status -notin 'paused', 'failed') { if ((Get-Date) -gt $end) { throw 'never paused: the 512 MB disk should be too small' }; Start-Sleep 2 }
            $label = Get-Label $id
            if ((Get-Job1 $id).status -ne 'paused' -or $label -notmatch 'space|disk|full') { throw "no clear status: $((Get-Job1 $id).status) / $label" }
            # free the space by moving the disk's limit: the download is the only thing on it, so grow it instead
            $letter = $part.DriveLetter
            Dismount-VHD $vhd; Resize-VHD $vhd -SizeBytes 8GB; Mount-VHD $vhd
            $p = Get-Partition -DiskNumber (Get-DiskImage $vhd | Get-Disk).Number | Where-Object Type -eq 'Basic' | Select-Object -First 1
            # Windows may give the remounted volume another letter: the download's folder must be where it was.
            if ($p.DriveLetter -ne $letter) { if ("$($p.DriveLetter)" -match "^[A-Z]$") { $p | Remove-PartitionAccessPath -AccessPath "$($p.DriveLetter):\" }; $p | Set-Partition -NewDriveLetter $letter; $p = $p | Get-Partition }
            Resize-Partition -DiskNumber $p.DiskNumber -PartitionNumber $p.PartitionNumber -Size (Get-PartitionSupportedSize -DiskNumber $p.DiskNumber -PartitionNumber $p.PartitionNumber).SizeMax
            Call resume @{ id = $id } | Out-Null # by design a disk-full pause waits for the user (usertext: "free some space, then resume"): this is that one click
            $j = Wait-Done $id
            if ((Get-Sha256 (Get-Path1 $j)) -ne $Sha256.ToLower()) { throw 'wrong bytes' }
        } finally { Dismount-VHD $vhd -ErrorAction SilentlyContinue; Remove-Item $vhd -Force -ErrorAction SilentlyContinue }
    }
}
if (6 -in $want) {
    Check '6 sleep: the engine is suspended for 5 minutes' {
        $id = Add-Big; Wait-Frac $id 0.3
        $p = Get-Process dms-engine
        Add-Type -Namespace Fault -Name Nt -MemberDefinition '[DllImport("ntdll.dll")] public static extern uint NtSuspendProcess(IntPtr h); [DllImport("ntdll.dll")] public static extern uint NtResumeProcess(IntPtr h);'
        [void][Fault.Nt]::NtSuspendProcess($p.Handle)
        try { Start-Sleep 300 } finally { [void][Fault.Nt]::NtResumeProcess($p.Handle) }
        Test-Sha $id
    }
}
if (7 -in $want) {
    if (-not $Tunnel) { Write-Host 'skip 7: no -Tunnel' } else {
        Check '7 a tunnel dies: a VPN-only download stops, no bare line' {
            $id = (Call add @{ url = $Url; vpn = 'vpn'; checksum = $Sha256 }).id
            Call chooseVpn @{ id = $id; vpn = 'vpn' } | Out-Null
            Wait-Frac $id 0.2
            $before = (Get-Job1 $id).done
            # kill the tunnel: the userspace tunnel lives in the engine, so removing it is the kill
            $svc = Get-Service "WireGuardTunnel`$$Tunnel" -ErrorAction SilentlyContinue
            if ($svc) { Stop-Service $svc -Force } else { Call removeTunnel @{ iface = $Tunnel } | Out-Null }
            Start-Sleep 60
            $j = Get-Job1 $id
            if ($j.status -eq 'completed') { throw 'finished although its tunnel died: it used a bare line' }
            # bytes still arriving over the bare line show as progress beyond a small in-flight margin
            if (($j.done - $before) -gt 64MB) { throw "grew by $(($j.done - $before) / 1MB) MB after the tunnel died" }
        }
    }
}

if (8 -in $want) {
    Check '8 one damaged state is set aside and an unaffected download resumes' {
        $id = $null
        $badId = [guid]::NewGuid().ToString('N').Substring(0, 16)
        $badState = Join-Path (Join-Path $DataDir 'downloads') "$badId.json"
        try {
            $id = (Call add @{ url = $Url; filename = "$badId.bin"; checksum = $Sha256; vpn = 'off' }).id
            if (-not $id) { throw 'add did not return an ID' }
            Call pause @{ id = $id } | Out-Null
            $statePath = Join-Path (Join-Path $DataDir 'downloads') "$id.json"
            $deadline = (Get-Date).AddSeconds(15)
            while (-not (Test-Path -LiteralPath $statePath)) {
                if ((Get-Date) -ge $deadline) { throw 'The test download was not persisted under DataDir' }
                Start-Sleep -Milliseconds 250
            }
            $p = Get-Process dms-engine
            Call quit @{} | Out-Null
            if (-not $p.WaitForExit(30000)) { throw 'Engine did not exit' }
            Set-Content -LiteralPath $badState -Value '{"truncated":' -Encoding ASCII
            Start-Engine
            if (-not (Test-Path -LiteralPath "$badState.broken")) { throw 'Damaged state was not set aside' }
            if (-not (Get-Job1 $id)) { throw 'Unaffected state disappeared' }
            if ((Get-Job1 $id).status -ne 'completed') { Call resume @{ id = $id } | Out-Null }
            Test-Sha $id
        } finally {
            Start-Engine
            if ($id) { Call remove @{ id = $id; deleteFile = $true } | Out-Null }
        }
    }
}

Show-Results $Results
