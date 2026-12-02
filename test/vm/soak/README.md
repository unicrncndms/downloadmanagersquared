# Soak test (DMSTEST)

Runs DMSÂ² for hours with a steady mix of work and logs the engine's resources every minute. Leaks show only over hours. Not run in CI.

```
powershell -ExecutionPolicy Bypass -Command "& test\vm\soak\run.ps1 -Hours 6 -Url <big file>,<one on another host> -Magnet <magnet> -FolderUrl <zip> `
  -Adapter Ethernet2 -ResolveUrl <per-IP page> -Tunnel <iface id> -TunnelConf C:\dmst\tun.conf"
```

Every option is optional; leave one out and that part of the mix is skipped. `-Url` takes several links, used in turn: one speed-test host rate-limits hours of parallel parts (OVH answered 429 and stopped taking connections after 10 minutes). `-Limit` caps all downloads together, 4 MB/s by default (0: none); run it with `-Command`, as `-File` passes `a,b` as one string. `-Adapter` must not be the one ssh uses. Needs `C:\dmst\e2e\lib.ps1`.

- Load: three large HTTP downloads (each removed with its file when it finishes, and replaced), a torrent (downloads, then seeds), a Download as folder, a resolve every 30 minutes, the adapter off and on every 10-20 minutes at random, the tunnel removed and imported again every hour.
- `soak-<time>.csv`: minutes, working set, private bytes, CPU %, handles, threads, goroutines (from the `Engine: N goroutines` line of the `diagnostics` call), Firefox working set.
- `soak-<time>.summary.txt`: start, peak, end and slope per hour of each value. A value that keeps growing gets its own ticket with the CSV attached.
- `-SummarizeOnly file.csv` prints the summary of an earlier CSV, on any machine.

Not covered: the extension's popup is not opened every 5 minutes (a script can't open it); the engine's Downloads window is opened instead (`openManager`). The resolve needs a browser with the extension to answer it. The 6 h run itself is not done: Robin must run it and paste the summary into the ticket.

## Finite queue load on DMSTEST

Start the local range fixture from the [fault suite](../fault/README.md#local-test-fixture). Use the VM's interface IPv4 address in the URL so connections bound to that interface can reach it. Run from PowerShell on DMSTEST.

```powershell
$fixtureHost = '<DMSTEST interface IPv4 address>'
$hash = Get-Content C:\dmst\review-fixtures\fixture.sha256
.\test\vm\soak\run.ps1 -Url "http://${fixtureHost}:8765/fixture.bin" -BatchCount 250 -BatchParallel 4 -BatchSha256 $hash -BatchBytes 262144 -Hours 0.1 -IntervalSec 2
```

The example uses a VM with 8 logical processors and about 4.3 GiB RAM. Keep at least 1 GiB of disk headroom above the 63 MiB batch and finish within six minutes. Record CPU, working set, private bytes, handles, and peak queued and running jobs from the CSV. The running count includes jobs yielding their slot while retrying. Run with only the test downloads active to separate the batch from background load. Completion requires an independent SHA-256 match for every file.
