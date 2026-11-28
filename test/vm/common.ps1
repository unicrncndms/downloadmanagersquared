# Shared by test/vm/*/run.ps1: the engine-call helper of the VM and the pass/fail table. Dot-source it; not run on its own.
$ErrorActionPreference = 'Stop'

# Engine calls: C:\dmst\e2e\lib.ps1 on DMSTEST gives `Call <method> @{...}`.
function Import-VmLib([string]$Path = 'C:\dmst\e2e\lib.ps1') {
    if (-not (Test-Path $Path)) { throw "$Path is missing: run this on DMSTEST (ssh dms-vm)" }
    . $Path
}

$script:Results = New-Object System.Collections.Generic.List[object]

# Check runs the block; a throw or a $false result is a fail. The text it throws is kept as the detail.
function Check([string]$Case, [scriptblock]$Body) {
    $t = Get-Date
    $ok = $false; $detail = ''
    try { $r = & $Body; $ok = ($r -ne $false) } catch { $detail = $_.Exception.Message }
    $script:Results.Add([pscustomobject]@{ Case = $Case; Result = $(if ($ok) { 'pass' } else { 'fail' }); Seconds = [int]((Get-Date) - $t).TotalSeconds; Detail = $detail })
    Write-Host ('{0,-6} {1}  {2}' -f $script:Results[-1].Result, $Case, $detail)
}

# Show-Results prints the table, appends it to $File as CSV and exits 1 on any fail.
function Show-Results([string]$File) {
    $script:Results | Format-Table -AutoSize | Out-String | Write-Host
    if ($File) { $script:Results | Export-Csv -Path $File -NoTypeInformation -Append }
    if ($script:Results | Where-Object Result -eq 'fail') { exit 1 }
}

function Get-Sha256([string]$Path) { (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLower() }
