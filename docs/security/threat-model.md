# Threat model

What DMS² protects, who it protects it from, and where the lines are. The seams and their tests are in [attack-surface.md](attack-surface.md). To report a vulnerability, see [SECURITY.md](../../SECURITY.md).

## Assets

- **Your files.** What you download must land where you chose, under the name you can see, and nothing else on the disk is written, replaced or deleted.
- **Your secrets.** Cookies, FTP, SFTP and HTTP logins, the PIA login, WireGuard keys, archive passwords and private-tracker keys. They are sealed with DPAPI at rest ([ADR 0005](../adr/0005-secrets-at-rest-use-dpapi.md)) and stay out of logs, diagnostics and everything the engine sends back.
- **Your privacy.** What is stored, sent, logged and shown must match [PRIVACY.md](../../PRIVACY.md), [SECURITY.md](../../SECURITY.md) and the store listings. A line is never used to see more than it needs, and a tunnel never leaks outside itself.
- **The PC's integrity.** DMS² must not run code it was not given, must not hand a program more rights than it had, and must not open a way in for a page, a peer or a device on the network.
- **The release.** What is in the zip and the `.xpi`, and what the update check accepts, must be what this repository's release workflow built from the tagged source.

## Trust boundaries

```
 web page ----> content script ----> extension background
                                          |
                          native messaging (browser stdio)
                                          |
                                     dms-host.exe
                                          |
                      named pipe (same Windows user only)
                                          |
 Downloads window (WebView2, in memory) -> dms-engine.exe <---- tray, installer, CLI
                                          |
        +----------+-----------+----------+------------+------------+
        |          |           |          |            |            |
     network     disk        OS and      engine-driven  VPN         update
   (servers,   (data       elevation     Chromium       providers   channel
    peers,     folder,     (UAC,         (landing       (PIA API,   (GitHub)
    LAN)       downloads)  registry)     pages)         WireGuard)

 CI and release: source -> GitHub Actions -> zip, .xpi, store uploads -> update check
```

Every arrow is a place where data from a less trusted side enters a more trusted one:

- **Page to extension.** A page controls the links, headers, names, redirects and DOM the extension sees.
- **Extension to host to engine.** The engine treats every argument as hostile, even from the extension (see attacker 8; [ADR 0009](../adr/0009-the-extension-may-call-nearly-every-engine-method.md)).
- **Pipe.** Only the Windows user the engine runs as may connect, and each side checks the other's user.
- **Network to engine.** Servers, peers, trackers, DHT nodes, routers and anyone on a LAN, hotspot or tethered line.
- **Disk.** Files the engine reads back (state, recipes, tunnels, archives) were written by someone, and other users or programs may be able to write them.
- **OS.** The installer, the elevated copy, the DLL search order, the registry Run key and the native-messaging manifests decide what runs with which rights.
- **Engine-driven Chromium.** It loads landing pages the user does not control.
- **CI and release.** Whoever can change a workflow, a tag or a setting can change what ships.

## Attackers in scope

Each is a person or program DMS² must hold the line against. "Promise" is what DMS² keeps, whatever that attacker sends.

1. **Web servers and pages.** Anything they send (headers, file names, redirects, mirrors, Metalink, archives, torrents) and anything a page can make the extension or the resolver do. Promise: a file lands in the chosen folder under a safe name; no read or write outside it; no request to your local network through a redirect from a public host or a server-chosen mirror; no code runs because of a download except by the file's own content; every downloaded file gets the Mark of the Web where the volume can hold it (on exFAT or FAT32 it is not written and the user is not warned; the log says so); opening a file Windows would run asks for confirmation with OK and Cancel first; a page cannot drive the extension or the engine.
2. **Torrent peers, trackers, DHT and web seeds.** Promise: a torrent writes only inside the save folder; trackers and web seeds cannot reach private addresses; a peer cannot crash, hang or fill the disk of the engine; private torrents stay off DHT and PEX.
3. **LAN devices and hostile hotspots**, on every line including mobile and tethered: spoofed DNS, tampered plain HTTP, captive portals, hostile UPnP, NAT-PMP and SSDP answers, a hostile router. Promise: TLS is verified and never skipped; a portal page is never saved as the file; a router or gateway answer cannot point DMS² at another host; DMS² adds no limit to a metered line.
4. **Path observers** (ISP, hotspot). Promise: what each outbound call reveals in cleartext (DNS, SNI, update checks, trackers, client name) is known, minimal and the same as PRIVACY.md says.
5. **The VPN provider, mostly.** A hostile config import, hostile PIA answers, and every tunnel leak (DNS, IPv6, kill switch, wrong line). Promise: an imported config or an API answer cannot run code or write files; under VPN-only nothing leaves outside a tunnel except the listed flows. Only "the provider sees the tunnel's traffic" is out of scope.
6. **Other Windows users on the same PC.** Promise: they cannot reach the pipe, the files, the registry values or the SOCKS proxies of your session.
7. **Programs running as your own user, for escalation only.** Promise: they gain no admin rights through DMS² (the elevated copy, [ADR 0008](../adr/0008-the-elevated-copy-is-held-unchanged.md), the install folder ACL); they cannot plant code or config that DMS² later runs or trusts (state files, DLL search, the Run key, the native-messaging manifest); they cannot pose as the engine or the host. Landed: the data folder is owner-only, a link at its `downloads`, `torrents`, `webview`, `tunnels` or `resolver-profile` is moved aside, the host and engine dial the pipe only when its server is the `dms-engine.exe` beside them, DLLs load from the exe's folder and System32 only, the downloaded update exe is held and its digest checked again before it starts, and the engine's opt-in profiling writes local files without a debug listener. Reading your own data stays out of scope.
8. **A compromised browser renderer, content script or extension page** (defense in depth). Promise: even with the whole engine API of ADR 0009 the engine gives no code execution, no read-back of arbitrary files, no write outside what a user could pick, no secret out (PIA password, other sites' cookies, logins) and no UNC or NTLM leak. A weak point in the content scripts alone is tested like any other.
9. **Denial of service.** Promise: no hostile input crashes, hangs or exhausts the engine or the extension (bombs, endless headers, slowloris, huge torrents and Metalinks, hostile pipe and native messages, growing maps).
10. **Libraries.** Promise: CI runs govulncheck and fails on a known vulnerability in code the engine calls, and versions are pinned (the one `replace` is the in-repo `envpprof` stub); every parser that takes hostile input, DMS²'s own or a library's, is fuzzed.
11. **Release and GitHub compromise, partly.** Promise: CI checks the live protection settings (release reviewer rule, `v*` tag policy, read-only default token); the release's exes and zips carry build provenance (`gh attestation verify`). The engine verifies the Ed25519 signature over the release version, asset name and asset SHA-256 with its embedded public key. An update requires both a valid signature and a downloaded asset matching the signed digest.
12. **Privacy against everyone above.** Promise: what is stored, sent, logged and shown matches the documents. Each claim in PRIVACY.md, SECURITY.md and the store listings has a test or a review step.

## Out of scope

- **PC administrators.** They can read your files and talk to the engine as you can.
- **Compromise of a browser extension store** (AMO, Chrome Web Store signing). The stores sign what they are given.
- **The downloaded file's own content.** DMS² does not scan files. It marks them (Mark of the Web) and does not open them on its own. A file that is malware is the site's and your choice.
- **The VPN provider seeing the tunnel's traffic.** That is what a VPN provider does.
- **Programs running as your own user reading your own data.** Same rights, same files. Escalation by such a program is in scope (attacker 7).
