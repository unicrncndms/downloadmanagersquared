# Fault-injection suite (DMSTEST)

Starts real downloads and breaks them on purpose. A case passes only if the download finishes by itself, with no click, and the file's SHA-256 matches the source. Not run in CI: it needs the VM, administrator rights and the network.

```
ssh dms-vm
powershell -ExecutionPolicy Bypass -File test\vm\fault\run.ps1 -Url <https url> -Sha256 <hex> -Adapter Ethernet2 -AllAdapters Ethernet2,Ethernet3 `
  -ZipUrl <url> -ZipManifest zip.json -RarUrl <url> -RarManifest rar.json -Tunnel <interface id>
```

- `-Url`: a public file of 1-4 GB from a CDN that supports ranges. The VM can't use a test server on the host: each line's proxy refuses local addresses. Get its SHA-256 once from a normal download.
- `-Adapter`: the line that may be dropped. Never the one ssh uses, or the suite cuts itself off. `-AllAdapters` is every DMSÂ² line that may drop together (case 2).
- `-ZipManifest`, `-RarManifest`: JSON `{"relative\\path": "sha256", ...}` of what the archive holds.
- `-Cases 1,3`: run only some. Needs `C:\dmst\e2e\lib.ps1` (`Call <method> @{...}`).

| Case | What is broken | Passes if |
|---|---|---|
| 1a, 1b | one adapter off at 30%, on at 60% / left off | file correct, no click |
| 2 | every adapter off for 2 min | file correct |
| 3 | `Stop-Process -Force` on the engine at 40% | the suite restarts it, file correct |
| 4 | engine killed during extraction (ZIP, RAR), Keep until extracted | files match the manifest; archive deleted afterwards (ADR 0007) |
| 5 | download folder is a 512 MB VHD | pauses with a space status; after the VHD grows, one resume (by design: a full disk waits for the user), then file correct |
| 6 | engine process suspended 5 min (stands in for sleep) | file correct |
| 7 | tunnel killed; download is VPN-only | stops, no growth over a bare line |
| 8 | a synthetic malformed state record is added while the engine is stopped | the record is set aside and an unaffected download still completes with the expected hash |

Each case adds a row (case, pass or fail, seconds, detail with the engine's status text) to `results.csv` and the table printed at the end. Exit code 1 on any fail. Every failure gets its own ticket.

The suite was written without being run on the VM: the parameter names of some `Call` methods (`setFolder`, `chooseVpn`, `removeTunnel`) and the state fields (`dir`, `filename`, `label`, `folder.files`) come from the engine source and may need a small fix on the first run.

## Local test fixture

On DMSTEST, build and run the fixture in a separate PowerShell session. Choose the IPv4 address of the test interface. A connection bound to an interface cannot reach the VM's loopback address.

```powershell
go build -o C:\dmst\review-fixture.exe test/vm/fault/fixture.go
C:\dmst\review-fixture.exe -addr <DMSTEST-interface-IPv4>:8765 -dir C:\dmst\review-fixtures
```

The server provides a range-capable 256 KiB binary and a stored ZIP with 24 entries. Use `fixture.sha256` for the binary and `zip.json` for the extracted files. Stop the fixture when the run finishes.

For case 8, specify `-DataDir` for the running test engine and pass the fixture URL and SHA-256. The script creates a new malformed state record with a unique ID and retains the quarantined copy for inspection. Pass `-Cases 4,8` with `-ZipUrl` and `-ZipManifest` to include archive interruption. Case 4 requires an extraction long enough to sample. Use `-ArchiveLimit 524288` for the local ZIP fixture to leave time to interrupt extraction.
