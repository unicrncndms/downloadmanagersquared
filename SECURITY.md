# Security

## Reporting a vulnerability

Please report it privately: on GitHub, open the repository's **Security** tab and choose **Report a vulnerability**. Don't open a public issue for it. The report stays private until a fix is released.

Supported: the latest release only.

## In scope

- The engine (`dms-engine.exe`), the native-messaging relay (`dms-host.exe`) and the browser extension
- The installer and the release pipeline (what ends up in the zip and the `.xpi` Mozilla signs)
- How DMS² stores your settings, download list, cookies, WireGuard configs and PIA login
- What the log and *Copy diagnostics* leave out at each *Log privacy* level: a password, cookie or token that gets through is a vulnerability
- Who DMS² protects against, and what it promises against each: the [threat model](docs/security/threat-model.md)

Out of scope: the sites you download from, your VPN provider, and the libraries DMS² uses, unless DMS² uses them unsafely (report those upstream too). CI runs govulncheck on every change and fails on a known vulnerability in code the engine actually calls; versions of the libraries are pinned, and every parser of hostile input has a fuzz target.

## What DMS² keeps out, and what it doesn't

The engine's named pipe only admits the Windows user the engine runs as; it skips any request line over 4 MiB, and a request that fails inside the engine gets an error back instead of bringing it down. Each connection's SOCKS5 proxy listens on loopback, looks up the process at the other end of every connection and refuses it unless it belongs to that same user, refusing too when it can't tell. The proxies connect only to public addresses. IPv6 targets require IPv6 on the connection.

Against other programs running as your own user, DMS² keeps one promise: they gain no more rights through it. They can read your files and talk to the engine, as you can, but the engine's data folder is owner-only (your user and SYSTEM), the host and the engine dial the pipe only when its server runs the `dms-engine.exe` beside them, so a program that took the pipe name first gets no calls, and both load DLLs only from their own folder and System32. A junction or symlink at the data folder's `downloads`, `torrents`, `webview`, `tunnels` or `resolver-profile` is moved aside at start. A state file that crashed the engine while loading, or in the first 30 seconds after start, is set aside as `<id>.json.broken`; `recipes.json` and `stepbacks.json` over 4 MiB are not read. With both the engine and the extension at 1.2.0 or later, the queue state of downloads taken from a private window stays in memory. The engine's opt-in profiling writes local files. It does not link `net/http/pprof` or the upstream `envpprof` implementation, so `GOPPROF` opens no debug listener. A tray clipboard add takes at most 100 links of at most 8 KiB each. A same-user program can still read what you can read, so it is not protected against; neither are the PC's administrators. See [PRIVACY.md](PRIVACY.md) for what is stored and where.

A compromised browser renderer, content script or extension page can call every engine method the extension can ([ADR 0009](docs/adr/0009-the-extension-may-call-nearly-every-engine-method.md)). The aim is that even then it gets no code execution, no read-back of arbitrary files, no write outside a folder you could pick, no secret out (PIA password, other sites' cookies, logins) and no UNC or NTLM leak. This is defense in depth and not yet a promise: what is tested and what is still missing is listed under the `E-RPC-` seams of [docs/security/attack-surface.md](docs/security/attack-surface.md).

## Updates

Firefox gets extension updates from addons.mozilla.org and requires Mozilla's signature. Chrome and Edge get extension updates from the Chrome Web Store. (Builds before 0.12.0 updated from this repository's releases and move to addons.mozilla.org with 0.12.0.) To decide on updates yourself, open `about:addons`, choose downloadmanagersquared, and set **Allow automatic updates** to **Off**. The engine updates only when you press **Update now**: it downloads the release zip from github.com over HTTPS, checks the signature over the release version, zip name and SHA-256 with the built-in DMS² release key and checks the downloaded zip against that digest, takes only `dms-engine.exe` out of it and runs it, which upgrades the install the usual way and asks before quitting if at least 1 GiB would have to be downloaded again. Right after the check the downloaded exe is held open and its digest checked again, so a same-user program can't swap it in the temp folder before it starts. Nothing is ever installed automatically; the binaries are not code-signed (Windows has no publisher name to show) and you can still run a newer `dms-engine.exe` yourself instead.

To check that a release's zip, `dms-engine.exe` or `dms-host.exe` was built by this repository's release workflow from the tagged source, run `gh attestation verify <file> --repo unicrncndms/downloadmanagersquared`. It shows the workflow run and commit; it doesn't mean the build is reproducible.
