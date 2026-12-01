# One flow in Firefox, Chrome and Edge on DMSTEST: capture, context menu, magnet, resolve, engine restart, sleeping worker.
#   powershell -ExecutionPolicy Bypass -File test\vm\browsers\run.ps1 -Browser all -PageUrl https://host/page.html -BigUrl <url> `
#       -ResolveUrl <per-IP link> -RecipeJson recipe.json
# -PageUrl is a public copy of page.html here (links #big, #magnet, #resolve). Needs node 22+ and C:\dmst\e2e\lib.ps1. See README.md.
param(
    [ValidateSet('firefox', 'chrome', 'edge', 'all')][string]$Browser = 'all',
    [Parameter(Mandatory)][string]$PageUrl,
    [Parameter(Mandatory)][string]$BigUrl,      # the href of #big: 100 MB or more, so DMS² takes it over
    [string]$ResolveUrl,                        # the href of #resolve; the step is skipped without it and -RecipeJson
    [string]$RecipeJson,                        # {"host":"...","recipe":{...}} recorded once (as in test\vm\upgrade)
    [string]$FirefoxExtension = 'C:\dmst\ffx',
    [string]$ChromiumExtension = 'C:\dmst\chromtest\chromium',
    [string]$FirefoxUuid = $env:DMS_FF_UUID,    # the extension's internal UUID (about:debugging), for the background steps
    [string]$Results
)
# In a script with [Parameter()], PowerShell 5.1 binds defaults before $PSScriptRoot is set: the defaults that use it are filled here.
if (-not $Results) { $Results = Join-Path $PSScriptRoot 'results.csv' }
. (Join-Path $PSScriptRoot '..\common.ps1')
. Import-VmLib # dot-sourced: lib.ps1's Call must land in this script's scope
$driver = Join-Path $PSScriptRoot 'driver.mjs'
$exe = @{
    firefox = "$env:ProgramFiles\Mozilla Firefox\firefox.exe"
    chrome  = "$env:ProgramFiles\Google\Chrome\Application\chrome.exe"
    edge    = "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe"
}
$ports = @{ firefox = 9222; chrome = 9223; edge = 9224 }
$names = if ($Browser -eq 'all') { 'firefox', 'chrome', 'edge' } else { , $Browser }

function Drive([string]$Kind, [int]$Port, [string]$Cmd, [string]$Arg) {
    $out = node $driver $Kind $Port $Cmd $Arg 2>&1
    if ($LASTEXITCODE -ne 0) { throw "driver $Cmd $Arg : $out" }
    $out
}
function Wait-Until([scriptblock]$Cond, [int]$Sec, [string]$What) {
    $end = (Get-Date).AddSeconds($Sec)
    while ((Get-Date) -lt $end) { if (& $Cond) { return }; Start-Sleep 2 }
    throw "timed out after $Sec s: $What"
}
function Find-Job([string]$Part) { @((Call getState @{}).downloads) | Where-Object { $_.url -like "*$Part*" } | Select-Object -First 1 }
function Start-Engine { if (-not (Get-Process dms-engine -ErrorAction SilentlyContinue)) { Start-Process "$env:ProgramFiles\downloadmanagersquared\dms-engine.exe" }; Wait-Until { try { Call version @{}; $true } catch { $false } } 60 'the engine answers' }

