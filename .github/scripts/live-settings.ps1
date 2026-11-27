# Reads the repository's live GitHub protections (read-only `gh api` calls) and fails if one is not as the release
# path assumes:
#   a. the `release` environment has a required reviewer and deploys only from tags v*
#   b. the default workflow token is read-only
#   c. an active ruleset makes v* tags immutable (no delete, no update) with no bypass beyond admins
#   d. nobody but -Owner has write access
# Needs GH_TOKEN with repository Administration: read (GITHUB_TOKEN cannot read environment protection rules or
# rulesets bypass lists). Exits 1 with every failed check listed.
param([Parameter(Mandatory)][string]$Repo, [Parameter(Mandatory)][string]$Owner)
$ErrorActionPreference = 'Stop'
function Get-Api([string]$path) {
    $json = gh api $path
    if ($LASTEXITCODE) { throw "gh api $path failed" }
    $json | ConvertFrom-Json | ForEach-Object { $_ } # Windows PowerShell hands a JSON array over as one object: unrolled here
}
$bad = [System.Collections.Generic.List[string]]::new()

# a. the release environment
$env_ = Get-Api "repos/$Repo/environments/release"
$reviewers = @($env_.protection_rules | Where-Object { $_.type -eq 'required_reviewers' } | ForEach-Object { $_.reviewers })
if (-not $reviewers.Count) { $bad.Add('the release environment has no required reviewer') }
if (-not $env_.deployment_branch_policy -or -not $env_.deployment_branch_policy.custom_branch_policies) { $bad.Add('the release environment is not limited to custom deployment policies') }
else {
    $pol = @((Get-Api "repos/$Repo/environments/release/deployment-branch-policies").branch_policies)
    if ($pol.Count -ne 1 -or $pol[0].name -ne 'v*' -or $pol[0].type -ne 'tag') { $bad.Add("the release environment's deployment rule is [$(($pol | ForEach-Object { "$($_.type):$($_.name)" }) -join ', ')], not the tag v*") }
}

# b. the default workflow token
$perm = Get-Api "repos/$Repo/actions/permissions/workflow"
if ($perm.default_workflow_permissions -ne 'read') { $bad.Add("the default workflow token is '$($perm.default_workflow_permissions)', not read") }

# c. the tag ruleset
$ok = $false
foreach ($r in @(Get-Api "repos/$Repo/rulesets")) {
    $d = Get-Api "repos/$Repo/rulesets/$($r.id)"
    $refs = @($d.conditions.ref_name.include)
    if ($d.target -ne 'tag' -or $d.enforcement -ne 'active') { continue }
    if (-not ($refs | Where-Object { $_ -in 'refs/tags/v*', '~ALL' })) { continue }
    # The tags are made immutable: no deleting, moving or force-pushing a v* tag.
    $types = @($d.rules | ForEach-Object { $_.type })
    if (-not (('deletion' -in $types) -and ('update' -in $types))) { continue }
    # Repository role 5 is admin: the only bypass that is the owner's.
    $other = @($d.bypass_actors | Where-Object { -not ($_.actor_type -eq 'RepositoryRole' -and $_.actor_id -eq 5) })
    if ($other.Count) { $bad.Add("the tag ruleset '$($d.name)' can be bypassed by $(($other | ForEach-Object { "$($_.actor_type) $($_.actor_id)" }) -join ', ')"); continue }
    $ok = $true
}
if (-not $ok) { $bad.Add('no active tag ruleset makes the v* tags immutable (deletion and update rules)') }

# d. who can write
$writers = @(Get-Api "repos/$Repo/collaborators?affiliation=all&per_page=100" | Where-Object { $_.permissions.push -or $_.permissions.admin } | ForEach-Object { $_.login })
$extra = @($writers | Where-Object { $_ -ne $Owner })
if ($extra.Count) { $bad.Add("others have write access: $($extra -join ', ')") }

if ($bad.Count) { $bad | ForEach-Object { Write-Host "live settings: $_" }; exit 1 }
Write-Host 'live settings: the release environment, the workflow token, the tag ruleset and the collaborators are as expected'
