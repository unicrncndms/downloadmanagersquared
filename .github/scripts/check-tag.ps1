# A release is built only from a tag vX.Y.Z whose commit is on main (a tag on a side branch is refused), so a
# release is only what was reviewed and merged. Run in a checkout that has the tag and origin/main (fetch-depth: 0).
# -Tag is checked against the pattern first, because it can come from a workflow input.
param([Parameter(Mandatory)][string]$Tag, [string]$Main = 'origin/main')
$ErrorActionPreference = 'Stop'
if ($Tag -notmatch '^v\d+\.\d+\.\d+$') { throw "'$Tag' is not a release tag (vX.Y.Z)" }
git rev-parse --verify --quiet "refs/tags/$Tag^{commit}" | Out-Null
if ($LASTEXITCODE) { throw "the tag $Tag is not in this checkout" }
git rev-parse --verify --quiet "$Main^{commit}" | Out-Null
if ($LASTEXITCODE) { throw "$Main is not in this checkout: fetch it (fetch-depth: 0)" }
git merge-base --is-ancestor "refs/tags/$Tag^{commit}" $Main
if ($LASTEXITCODE) { throw "the commit of $Tag is not on ${Main}: a release is cut from main only" }
Write-Host "$Tag is on $Main"
