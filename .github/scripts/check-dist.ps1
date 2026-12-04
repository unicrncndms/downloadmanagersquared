# Checks what build.ps1 put in dist\ before it is uploaded or released: the three packages hold exactly what
# they should (no dev pages, tests, Go source or stray exe), the Chromium zip's manifest has no `key` and the
# Firefox one has the add-on id, and the engine exe holds no dev window or pages flag. -Version also checks
# the manifests' version. Exits 1 with every problem listed.
param([string]$Dist = (Join-Path $PSScriptRoot '..\..\dist'), [string]$Version)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$bad = [System.Collections.Generic.List[string]]::new()

function Get-ZipEntries($zip) {
    $z = [IO.Compression.ZipFile]::OpenRead($zip)
    try { $names = @($z.Entries | ForEach-Object FullName) } finally { $z.Dispose() }
    ,$names
}
function Get-ZipText($zip, $name) {
    $z = [IO.Compression.ZipFile]::OpenRead($zip)
    try {
        $e = $z.GetEntry($name)
        if (-not $e) { return $null }
        $r = [IO.StreamReader]::new($e.Open()); try { $r.ReadToEnd() } finally { $r.Dispose() }
    } finally { $z.Dispose() }
}
function Test-Zip($name, [scriptblock]$Check) {
    $zip = Join-Path $Dist $name
    if (-not (Test-Path $zip)) { $bad.Add("$name is missing"); return }
    & $Check $zip
}

# The release zip: exactly these.
Test-Zip 'downloadmanagersquared-windows.zip' {
    param($zip)
    $want = 'LICENSE', 'README.txt', 'THIRD-PARTY-NOTICES', 'dms-engine.exe', 'dms-host.exe'
    $got = (Get-ZipEntries $zip) | Sort-Object
    if (($got -join '|') -ne (($want | Sort-Object) -join '|')) { $bad.Add("downloadmanagersquared-windows.zip holds [$($got -join ', ')], not [$($want -join ', ')]") }
}

# The two extension packages: the extension's own folders, nothing built for development.
$allowed = '^(manifest\.json|resolver-content\.js|(background|content|icons|lib|ui)/.*)$'
$forbidden = '(^|/)(dev|test|tests|bundle|\.scratch|\.claude|node_modules)(/|$)|_test\.|\.go$|\.exe$|\.map$|\.ps1$|\.py$|\.env'
foreach ($name in 'browser-extension-chrome-edge.zip', 'browser-extension-firefox.xpi') {
    Test-Zip $name {
        param($zip)
        foreach ($e in (Get-ZipEntries $zip)) {
            if ($e -notmatch $allowed) { $bad.Add("${name}: $e is not part of the extension") }
            elseif ($e -match $forbidden) { $bad.Add("${name}: $e must not ship") }
        }
        $m = Get-ZipText $zip 'manifest.json' | ConvertFrom-Json
        if ($Version -and $m.version -ne $Version) { $bad.Add("${name}: manifest version $($m.version), not $Version") }
        if ($name -eq 'browser-extension-chrome-edge.zip' -and $m.PSObject.Properties['key']) { $bad.Add("${name}: the manifest has a key, which the Chrome Web Store refuses") }
        if ($name -like '*.xpi' -and $m.browser_specific_settings.gecko.id -ne 'downloadmanagersquared@dms') { $bad.Add("${name}: add-on id is $($m.browser_specific_settings.gecko.id)") }
    }
}

# The engine exe is the release build: no dev window, no pages flag (found by its usage text: a bare
# "-pages" is in the Public Suffix List the engine carries, as git-pages.rit.edu).
$exe = Join-Path $Dist 'dms-engine.exe'
if (Test-Path $exe) {
    $text = [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($exe))
    foreach ($s in 'dms-window-dev', 'the folder holding ui/ and lib/') { if ($text.Contains($s)) { $bad.Add("dms-engine.exe holds the string '$s'") } }
} else { $bad.Add('dms-engine.exe is missing') }

if ($bad.Count) { $bad | ForEach-Object { Write-Host "dist check: $_" }; exit 1 }
Write-Host 'dist check: the packages hold what they should'
