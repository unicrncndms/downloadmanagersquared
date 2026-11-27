# Throws unless -Xpi is a zip whose manifest is DMS²'s Firefox add-on at -Version. Used on the file AMO signed,
# before it is attached to the release.
param([Parameter(Mandatory)][string]$Xpi, [Parameter(Mandatory)][string]$Version)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
try { $z = [IO.Compression.ZipFile]::OpenRead($Xpi) } catch { throw "$Xpi is not a zip" }
try {
    $e = $z.GetEntry('manifest.json')
    if (-not $e) { throw "$Xpi has no manifest.json" }
    $r = [IO.StreamReader]::new($e.Open()); try { $m = $r.ReadToEnd() | ConvertFrom-Json } finally { $r.Dispose() }
} finally { $z.Dispose() }
if ($m.browser_specific_settings.gecko.id -ne 'downloadmanagersquared@dms') { throw "$Xpi's add-on id is '$($m.browser_specific_settings.gecko.id)', not downloadmanagersquared@dms" }
if ($m.version -ne $Version) { throw "$Xpi is version $($m.version), not $Version" }
