# Uploads -Zip to the Chrome Web Store as the next version of DMS²'s item and
# submits it for review (Chrome Web Store API V2). With -Staged, an approved
# version waits (state STAGED) until cws-live.ps1 makes it live: release.yml
# uploads staged so Chrome goes live with the GitHub release, not before it.
# Environment: see cws-lib.ps1 (needs CWS_REFRESH_TOKEN, the write scope). The
# zip's manifest version must be above the store's.
param([Parameter(Mandatory)][string]$Zip, [switch]$Staged, [string]$Version)
$ErrorActionPreference = 'Stop'
# A release run (a tag) only stages: going live is cws-live.ps1's step, after the GitHub release is out.
if ($env:GITHUB_REF_TYPE -eq 'tag' -and -not $Staged) { throw 'a release run uploads with -Staged only' }
# The store takes a package without the manifest key and with the version this release is.
Add-Type -AssemblyName System.IO.Compression.FileSystem
$z = [IO.Compression.ZipFile]::OpenRead($Zip)
try {
    $e = $z.GetEntry('manifest.json')
    if (-not $e) { throw "$Zip has no manifest.json" }
    $r = [IO.StreamReader]::new($e.Open()); try { $m = $r.ReadToEnd() | ConvertFrom-Json } finally { $r.Dispose() }
} finally { $z.Dispose() }
if ($m.PSObject.Properties['key']) { throw "$Zip's manifest has a key: the store refuses it" }
if ($Version -and $m.version -ne $Version) { throw "$Zip is version $($m.version), not $Version" }
. (Join-Path $PSScriptRoot 'cws-lib.ps1')
$auth = CwsAuth

$up = Invoke-RestMethod -Method Post -Uri "https://chromewebstore.googleapis.com/upload/v2/publishers/$env:CWS_PUBLISHER_ID/items/${CwsItem}:upload" -Headers $auth -InFile $Zip -ContentType 'application/zip'
$state = $up.uploadState
# The store may process the zip after answering: its state is then fetchStatus's lastAsyncUploadState. At most 5 minutes.
for ($i = 0; $state -eq 'IN_PROGRESS' -and $i -lt 60; $i++) {
    Start-Sleep -Seconds 5
    $state = (Invoke-RestMethod -Uri "${CwsBase}:fetchStatus" -Headers $auth).lastAsyncUploadState
}
if ($state -ne 'SUCCEEDED') { throw "the Chrome Web Store didn't take the zip (upload state $state): $($up | ConvertTo-Json -Depth 5 -Compress)" }

$body = @{ publishType = $(if ($Staged) { 'STAGED_PUBLISH' } else { 'DEFAULT_PUBLISH' }) } | ConvertTo-Json -Compress
$pub = Invoke-RestMethod -Method Post -Uri "${CwsBase}:publish" -Headers $auth -Body $body -ContentType 'application/json'
Write-Host "Submitted to the Chrome Web Store for review$(if ($Staged) { ', staged' }): $($pub | ConvertTo-Json -Depth 5 -Compress)"
