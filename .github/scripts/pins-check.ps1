# Compares the newest upstream tag of each commit-pinned Go dependency (.github/pseudo-versions.json) with the one
# written there. A newer tag means the pin may now be replaceable by a release: it exits 1 and says which.
# -LsRemote takes the repo URL and prints `git ls-remote --tags` lines newest first; a test passes a fake.
param(
    [string]$File = (Join-Path $PSScriptRoot '..\pseudo-versions.json'),
    [scriptblock]$LsRemote = { param($repo) git ls-remote --tags --sort=-v:refname $repo }
)
$ErrorActionPreference = 'Stop'
$pins = Get-Content -Raw $File | ConvertFrom-Json
$stale = 0
foreach ($p in $pins.PSObject.Properties | Where-Object { $_.Name -ne '_' }) {
    $newest = (& $LsRemote $p.Value.repo | Where-Object { $_ -match 'refs/tags/([^\s^]+)$' } | Select-Object -First 1) -replace '.*refs/tags/', ''
    if (-not $newest) { throw "no tags read from $($p.Value.repo)" }
    if ($newest -ne $p.Value.lastUpstreamTag) {
        Write-Host "$($p.Name): upstream is at $newest, the list says $($p.Value.lastUpstreamTag). Check whether the pin can move to a release, then update the list."
        $stale++
    }
}
if ($stale) { exit 1 }
Write-Host 'every pinned dependency is still at the upstream tag the list names'
