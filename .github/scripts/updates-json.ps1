# The updates.json that the self-distributed Firefox builds (0.11.x and earlier,
# which carry an update_url) fetch from releases/latest/download/updates.json.
# From 0.12.0 the extension is AMO-listed without update_url, so this file has
# one last job: send those builds to the AMO-approved 0.12.0 .xpi, copied onto
# its GitHub release. It is written once, for $last, and never changes after.
#   -Xpi given (release-signed.yml, once AMO approved it): writes Dir\updates.json
#     for $last only; any other tag gets nothing.
#   -Xpi absent (release.yml): any other tag gets the previous latest release's
#     updates.json, so the URL keeps working while it is the latest release.
param(
    [Parameter(Mandatory)][string]$Tag,
    [Parameter(Mandatory)][string]$Dir,
    [string]$Xpi
)
$ErrorActionPreference = 'Stop'
$last = '0.12.0'
if ($Tag -notmatch '^v\d+\.\d+\.\d+$') { throw "'$Tag' is not a release tag (vX.Y.Z)" }
$version = $Tag.TrimStart('v')
New-Item -ItemType Directory -Force $Dir | Out-Null
$json = Join-Path $Dir 'updates.json'
Remove-Item $json -ErrorAction SilentlyContinue

if ($Xpi) {
    if ($version -ne $last) { return }
    $hash = (Get-FileHash -Algorithm SHA256 $Xpi).Hash.ToLower()
    $updates = [ordered]@{
        addons = [ordered]@{
            'downloadmanagersquared@dms' = [ordered]@{
                updates = @([ordered]@{
                    version     = $version
                    update_link = "https://github.com/$env:GITHUB_REPOSITORY/releases/download/$Tag/downloadmanagersquared.xpi"
                    update_hash = "sha256:$hash"
                })
            }
        }
    }
    [IO.File]::WriteAllText($json, ($updates | ConvertTo-Json -Depth 6), (New-Object Text.UTF8Encoding $false))
} elseif ($version -ne $last) {
    # No previous updates.json (or no release) is not an error: nothing to carry.
    $why = & { $ErrorActionPreference = 'Continue'; gh release download --pattern updates.json --dir $Dir --clobber --repo $env:GITHUB_REPOSITORY 2>&1 | Out-String }
    # Only GitHub saying there is no such release or file is "nothing to carry"; any other failure stops the release.
    $failed = $LASTEXITCODE
    $global:LASTEXITCODE = 0
    if ($failed -and $why -notmatch 'no assets match|release not found|Not Found') { throw "could not fetch the previous updates.json: $why" }
    # What came from the previous release is copied into the new one: only if it is what it should be.
    if (Test-Path $json) {
        try {
            $u = (Get-Content -Raw $json | ConvertFrom-Json).addons.'downloadmanagersquared@dms'.updates
            if (-not $u) { throw 'no updates for downloadmanagersquared@dms' }
            foreach ($x in $u) {
                $l = [uri]$x.update_link
                if ($l.Scheme -ne 'https' -or $l.Host -ne 'github.com' -or -not $l.AbsolutePath.StartsWith("/$env:GITHUB_REPOSITORY/releases/download/")) { throw "update_link $($x.update_link) is not a release file of $env:GITHUB_REPOSITORY" }
            }
        } catch { Remove-Item $json; throw "the previous updates.json is not carried: $_" }
    }
}
