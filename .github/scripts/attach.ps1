# Attaches the AMO-approved -Xpi to the draft release of -Tag (and, for the one
# migration version, its updates.json: see updates-json.ps1), adds its SHA-256
# to the release notes and publishes the release: it is never public without its .xpi.
param(
    [Parameter(Mandatory)][string]$Tag,
    [Parameter(Mandatory)][string]$Xpi
)
$ErrorActionPreference = 'Stop'
$repo = $env:GITHUB_REPOSITORY
$version = $Tag.TrimStart('v')
# A folder of this run's own: a *.zip left by an earlier run would be listed in the notes.
$dir = Join-Path ([IO.Path]::GetTempPath()) "dms-attach-$version-$([guid]::NewGuid().ToString('N'))"
New-Item -ItemType Directory -Force $dir | Out-Null
& (Join-Path $PSScriptRoot 'xpi-check.ps1') -Xpi $Xpi -Version $version

$asset = Join-Path $dir 'browser-extension-firefox.xpi'
Copy-Item $Xpi $asset -Force
& (Join-Path $PSScriptRoot 'updates-json.ps1') -Tag $Tag -Dir $dir -Xpi $asset
$files = @($asset) + @(Get-ChildItem (Join-Path $dir 'updates.json') -ErrorAction SilentlyContinue | ForEach-Object FullName)
gh release upload $Tag @files --clobber --repo $repo
if ($LASTEXITCODE) { throw 'uploading the extension failed' }

# The notes list every attached file's hash: fetch the zips (their hashes are those of the upload).
gh release download $Tag --pattern '*.zip' --dir $dir --clobber --repo $repo
if ($LASTEXITCODE) { throw 'downloading the zips failed' }
$notes = Join-Path $dir 'notes.md'
$zips = @(Get-ChildItem (Join-Path $dir '*.zip') | Where-Object { $_.Name -in 'downloadmanagersquared-windows.zip', 'browser-extension-chrome-edge.zip' } | ForEach-Object FullName)
$text = & (Join-Path $PSScriptRoot 'release-notes.ps1') -Tag $Tag -Files ($zips + $asset)
[IO.File]::WriteAllText($notes, $text, (New-Object Text.UTF8Encoding $false))
# Two calls: GitHub refuses --latest on a release that is still a draft (HTTP 422),
# and v0.12.1 came out of the draft as a pre-release unless that is cleared too.
gh release edit $Tag --notes-file $notes --draft=false --prerelease=false --repo $repo
if ($LASTEXITCODE) { throw 'publishing the release failed' }
gh release edit $Tag --latest --repo $repo
if ($LASTEXITCODE) { throw 'marking the release latest failed' }
Remove-Item $dir -Recurse -Force -ErrorAction SilentlyContinue
Write-Host "Attached the AMO-signed extension to $Tag and published it"
