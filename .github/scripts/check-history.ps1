# A push or pull request must not carry commits that touch the local-only agent files (CLAUDE.md, docs/agents/) or
# credit Claude as co-author. The pre-push hook checks the same locally; this is the same check where a push without
# the hook lands. The private e-mail pattern is not here on purpose: it stays in the local hook.
# -Range is a git revision range such as origin/main..HEAD.
param([Parameter(Mandatory)][string]$Range)
$ErrorActionPreference = 'Stop'
if ($Range.StartsWith('-')) { throw "-Range '$Range' is not a revision range" }
$bad = [System.Collections.Generic.List[string]]::new()
$touch = @(git log --format=%h $Range -- CLAUDE.md docs/agents)
if ($LASTEXITCODE) { throw "git log $Range failed" }
if ($touch.Count) { $bad.Add("commits touch CLAUDE.md or docs/agents/: $($touch -join ' ')") }
$msgs = git log --format='%h %B' $Range
if ($LASTEXITCODE) { throw "git log $Range failed" }
foreach ($l in $msgs) { if ($l -match '(?i)^co-authored-by:\s*claude') { $bad.Add("a commit credits Claude as co-author: $l") } }
if ($bad.Count) { $bad | ForEach-Object { Write-Host "history check: $_" }; exit 1 }
Write-Host "history check: $Range is clean"