foreach ($b in $names) {
    $port = $ports[$b]; $kind = if ($b -eq 'firefox') { 'firefox' } else { 'chromium' }
    $profile = Join-Path $env:TEMP "dms-browsers-$b"
    if (Test-Path $profile) { Remove-Item -Recurse -Force $profile }
    $p = $null
    try {
        Start-Engine
        Get-Process dms-engine | Out-Null
        # 1. load the build
        if ($b -eq 'firefox') {
            $p = Start-Process $exe.firefox -PassThru -ArgumentList '--no-remote', '--profile', "`"$profile`"", '--remote-debugging-port', $port, 'about:blank'
            Wait-Until { try { (Invoke-WebRequest "http://127.0.0.1:$port/json/version" -UseBasicParsing -TimeoutSec 2) -ne $null } catch { $false } } 30 'Firefox remote debugging'
            Check "$b load the build" { Drive firefox $port install $FirefoxExtension | Out-Null; if (-not $FirefoxUuid) { throw 'set -FirefoxUuid / DMS_FF_UUID (about:debugging) for the background steps' }; $true }
            $env:DMS_FF_UUID = $FirefoxUuid
        } else {
            $p = Start-Process $exe[$b] -PassThru -ArgumentList "--remote-debugging-port=$port", "--user-data-dir=`"$profile`"", "--load-extension=`"$ChromiumExtension`"", '--disable-features=DisableLoadExtensionCommandLineSwitch', 'about:blank'
            Check "$b load the build" { Wait-Until { try { (Drive chromium $port bg 'Engine.connected') -ne $null } catch { $false } } 30 'the extension background'; $true }
        }
        Wait-Until { try { (Drive $kind $port bg 'Engine.connected') -eq 'true' } catch { $false } } 60 'extension connected to the engine'
        Drive $kind $port open $PageUrl | Out-Null; Start-Sleep 3

        # 2. capture: the browser's own download is gone, the engine has it
        Check "$b capture a link click" {
            Drive $kind $port click '#big' | Out-Null
            Wait-Until { Find-Job ($BigUrl -replace '^https?://', '') } 30 'the engine got the download'
            $own = Drive $kind $port bg "(globalThis.browser || chrome).downloads.search({ state: 'in_progress' }).then((d) => d.filter((x) => x.url.includes('$([uri]$BigUrl | ForEach-Object Host)')).length)"
            if ($own -ne '0') { throw "the browser still has $own download(s) of its own" }
            $true
        }
        # 3. context menu, through the extension's handler (the real OS menu is manual, see README)
        Check "$b context menu: Download with DMS2 (handler)" {
            $u = "$BigUrl?ctx=1"
            Drive $kind $port bg "Capture.handOff({ url: '$u', pageUrl: '$PageUrl' }).then(() => true)" | Out-Null
            Wait-Until { Find-Job 'ctx=1' } 30 'the engine got the link'; $true
        }
        # 4. magnet
        Check "$b magnet link reaches the engine" {
            Drive $kind $port click '#magnet' | Out-Null
            Wait-Until { Find-Job 'magnet:' } 30 'the engine got the magnet'; $true
        }
        # 5. resolve: replay a recorded recipe, one link per line
        if ($ResolveUrl -and $RecipeJson) {
            Check "$b resolve gives one link per line" {
                $r = Get-Content -Raw $RecipeJson | ConvertFrom-Json
                Call setRecipe @{ host = $r.host; recipe = $r.recipe } | Out-Null
                Drive $kind $port click '#resolve' | Out-Null
                $lines = @((Call getState @{}).interfaces | Where-Object { $_.enabled -ne $false }).Count
                Wait-Until { $j = Find-Job ($ResolveUrl -replace '^https?://', ''); $j -and @($j.links.PSObject.Properties).Count -ge [math]::Min(2, $lines) } 180 'a link per line'; $true
            }
        } else { Write-Host "skip $b resolve: no -ResolveUrl/-RecipeJson" }
        # 6. engine restart: offline in the extension, then back by itself
        Check "$b engine restart: offline, then recovers" {
            Get-Process dms-engine | Stop-Process -Force
            Wait-Until { (Drive $kind $port bg 'Engine.connected') -eq 'false' } 30 'the extension shows offline'
            Start-Engine # the host starts it when asked; here it is started directly, the extension must reconnect without a click
            Wait-Until { (Drive $kind $port bg 'Engine.connected') -eq 'true' } 90 'the extension reconnects'; $true
        }
        # 7. Chromium: let the service worker sleep, then capture again
        if ($kind -eq 'chromium') {
            Check "$b service worker asleep, then capture" {
                Start-Sleep 45 # no driver connection meanwhile: DevTools attached keeps a worker awake
                Drive $kind $port click '#big' | Out-Null # the page is still open; a click wakes the worker through the browser's download event
                Wait-Until { @((Call getState @{}).downloads | Where-Object { $_.url -like "*$([uri]$BigUrl | ForEach-Object Host)*" }).Count -ge 3 } 60 'a fresh download after the sleep'; $true
            }
        }
    } catch { Check "$b setup" { throw $_.Exception.Message } }
    finally { if ($p) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
}
Show-Results $Results
