# Runs every fuzz target of the engine (every `func FuzzX(f *testing.F)` in a _test.go file) for -Time each, so a new
# target is picked up without editing the workflow. -Race builds with the race detector (needs CGO_ENABLED=1).
# -List prints "package target" per target and runs nothing. A failing input is left in testdata/fuzz of its package:
# the workflow uploads it. Exits 1 if any target failed.
param([ValidatePattern('^\d+[smh]$')][string]$Time = '3m', [switch]$Race, [switch]$List)
$ErrorActionPreference = 'Stop'
$engine = Join-Path $PSScriptRoot '..\..\engine' | Resolve-Path | ForEach-Object Path
$targets = foreach ($f in Get-ChildItem $engine -Recurse -Filter '*_test.go') {
    foreach ($m in Select-String -Path $f.FullName -Pattern '^func (Fuzz\w+)\(\w+ \*testing\.F\)') {
        [pscustomobject]@{ Dir = $f.DirectoryName; Pkg = './' + ($f.DirectoryName.Substring($engine.Length + 1) -replace '\\', '/'); Name = $m.Matches[0].Groups[1].Value }
    }
}
$targets = @($targets | Sort-Object Pkg, Name)
if ($List) { $targets | ForEach-Object { "$($_.Pkg) $($_.Name)" }; return }
if (-not $targets.Count) { throw 'no fuzz targets found' }
$failed = 0
Push-Location $engine
try {
    foreach ($t in $targets) {
        $args_ = @('test', '-run', '^$', '-fuzz', "^$($t.Name)$", '-fuzztime', $Time) + $(if ($Race) { '-race' } else { @() }) + $t.Pkg
        Write-Host "> go $($args_ -join ' ')"
        & go @args_
        if ($LASTEXITCODE) { $failed++; Write-Host "::error::$($t.Pkg) $($t.Name) failed" }
    }
} finally { Pop-Location }
if ($failed) { exit 1 }
