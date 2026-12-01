# Shared by test/vm/*/run.ps1: the engine-call helper of the VM and the pass/fail table. Dot-source it; not run on its own.
$ErrorActionPreference = 'Stop'

# Engine calls: C:\dmst\e2e\lib.ps1 on DMSTEST gives `Call <method> @{...}`.
# These scripts wipe the data folder, replace the install and switch adapters off: only on the test VM.
function Assert-Vm {
    if ($env:COMPUTERNAME -ne 'DMSTEST' -and $env:DMS_VM_OK -ne '1') { throw "this is $env:COMPUTERNAME, not DMSTEST: these scripts run only on the test VM (set DMS_VM_OK=1 for another test VM)" }
}

# Assert-Adapters refuses an adapter the ssh session runs over: switching it off would cut the session and the script with it.
function Assert-Adapters([string[]]$Names) {
    if (-not $env:SSH_CONNECTION) { return }
    $ip = ($env:SSH_CONNECTION -split ' ')[2]
    $sshIf = (Get-NetIPAddress -IPAddress $ip -ErrorAction SilentlyContinue).InterfaceAlias
    foreach ($n in $Names) { if ($n -and $n -eq $sshIf) { throw "$n carries this ssh session ($ip): choose another adapter" } }
}

# Call it dot-sourced (`. Import-VmLib`): a plain call defines lib.ps1's functions in its own scope, gone when it returns.
function Import-VmLib([string]$Path = 'C:\dmst\e2e\lib.ps1') {
    Assert-Vm
    if (-not (Test-Path $Path)) { throw "$Path is missing: run this on DMSTEST (ssh dms-vm)" }
    . $Path
}

$script:CheckResults = New-Object System.Collections.Generic.List[object]

# Check runs the block; a throw or a $false result is a fail. The text it throws is kept as the detail.
function Check([string]$Case, [scriptblock]$Body) {
    $t = Get-Date
    $ok = $false; $detail = ''
    try { $r = & $Body; $ok = ($r -ne $false) } catch { $detail = $_.Exception.Message }
    $script:CheckResults.Add([pscustomobject]@{ Case = $Case; Result = $(if ($ok) { 'pass' } else { 'fail' }); Seconds = [int]((Get-Date) - $t).TotalSeconds; Detail = $detail })
    Write-Host ('{0,-6} {1}  {2}' -f $script:CheckResults[-1].Result, $Case, $detail)
}

# Show-Results prints the table, appends it to $File as CSV and exits 1 on any fail.
function Show-Results([string]$File) {
    $script:CheckResults | Format-Table -AutoSize | Out-String | Write-Host
    if ($File) { $script:CheckResults | Export-Csv -Path $File -NoTypeInformation -Append }
    if ($script:CheckResults | Where-Object Result -eq 'fail') { exit 1 }
}

function Get-Sha256([string]$Path) { (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLower() }
