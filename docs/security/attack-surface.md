# Attack surface

Every place where input from outside crosses into DMS², and the tests that keep it safe. It is the single source for security testing: a security review starts here, and so does a test for a new input. The attackers are numbered as in the [threat model](threat-model.md). To report a vulnerability, see [SECURITY.md](../../SECURITY.md).

## How a seam is written

- **Id.** `E-` engine, `X-` extension, `S-` scripts, CI and release, `P-` privacy. An id never changes or moves; it is what tests and reviews cite.
- **Attackers.** The numbers from the threat model that can reach the seam.
- **Entry.** The file and function (or the setting) where the input is first read. Look up the function by name.
- **Checks that must hold.** What the code does with that input. Each one is a promise.
- **Covered now.** The tests that exist: test file (relative to `engine/internal/` for Go, to the repository for the rest) and test name.
- **Tests: must cover.** Cases the seam's tests must include. A test that covers one is added under the seam it belongs to, and the item stays as the requirement it satisfies.

Paths in Go entries are relative to `engine/internal/` unless they start with `engine/` or `i/` (short for `engine/internal/`).


## Engine IPC and RPC

The named pipe, the host relay and every RPC method. The engine treats every argument as hostile, whoever sends it.

### E-PIPE: Named pipe listener and Dial owner check
- Attackers: 6, 7, 9
- Entry: engine/internal/ipc/ipc.go: `Listen`, `Serve`, `serveConn`, `Dial`, `serverUser`.
- Checks that must hold: The pipe name carries the user SID. The DACL admits only that user and is protected. Remote clients are refused (FILE_PIPE_REJECT_REMOTE_CLIENTS). The first instance is created exclusively, so a taken name fails `Listen`. `Dial` refuses a server whose process user is another SID, and refuses when the owner cannot be read. A line is capped at 4 MiB (an oversized line is skipped, the connection carries on). At most 64 calls are in flight per client. The write queue holds 4096 lines and a write has a 10 s deadline. A panic in a call answers "internal error". Malformed JSON lines are skipped. There is no authentication beyond the DACL.
- Covered now: engine/internal/ipc/ipc_test.go:TestPipeNameHoldsTheUsersSID, TestDialReachesAnEngineOfTheSameUser, TestDialRefusesAServerOfAnotherUser (serverUser faked), TestListenFailsWhileTheNameIsTaken, TestCallReturnsTheResultPastEvents; ipc/limits_test.go:TestAnOversizedLineIsRefusedAndTheConnectionCarriesOn, TestMalformedLinesAreSkipped, TestAPanickingCallAnswersWithAnErrorAndTheEngineLives.
- Tests: must cover
  - To the real pipe as a different user / from a restricted token / a low-integrity process and expects access denied (the DACL string is never asserted)
  - The DACL stays protected and has no SYSTEM/Everyone ACE
  - Remote (\host\pipe) refusal
  - MaxInflight flood, maxQueued drop, or the 10 s write deadline against a client that never reads
  - A pre-created pipe by an attacker process makes the engine refuse to start (FILE_CREATE) rather than serve on a pipe someone else holds

### E-PIPE-SQUAT: posing as the engine before or after it runs
- Attackers: 6, 7, 9
- Entry: engine/internal/ipc/ipc.go: `Dial`, `Listen`; engine/cmd/dms-host/main.go: `connect`, `startEngine`; engine/internal/winutil/updateguard.go: `WaitUpdate`, `HoldUpdate` (mutex `Local\downloadmanagersquared-updating`).
- Checks that must hold: The first pipe instance is created exclusively, so a squatter that exists first makes the engine fail to listen instead of serving on its pipe. `Dial` accepts a server only when its process user equals the SID. The host waits at most 60 s on the update mutex. If it is still held, the host does not start the engine and the connection fails ("DMS² was being updated or removed"); once it is free, the host starts the engine and retries `Dial` for 10 s. A same-user process can compute the pipe name and create the mutex: the engine and host must not give such a process anything it could not already do as that user. Beyond the user check, `Dial` (host and engine both) connects only when the pipe's server process runs the `dms-engine.exe` beside the dialling exe (`engineImage`), so a same-user process that took the name first gets no calls.
- Covered now: ipc_test.go:TestDialRefusesAServerOfAnotherUser (serverUser faked), TestListenFailsWhileTheNameIsTaken, TestDialRefusesASquatterThatIsNotTheEngineImage.
- Tests: must cover
  - A test that `WaitUpdate` returns after `updateWait` when a mutex is held forever, and that the host then fails the connection instead of starting the engine
  - The mutex created by another user (Local\ is per session, so a second session cannot) and by a low-integrity process
  - `HoldUpdate` release path when the holder is killed (abandoned mutex returns WAIT_ABANDONED, handled)

### E-HOST: dms-host relay and native messaging framing
- Attackers: 7, 9
- Entry: engine/cmd/dms-host/main.go: `main`, `relayIn`, `relayOut`, `readFrame`, `withBrowser`, `connect`, `startEngine`.
- Checks that must hold: A console stdin short-circuits. The frame length prefix is capped at ipc.MaxMessage-1; a longer frame is read past and answered by its id. Non-JSON is dropped by json.Compact. For the extension path, `hello` params.browser is overwritten by the host with the parent process exe and dropped if unknown; any other client (the Downloads window bridge, a direct pipe client) sends its own `hello` and is covered by E-HELLO-BROWSER. `connect` uses ipc.Dial, so the owner check of E-PIPE applies. Engine lines over 1 MiB go to the browser in chunks and over 64 MiB are dropped. `startEngine` launches dms-engine.exe from the host's own directory. Every other method passes unchanged: the engine decides (ADR 0009).
- Covered now: engine/cmd/dms-host/main_test.go:TestHelloCarriesTheBrowser, TestAnOversizedFrameFromTheBrowserIsSkipped, TestAnOversizedFrameIsAnsweredToTheBrowserByItsId, TestALineTooLongForTheBrowserGoesInChunks, TestALineTooLongForTheBrowserIsSkippedAndSaidSo, TestPickFolderLetsTheEngineComeToTheFront.
- Tests: must cover
  - Fuzz/short-read test of readFrame (length prefix of 0, 0xFFFFFFFF, EOF mid-frame; make([]byte,n) is allocated only after the max check, but n=max allocs 4 MiB per frame)
  - A hello with `"params":"string"` or `"browser"` nested differently still ends with the host's value
  - ParentExe is a non-browser (the engine trusts any exe the parent is; same-user, pinned by ADR)

### E-HELLO-BROWSER: `hello` names a browser exe that the engine later starts
- Attackers: 7, 8
- Entry: engine/internal/engine/api.go: `hello` (sets cl.extension, cl.browser, cl.userAgent, e.browser); engine/internal/engine/clients.go and windowhost.go: `startBrowser`, `openInBrowser`; engine/internal/winutil/browser.go: `OpenBrowser`, `browserLaunch`; `add` copies the connection's browser into the request.
- Checks that must hold: Through dms-host the browser value is the parent process exe, replaced by the host. For any other client the value is hostile: the engine must start only an exe that `winutil.Browsers` lists, never a UNC path or a path a client names freely, and must bound `userAgent` and refuse CR/LF in it. A second `hello` must not widen what the first allowed.
- Covered now: engine/cmd/dms-host/main_test.go:TestHelloCarriesTheBrowser
- Tests: must cover
  - `hello` with a 1 MiB `userAgent` (stored in `e.userAgent` and logged), with CR/LF in `userAgent`
  - `hello` sent twice from the window bridge
  - `browser` with UNC (`\\host\share\a.exe` would be fetched and run: NTLM + code)

### E-RPC: RPC dispatch, every method
- Attackers: 8
- Entry: engine/internal/engine/api.go: `methods`, `Call`, `decode`; api_settings.go; settings.go: `normalize`; asks.go: `answerAsk`.
- Checks that must hold: Every id goes through the queue, so an unknown id errors. An unknown method errors, and every call errors during shutdown. Params decode into typed structs; a wrong type fails the call. `deleteFile` acts only on a finished download, through the recycle bin; `open` and `again` act only on a finished download. Folder params need an absolute path with a volume. `setHashes` checks hex length. `setSettings` is normalized: numbers, enums, colours, hosts, folder rules and the queue window are clamped, and `setInterface` labels are capped at 40 runes. `resolved` needs a known download id. `answerAsk` needs a choice that is a key of the held question. `quit` and `restartCost` are refused for a connection that said hello as the extension; a compromised page can send `hello`, which sets that flag and so gets those two refused, but also gets the extension's attribution on `add`. Every other method is allowed (ADR 0009); what a hostile caller can do with them is in E-RPC-CODEEXEC, E-RPC-PATHS, E-RPC-READBACK and E-RPC-PROMPTS.
- Covered now: extension/test/protocol.test.js ("every method the extension calls exists in the engine", "every engine method is called by the extension or listed..."); engine/internal/engine/files_test.go:TestQuitSavesStateBeforeThePipeCloses, TestOpenDeleteFileAndAgainActOnAFinishedDownload; settings_page_test.go:TestCheckSaveDir, TestCleanHosts, TestAlwaysCaptureCleaned, TestPeersPerLineDefaultsAndStaysInRange; save_folder_test.go:TestAddAndSetDirTakeAFolderChosen; download/rename_test.go:TestCleanFileName, TestRenameRefusedWhereTheNameIsNotOurs; engine_test.go:TestArchiveKeepingIsSetThroughSetSettings, TestVPNProviderIsSetThroughSetSettings; recordrecipe_test.go:TestRecipesAreKeptByTheEngineForEveryBrowser, TestStepBacksAreSharedByEveryBrowser; asks_test.go:TestExistingFileFollowsTheSetting.
- Tests: must cover
  - Quit/restartCost return errNotForExtension after hello
  - Calling every method with garbage params (null, wrong types, huge or negative numbers, missing id) expecting an error and no panic (ipc's recover is the only net; TestAPanickingCallAnswersWithAnErrorAndTheEngineLives uses a fake handler)
  - A UNC or device path (`\\host\share`, `\\?\C:\`, `C:rel`) is refused or accepted on purpose by cleanDir, SetFolderInto, saveDir

### E-ADD: add (URL, file, filePath, magnet, dir)
- Attackers: 1, 8
- Entry: engine/internal/engine/add.go: `Add`, `addLocalFile`, `AddUnlessKnown`; api.go: `add`.
- Checks that must hold: `dir` is absolute with a volume. The scheme must be http(s), ftp(s), sftp or magnet. FTP and SFTP logins are split off into sealed secrets. The file name goes through `SanitizeFilename`. The checksum is parsed. `file` and `filePath` are capped at 16 MiB and must end `.torrent`, `.meta4` or `.metalink`. A `.torrent` or `.meta4` URL is fetched with a 30 s timeout and a 16 MiB cap, with the user's cookie, referer and user agent.
- Covered now: engine/internal/engine/save_folder_test.go:TestAddAndSetDirTakeAFolderChosen; folder_api_test.go:TestAddCanSwitchDownloadAsFolderOnOrOff; download/ftp_test.go and sftp_test.go (login split); download/sanitize_test.go:TestSanitizeFilename; engine/dups_test.go, dupkey_test.go (duplicate keys).
- Tests: must cover
  - Add with `file:///`, `javascript:`, `data:`, `ws:`, `//host`, leading whitespace/NUL/newline, a 1 MiB URL, `http://u:p@host`, `filePath` naming a device (`\\.\pipe\x`, `CON`), a directory, a huge file, a UNC path
  - `file` base64 with trailing garbage
  - `.torrent` with a bencode bomb (E-TORRENT)
  - `dir` UNC or `\\?\`
  - A .torrent/.meta4 URL that redirects (E-REDIRECT-MIRROR)
  - AddUnlessKnown with 1e5 clipboard links

### E-ADD-FIELDS: raw filename, cookie, referer, userAgent, pageUrl, cookieStore, checksum from the extension, and what the engine hands back
- Attackers: 1, 8
- Entry: engine/internal/engine/add.go: `AddRequest`, `Add` (builds `download.State`); api.go: `add` (copies the connection's browser exe and user agent into the request; the extension cannot choose `Browser`).
- Checks that must hold: The cookie and login are sealed secrets and are cleared on completion. A filename from the extension goes through `SanitizeFilename`. The checksum is parsed. The cookie store id is used only to pick the cookie store for a resolve. The cookie goes only to the source URL and its resolved link, not to mirrors.
- Covered now: download/sanitize_test.go:TestSanitizeFilename; download/checksum_test.go:TestParseChecksum; download/secret_test.go:TestASavedStateHoldsNoReadableCookie; engine/files_test.go:TestPlainCookiesFromAnOlderVersionAreEncryptedRightAway, TestACompletedDownloadKeepsNoCookie; engine/browsers_test.go:TestAResolveCarriesTheDownloadsCookieStore.
- Tests: must cover
  - `pageUrl`/`cookieStore` containing `"`, `<`, newline, `javascript:` or 1 MiB are bounded before the `resolve` event and the Summary (extension side escapes with textContent? see extension seams)
  - `again` re-adds `Summary.URL` with the referer/cookie preserved or dropped on purpose
  - `filename` with `\r\n`, NUL, 10 000 chars, bidi, or a name colliding with another download's `.part`
  - `userAgent` over 8 KB (servers/Go limits), `cookie` with 1 MiB (State grows; saved every second?), `checksum` with unicode digits or a `sha256:` prefix of mixed case
  - `setHashes` on a completed download triggers a full-file hash (CPU/disk: no rate limit)

### E-RPC-CODEEXEC: code execution by RPC: write anywhere, then open
- Attackers: 1, 8
- Entry: engine/internal/engine/add.go: `cleanDir`; settings.go: `checkSaveDir`; folderrules.go: `cleanFolderRules`; api.go: `open`, `showInFolder`, `renameFile`, `move`; engine/internal/winutil/winutil.go: `OpenFile`, `ShowInFolder`; download/rename.go, download/move.go.
- Checks that must hold: A client that can pick any folder and any file name must not be able to make the engine write a file that runs by itself and then open it. The engine must refuse or ask before it writes into the Startup folder, the install folder, the data folder, `%WINDIR%`, a browser profile `extensions` folder or a native-messaging folder, and must ask before `open` runs an executable or script type. Every written file gets its Zone.Identifier before it is visible under its final name.
- Covered now: engine/files_test.go:TestOpenDeleteFileAndAgainActOnAFinishedDownload (open is stubbed), save_folder_test.go:TestAddAndSetDirTakeAFolderChosen; settings_page_test.go:TestCheckSaveDir.
- Tests: must cover
  - `add`/`setDir`/`saveDir`/`folderRules` with the Startup folder, the install folder, the data folder, `%WINDIR%`, a browser profile `extensions\` folder, `C:\` root: decide the policy first (refuse, or ask), then test it
  - `open` of `.lnk`/`.url`/`.hta`/`.bat` finished downloads with `openFile` stubbed: expect the policy (ask for executable types?)
  - An `add` whose URL serves `Content-Disposition: filename="..\..\x.bat"`, `x.bat.`, `x.bat::$DATA`, `CON.txt`, `x.bat ` (E-NAME) into the Startup folder
  - Name collision with an existing `dms-host.exe` in the install folder
  - Time of the Zone.Identifier write versus the file appearing under its final name (a `.bat` visible without MOTW for a moment; E-MOTW)

### E-RPC-PATHS: every RPC parameter that reaches a file API
- Attackers: 3, 8
- Entry: `add.dir`, `setDir.dir`, `setFolder.into`, `chooseFiles`, `addFromFiles`, `browseFolder.start`, `pickFolder`, `pickSaveFolder`, `setSettings.saveDir`, `folderRules[].dir` -> `cleanDir` / `checkSaveDir` (`CreateTemp(dir, ...)` in a UNC folder sends NTLM to that host: i/winutil/elevate.go `CanWrite` does the same for the installer) / `os.MkdirAll` / `uniqueName` + `os.Mkdir`; `add.filePath` -> `os.Open` through `addLocalFile` (E-ADD, 16 MiB cap, extension test); `add.file` base64 -> memory only; `renameFile.name` -> `Rename`; `move.target` -> `doMove` (move.go, `RemoveAll(m.moveOut)`, `Rename`, `copyTree` over `filepath.WalkDir`, which skips symlinks and non-regular files, move.go); `importTunnel.path`/`text` -> E-VPN-CONF; `sftp keyFile` in add -> `os.ReadFile` of the key path (E-SFTP); `openManager.hash` -> window URL (E-WINDOW); `torrentFiles`/`setFiles` indexes -> torrent file selection (E-TORRENT); `openLog`/`openDataFolder` fixed paths. `setInterface.id`, `forgetInterface.id` are map keys only.
- Checks that must hold: destination checks require an absolute path with a volume and reject device paths and protected directories (`cleanDir`, `refuseDir`). UNC shares and mapped drives resolve to a share root that needs approval before use (`networkshares.go`). The picker supplies new approvals. Migration approves share roots found in old settings. An unresolved drive stays in settings and is checked when used.
- Covered now: engine/save_folder_test.go:TestAddAndSetDirTakeAFolderChosen; settings_page_test.go:TestCheckSaveDir; download/rename_test.go; engine/networkshares_test.go (picker approval, migration and unresolved mapped drives).
- Tests: must cover
  - A table over every parameter above with `\\127.0.0.2\share`, `\\?\C:\x`, `\\?\UNC\h\s`, `\\.\pipe\x`, `C:rel`, `C:`, `\`, `C:\x\..\..\y`, `C:\x\CON`, a path of 40000 characters, trailing dot/space, ADS `C:\x:stream`
  - Use a listener on 127.0.0.2 or a name that cannot resolve and count SMB attempts (a test that `cleanDir` rejects UNC and device prefixes unless that is the product's choice: decide)
  - `move` target inside the source folder (copyTree into itself), onto the data folder
  - `renameFile` name `..\x`, `a\b`, `CON`, 300 characters

### E-RPC-READBACK: what each read-only method returns to a hostile caller
- Attackers: 8, 12
- Entry: engine/internal/download/summary.go: `Summary`; engine/internal/engine/api.go and settings.go: `getState`, `watch`, `getSettings`, `hello`, `sftpLogins`, `sftpHostKeys`, `recipes`, `downloadLog`, `diagnostics`, `torrentFiles`, `piaRegions`.
- Checks that must hold: Results are typed structs. Secrets live in `Secret` fields sealed by DPAPI and are excluded from `Summary`. No read method returns file contents, a cookie, a referer, the PIA password, a WireGuard key or an SFTP password. `open`, `openLog` and `showInFolder` start the shell on a file; they return no bytes. The Downloads window `log` bridge message writes to engine.log, where the scrub applies.
- Covered now: engine/files_test.go:TestACompletedDownloadKeepsNoCookie; download/secret_test.go:TestASavedStateHoldsNoReadableCookie; extension/test/protocol.test.js (method names only).
- Tests: must cover
  - `diagnostics` and `downloadLog` for the same download
  - `recipes` with a URL containing a token in the query
  - `getState` for a download added as `https://u:p@host/`

### E-RPC-PROMPTS: calls that put prompts or system changes in front of the user
- Attackers: 8
- Entry: engine/internal/engine/api.go: `keepAllConnections`, `installUpdate`, `setAutostart`, `quit`, `restartCost`, `openManager`, `answerAsk`, `trustHostKey`, `chooseVpn`, `setForwardedPort`, `setSettings`, `importTunnel`, `setPia`; asks.go; download/download.go: `TrustHostKey`.
- Checks that must hold: UAC gates `keepAllConnections`. `trustHostKey` needs a download whose host-key question is pending. `answerAsk` needs an open question, but any connection may answer it (accepted in ADR 0009: the popup answers through the extension's connection, so a compromised extension can answer "Replace it" itself and overwrite an existing file). A caller must not be able to loop a UAC prompt or quit the engine.
- Covered now: files_test.go:TestQuitSavesStateBeforeThePipeCloses; asks_test.go:TestExistingFileFollowsTheSetting.
- Tests: must cover
  - `keepAllConnections` 20 times in a second (stubbed `RunElevated`): expect one prompt at a time and a rate limit
  - `quit` from a bridge connection that never said hello

### E-DOS-ENGINE: unbounded growth, hangs and exhaustion in the engine
- Attackers: 1, 2, 3, 5, 9
- Entry: engine/internal/ipc/ipc.go (line cap, in-flight cap, write queue); engine/internal/engine/add.go (16 MiB); update/update.go (API body 1 MiB, zip caps); pia.go (body caps); portmap.go (1 MiB XML); download/worker.go: `stallReader`; netif/binding.go (timeouts); download/mirror.go (16 mirrors); archive/archive.go; cdp/cdp.go (line buffer); dnscache/dnscache.go; settings maps (`Interfaces`); queue.
- Checks that must hold: Pipe line 4 MiB, 64 calls in flight per client, a 4096-line write queue with a 10 s deadline. Add file, torrent and Metalink 16 MiB. Update API body 1 MiB, zip entry capped. PIA bodies 64 KiB, 8 MiB, 1 MiB. UPnP XML 1 MiB. A download stall timer. ResponseHeaderTimeout 45 s, TLS handshake 20 s, idle connection 90 s. At most 16 mirrors. Zip entries preallocate at most 4096. Every map or list that a client or a server can grow (`Settings.Interfaces`, `removeMany` ids, the DNS cache, started-browser keys, resolves, recipes by host, the queue, the CDP line buffer) must be bounded.
- Covered now: ipc/limits_test.go (line cap, malformed lines, panic); archive tests for bombs (E-ARCHIVE-ZIP); atomicfile tests; none for the rest.
- Tests: must cover
  - A server that sends 100 MB of header lines, one that sends headers at 1 byte/s (does `ResponseHeaderTimeout` end it?), a long redirect chain (default client stops at 10), a body at 1 byte/s (stall timer), a Content-Range lie
  - 1000 pipe clients
  - `setInterface` x 10^5
  - `add` x 10^5 over a 4 MiB-line pipe (memory, state file writes, the `order.json` rewrite on every add)
  - `dnscache` with 10^6 distinct names
  - A CDP stream of 1 GiB without NUL
  - The Downloads window page sending 10^6 `send` lines (E-WINDOW: blocks the page thread)
  - Extension side X-DOS-EXT

### E-GOROUTINE-PANIC: panics outside the RPC recover take the whole engine down
- Attackers: 1, 2, 3, 5, 9, 10
- Entry: engine/internal/ipc/ipc.go (the RPC recover); engine/internal/archive/sevenzip.go (the library recover); goroutines that handle hostile data: download/worker.go, sftp.go, folder_run.go, probe.go; archive/extract.go, sevenextract.go, stream.go; torrent/torrent.go and the anacrolix/torrent library; cdp/cdp.go; resolver/loop.go; engine/engine.go; netif/binding.go, uplink.go; tray, balloon and setup windows.
- Checks that must hold: A panic in any goroutine ends the process; crash.log receives the trace and the next dms-host connect starts a new engine. Hostile input must not reach a panic in any goroutine of the entry list. A state that panics on load or resume must be set aside after the first crash.
- Covered now: ipc/limits_test.go:TestAPanickingCallAnswersWithAnErrorAndTheEngineLives (a fake handler); the 7z reflection recovery in archive tests.
- Tests: must cover
  - For each goroutine in the Entry list a test that feeds garbage (fuzz corpus or a crafted file) and fails on any panic, run with `-race`
  - A crash-loop test: a state that panics on load or resume must be set aside `.broken` after the first crash
  - Decide whether goroutine entry points should `defer recover` and mark the download failed

## Network protocols

Everything that arrives from a server, a peer, a router or the LAN, and the parsers and listeners that take it.

### E-HTTP: HTTP/HTTPS response (probe and range workers)
- Attackers: 1, 3, 9
- Entry: engine/internal/download/http_fetcher.go (`httpFetcher.probe`, GET `Range: bytes=0-0`; `httpFetcher.open`), download/worker.go `fetch`; client built at netif/binding.go `NewHTTPClient`.
- Checks that must hold: System-root TLS verification with Go defaults, HTTP/1.1 only, no compression. ResponseHeaderTimeout 45 s, TLS handshake 20 s, probe timeout 40 s. The transport has no explicit `MaxResponseHeaderBytes`; the Go default is 10 MiB per response. A stall timeout cancels a silent body. HTML answers are never written as the file (`isPageAnswer`). A range answer must be 206 with a Content-Range start equal to the requested start. `changedError` rejects another version, another total or a 416. Writes are limited to the claimed segment (`plan.take`). Retry-After is parsed and capped at 10 min. The advertised size triggers a free-space check before allocating. Size and whole-file hashes (Digest, Repr-Digest, X-Goog-Hash) verify the finished file and are never trusted for the transfer. ETag and Last-Modified only detect change.
- Covered now: download/range_test.go:TestServerIgnoringRangeOnOneConnectionNeverCorrupts, TestFileReplacedMidDownloadIsNotStitched, TestFileReplacedMidDownloadIsCaughtByLastModified, TestFileShrinkingMidDownloadIsNotStitched, TestRangeNotSatisfiableIsNeverTakenAsData, TestFileReplacedWhilePausedIsNotResumed, TestConnectionServingAnotherVersionIsExcluded, TestSameVersion, TestEmptyRangeAnswersAreSweptFromTheWholeFile; download/download_test.go:TestDiskAlmostFullPauses; download/space_test.go:TestCheckSpaceNamesTheReserve; download/mirror_test.go:TestVersionReadsDigestAndReprDigest; download/link_test.go:TestServerPushBackCostsNoTry; download/backoff_test.go.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### E-REDIRECT-MIRROR: HTTP redirects, `Link: rel=duplicate` mirrors, Metalink mirrors
- Attackers: 1, 3
- Entry: redirects are followed inside `client.Do` with Go's default policy at probe.go and worker.go; mirrors from `duplicates` mirror.go (called probe.go) -> `addMirrorsLocked` mirror.go; Metalink mirrors add.go.
- Checks that must hold: Go default max 10 redirects. For guarded HTTP requests, a public connection activates the internal-address block for later redirects. Server-chosen mirror requests start with the guard active. The binding or `GuardedDial` filters addresses before dialing, and the transport checks the connected address, including pooled connections. Redirects use Go's sensitive-header policy; mirrors from a Link header need `Digest`/hash from the server (`version.hashed` gate probe.go) and are only http/https; at most 16 mirrors; the final file is verified when a checksum is known.
- Covered now: download/mirror_test.go:TestDuplicatesReadsTheLinkHeader, TestEachInterfaceFetchesFromItsOwnMirror, TestAMirrorServingAnotherFileIsDropped, TestLinkDuplicateWithADigestAddsMirrors, TestLinkDuplicateWithoutADigestIsIgnored.
- Tests: must cover
  - Public server redirecting to 127.0.0.1, 10.x, 169.254.169.254, `[::1]`, a name resolving to 127.0.0.1 (rebinding)
  - Redirect loop of 11
  - Redirect to `ftp://`/`file://`/`javascript:`
  - Https->http downgrade keeping Referer
  - Link header with `<>` unbalanced, 10 000 entries, `pri` overflow, relative `//host` targets
  - Mirror that returns the right size and a different body when no hash is known
  - A mirror host name equal to an internal name

### E-CAPTIVE-MITM: captive portals, hostile hotspots and plain-HTTP tampering on the line
- Attackers: 1, 3, 4
- Entry: No code of its own. The paths are E-HTTP (http_fetcher.go `httpFetcher.probe`, `isPageAnswer`; worker.go), E-REDIRECT-MIRROR, E-FTP (cleartext unless FTPS), E-DNS, E-PORTMAP, E-PIA and E-UPDATE (TLS only), run against a hotspot, router or portal on each line type.
- Checks that must hold: TLS verification with the system roots. An HTML answer is not written as the file unless the server sends `Content-Disposition: attachment`. Ranges must be 206 with the right start. Whole-file hashes verify when the server or the user gives one. A link the user gave as HTTPS can still be redirected by its server to plain HTTP: that hop is followed (decided 2026-12-08, many hosts send files from http CDNs), with Cookie, Authorization and Referer dropped (`netif` `CheckRedirect`, pinned in redirect_test.go). The body of such a hop can be changed on the wire, so only a checksum from the server or the user protects it.
- Covered now: download/range_test.go (version and range switches); probe tests for `isPageAnswer`.
- Tests: must cover
  - A local server per case: 302 to a portal page on one connection of three
  - 200 `text/html` with attachment disposition
  - A 206 whose body differs from the first connection's bytes at equal length
  - HTTPS with a certificate for another name (must fail, no "continue anyway")
  - RST after the headers on every Nth range

### E-COOKIE: cookies, referer, UA, login sent and stored
- Attackers: 1, 12
- Entry: engine/internal/download/http_fetcher.go (`newRequest`: Cookie, Referer, User-Agent, Accept-Encoding identity), download/secret.go (`Secret` type, DPAPI), download/link.go `resolved`, engine/ownresolver.go `pageCookies`.
- Checks that must hold: The cookie is a `Secret` sealed with DPAPI in the saved state (ADR 0005) and dropped from a completed download. Only the source URL and its resolved link carry it. Go strips Cookie on a cross-host redirect. Set-Cookie from servers is ignored (no cookie jar). The log keeps URLs and cookies out (E-LOGS). Cookie and referer text are set as header values, and Go rejects CR/LF in them.
- Covered now: download/secret_test.go:TestASavedStateHoldsNoReadableCookie; engine/files_test.go:TestPlainCookiesFromAnOlderVersionAreEncryptedRightAway, TestACompletedDownloadKeepsNoCookie, TestSetAsideDownloadFilesKeepNoCookies; download/mirror_test.go:TestLinkDuplicateWithADigestAddsMirrors (mirror has no cookie); download/activity_test.go (log has no cookie).
- Tests: must cover
  - A cookie containing `\r\n`/NUL, a 1 MiB cookie
  - Cookie on a same-host https->http redirect
  - Cookie reaching a `Link: rel=duplicate` mirror on the same host (moveTo only checks URL equality with st.URL)
  - Http link password is the same class

### E-FTP: FTP and FTPS server (control replies, PASV, file data)
- Attackers: 1, 3
- Entry: engine/internal/download/ftp.go `ftpDial`, `replyWithin`, `cmd`, `stat`, `passive`, `retr`, `ftpFetcher.probe`, `ftpFetcher.open`.
- Checks that must hold: login split out of the link and kept as a Secret (ftp.go `SplitLogin`); a CR or LF in a command (a path can carry `%0d%0a` once decoded) is refused (ftp.go, message ); control reply read with a 4096-byte line buffer, at most 200 lines, 30 s deadline; the data connection always goes to the control connection's own address, never the address in a PASV reply, port 1-65535 checked; ftps verifies the certificate with the system roots (RootCAs ftpRoots nil = system), TLS 1.2+, one shared config so data connections resume the session; an untrusted certificate fails the link at once (ftpFetchError ftp.go); a path ending in `/` or empty is refused (ftp.go `ftpName`); size and mtime change are caught like HTTP versions (download/ftp tests). Plain ftp:// sends user and password in clear; no downgrade protection from ftps to ftp (the link's scheme decides). File name comes from the URL path through SanitizeFilename (E-NAME).
- Covered now: download/ftp_test.go:TestFTPSplitOverTwoInterfacesIgnoresPasvAddress, TestFTPLoginFromTheLinkStaysOutOfIt, TestFTPSUntrustedCertificateFailsTheLink, TestFTPSReusesTheControlSession, TestFTPChangedFileIsCaught, TestFTPChangedFileIsCaughtInALaterChunk, TestFTPLoginLimitCostsConnectionsNotTheLink, TestFTPDroppedControlConnectionRecovers, TestFTPResumesWithRest, TestFTPWithoutRestUsesOneConnection, TestFTPKeepsItsLoginAcrossChunks.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### E-SFTP: SFTP server, host keys, saved logins, key files
- Attackers: 1, 3
- Entry: engine/internal/download/sftp.go `SplitSFTP`, `sftpTarget`, (`sftpAuth`, reads the key file ), `SFTPStore.dial`, `sftpFetcher.probe`, `sftpFetcher.try`, `TrustHostKey`; download/sftpstore.go `OpenSFTPStore`, `saveLocked`, `TrustHostKey`.
- Checks that must hold: host key callback: unknown key fails with a question, a different key than the trusted one fails and never asks; trust only through the user's `trustHostKey` call for the key the download itself recorded; the user name is required in the link; passwords and key passphrases are Secrets, saved sealed in the store (sftpstore.go writes 0600 via tmp+rename; the store holds logins sealed by Secret/DPAPI, host keys in clear base64); the list of logins shows no secret; a path ending `/` or empty is refused. A private key file named by the extension is read from any local path and its path is stored in the login Secret.
- Covered now: download/sftp_test.go:TestSFTPUnknownHostKeyAsksBeforeAnyLogin, TestSFTPChangedHostKeyFailsAndNeverAsks, TestSFTPStoreSealsLoginsAndRemovesThem, TestSFTPStoreListsAndForgetsHostKeys, TestSFTPKeyLogin, TestSFTPPasswordSplitOverTwoInterfaces, TestSFTPSessionLimitCostsConnectionsNotTheLink, TestSFTPKeepsItsSessionAcrossChunks, TestSFTPPassphraseKeyIsParsedOncePerDownload, TestSFTPChangedFileIsCaughtInALaterChunk.
- Tests: must cover
  - `trustHostKey` on a download whose HostAsk was edited in the state file trusts that key (the saved State carries HostAsk with Key)
  - Sftp.json with a planted HostKeys entry is trusted (same-user write; see E-STATE-FILES)
  - A server that sends a host key of a weak/unusual type, huge SSH banner, or a file whose attrs claim 2^63 size
  - An sftp path with `..`/NUL (server-side only)
  - Host key compared by the exact `host:port` string, so `Host`/`host` case and IPv6 forms are different entries

### E-METALINK: Metalink 4 files
- Attackers: 1, 9
- Entry: engine/internal/metalink/metalink.go (`Parse`: encoding/xml Unmarshal), engine/add.go `addMetalinkURL`, `addMetalink`.
- Checks that must hold: namespace must be Metalink 4 (the XMLName in metalink.go); sizes below 0 become 0; hashes must be hex of the right length for sha-256 or md5; mirrors only http/https with a host, de-duplicated; files with no usable mirror dropped, none left = error; each file name goes `SanitizeFilename(path.Base(f.Name))`; no cookie/referer given to mirrors (add.go comment); at most MaxMirrors (16) per file.
- Covered now: engine/engine_test.go:TestAMetalinkAddsAGroupOfDownloadsWithTheirMirrors; download/group_test.go:TestGroupsSummarizeAndOrder.
- Tests: must cover
  - A name of `..\..\x.exe`, `a/b`, bidi
  - Size 2^63-1
  - XML with DOCTYPE/entity bomb
  - Deeply nested elements
  - Mirror `http://127.0.0.1` or `http://[::1]`
  - A hash given twice (last wins?)
  - One file with `<url>` of 1 MiB length

### E-TORRENT: .torrent files, magnet links, trackers, web seeds, DHT, PEX, peers, ut_metadata
- Attackers: 1, 2, 9, 10
- Entry: engine/internal/torrent/file.go (`ParseFile`: anacrolix metainfo.Load + UnmarshalInfo), torrent.go (`Session.Add`: TorrentSpecFromMagnetUri), session.go (tracker and web seed dial through `publicOnly`), ssrf.go `publicOnly` and `internalIP`, session.go `peerListener.Accept`, session.go (listeners added), torrent.go `Choose`, torrent.go `diskPaths`, `diskParts`, `diskPart`, `samePath`.
- Checks that must hold: .torrent must parse, have piece length, pieces and a positive total length; trackers and web seeds (`HTTPDialContext`, `TrackerDialContext`) refuse loopback, private, link-local, CGNAT, unspecified, multicast and IPv4-mapped IPv6, resolving first and dialling the checked address; every file path is built from the torrent's name and parts, each part through `archive.CleanPart` with `/` and `\` replaced, then checked to stay inside the save folder with `filepath.IsLocal`, else "" and the storage refuses to open it; two files that clean to one path are found `samePath`; Choose checks the ticked count equals the file count; upload can be gated per interface (filter.go; encrypted peers refused when upload is off); peer limit per interface follows the setting (torrent.go maxPeers); private torrents stay off DHT/PEX.
- Covered now: torrent/ssrf_test.go:TestPublicOnly, TestIsOtherLine; torrent/file_test.go:TestTorrentFileKeepsItsTrackersWebSeedsAndInfo, TestNotATorrentFileIsRefused; torrent/session_test.go:TestDiskPathsStayInTheSaveFolderAndFitWindows, TestLongNamesStayWholeAndApart, TestFilesThatCleanToOnePathAreFound; torrent/filter_test.go:TestUploadFilterSendsNothingThatLetsAPeerDownload, TestUploadFilterRefusesAnEncryptedHandshake, TestEncryptedPeerIsClosedWhenUploadGoesOff; torrent/peers_test.go:TestThePeerLimitIsPerInterfaceAndFollowsTheSetting; torrent/addr_test.go:TestAClosedTunnelsAddressesNeverReachTheClientAsNil; torrent/trackers_test.go:TestUDPTrackersAreAnnouncedToAddressesResolvedThroughTheInterface.
- Tests: must cover
  - With 10^6 files, a 1 PiB total, a piece length of 1 or 2^40, a name with U+202E or an Alternate-Data-Stream name, `info` with both `length` and `files`, bencode nested 10^5 deep, or trailing data
  - Disk space is checked for torrents
  - (oversized extended handshake, ut_metadata size 2^31, PEX with 10^5 addresses, bad piece indexes)
  - Inbound connection flood on the listener `trackLocked`
  - Magnet with `dn` containing path characters, `tr` of 10^4 entries, `xs`/`as` pointing at the LAN (the `as` web source path is the library's)
  - A magnet name vs torrent name used for Summary/notification text
- Additional coverage: `torrent/file_fuzz_test.go` seeds validly structured metainfo with a value beyond the pinned bencode decoder's depth limit. The regression test requires a nesting error. The HTTP tracker client delegates response parsing and its response-size limit to anacrolix/torrent (currently v1.63.0). Its tracker/http package contains announce and scrape fuzz targets and malformed-peer tests. The DMS² fuzz workflow runs engine targets and does not run those upstream tests.

### E-DNS: DNS lookups per interface, the cache, STUN
- Attackers: 2, 3, 5
- Entry: engine/internal/netif/binding.go (`net.Resolver{PreferGo: true,...}` bound to the interface's DNS, `lookup`: cache key `network+" "+host`), dnscache/dnscache.go `Lookup`, netif/stun.go `parseStunResponse`, `stunQuery`, tunnel/tunnel.go and (the tunnel's own cache).
- Checks that must hold: answers come only from the interface's own resolver, or the tunnel's DNS inside WireGuard (`ErrNoDNS`: a tunnel with no DNS line never falls back to the bare connection, tunnel.go); STUN reply must match the request's transaction id (uplink_test.go:TestStunAnswerToAnotherRequestIsIgnored); the cache is per Binding/Tunnel, so one path's answer never serves another.
- Covered now: dnscache/dnscache_test.go:TestAnswersAreKeptForTheTTLAndRotate, TestFailuresAreNotKeptAndCachesAreSeparate, TestConnectionsThatAskTogetherShareOneLookup; netif/binding6_test.go:TestLookupAsksOnlyForTheInterfacesFamilies, TestLookupsAreCachedPerBinding, TestAnIPv6OnlyInterfaceWithoutDNSFallsBackToPublicIPv6Resolvers; netif/uplink_test.go:TestStunQueryReadsTheMappedAddressAndResends, TestStunAnswerToAnotherRequestIsIgnored, TestStunOverIPv6ReadsTheIPv6AddressAndLinesCompareBy64, TestAFailedMACLookupIsTriedAgainSoon; netiftest/dns.go (test DNS server).
- Tests: must cover
  - `parseStunResponse` (truncated attributes, length fields beyond the packet, XOR-MAPPED-ADDRESS with a bad family)
  - A DNS answer of 10 000 addresses, CNAME loops, an answer that returns 127.0.0.1 for a public name
  - A name with a trailing dot or mixed case giving separate cache keys
  - TTL logic with a clock that jumps backwards

### E-PORTMAP: UPnP (SSDP + SOAP) and NAT-PMP with the router
- Attackers: 2, 3, 5
- Entry: engine/internal/portmap/portmap.go `Map`, `mapNATPMP`, `MapPMP`, `pmpExchange`, `pmpRequest`, `mapUPnP`, `discover`, `controlURL`, `addPortMapping`; vpn/natpmp.go (NAT-PMP inside a tunnel for forwarded ports).
- Checks that must hold: SSDP replies are parsed with http.ReadResponse from a 2 KiB buffer; the `Location` must be http(s) and its host must equal this interface's gateway IP (portmap.go; TestUPnPAsksOnlyTheGatewayAndItsOwnScheme); description XML read through a 1 MiB limit and only the WAN(IP|PPP)Connection service is used; SOAP response body limited to 64 KiB; NAT-PMP replies must have opcode 128+request and result 0, a 12 or 16 byte minimum, a router granting another port is an error (TestAHomeRouterGrantingAnotherPortIsAnError); everything is sent through the `Gateway` functions of that interface only.
- Covered now: portmap/portmap_test.go:TestNATPMPMapsTCPAndUDP, TestUPnPMapsWhenNATPMPIsMissing, TestUPnPAsksOnlyTheGatewayAndItsOwnScheme, TestNoRouterSupportIsAnError, TestAHomeRouterGrantingAnotherPortIsAnError, TestMapPMPTakesThePortAndLifetimeTheGatewayGrants, TestMapPMPRefusedIsAnErrorForThatProtocolOnly, TestExternalAddressProbesForNATPMP; engine/natpmp_test.go; vpn/natpmp_test.go.
- Tests: must cover
  - A reply from a non-gateway source IP on the same socket
  - A 10 MB description, deeply nested XML, two services
  - An SSDP answer with a header block over 2 KiB or LOCATION with CR/LF
  - NAT-PMP reply with a changed external port and lifetime 0, an `ExternalAddress` of 0.0.0.0 or a private address (used for the line's address?)
  - The redirect case of `gw.HTTP`

### E-LISTENERS: inventory of every socket the engine opens for input
- Attackers: 2, 3, 6, 9, 10
- Entry: named pipe (i/ipc/ipc.go, E-PIPE); local SOCKS5 `tcp4 127.0.0.1` per connection and tunnel (i/socks/socks.go, i/engine/interfaces.go, E-SOCKS-OWNER); torrent peers: TCP `Binding.Listen(port)` and `Listen6` on the interface's own address (i/netif/binding.go, `shapedListener`), UDP `ListenPacket`/`ListenPacket6` for uTP, DHT and tracker UDP, created through `paths` and `torrent.Session` (i/torrent/session.go: `tcp net.Listener // nil unless peers can connect in over TCP`); inside a tunnel `Tunnel.Listen`/`ListenPacket` (i/tunnel/tunnel.go, netstack: user-space, never a Windows socket); STUN socket (i/netif/stun.go-byte reads ); UPnP/NAT-PMP UDP sockets (i/portmap/portmap.go, `gw.Listen`; i/vpn/natpmp.go); the in-memory pipe of the Downloads window (`ipc.ServeConn`, E-WINDOW); the library listener of E-ENVHOOKS (GOPPROF); the `net/http` listeners of test helpers.
- Checks that must hold: torrent listeners bind the interface's address only, so a mobile or tethered line is reachable from its LAN/carrier only on the port DMS² opens; whether the TCP listener exists depends on settings and the port map; peers are filtered (E-TORRENT: `publicOnly`, torrent/filter.go length-prefixed message filter).
- Covered now: ipc tests (E-PIPE); socks tests; torrent/lines tests; none assert the set of open ports.
- Tests: must cover
  - Start the engine with a torrent running on a LAN interface and list its listening sockets (`GetExtendedTcpTable` or `netstat -ano`): expect only the interface-bound torrent port and nothing on `0.0.0.0` or `::`
  - The same with every setting at default and with GOPPROF set (E-ENVHOOKS)
  - A flood of 10^4 connections to the torrent port (E-TORRENT `trackLocked`)
  - IPv6 listener on a link-local address

### E-LIB-INVENTORY: third-party parsers reached by hostile input
- Attackers: 1, 2, 5, 9, 10
- Entry: `github.com/anacrolix/torrent v1.63.0` (bencode, metainfo, peer wire, ut_metadata, PEX, webseed, HTTP and UDP trackers, storage: i/torrent/session.go, torrent.go, file.go, filter.go; `go.etcd.io/bbolt` v1.3.6 for the piece-completion DB in `<data>\torrents`, i/engine/engine.go; also envpprof, E-ENVHOOKS); `anacrolix/dht/v2 v2.24.0` (KRPC over UDP from any node); `anacrolix/utp v0.2.0` and `go-libutp` (built with CGO_ENABLED=0, build.ps1, so the pure-Go uTP path); `bodgit/sevenzip v1.6.5` with its codec packages (aes7z, bcj2, bra, brotli via `andybalholm/brotli`, bzip2, deflate, delta, lz4 via `pierrec/lz4/v4`, lzma/lzma2 via `ulikunitz/xz`, ppmd): i/archive/sevenzip.go; `nwaples/rardecode/v2 v2.4.6`: i/archive/rar.go; `klauspost/compress v1.20.5` (flate, zstd, fse: ZIP methods, i/archive/archive.go); `pkg/sftp v1.13.13` and `golang.org/x/crypto v0.59.0` (ssh client handshake, host keys, server replies: i/download/sftp.go; curve25519 for WireGuard keys); `golang.org/x/net v0.60.0` (`dns/dnsmessage` in netif DNS, hpack/http2 pieces linked through net/http, idna, httpproxy); `golang.zx2c4.com/wireguard v0.0.0-2025...` (netstack device and handshake from the endpoint: i/tunnel/tunnel.go); `go-webview2` (E-DLLSEARCH, E-WINDOW); `fyne.io/systray v1.12.2` (tray); `Microsoft/go-winio v0.6.4` (pipe); `golang.org/x/text/encoding/charmap` (name decoding, archive.go); stdlib `encoding/xml`, `encoding/json`, `net/http`, `crypto/tls`.
- Checks that must hold: `govulncheck@v1.1.4 ./...` in CI fails on reachable vulnerable code; versions pinned in go.sum; dependabot (S-DEPENDABOT); `archive/decoder.go` contains panics at wrapped decoder call sites for ZIP, 7z and RAR. An affected extraction fails with a generic error, and the unfinished entry is discarded; the deflate64 decoder is a vendored copy under i/archive/deflate64 with one fuzz target; archive bombs have caps (E-ARCHIVE-*).
- Covered now: archive tests with crafted archives (E-ARCHIVE-*); download/sftp_test.go; torrent/*_test.go; ci.yml govulncheck step.
- Tests: must cover
  - A pinned-version test that `go.mod` still lists the versions above (a diff of `go list -m all` against a committed list makes dependabot bumps visible)
  - Fuzz targets (E-FUZZ-TARGETS)
  - A test that the sevenzip reflection (sevenzip.go `reflect.ValueOf(zr).Elem`) still finds its fields after each bump
  - `go list -deps` allow-list so a new dependency or a test helper in the binary (E-LISTENERS) shows in review

### E-FUZZ-TARGETS: fuzz targets for own and library parsers
- Attackers: 1, 2, 3, 5, 9, 10
- Entry: Own parsers that take hostile bytes: `archive.readZip`, `readCentral`, `findEnd64`; `archive.Parts` and the set end-record scan; the `read7z` and `readRar` wrappers; `metalink.Parse`; `torrent.ParseFile`; the peer-wire filter; FTP reply, `stat`, passive-port and LIST/MLSD parsing; `parseContentRange`, Content-Disposition and Link handling in download/http_fetcher.go; `tunnel.ParseConf`; `parseStunResponse`; NAT-PMP replies and SOAP/SSDP XML; `update.parse` and the release JSON; `ipc.ReadLine` and the host `readFrame`; `logprivacy.Scrub`; `winutil.Links`; `commandExe`; CDP line decoding; `SanitizeFilename`, `cleanFileName`, rename; `SplitLogin`; and in the extension `lib/list.js`, `lib/folder.js`, `lib/capture-rules.js`, `lib/recipe.js`, `lib/chunks.js` (a `node --test` property test with random input is the equivalent).
- Checks that must hold: Every parser above runs under a fuzz target with the invariant: no panic, returns within 1 s, allocation under a cap. Not yet true for all: `FuzzScrub`, `FuzzSanitizeFilename` and `FuzzSplitLogin` exist since the 2026-12-08 audit; the FTP reply and LIST parsers, the torrent peer-wire filter, NAT-PMP and SSDP XML, `update.parse`, `archive.Parts` and Content-Disposition handling still have none. The deflate64 decoder has `FuzzInflate`, and archive tests hold hand-written bomb and truncation cases.
- Covered now: fuzz targets cover native-message and IPC framing, CDP input, Metalink, WireGuard configuration, DNS and STUN, ZIP and Deflate64, 7z and RAR (including library readers), torrent files, range and checksum parsing, and engine settings. The workflow below discovers and runs these targets.
- Remaining coverage: compare the entry list above against the fuzz targets and regression tests. Add targets or document dependency coverage for parser entry points still missing, and check runtime and allocation bounds where applicable.

## Archives

ZIP, 7z, RAR and split sets extracted by Download as folder.

### E-ARCHIVE-ZIP: ZIP and ZIP64 (central directory, local headers, entry data), including Deflate, Store, Zstandard
- Attackers: 1, 2, 9
- Entry: engine/internal/archive/archive.go `ReadWith`, `readZip`, `findTail`, `readCentral`, `check`, `cleanName`; archive/extract.go `extractFile`, `header`, `create`, `zstdFits`, `copyEntry`.
- Checks that must hold: entry count must fit the central directory size (archive.go `t.count > dirSize/centralLen`) and allocation is min(count,4096) up front; offsets and sizes above MaxInt64 refused; each entry's local header and data must lie before the next entry's start, so overlapping entries and zip-quine layouts fail; encrypted entries (flag or method 99), symbolic links, unknown methods, split-disk entries and Store with csize != usize are refused; names go through `cleanName`: leading `/`, `X:`, any `..` part refused as "outside its folder", each part through CleanPart (archive.go, ); two entries with one name (case-folded) refused (archive.go,~620); a name ending in the unfinished-file suffix refused; each entry's output is cut at its declared size plus one byte and its length and CRC32 checked; Zstandard window over 256 MiB or needing a dictionary refused, decoder concurrency 1; the extracted bytes go to `<name>.part`-style unfinished files, renamed in place when checked (extract.go, ); free space for the declared total is checked before extraction; MotW is put on each extracted file.
- Covered now: archive/archive_test.go:TestNamesWindowsCantUseAreChanged, TestSeparatorsAndDotFoldersAreNotRenames, TestTheseArchivesCantBeDownloadedAsAFolder, TestReadsMoreThan65535Entries, TestReadsOffsetsBeyond4GB, TestAStoredEntryMustBeAsLongAsItsFile, TestNeedSaysWhenItIsntAZip, TestNeedAsksForMoreWhenALongCommentHidesTheEnd; archive/extract_test.go:TestAWrongByteFailsTheEntryAndLeavesNoFile, TestASizeThatDoesntMatchFailsTheEntry, TestAFileNamedLikeAnUnfinishedOneIsTurnedDown, TestAFolderMadeForAPathCantTakeAnUnfinishedName, TestAStoppedExtractionLeavesNothingHalfWritten; archive/methods_test.go:TestZstandardFramesThatCantBeDecodedHereStopWithAReason, TestALargeZstandardEntryWithTooBigAWindowFreesNothing, TestAFailingReadIsntTheEntrysFault; download/extraction_test.go (space check).
- Tests: must cover
  - `Read`/`readCentral`/`findTail` on a ZIP (only deflate64 has a Fuzz: archive/deflate64/inflate_test.go:FuzzInflate)
  - `../`, `..\`, `C:\x`, `\\?\C:\x`, `\\server\share\x`, `CON`, `x/./../y`, a name with NUL or bidi, an entry named `a:b` (ADS) inside the archive through `Read` + `Extract` end to end (cleanName cases are unit-level)
  - `a.Total` overflow is refused (two entries of 2^62)
  - A ZIP64 end record whose dirSize/dirStart point inside the archive's own data, or a central directory larger than the file
  - 1e6 tiny entries (memory/time of check)
  - A zip bomb ratio, an entry that declares Size 1 and inflates far more
  - An extracted file never replaces an existing read-only or system file in the chosen folder (TestAnEntryDoneButNotSavedIsWrittenOverEvenReadOnly shows overwrite on purpose for its own leftovers)

### E-ARCHIVE-DEFLATE64: Deflate64 decoder (ZIP method 9)
- Attackers: 1, 2, 9, 10
- Entry: engine/internal/archive/deflate64/inflate.go `NewReader`, `NewReaderDict`; used by archive/extract.go `deflate64.NewReader`.
- Checks that must hold: it is Go's compress/flate decompressor modified for a 64 KiB window and extended length/distance codes; invalid codes return errors (TestInflateRefusesBadInput); output is cut by copyEntry's LimitReader at the declared size + 1; a fuzz target exists.
- Covered now: archive/deflate64/inflate_test.go:TestInflateKnownStreams, TestInflateRefusesBadInput, FuzzInflate; archive/methods_test.go:TestDeflate64EntriesAreExtracted, TestADeflate64LargeEntryStreams.
- Tests: must cover
  - Ordinary `go test` runs the seeds. Scheduled corpus runs are covered by S-FUZZ-CI.
  - A distance beyond the window, a length-code 285 variant, a dynamic block with 0 literal codes, stored block with a bad complement, or a stream that never ends within the declared size (time bound)

### E-ARCHIVE-7Z: 7z (bodgit/sevenzip) lists, blocks, LZMA etc.
- Attackers: 1, 2, 9, 10
- Entry: engine/internal/archive/sevenzip.go (reads the file list with github.com/bodgit/sevenzip v1.6.5 and, by reflection, its unexported isEmptyStream field at sevenzip.go), archive/sevenextract.go (output paths, unfinished-name guard, `copyEntry` on each file of a block).
- Checks that must hold: header start/tail read only (`HeadLen` 64 KiB, `sevenStartLen` 32); a symbolic link entry refuses the archive; a password-protected 7z is turned down (errPassword, sevenzip.go); names through the same `check` as ZIP (cleanName, collisions, `..`); a file named like an unfinished one refused; each file cut at its declared size and CRC32 checked (CRC 0 means "no CRC": `noCRC`, size still checked, sevenzip.go); declared total goes into the space check; the decoder is the third-party library (LZMA, LZMA2, BZip2, Deflate, PPMd, etc.).
- Covered now: archive/sevenzip_test.go:TestSevenZipNeedAndReadUseOnlyTheHeadAndTail, TestAPasswordProtected7zIsTurnedDown, TestNotA7zIsTurnedDown, TestSevenZipBlocksAreExtractedAndFreedAsTheirBytesArriveInAnyOrder, TestAWrongByteFailsTheSevenZipBlockAndLeavesNoFile, TestAStoppedSevenZipBlockLeavesNothingHalfWritten; archive/set_test.go:TestASplit7zIsExtractedAcrossItsPartsAndFreesThemAll.
- Tests: must cover
  - The 7z header path (`Read` on mutated testdata)
  - 7z with `..`, absolute or ADS names through `Read`+`Extract`
  - 7z with a huge unpack size in a header but a tiny packed stream and a CRC of 0
  - 7z with an empty-stream "anti-item", hard-link or "attribute is symlink" via attributes only (the check is on FileInfo.Mode)
  - The reflection on `isEmptyStream` fails safe if the field disappears (it would panic)
  - Nested folders with 100 000 levels

### E-ARCHIVE-RAR: RAR 4 and 5 (nwaples/rardecode v2), solid streams
- Attackers: 1, 2, 9, 10
- Entry: engine/internal/archive/rar.go `readRar`, `decodeRar`, (`cleanName` of each header name).
- Checks that must hold: only the first headers are read up front (HeadLen); encrypted headers or files need a password (errPassword rar.go); a volume without the other parts is refused (errSplit); a name that cannot be cleaned stops the extraction; symbolic links and any `LinkType != 0` are skipped; a file named like an unfinished one is refused; each file's output is cut at the header's UnPackedSize or, for unknown size, 2^63-2; the decoder verifies its own checksums (noCRC for DMS² itself).
- Covered now: archive/rar_test.go:TestARarIsOneEntryReadFromItsFront, TestRarsDMSCantExtractAreTurnedDown, TestASmallRarIsExtractedOnceItIsAllThere, TestALargeRarIsExtractedInOrderAndFreedBehind, TestAWrongByteFailsTheRar; archive/password_test.go:TestAnEncryptedArchiveAsksForItsPassword, TestAWrongPasswordIsRefusedAndNothingIsFreedOrFailed, TestTheRightPasswordExtractsIt.
- Tests: must cover
  - A RAR with `..\`, absolute, ADS or bidi names end to end
  - A RAR with 1e6 file headers in a solid block
  - RAR with a "file copy" / reference record (RAR5 service records) pointing at another file
  - Hostile header sizes, 0-byte `UnPackedSize` with `UnKnownSize` set
  - Fuzz of `readRar`

### E-ARCHIVE-VOLUMES: multi-volume and split sets (part names, laid-out parts, waits for parts)
- Attackers: 1, 2, 9
- Entry: engine/internal/archive/parts.go (`PartOf`: six regexes), `mayBePart`, archive/volumes.go `ReadVolumes`, `volumeFS.Open`, download/set_members.go `Splittable`, archive/set.go, download/set.go (set of parts, Download as folder across parts).
- Checks that must hold: part names are matched by anchored case-insensitive regexes on the sanitised file name; a ZIP's end record must name the number of parts it was given; `volumeFS.Open` takes a volume number only from the name the decoder asks for, via PartOf, refuses n < 1; the files of one set are grouped by directory and set name, case-insensitive (parts.go `SetKey`); parts are read through a gate that reads only bytes already on disk.
- Covered now: archive/volumes_test.go:TestARarInVolumesIsExtractedAcrossThemAsTheyAreLaidOut; archive/set_test.go:TestASplit7zIsLaidOutFromItsFirstPart, TestReadingAMissingPartSaysWhichOne, TestASplit7zIsExtractedAcrossItsPartsAndFreesThemAll, TestASplitZipIsReadAcrossItsParts; download/set_test.go, download/setdir_test.go, download/setplan_test.go.
- Tests: must cover
  - `volumeFS.Open` polls every 50 ms for a part that never comes (volumes.go, comment says shortcut): a RAR header that asks for part 10 000 keeps the extraction goroutine alive until the download is stopped
  - Two sets with the same name in different case or in different folders
  - Parts from different servers with different content for the same part number
  - Names like `x.part0000000001.rar`, `.r999`, a set key with `|` in a path
  - A part whose size is 0
  - A set whose part list grows during extraction (Parts.Grow) under a hostile ordering

## Files and names

What the engine writes, under which name, and what it reads back from the data folder.

### E-NAME: file names and paths written to disk (HTTP, FTP, SFTP, Metalink, rename, folder, set)
- Attackers: 1
- Entry: download/http_fetcher.go (`remoteName`: mime.ParseMediaType of Content-Disposition, else last URL path element PathUnescape'd), `SanitizeFilename`, archive/archive.go `CleanPart`, download/rename.go `Rename`, download/names.go `uniqueName`, `finalName`.
- Checks that must hold: `/`, `\` and Cc control runes become `_`; trims leading/trailing space and dot; CleanPart replaces `<>:"|?*` and codes below 32 with `_`, trims trailing dots/spaces, prefixes `_` to reserved device names (CON, PRN, AUX, NUL, COM1-9 incl. superscripts, LPT1-9) by the part before the first dot; a name over 200 bytes is cut, extension kept; `:` replaced so no alternate data streams; empty name falls back to `download`.
- Covered now: download/sanitize_test.go:TestSanitizeFilename; download/rename_test.go:TestCleanFileName, TestRenameRefusedWhereTheNameIsNotOurs, TestRenameAPausedDownload; download/names_test.go:TestFinalNameReplacesOnlyTheFileChosen, TestNumberedKeepsTarExtensionsTogether; archive/archive_test.go:TestNamesWindowsCantUseAreChanged.
- Tests: must cover
  - Names with U+202E/U+2066, `filename*=UTF-8''..%2e%2e%2f`, `filename="a\x00b.exe"`, `filename="..."`, `filename="x.exe "` and `x.exe.` after the 200-byte cut, `AUX.` / `COM1 .txt` / `NUL:stream`, 8.3-style `PROGRA~1`, a name of 190 bytes plus a 20-byte extension of multibyte runes, case-insensitive collision with the `.part` file (partSuffix) or with `.dms-write-test-*`
  - Content-Disposition with two filename parameters
  - URL path `%5c..%5c`, `%00`
  - A Metalink name of `..\..\x` (see E-METALINK)

### E-MOTW: Mark of the Web written on downloaded and extracted files
- Attackers: 1, 12
- Entry: engine/internal/winutil/motw.go (`MarkFromInternet`: writes `<path>:Zone.Identifier` with ZoneId=3, ReferrerUrl, HostUrl), `markURL`, download/complete.go (`markFunc`, `markLocked`: host = d.st.URL, ref = Referer else PageURL), engine/engine.go (torrent files, no URLs), archive extraction passes `Mark` (download/extraction.go `x.Mark = e.mark`).
- Checks that must hold: only http(s) URLs are recorded, user info removed, anything else dropped (motw.go; url.Parse refuses control characters, so no CR/LF can add a line); a read-only file is made writable for the stream and restored; a failure (FAT32/exFAT, no streams) is only logged: the file is left unmarked, and the user is not warned (decided: the log line stays). Opening a finished file whose ending Windows would run (`.exe`, `.lnk`, `.bat` and the like, `programExts`) asks for confirmation with OK and Cancel (`confirmRun`, default Cancel).
- Covered now: winutil/motw_test.go:TestMarkFromInternet; engine/motw_test.go:TestMarkTorrentMarksEveryFile; download/download_test.go (reads `:Zone.Identifier`, ).
- Tests: must cover
  - Every extracted file (ZIP, 7z, RAR, set parts, resumed extraction after restart) carries the mark
  - A finished file that is renamed `finalName` or moved to another drive keeps its mark
  - A URL with `\r\n` inside an encoded query, a 1 MiB URL, or `ZoneId` spoof in the host

### E-STATE-FILES: settings, download list, logins, recipes and other files in the data folder
- Attackers: 6, 7
- Entry: engine/internal/engine/engine.go (`DataDir`, load of every file); settings.go: `loadSettings`; store.go: `loadDownloads`, `readStates`; resolver/recipe.go: `OpenRecipes`; engine/recipes.go: `openStepBacks`; download/sftpstore.go: `OpenSFTPStore`; update/update.go: `Load`; vpn/imported.go: `load` of `tunnels\*.conf`; vpn/pia.go; queue/queue.go; window placement; atomicfile/atomicfile.go: `Write`, `WriteJSON`.
- Checks that must hold: Files are written atomically (temp file, then rename). An unreadable settings file, recipes file, state, tunnel or PIA login is set aside as `.broken` with cookies stripped. Secrets (cookies, FTP/SFTP/HTTP logins, WireGuard configs, PIA login) are DPAPI-sealed per user, so another Windows user cannot read them. Settings go through `normalize` on load. File modes have no effect on Windows; access is the folder ACL. The data folder gets a protected owner-only DACL (the user and SYSTEM, nothing inherited) once at start (`ownerOnly`, acl.go); a junction or symlink at its `downloads`, `torrents`, `webview`, `tunnels` or `resolver-profile` is renamed to `<name>.link` at start; `recipes.json` and `stepbacks.json` over 4 MiB are not read (recipes.json is set aside as `.broken`, the engine starts without step-backs); a state that was loading when the engine stopped, or that was the first to resume in the 30 s before a crash, is set aside as `<id>.json.broken` without its cookies, with one notice. Every value read from a state file (`id`, `dir`, `filename`, `url`, mirrors, `folder.into`/`out`, host keys, recipe steps) is treated as hostile before it builds a path, a request or a click.
- Covered now: engine/files_test.go:TestUnreadableSettingsAreSetAsideAndDefaultsUsed, TestMissingSettingsAreNoNews, TestBrokenStateFilesAreSetAsideWhileTheOthersLoad, TestSetAsideDownloadFilesKeepNoCookies, TestUnreadablePIALoginAndTunnelAreSetAside, TestPlainCookiesFromAnOlderVersionAreEncryptedRightAway; atomicfile/atomicfile_test.go:TestWriteJSONReplacesTheFile, TestAFailedWriteLeavesTheOldFileIntact, TestRemoveStaleDeletesTempFilesBelowDir; download/secret_test.go; download/sftp_test.go:TestSFTPStoreSealsLoginsAndRemovesThem; resolver/loop_test.go:TestRecipeFamiliesAreIndependentAcrossReopens; engine/state_hostile_test.go:TestDataFolderIsOwnerOnly, TestJunctionAtDownloadsIsMovedAside, TestHugeRecipesFileIsSetAside, TestHugeStepBacksFileIsNotRead, TestAnOversizedFileIsRefusedBeforeItIsRead; engine/listeners_test.go:TestACrashSoonAfterStartSetsAsideTheFirstToResume, TestACrashLoopIsBrokenAfterTheFirstCrash.
- Tests: must cover
  - `folder.into` pointing at a system folder
  - Hostile `sftp.json` HostKeys
  - A `tunnels\<hex>.conf` with a changed endpoint
  - Recipes.json with `null` entries and 10^6 steps
  - A 1 GB settings.json (ReadFile without a size cap)

### E-STATE-DELETE: delete, rename and write sinks that take a path out of a state file or a request
- Attackers: 7, 8
- Entry: `os.Remove(part)`, `os.RemoveAll(out)`, `os.RemoveAll(moveOut)`, `os.Remove(movePart)` on a removed download with `deleteFile` (i/download/entry.go: `out`, `moveOut`, `movePart` come from `st.Folder`); `doMove` `os.RemoveAll(m.moveOut)` and `RemoveAll(m.newOut)`; `folder.go` `os.Remove(f.Out)`; `winutil.Recycle(path)` = `SHFileOperationW(FO_DELETE)` with the path as `pFrom` (i/winutil/winutil.go; `pFrom` accepts wildcards, so a path or file name containing `*` or `?` deletes every match; file names from servers cannot hold them after sanitising, a tampered state can); `os.Rename(old, new)` in `rename.go`, `move.go`, `install.go`; `atomicfile.RemoveStale` walks a dir and deletes temp files; the extraction temp deletes.
- Checks that must hold: `deleteFile` only for a finished download or one the engine made.
- Covered now: download entry tests; files_test.go:TestBrokenStateFilesAreSetAsideWhileTheOthersLoad (corrupt JSON only).
- Tests: must cover
  - Load a state with `Folder.Out` = a pre-existing user folder with files, remove with `deleteFile:true`: expect the folder untouched
  - A state with `Filename:"*"` and `Dir` of a folder with files, `deleteFile`
  - `Recycle` with `*`, `?`, a trailing backslash, a path of `C:\`
  - `Recycle` of a path that is a junction (Lstat is used; SHFileOperation may follow)

## Resolver and browsers

Landing pages driven by the extension or by the engine's own Chromium, and the recipes they record.

### E-RESOLVER-BRIDGE: page script <-> engine channel (resolver-content.js in the engine-driven Chromium)
- Attackers: 1, 8
- Entry: engine/internal/resolver/script.go (`bindingCalled`: Runtime.bindingCalled -> `Events.Message`, `Drive`: Page.createIsolatedWorld, Runtime.addBinding, Runtime.evaluate of ready.js + resolver-content.js, `Send`: json.Marshal'd message into `__dmsDeliver(...)` via Runtime.evaluate), resolver/loop.go (`onMessage`: the only parser of the payload), resolver/browser.go (`paused`: Fetch.requestPaused response headers -> `Catch`), extension/resolver-content.js (what it sends).
- Checks that must hold: the payload is JSON that must carry `resolver:true`, else dropped; the tab must belong to a live job (`r.byTab[tab]`, loop.go); message types accepted are a fixed switch (clicked, notReady, effect, notFound, captcha, captchaDone, skip, recorded) and each is gated on the job's mode (replay or record); numeric `index` is compared with the job's step, never used to index memory without a bound (loop.go uses `m.Index+1 < len(steps)`); a recorded `Step` ({tag,id,text,selector}) is stored as a recipe, `Wait` set by the engine's clock; the record handler only emits on `e.isTrusted` clicks outside the bar and captcha; targets of other browser contexts are ignored (`mine`, browser.go); Fetch pause only stops responses that look like the download and fails them `Aborted` before any body is read; media and fonts are blocked unless a captcha shows. Messages the engine sends to the page are built by the engine (steps from recipes.json, accent tokens, page list), JSON-encoded. : control the text and selector of an element the user clicks in Record mode (the engine stores them verbatim, unbounded in length), cause `notFound`/`notReady`/`effect` outcomes by its DOM, show or hide a captcha widget (holds the job and shows the window), and choose the URL and cookies of the response that ends the job (`Catch{URL, Cookie, Referer, Headers}` -> `Hooks.Resolved` -> `SetResolved`, see E-RPC).
- Covered now: resolver/browser_test.go:TestThePageScriptGoesInOncePerDocumentAndTalksBothWays, TestTheCatchDropsTheDownloadAndNamesItsPageEvenFromAnIframe, TestMediaAndFontsAreNotFetchedUnlessACaptchaShows, TestPageEventsOfOurContextsOnly, TestOurPagesAreWatchedOthersRunUnwatched; resolver/loop_test.go:TestAFirstVisitRecordsTheRecipeAndReportsTheLink, TestAReplayClicksStepByStepMinimizedAndKeepsTheWaitsItSaw, TestACaptchaShowsTheWindowAndHoldsTheBudgetUntilSolved, TestAClickThatOpensAnAdTabClosesItAndOneOnTheSameSiteIsFollowed, TestStepTextLeavesOutFileNames; extension/test/resolver-content-api.test.js; resolver/rules_test.go (header rules).
- Tests: must cover
  - `onMessage` malformed or hostile payloads (non-JSON, `resolver:false`, huge `index` or negative, `step` with 10 MB text, 10^5 `recorded` messages, `type` of an unknown job's tab, `kind` strings with control characters, a "recorded" in replay mode): there is no table-driven test of onMessage
  - Page JS in the main world cannot call `__dmsSend` or see `__dmsDeliver` (needs the real Chromium test, resolver/real_test.go may cover; check its tests before relying)
  - A replayed recipe selector from recipes.json cannot run script (`document.querySelector(step.selector)` is a selector, but an invalid one only throws)
  - A response with `Content-Disposition` and a `Location`/redirect chain ending on a LAN address or a non-http scheme URL as `Catch.URL`
  - Cap test for recorded step count or text length before it reaches `Recipes.Set` (atomic write of recipes.json on each save)

### E-RESOLVER: engine-driven Chromium launch, CDP pipe, landing-page navigation, recipes store
- Attackers: 1
- Entry: engine/internal/cdp/launch.go (`Start`: exec of the browser exe with `--remote-debugging-pipe`, own `--user-data-dir`, `Exe`: Chrome, else Edge, else any Chromium from winutil.Browsers), resolver/browser.go `Start`, (`Context`: one browser context per interface through its SOCKS port, `Open`: `Page.navigate` to the job's pageURL, `SetCookies`: Storage.setCookies), engine/ownresolver.go `startOwn`, `askPageInfo`, `gotPageInfo`, `pageCookies`, engine/recipes.go `setRecipe`, `addStepBacks`, resolver/recipe.go (`OpenRecipes`: recipes.json).
- Checks that must hold: Debugging runs over inherited pipes, with no TCP port. The browser gets a fresh profile folder under the engine data dir. Each interface's browser context routes through that interface's SOCKS proxy (public addresses only, IPv6 where enabled on the path, own user only). Only targets of the engine's own contexts are driven. Popups from clicks are judged: the same site is kept, another is closed after 4 s. At most 2 windows per host. Steps have budgets and timeouts. An unreadable recipes.json is set aside as `.broken`; the store is written atomically. `pageURL` must be http(s) before `Page.navigate`. Cookie fields from `pageInfo`, and recipe fields (step count, `Wait`, text and selector length, `From`), must be bounded and checked before use.
- Covered now: cdp/cdp_test.go; resolver/browser_test.go:TestAContextPerInterfaceThroughItsSocksPortAndANewOneWhenThePortChanges, TestAContextWhoseDownloadsCannotBeDeniedIsNotUsed; resolver/loop_test.go:TestAtMostEightWindowsPerHostTheRestWait, TestAnIdleRecordingAndAClosedWindowFail, TestADeadBrowserFailsItsJobsAndTheNextResolveStartsANewOne, TestRecipeFamiliesAreIndependentAcrossReopens, TestTheRulesAgreeWithTheExtension; engine/recordrecipe_test.go:TestRecipesAreKeptByTheEngineForEveryBrowser, TestStepBacksAreSharedByEveryBrowser, TestRecordRecipeNeedsTheBrowserRunning; engine/ownresolver_test.go; engine/browsers_test.go:TestAResolveCarriesTheDownloadsCookieStore.
- Tests: must cover
  - `setRecipe` with 10^6 steps, Wait 2^62, a 1 MiB selector, host `""` or with `/`
  - A `recipes.json` containing `null` entries (OpenRecipes unmarshals into a map of pointers; Get returns nil entry)
  - Cookie with Domain `.com` or a different host than the page set through pageInfo
  - Browser launch when the picked exe path is a non-Chromium (Exe uses the Chromium flag from winutil.Browsers only)
  - Profile dir reused across engine runs

### E-LAUNCH: every process the engine or host starts, and how the path is found
- Attackers: 1, 7, 8, 12
- Entry: `OpenBrowser(exe, url)` -> `exec.Command(exe)` with `url` appended as an argument (i/winutil/browser.go; Firefox fallback `startFirefox` by its App Paths entry; no shell); `ShellOpen(target)` -> `ShellExecute("open", target)` for the guide and AMO links and the window's `openOutside` (i/window/window.go: http/https only); `OpenFile(path)` -> `ShellExecute` of a downloaded file (winutil.go, E-RPC-CODEEXEC); `ShowInFolder` -> `exec.Command("explorer.exe")` with `SysProcAttr.CmdLine = explorer.exe /select,"<path>"` (winutil.go; Go looks `explorer.exe` up on PATH and refuses a result found in the current directory); `StartDetached(exe, args...)` (i/winutil/process.go: `CREATE_BREAKAWAY_FROM_JOB`) for the engine from the host and for the update; the resolver's own Chromium (E-RESOLVER, resolver/browser.go; exe from `winutil.Browsers`); `Browsers` reads `SOFTWARE\Clients\StartMenuInternet` (and WOW6432Node) under HKCU first, then HKLM, takes the exe from `shell\open\command` through `commandExe` (: quoted path, else up to the first `.exe`, else the whole string), keeps it only if the base name is in the Firefox or Chromium family list and the file exists (35-41), so a program named `chrome.exe` in any folder is accepted when it is registered under HKCU; `ParentExe` walks up to 3 parents, skipping `cmd.exe`, and the host passes that exe to the engine in `hello`.
- Checks that must hold: names of the family lists; the URL is an argument, never a command line; the `explorer.exe /select` path comes from the download's own path (names cannot hold `"`); http/https only for window links.
- Covered now: winutil browser tests; install and uninstall tests.
- Tests: must cover
  - `OpenBrowser("C:\\x\\chrome.exe", "--renderer-cmd-prefix=calc")` and `"-osint"`, URL with spaces and quotes (Chromium and Firefox treat leading dashes as flags; require `https?://`), `commandExe` with `"C:\x\a.exe" & calc`, with a path containing `.exe` earlier `C:\a.exe.d\b\chrome.exe`, an empty value, UNC
  - `Browsers` with an HKCU entry pointing at a UNC `chrome.exe`
  - `ShowInFolder` with a path containing `"` (a tampered state, E-STATE-DELETE) and with `explorer.exe` planted in the current directory

### X-MSG-RESOLVER: resolver content-script messages (clicked, notReady, effect, notFound, captcha, captchaDone, skip, recorded)
- Attackers: 1, 8
- Entry: registered extension/background/resolver.js; handler extension/background/resolver-messages.js.
- Checks that must hold: then mode and index checks per type. `notFound` reads `steps[msg.index].wait`, which throws for an out-of-range index. `skip` closes the window; `captcha` raises the window and notifies.
- Covered now: extension/test/background.test.js: "a captcha that reloads is left alone, recording or replaying"; "a learn job saves the recipe and reports no link"; helper `message(b, job, msg)` at background.test.js; extension/test/background-cost.test.js sends a clicked message.
- Tests: must cover
  - `index` out of range, string or negative
  - `recorded` with `step` null, a huge object, `__proto__` keys or extra keys
  - Repeated captcha/captchaDone toggles (window raising loop, one notification each)

### X-RESOLVER-INJECT: script injection and replayed clicks inside pages the user does not control
- Attackers: 1
- Entry: extension/background/resolver.js (drive): `tabs.executeScript(job.tabId, {file:"/lib/ready.js"})` then `/resolver-content.js` into whatever page the job tab shows after `status === "complete"`. Content script: resolver-content.js (`find`: getElementById, `querySelector(step.selector)`, text match), 127-169 (replay, `el.click` at 159), 190-235 (recording bar and click recorder).
- Checks that must hold: injected only into a job's `tabId`; isolated world; fixed file; `visible`/`isReady` before click; `e.isTrusted` before recording. The script is injected on any URL the tab reaches, including after cross-site redirects. Recipe steps replay there too: the recipe is chosen by the host the job started on, but its steps run on every page the tab reaches (see X-RECIPE); nothing fences replay to that host.
- Covered now: extension/test/smoke.test.js: "the resolver's content script loads in a page"; extension/test/resolver-content-api.test.js: "the resolver page script needs only runtime.sendMessage and runtime.onMessage"; extension/test/ready.test.js: "a visible, uncovered, enabled element is ready"; "each readiness rule holds a click back"; "a link without any href is a script's button: ready".
- Tests: must cover
  - DOM-level test of `find`/`replay` against hostile pages (two elements with the same text where the second is the ad; selector with `:has(...)`; a 1 MB selector)
  - The bar's `tokens` (resolver-content.js, interpolated into CSS text) are trusted from the background message (hex-only upstream, accent.js)

### X-RESOLVER-OPEN: windows, tabs and cookies the resolver opens for the engine's pageUrl
- Attackers: 1
- Entry: extension/background/resolver.js (request), 206-238 (launch): `copyCookies(job.pageUrl, job.cookieStore, store)`, then `browser.windows.create({url: job.pageUrl, cookieStoreId: store, ...})`.
- Checks that must hold: Cookies copied are those `cookies.getAll({url})` returns for the landing page, never from a private window, and nothing is copied back. The page URL must be http(s) before a window is opened. Interface names used in container names and keys must be safe.
- Covered now: extension/test/background.test.js: "a resolve's container starts with the user's cookies for the landing page, from the store the download came from"; "a download with no known store uses the normal window's cookies, and a private window's never leave it".
- Tests: must cover
  - `iface` with odd characters (used in the container name `DMS² · ${name}`, resolver-routing.js, and the key `${id}|${iface}`)

### X-RESOLVER-LINK: the download a site starts in a job's tab becomes the engine's link, with cookies
- Attackers: 1
- Entry: extension/background/resolver.js (onHeaders, onDownload, finish) -> `Engine.call("resolved", {id, iface, url, cookie, referer})` at.
- Checks that must hold: `cookie` is the header the browser sent to that URL or `cookieHeader(url, container)`.
- Covered now: "a learn job saves the recipe and reports no link"; "a real resolve during a learn job makes it report its link".
- Tests: must cover
  - POST response in a job tab
  - Redirect to another site
  - `Content-Disposition: attachment` with status 206
  - A second download after `job.done`
  - `blob:`/`data:`/`ftp:` URL in onDownload (`item.finalUrl || item.url`, resolver.js)

### X-RESOLVER-POPUP: tabs a replayed click opens
- Attackers: 1
- Entry: extension/background/resolver.js (onTabCreated, watchNewTab); lib/route.js (ownerOf).
- Checks that must hold: a tab is the job's if its opener tab or its window belongs to a job; `popupVerdict`: same site as the opener, or a started download, is kept; others closed after POPUP_GRACE. `siteOf` takes the name under the public suffix, so `evil.co.uk` and `good.co.uk`, or `x.github.io` and `y.github.io`, are two sites: in the engine (resolver/recipe.go, and the Referer and pop-up checks in engine/ownresolver.go) it is `golang.org/x/net/publicsuffix`, in the extension (lib/capture-rules.js) a built-in trimmed list; an IP host is its own site.
- Covered now: engine/internal/resolver/loop_test.go (siteOf for evil.co.uk vs good.co.uk, x.github.io vs y.github.io); extension/test/resolver-hostile.test.js (C.siteOf, same pairs); extension/test/ready.test.js: "a new tab on another site is closed unless it starts a download"; extension/test/background.test.js: "a resolver tab and the tab it opens go through its interface; an unrelated tab doesn't".
- Tests: must cover
  - `siteOf` for IP hosts, empty host (about:blank: "" equals "" is "same site")
  - A user-opened tab in the job's window (the ownerOf windowId branch proxies it)

### X-RECIPE: recipes (recorded clicks per host): source, and whether a page influences them
- Attackers: 1, 8
- Entry: record: extension/resolver-content.js (cssPath, describe), 230-234 -> background/resolver-messages.js -> resolver.js (saveRecipe, putRecipe -> `Engine.call("setRecipe")`); load: resolver.js (setRecipes: `typeof recipes === "object"` only), 569-578 (syncRecipes); use: resolver.js (sendStep), resolver-content.js (find).
- Checks that must hold: Recipes are keyed by `hostOf(pageUrl)` of the page the job started on. Once chosen, a recipe's steps replay on every page the job's tab reaches, including after a cross-site redirect (resolver.js `drive`, resolver/loop.go): the host key picks the recipe, it does not fence where it runs: the job's tab is the only boundary (as X-RESOLVER-INJECT says; engine `drive` runs on every http(s) page the tab loads). Fencing replay to the keyed host is an open decision. Steps are checked (types, count, selector size, `wait`) before they are stored or replayed. Recipe lookup by host must not match inherited object keys (`constructor`, `toString`, `__proto__`).
- Covered now: extension/test/recipe.test.js: "a recording replaces the steps from where the user took over"; "a step's budget is twice its recorded wait plus 15 s"; "replay's overall timeout is every budget plus a minute"; "a successful replay replaces the waits with the measured ones"; "a recording keeps the waits it saw"; extension/test/background.test.js: "on connect the engine's recipes are the ones used, not this browser's older copy" (the one-time move of this browser's own recipes to the engine is untested); extension/test/route.test.js: "startChoice: replay a known site, wait behind a recorder, else record; a learn job on a known site ends".
- Tests: must cover
  - A recipe with `steps` missing, a string or a non-array is refused
  - `wait` NaN, negative or huge is clamped or refused
  - A recipe with 10^5 steps or a 1 MiB selector is refused

## VPN and lines

Per-line proxies, tunnels, configs and the PIA API.

### E-SOCKS: local SOCKS5 proxy (one per connection and per tunnel)
- Attackers: 2, 3, 5, 6
- Entry: engine/internal/socks/socks.go (`Listen` on `127.0.0.1`), `fromOwnUser`, `handle`, `readRequest`, `publicAddrs`, `public`.
- Checks that must hold: loopback only; the owner of the client end is looked up (winutil.TCPOwnerPID + ProcessUser) and must be the engine's own user SID, failing closed when it cannot be told; 30 s handshake deadline; only SOCKS5 CONNECT, no auth method (socks.go, version byte ); targets must be public IPv4, or public IPv6 only when the path has IPv6; IPv4-mapped, NAT64, 6to4, Teredo mapped to the IPv4 inside; `::1`, link-local, ULA, multicast, documentation refused (socks.go, netif.go `PublicIPv4`); DNS is resolved by the path (the interface or tunnel), and the checked address is the one dialled (socks.go `dialFirst`); closing the server ends its relays.
- Covered now: socks/socks_test.go:TestAClientOfTheSameUserGetsThrough, TestClientsOfOtherUsersAreClosed, TestOnlyPublicTargetsAreDialled, TestTheOwnProcessOwnsItsLoopbackConnection, TestAnOwnerWhoseUserCantBeReadIsRefused, TestNoLocalOrSpecialTargetIsDialled, TestAnIPv6TargetIsRefusedUndialled, TestGarbageFromAClientClosesOnlyItsConnection, TestAPublicIPv6TargetGoesThroughAPathWithIPv6, TestPrivateIPv6TargetsAreRefused, TestSixToFourAndTeredoTargetsCheckTheirIPv4, TestCloseEndsTheRelaysUnderWay.
- Tests: must cover
  - DNS rebinding through `path.Lookup` returning one public and one private address
  - A hostname that is an IP literal in an unusual form (`0x7f.1`, `2130706433`, `127.1`) passed as a domain-name ATYP
  - SOCKS4 / unsupported commands (BIND, UDP ASSOCIATE) and ATYP 0 or a 255-byte host
  - A flood of 10 000 connections from the own user (no per-server cap)
  - Port reuse after the client process exits between the TCP-table lookup and the check (TOCTOU of `TCPOwnerPID`)
  - A same-user sandboxed (AppContainer) process, which has the same SID

### E-SOCKS-OWNER: who owns the TCP connection that reached the local SOCKS proxy
- Attackers: 3, 6, 7
- Entry: `socks.Listen` binds `tcp4 127.0.0.1`; `fromOwnUser` asks `winutil.TCPOwnerPID(client, server)` (i/winutil/tcpowner.go: `GetExtendedTcpTable(AF_INET, TCP_TABLE_OWNER_PID_CONNECTIONS)`, grows the buffer up to 5 times, reads `n` rows with `unsafe.Slice` from the first 4 bytes of the buffer), then `ProcessUser(pid)` equals the engine's SID, else the connection is refused and remembered in `refused` (E-SOCKS).
- Checks that must hold: The listener binds `tcp4 127.0.0.1`. `fromOwnUser` asks `winutil.TCPOwnerPID` for the owner of the connection and compares `ProcessUser(pid)` with the engine's SID; any other owner, and any lookup that fails, refuses the connection (fail closed). The row loop must not trust a count `n` larger than the buffer the kernel filled.
- Covered now: socks/socks_test.go (owner faked through `clientOwner`)
- Tests: must cover
  - A real second-session or second-user client (a `runas` test, run by hand before a release): `TCPOwnerPID` names that user and the connection is refused
  - `TCPOwnerPID` against a table that grows between calls and a buffer shorter than `n` rows
  - A flood of refused connections (the `refused` map is keyed by PID and bounded by the PID count)

### E-VPN-CONF: WireGuard .conf import and saved tunnel configs
- Attackers: 3, 5
- Entry: engine/internal/tunnel/tunnel.go (`ParseConf`; ErrNoDNS ), vpn/imported.go `Import`, `set`, `saveConf`, (`load`: reads every `tunnels\*.conf` at start, `file`: name is the hex of the interface id), engine/api.go (the RPC: only `iface != ""` is checked).
- Checks that must hold: the parser only understands PrivateKey, Address, DNS, MTU, PublicKey, PresharedKey, Endpoint (must split host:port), AllowedIPs, PersistentKeepalive; every other key, including PreUp/PostUp/PreDown/PostDown/Table/SaveConfig, is ignored and never executed; keys must be 32-byte base64; MTU 576-9000; one `[Peer]` only; at least one IPv4 DNS (else ErrNoDNS and the tunnel stays down); AmneziaWG keys refused; a line without `=` is refused without echoing the line (a key could be in it, tunnel_test.go:TestAConfLineWithoutEqualsDoesNotEchoItsKey); two interfaces cannot share one private key; saved sealed with DPAPI (imported.go, ADR 0005); a plain-text conf found in `tunnels\` at start is accepted and re-sealed (imported.go: so anyone who can write that folder can install a tunnel, see E-STATE-FILES); a conf that fails to parse is set aside `setAside`. The `iface` id is hex-encoded in the file name, so no path traversal; an unknown id still creates an entry and a SOCKS listener for it. Port typed for the tunnel is 0-65535.
- Covered now: tunnel/tunnel_test.go:TestBadConfIsRefused, TestAConfLineWithoutEqualsDoesNotEchoItsKey, TestAmneziaWGConfIsRefusedSayingWhy, TestConfWithoutIPv4DNSIsRefusedSayingWhy; vpn/tunnels_test.go; engine/tunnels_test.go:TestTunnelKeysStayOutOfTheSettings; engine/files_test.go:TestUnreadablePIALoginAndTunnelAreSetAside; vpn/forwardedport_test.go.
- Tests: must cover
  - PostUp/PreUp/Table lines are ignored (the "ignored" is by absence from the switch)
  - 1 MiB / 10^5-line conf, AllowedIPs of 10^5 prefixes, an `Endpoint` of `127.0.0.1:x`, a LAN host or a hostname resolving to loopback (the engine sends WireGuard UDP there through the chosen interface)
  - A conf file in `tunnels\` that is plain text with a different endpoint
  - A conf named by a hex of a non-existing interface
  - DNS = a LAN or loopback server
  - A Preshared key of all zeros
  - Importing while another import runs

### E-PIA: Private Internet Access API client (login, server list, addKey, port forwarding)
- Attackers: 3, 5
- Entry: engine/internal/pia/pia.go `Token`, `Regions`, `Fastest`, `client`, `AddKey`, `get`, `Key.Conf`, `Signature`, `BindPort`; vpn/pia.go (the provider), engine/api.go `setPia`, api piaRegions.
- Checks that must hold: login and server list over HTTPS with the system roots; server-list body capped 8 MiB, one JSON line; token reply capped 64 KiB; other replies capped 1 MiB and must have `status: OK`; the WireGuard servers (addKey, port forwarding) are reached at the server list's IP but verified by TLS against PIA's embedded CA and the server's name (CN) with TLS 1.2+ (pia.go; TestAddKeyRefusesAServerWithoutPIAsCertificate); the token is stripped from errors that end up in the log (pia.go; TestFailedRequestsDontRevealTheToken); the key reply must have server key, peer IP and a port 1-65535; a port signature must have a usable port 1-65535 and expiry; the server list's own signature is ignored (TestServerListIgnoresTheSignature: the list is trusted as served over TLS); login stored sealed with DPAPI (ADR 0005).
- Covered now: pia/pia_test.go:TestLoginGivesATokenAndAWrongPasswordSaysSo, TestAPageThatIsNotALoginReplyIsNotARefusal, TestServerListIgnoresTheSignature, TestFastestSkipsRegionsThatDontAnswer, TestAddKeyBuildsATunnelConf, TestAddKeyRefusesAServerWithoutPIAsCertificate, TestDefaultAPIHasPIAsCA, TestASignatureWithABadPortOrNoExpiryIsRefused, TestPortForwardingSignsThenBinds, TestFailedRequestsDontRevealTheToken, TestSpreadGivesEachTunnelItsOwnNearbyRegion; vpn/pia_test.go; engine/pia_test.go.
- Tests: must cover
  - A server list with 10^5 regions or a region name/id of 1 MiB or with control characters (shown in the UI), a server `IP` of `127.0.0.1`/LAN (the engine would connect there through the line)
  - A `PeerIP`/`DNS` value containing `\n[Peer]\n...` ending in a conf with a second peer or an AllowedIPs change (ParseConf refuses a second [Peer], but the combined text is never tested)
  - `ServerPort` beyond range is tested for addKey only
  - Redirects from the token or server list host
  - Token reuse after logout (clearPia) leaving token files on disk
  - Password with `&`, `#`, `\n` in the login form body (Token builds a form: check encoding)

### X-PROXY: proxy.onRequest and the blocking cancel listener (Firefox only)
- Attackers: 6, 8
- Entry: extension/background/resolver.js (fence: registers `proxy.onRequest` and a blocking `webRequest.onBeforeRequest` for `<all_urls>` only while jobs or containers exist); handlers extension/background/resolver-routing.js (proxyFor, cancelUnrouted); lib/route.js.
- Checks that must hold: owned requests go to `127.0.0.1:<engine port>` SOCKS with `proxyDNS:true`, port `|| 1` fails closed; the cancel listener cancels owned requests with no port. The port comes from the job's resolve event or state; any positive number is accepted `job.socksPort > 0`. No proxy auth; the SOCKS side checks the same user (engine).
- Covered now: extension/test/route.test.js: "a container goes through its interface's proxy"; "no engine, an absent or unknown interface: nowhere"; "ownerOf: a job's tab, then its window, then its container; the user's own is null"; extension/test/background.test.js: "the proxy and cancel listeners exist only while a job or a DMS² container does"; "a container restored after a background restart keeps the listeners"; "a resolve is routed by the port its event names, with no state to read it from"; "a container stays fenced until its remove resolved, and a failed remove is retried".
- Tests: must cover
  - `socksPort` as a string, 65536 or 22 in a resolve event (proxy to an arbitrary loopback port)
  - `proxyFor` while `!loaded`
  - A request in a job's window opened by the user

### P-VPN-LINEBIND: HTTP, FTP, SFTP, SOCKS and probes stay on their line
- Attackers: 2, 3, 4, 5, 12
- Entry: `engine/internal/netif/binding.go` (dial) (dialRaw: local address = the interface's, `Control` sets `IP_UNICAST_IF` / `IPV6_UNICAST_IF` at; an error aborts the dial, no fallback).
- Checks that must hold: socket bound and pinned per interface.
- Covered now: engine/internal/netif/binding6_test.go:TestBindingDialsAndListensOverIPv6; engine/internal/torrent/session_test.go:TestMagnetDownloadsThroughTheGivenInterfacesOnly.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-VPN-KILL: VPN-only is a structural kill switch; Alongside and Off are not
- Attackers: 4, 5, 12
- Entry: `engine/internal/paths/paths.go` (VPNOnly returns only tunnel paths and `Wait` when none is up); tunnel `Up` = handshake within 3 min 20 s `engine/internal/tunnel/tunnel.go`; tunnel dial and lookup only inside the netstack (`tunnel.go`), no bare fallback (comment at); torrent VPN-only session has tunnel sockets only (ADR 0001 ); SOCKS route for a tunnel returns `errNotUp` when down `engine/internal/vpn/tunnels.go`; a download's mode starts as the default and changes when the user changes the setting: `setVPNAll` (`engine/internal/engine/engine.go`, called from `setSettings`) re-modes every download not completed (HTTP via `SetVPN`) and every torrent not completed, not choosing its mode (`AskVPN`) and not `Choosing`, so a running download moves to the new mode and is paused or restarted by `schedule`; completed ones keep theirs, and a failed re-mode is only logged; the default modes are `Settings.VPNHTTP/VPNTorrent` `settings.go`.
- Checks that must hold: notice `engine/internal/engine/engine.go`.
- Covered now: engine/internal/engine/tunnels_test.go:TestHTTPUnderVPNOnlyWaitsForATunnelThenUsesOnlyIt, TestVPNOnlyTorrentsGetNoBareSocket, TestVPNOnlyDownloadStopsWhenItsTunnelGoes, TestVPNOnlyTorrentPausesWithoutATunnelAndResumesWithOne; engine/internal/paths/paths_test.go:TestModeDecidesThePaths; engine/internal/engine/vpnnotice_test.go:TestTheVPNDropIsToldOnceAndTheReturnToo.
- Tests: must cover
  - The notice text is true only when no `off` or `alongside` download is running (assert the wording or the condition)

### P-VPN-DNS: DNS inside and outside tunnels
- Attackers: 3, 4, 5, 12
- Entry: `engine/internal/tunnel/tunnel.go`; `engine/internal/vpn/tunnels.go` (the tunnel's endpoint is resolved with the bare binding `b.LookupIP`, outside the tunnel, as it must be); `engine/internal/vpn/tunnels.go` (SOCKS for landing pages resolves with the tunnel's `LookupIP`).
- Checks that must hold: structural (netstack has no route out). The SOCKS proxies take host names from the client and resolve them on the path `engine/internal/socks/socks.go`, so a Firefox container or the engine's Chromium never uses the system resolver.
- Covered now: engine/internal/vpn/tunnels_test.go:TestATunnelCarriesTrafficToWhatOnlyItReaches, TestTunnelGetsItsOwnProxyForResolving; engine/internal/paths/open_test.go:TestTunnelThatWentDownIsSkipped.
- Tests: must cover
  - A name lookup through a tunnel sends nothing on the bare path (assert with a DNS server on the bare side)

### P-VPN-V6: IPv6
- Attackers: 3, 4, 5, 12
- Entry: `engine/internal/tunnel/tunnel.go` (IPv4 only inside; IPv6 addresses and resolvers left out) (dial refuses anything but tcp4/udp4); `engine/internal/netif/binding.go` (IPv6 only where the interface has a global address and the setting is on); `engine/internal/socks/socks.go` (IPv6 targets only through a path with IPv6).
- Checks that must hold: a VPN-only download uses tunnel paths only, which are IPv4. The VPN mode settings apply to every unfinished download of that type, not only new ones (`setVPNAll`, api_settings.go): turning a VPN mode off lets a download that was VPN-only use the bare line.
- Covered now: engine/internal/paths/open_test.go:TestTunnelCarriesOnlyIPv4; engine/internal/netif/binding6_test.go:TestLookupAsksOnlyForTheInterfacesFamilies; engine/internal/torrent/ipv6_test.go:TestWithoutIPv6NoIPv6PeerIsTried.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-VPN-BYPASS: what does not go through a tunnel even under VPN-only
- Attackers: 4, 5, 12
- Entry: see the entries above.
- Checks that must hold: Under VPN-only nothing leaves on the bare line except a short list: the GitHub update check, the PIA API and latency probes, the STUN test on click, WireGuard's own UDP packets to the tunnel's server and the lookup of the endpoint's host name (both before the tunnel is up, so they cannot go through it), the engine's Chromium and WebView2 background traffic, the browser's hand-back of a download the engine cannot take, and router port mapping in a no-VPN session. Each outbound client of the engine is on that list or goes through a tunnel.
- Tests: must cover
  - A test that lists every outbound client in the engine

## Install, update, elevation

The installer, the elevated copy, what runs from the install folder, and the update check.

### E-INSTALL: installer, uninstall, elevation, registry writes, native messaging registration
- Attackers: 6, 7
- Entry: engine/internal/install/install.go `Default`, (`Find`: InstallLocation from HKCU Uninstall key), `Install`, `PutFiles`, (`--put-files` elevated through `winutil.RunElevated`), `Register`, (native messaging manifests, HKCU Mozilla and Chromium keys, `setRun`: HKCU Run), `writeUninstallEntry`, `Unregister`, `RemoveLater`, `removeCommand`, engine/cmd/dms-engine/install.go (flags), engine/internal/setup/setup.go (installer window), winutil autostart (`setAutostart` RPC).
- Checks that must hold: all registry writes are under HKCU; native-messaging manifests are written into the install folder and name only the extension ids pinned in the build (allowed ids, install.go); the elevated copy holds the exe unchanged (`HoldUnchanged`, ADR 0008) and receives an absolute dir after the flag, `syscall.EscapeArg` quoted; `Find` needs `dms-engine.exe` present in the registry's folder; update replaces a running exe by renaming it aside (`*.old-*`, install.go; TestAnUpdateReplacesAnExeThatIsRunning). Installing to a UNC path or system folder is the user's choice, UAC shows.
- Covered now: install/install_test.go:TestFirstInstallCopiesAndRegistersEverything, TestRegisterWritesAChromiumManifestForTheChromiumKeys, TestRegisterRestoresAMissingOrMovedRegistration, TestUnregisterRemovesEveryEntry, TestFindUsesTheFolderOfTheInstalledAppsEntry, TestInstallingIntoTheFolderItWasExtractedTo, TestRemoveLaterKeepsWhatTheUserPutInTheFolder, TestRemoveLaterWaitsForTheEngineToExit, TestContainsTellsAnInstalledExeFromAnotherCopy, TestInstallFromALoneEngineWritesWhatItCarries, TestAnUpdateReplacesAnExeThatIsRunning.
- Tests: must cover
  - The RemoveLater elevation guard with InstallLocation = `C:\Windows`, `C:\`, `C:\Users\x\DMS²\..`, a dir containing `%TEMP%` or `"` (the guard sits behind `CanWrite`, so it is only reached for a non-writable folder: hard to test without elevation: needs an injectable CanWrite)
  - `Find` with InstallLocation as UNC or relative
  - `--put-files` with a relative path, with extra arguments, or run unelevated by another program
  - The native-messaging manifest `path` pointing at a user-writable copy
  - HKCU Run value with spaces (unquoted path) and the `setAutostart` RPC from any client
  - Unregister removing keys another product shares (key names fixed in Layout)

### E-ELEVATE: every elevated start and what the elevated copy touches
- Attackers: 7
- Entry: Elevated entry `main` cmd/dms-engine/main.go (`len(os.Args)==3 && os.Args[1]=="--put-files"` -> `putFiles(filepath.Dir(self), os.Args[2])`, cmd/dms-engine/install.go), `Layout.PutFiles` i/install/install.go (`MkdirAll(l.Dir)`, `Glob(l.Dir\*.old-*)` then `os.Remove` each (elevated), copy of `dms-engine.exe` from `src`, host and notices from the embedded bundle else from `src` (`place` ), icon, manifests), `replace` (: `<dst>.new`, `<dst>.old-<ns>`, renames), `copyFile` (`O_TRUNC` open of the destination).
- Checks that must hold: the exe that is elevated is held with `HoldUnchanged` (share-read only) until the elevated process exits (install.go, ADR 0008); `dir` must be absolute and is `EscapeArg` quoted; the host and notices come from the embedded bundle (`l.Bundled`, install.go) when the exe carries them, so the unheld files in `src` are used only for a dev build without a bundle (`has`, install.go); RemoveLater guard (E-INSTALL). Nothing validates `dir` beyond IsAbs: any process can run `dms-engine.exe --put-files C:\Windows\System32` (UAC prompt appears only if it asks for elevation; run unelevated it fails on access).
- Covered now: install/install_test.go:TestFirstInstallCopiesAndRegistersEverything, TestAnUpdateReplacesAnExeThatIsRunning, TestInstallFromALoneEngineWritesWhatItCarries, TestRemoveLaterKeepsWhatTheUserPutInTheFolder; winutil has no elevation test (needs a UAC prompt).
- Tests: must cover
  - `PutFiles` with `l.Dir` containing a junction to a temp folder (expect refusal or no write through it)
  - With `src` files swapped between `has` and `place` (TOCTOU, run in a loop)
  - A test that a release `dms-engine.exe` carries `dms-host.exe` in `bundle.Files` (so no unheld file is read: assert in build or CI)
  - `--put-files` with relative paths, `..\`, UNC, `\\?\`, device paths (only IsAbs is checked; `\\host\share` is absolute)
  - `KeepAllConnections` command text (fixed) with `SystemRoot` changed

### E-INSTALLDIR-PLANT: what runs from the install folder and who can plant it
- Attackers: 6, 7
- Entry: the browsers start `dms-host.exe` from the path in the native-messaging manifest (`path` field written by `writeManifests`, i/install/install.go; HKCU `Software\Mozilla\NativeMessagingHosts\<Name>` and the four Chromium keys, in `Default`); `dms-host` starts `dms-engine.exe` from its own folder (cmd/dms-host/main.go, `StartDetached(filepath.Join(filepath.Dir(self), "dms-engine.exe"))`); the Run value `"<exe>"` (`SetAutostart` i/winutil/winutil.go writes `"` + os.Executable + `"`; install.go `setRun`); Start Menu and Desktop shortcuts (`CreateShortcut`, install.go); the Uninstall key `UninstallString` and `InstallLocation` (install.go, `Find` ); `StartDetached(l.Engine, flagInstalled|flagUpdated|flagUninstall)` (cmd/dms-engine/install.go; main.go); update: `StartDetached(exe)` of the new engine from a temp folder.
- Checks that must hold: default install folder is `%ProgramFiles%\DMS²` (ACL inherited from Program Files, admin-write); `Find` needs `dms-engine.exe` in the folder named by HKCU; manifests list only the pinned extension ids; the Run value is quoted. that the file the manifest `path` names is the DMS² host; that the HKCU keys still point where DMS² wrote them (`Register` restores a missing or moved registration, test TestRegisterRestoresAMissingOrMovedRegistration, so a planted pointer is overwritten on the next engine start, but only if the engine runs).
- Covered now: install_test.go:TestRegisterWritesAChromiumManifestForTheChromiumKeys, TestRegisterRestoresAMissingOrMovedRegistration, TestUnregisterRemovesEveryEntry, TestFindUsesTheFolderOfTheInstalledAppsEntry.
- Tests: must cover
  - The manifest `path` after an in-place update
  - A native-messaging manifest whose `path` is relative
  - `Register` against a manifest planted at the same path by another program
  - HKCU Run value with `%` expansion or an unquoted path with a space (`SetAutostart` quotes; `getAutostart` reads it back)

### E-DLLSEARCH: DLL search order of every exe
- Attackers: 7, 10
- Entry: `windows.NewLazyDLL("WebView2Loader")` in the go-webview2 module (webviewloader/module.go, loaded on the first window; falls back to an embedded in-memory copy only when the by-name load fails, ); `syscall.LoadLibrary("comctl32.dll")` (i/setup/win32.go, the installer window); `windows.LoadLibraryEx("uxtheme.dll", 0, LOAD_LIBRARY_SEARCH_SYSTEM32)` (i/winutil/theme.go, safe). Every other DLL is `NewLazySystemDLL` (System32 only: the 100+ `.NewProc` lines in i/setup/{draw,win32}.go, i/window/win32.go, i/winutil/*.go, i/netif/uplink.go, systray, go-winio). Packages in the dependency list that load by name: `golang.zx2c4.com/wintun` dll.go loads `wintun.dll` with APPLICATION_DIR|SYSTEM32 flags, bbolt `syscall.NewLazyDLL("kernel32.dll")` (bolt_windows.go, a KnownDLL). dms-engine.exe links all.
- Checks that must hold: Every DLL is loaded from System32 or by absolute path, never by name through the process search order. The by-name loads (`WebView2Loader`, `comctl32.dll`) and wintun must not be reachable from a folder another user or program can write. The install folder ACL gives BUILTIN\Users no write. Windows safe search puts the application folder first, then System32, then the current directory and PATH.
- Tests: must cover
  - A Windows test that copies dms-engine.exe to a temp folder with a marker `WebView2Loader.dll` (exports `CreateCoreWebView2EnvironmentWithOptions`) and `comctl32.dll` beside it and checks whether either loads (use Process Monitor or a DllMain marker)
  - The same for the cwd and a PATH folder
  - Assert the installed folder's ACL (BUILTIN\Users has no write) after an elevated install
  - Assert no call path reaches wintun's `Load`

### E-ENVHOOKS: environment variables and library init hooks that change what the engine does
- Attackers: 2, 3, 6, 7, 10
- Entry: (1) Fixed: `go.mod` replaces `github.com/anacrolix/envpprof` with the empty in-repo stub `engine/third_party/envpprof`, and `dms-engine.exe` does not link `net/http/pprof`, so `GOPPROF` opens no listener and writes no profile (deps/deps_test.go:TestTheEnvpprofStubIsEmpty and the pinned module list, which allows that one `replace`). What follows describes the real module the stub replaces: linked into dms-engine through `github.com/anacrolix/torrent` -> `internal/testutil` -> envpprof (go list -deps), so `GOPPROF=http` or `GOPPROF=http=<host:port>` makes the engine start `net.Listen("tcp", addr)` and `http.Serve(l, nil)` with the default mux, which `net/http/pprof` (also linked) fills with /debug/pprof/heap, /profile, /goroutine, /cmdline. A bare `http=` value picks the first free port from 6061 on `localhost`; a value with a host `0.0.0.0` binds every interface. Other keys (cpu, heap, mutex, block) write profiles into `$HOME/pprof`. (2) `DMS_PROFILE=1`: writes cpu/heap/mutex .pprof into the data dir (files only). (3) `os.Getenv("SystemRoot")` builds the exe path of the elevated PowerShell in `KeepAllConnections`. (4) `LOCALAPPDATA` builds the Firefox WindowsApps alias path, `APPDATA` the Quick Launch glob, `os.TempDir` (TEMP/TMP) is the working directory of every elevated start and the folder of the installer's temp manifest and of update extraction (`MkdirTemp("", "dms-update-")`, i/update/update.go). (5) `os.Getenv("HOME")` in envpprof.
- Checks that must hold: A running process's environment cannot be changed from outside; the attacker changes what the next start inherits (HKCU\Environment, a launcher shim, a shortcut). The engine must not let an environment variable open a listener, write outside the data folder, or build the path of an elevated program (`SystemRoot`, `TEMP`) from a value a user-level program controls.
- Tests: must cover
  - A CI check on the dependency list
  - `KeepAllConnections` with `SystemRoot` pointing at a folder holding a `System32\WindowsPowerShell\v1.0\powershell.exe` marker (should use `windows.GetSystemDirectory`)
  - Elevated starts with a hostile `TEMP`
  - `GOPPROF=cpu` writing to `$HOME\pprof` with a hostile HOME

### E-DEVBINS: dev-only programs and flags that ship in or beside the release
- Attackers: 6, 7
- Entry: `cmd/dms-engine/profile.go` (`DMS_PROFILE=1`, E-ENVHOOKS); `engine.TickTiming`; `ui/files` and `bundle/files` filled by build.ps1 (CLAUDE.md; embedded: `internal/bundle/*.go //go:embed all:files`).
- Checks that must hold: release zip contents are `dms-engine.exe`, `dms-host.exe`, LICENSE, notices; the dev programs are separate `main` packages.
- Tests: must cover
  - A CI check that the release zip lists exactly the expected files and that `dms-engine.exe` strings contain no `-pages` flag or `dms-window-dev`
  - `go list -deps ./cmd/dms-engine` has no `cmd/dms-window-dev`
  - `genicon.go` keeps its `//go:build ignore` line

### E-UPDATE: update check and self-update (GitHub API, zip, digest, start of the new engine)
- Attackers: 3, 7, 11
- Entry: engine/internal/update/update.go (`Load`: update.json, `Fetch`/`FetchLatest`, `Download`), engine/update.go (check, once a day), `installUpdate`, `downloadAndStart`, engine/api.go checkUpdate/installUpdate (any client may call; only after the user presses Update now in the UI).
- Checks that must hold: both the zip URL and the saved URL must start with `https://github.com/` (update.go; the API URL is a constant, engine/update.go); the version must be a release and newer (`Release`, `Newer`); API body limited to 1 MiB; `CheckSignature` verifies the version, zip name and SHA-256 using the built-in release key. The digest must be `sha256:` + 64 hex; zip read through a size cap `maxZip` and its SHA-256 compared before opening; only an entry named exactly `dms-engine.exe` is extracted, into a fresh `MkdirTemp("", "dms-update-")` folder, size capped at 2*maxZip; a dev build never checks (engine/update_test.go:TestUpdateDevBuildNeverAsks); the downloaded exe is held open without write sharing (`winutil.HoldUnchanged`) and its digest checked again (`update.CheckExe`) right before it starts, so a same-user program cannot swap it in %TEMP%, and a failed re-check removes it and starts nothing; the new exe is started with StartDetached and upgrades the install by the normal path, which asks before quitting when the restart cost reaches 1 GiB.
- Covered now: update/update_test.go:TestNewer, TestDueOncePerDay, TestStateSurvivesRestart, TestFetch, TestLoadRefusesAReleaseFetchWouldNotHaveAccepted; update/download_test.go:TestDownload; engine/update_test.go:TestUpdateNoticeOncePerDay, TestUpdateDevBuildNeverAsks, TestARestartCostWarnsFrom1GiB; engine/updatenow_test.go:TestCheckUpdateNow; engine/update_test.go:TestInstallUpdateTwiceIsRefused, TestUpdateCheckUsesTheMainPathsClient.
- Tests: must cover
  - Download with a wrong digest, a digest with uppercase or without prefix, a zip that has `dms-engine.exe` twice, `..\dms-engine.exe`, `dms-engine.exe/` or in a subfolder, a zip bomb inside the entry, an asset URL of `https://github.com.evil.example/` or `https://github.com/..%2f` (prefix test only), a redirect from github.com to a non-GitHub host with the Authorization-free request, the temp folder being replaced between extraction and start (same user), update.json edited to a lower version or odd URL
  - `installUpdate` called twice or by a non-UI client

### E-UPDATE-SIG: release checksums signed with a key built into the engine
- Attackers: 11
- Entry: engine/internal/update/update.go: `Fetch`, `Download`; engine/internal/engine/update.go: `downloadAndStart` (`StartDetached`); build.ps1 (`-ldflags` carry `Version` and `Repo`); release workflows.
- Status: built (threat-model decision 11). release.yml signs the engine zip with `RELEASE_SIGNING_KEY` (cmd/release-sign; it refuses a key that is not the one in update/release.pub) and uploads `downloadmanagersquared-windows.zip.sig`. Update now calls `update.CheckSignature` before `Download`: the Ed25519 signature must cover the version, the asset name and the digest GitHub lists. Tests: update/signature_test.go, cmd/release-sign/main_test.go.
- Checks that must hold: The updater verifies the release checksums with a public key built into the engine before it runs anything. The signed text includes the tag and asset name, so a valid signature over another version fails. The key comes from a reviewed file in the repository, never from the release it verifies. TLS to github.com and the SHA-256 digest from the release API stay in place. Nothing is run with `StartDetached` that has not been verified.
- Covered now: update/update_test.go:TestFetch, TestLoadRefusesAReleaseFetchWouldNotHaveAccepted; update/download_test.go:TestDownload (digest); update/signature_test.go:TestReleaseSignature, TestASignedOlderVersionIsNotNewer, TestTheExeIsCheckedAgainBeforeItStarts.
- Tests: must cover
  - A release with a valid digest and no signature file, a signature by another key, a valid signature over another version's checksums (downgrade/replay: the signed text must include the tag and asset name), a signature file served from a different host, a truncated or base64-garbage signature, an `update.json` that names a signed older version
  - The signing step runs only in the `release` environment (S-RELEASE) and the private key never leaves it (S-SIGNKEY)
  - Also the extension updates (updates.json, S-UPDJSON) are outside this signature (Mozilla signs those)

## Downloads window

The extension pages hosted in the engine's WebView2 window, and the tray.

### E-WINDOW: Downloads window (WebView2 hosting the extension pages), its bridge to the engine, navigation
- Attackers: 8, 9
- Entry: engine/internal/window/window.go `pageURL`, `create`, (`c.Init(bridgeScript)` injects it into every document), `bridgeScript`, (`fromPage`: page message {engine, openUrl, log}, `toPage`: `Eval` of the engine line as a JSON string, `serve`: virtual origin `https://dms.invalid/` answered from the embedded pages), `ours`, `openOutside`, window/bridge.go `newBridge`, `send`, window/com.go `onNewWindow`, `onNavigation`; ADR 0004.
- Checks that must hold: Pages are served from the embedded `ui.Pages` filesystem through a WebResourceRequested filter on `https://dms.invalid/*`; `fs.ValidPath` rejects `..` and absolute names, unknown names get 404, responses carry `Cache-Control: no-store`. Developer tools and the status bar are off. Navigation may go only to the origin, `data:` URLs or `about:blank`; anything else is cancelled and passed to `openOutside`. New windows never open; their URL goes to `openOutside`, which opens only http(s) URLs through ShellOpen. A line from the page is dropped when empty or when it contains CR/LF, so one message is one request. The bridge is a client of the engine like any other, over an in-memory pipe; a compromised page can send `hello` and gets the same refusals as any extension client (E-RPC). `log` messages are cut to 2000 characters and written to engine.log, where the scrub applies. The WebView2 profile is in `<data>\webview`. A `view` string is appended to the settings page URL and must not be able to leave that origin.
- Covered now: window/bridge_test.go:TestTheBridgeCarriesLinesBothWays; window/placement_test.go:TestPlacementMustBeReachable, TestPlacementIsKeptInTheDataFolder; engine/open_test.go:TestOpenWindowOpensTheWindowWithTheViewAskedFor; extension/test (uirules.test.js, host.test.js: page-side rules).
- Tests: must cover
  - Bridge `send` with `\u2028`, 4 MiB lines (the engine's own limit applies), a page sending 10^5 lines fast (channel of 256 then blocks the page thread: `send` blocks on `b.out`)
  - `log` content with CR/LF (log injection: engine.log line forging)
  - A page message `openUrl` with a 2 KB URL containing credentials: logged redacted via u.Redacted only on error

### X-WINDOWHOST: Host bridge when the pages run in the engine's WebView2 window
- Attackers: 8
- Entry: extension/ui/host.js (windowHost): `bridge.onLine` JSON-parsed (96-108), only events state, settings, recipes accepted (101); `bridge.openUrl(url)` (140); `win.location.href = "settings.html" + hash` (138).
- Checks that must hold: JSON.parse in try/catch; non-object messages dropped; other events ignored; `pickHost` chooses by `win.chrome.webview && win.dmsWindow` and keeps an existing `win.Host`.
- Covered now: extension/test/host.test.js: "chrome.webview means the Downloads window"; "the window's calls are correlated with their answers by id"; "the window's subscribe sends the extension's message shape, connected once the first state and settings are in"; "the window's subscribers get each state, settings and recipes broadcast, and nothing else"; "the window switches views by navigating, and opens links in the default browser".
- Tests: must cover
  - `openSettings("//evil.example/")` and `openSettings("?x")` (no `#`: the url becomes `settings.htmlX`)
  - An event line with `data:null`
  - A huge line

### E-CLIP-TRAY: tray menu and clipboard
- Attackers: 9
- Entry: engine/internal/tray/tray.go (menu item), `addFromClipboard`, winutil/clipboard.go (`ClipboardText`: CF_UNICODETEXT via GlobalLock, size from GlobalSize), `utf16Text`, `Links`.
- Checks that must hold: only a user click on the tray item reads the clipboard; text is split on whitespace and only words that start with `magnet:?`, `http://`, `https://`, `ftp://`, `ftps://`, `sftp://` (with something after the scheme) are kept; a word with a control character is skipped; at most 100 links (`MaxClipboardLinks`) of at most 8 KiB each (`MaxLinkLen`) are taken, and the notice says how many were skipped; each goes through `AddUnlessKnown` and then the full `Add` checks (E-ADD). The tray menu itself only opens the window/settings, pauses, quits, and adds those links.
- Covered now: winutil/clipboard_test.go:TestLinksFindsWebMagnetAndFileTransferLinks, TestUtf16TextStopsAtNulOrAtTheEnd, TestLinksSkipsWordsWithControlCharacters, TestLinksOfAHugeClipboardIsFast, TestLinksCapsTheCountAndTheLengthAndCountsTheSkipped; engine/clipboard_log_test.go:TestAddingAClipboardLinkWithALoginLogsNoPassword; tray/tray_test.go (menu/tooltip/icon logic: TestTheMenuOpensTheWindowAtTheRightView and others); engine/dups_test.go.
- Tests: must cover
  - A clipboard link whose notification text is huge or contains bidi characters (the balloon shows `linkName(l)`)
  - Clipboard locked by another process (OpenClipboard fails: returns "" silently)

### P-CLIPBOARD: the clipboard is read on a tray click
- Attackers: 4, 12
- Entry: i/winutil/clipboard.go; i/tray/tray.go.
- Checks that must hold: only the user's click on "Add link from clipboard" reads it; nothing is read in the background.
- Covered now: winutil/clipboard_test.go:TestLinksFindsWebMagnetAndFileTransferLinks, TestUtf16TextStopsAtNulOrAtTheEnd.
- Tests: must cover
  - `addFromClipboard` with `https://u:p@h/` (what the notification, list and log show)
  - A log assertion that clipboard text beyond the added links is never written

## Extension

Manifests, content scripts, messages, web request hooks and the pages. Plain JS in `extension/`.

### X-MANIFEST-FF: Firefox manifest permissions and host permissions
- Attackers: 1
- Entry: extension/manifest.json (nativeMessaging, downloads, webRequest, webRequestBlocking, webNavigation, proxy, contextualIdentities, cookies, tabs, storage, contextMenus, menus, notifications, theme, `<all_urls>`: of these `webRequest`, `webRequestBlocking`, `webNavigation`, `proxy`, `cookies`, `tabs` and `<all_urls>` are in `optional_permissions`, not granted at install); content_scripts manifest.json; data_collection_permissions manifest.json; no `web_accessible_resources`, no `externally_connectable`, no `content_security_policy` (Firefox MV2 default applies).
- Checks that must hold: each permission is justified in docs/amo-reviewer-notes.md "Permissions"; nothing enforces the list in code. Message-side limits that do exist: port "ui" refuses a sender that is not a ui page (background/main.js `fromUi`); `socksPort` must be a whole number 1024-65535, else 0 (lib/route.js); the ui `openUrl` opens only http(s) links (ui/host.js); the chunk joiner takes `of` only as 1..1024 (lib/chunks.js `MAX_CHUNKS`).
- Covered now: extension/test/background-cost.test.js: "the magnet content script waits for the page to be idle but stays in every frame" (content script settings only).
- Tests: must cover
  - A test that fails when manifest.json gains `web_accessible_resources`, `externally_connectable`, `content_security_policy`, a second content script or a new permission without a pinned list changing
  - A test that background scripts never register `onMessageExternal`/`onConnectExternal`

### X-MANIFEST-CR: Chromium MV3 manifest (generated at build)
- Attackers: 1
- Entry: extension/dev/chromium.js (chromiumManifest): DROP list at (contextualIdentities, proxy, webRequestBlocking, theme, menus), `<all_urls>` moved to `host_permissions`, shim first in content scripts, `key` pinned (omitted in the store copy); service worker background/sw.js.
- Checks that must hold: tests below; `canBlock` decides at runtime whether a blocking listener is registered. Without webRequestBlocking, capture is downloads.onCreated only: the download starts first and is cancelled after.
- Covered now: extension/test/chromium.test.js: "MV3 keys, no Firefox-only permissions"; "sw.js imports the shim, then background.scripts in order"; "shim comes first in content scripts and in pages"; "ID from key equals ChromiumExtensionID in install.go"; "the Chrome Web Store copy has no key, and is otherwise the same"; extension/test/chromium-background.test.js: "Chromium startup throws nothing and registers no blocking, proxy or theme listener".
- Tests: must cover
  - Assertion that Chromium permissions are a subset of an explicit allowlist (a new Firefox permission would flow into Chromium unreviewed)

### X-CSP: extension page CSP, framing, and who can load ui/ pages
- Attackers: 1, 8
- Entry: extension/ui/popup.html, settings.html, welcome.html; the manifest's `content_security_policy` is `script-src 'self'; object-src 'self'; connect-src 'none'`.
- Checks that must hold: no `web_accessible_resources` (a web page cannot load or frame moz-extension://.../ui/*); no inline scripts; no HTML sinks.
- Covered now: extension/test/host.test.js: "every script a page loads exists in a folder build.ps1 copies" (says nothing about CSP).
- Tests: must cover
  - Assert the three html files have no inline `<script>` body, no `on*=` attributes, no `javascript:` hrefs
  - Assert no `innerHTML`/`insertAdjacentHTML`/`outerHTML`/`document.write` in ui, lib, background, content
  - Assert the manifest has no web_accessible_resources

### X-RENDERER-APIS: what a compromised extension page can do directly in the browser
- Attackers: 8
- Entry: manifest.json grants `nativeMessaging`, `downloads`, `webRequest`, `webRequestBlocking`, `webNavigation`, `proxy`, `contextualIdentities`, `cookies`, `tabs`, `storage`, `contextMenus`, `menus`, `notifications`, `theme` and `<all_urls>`; the manifest has no `content_security_policy` key (X-CSP: default `script-src 'self'`; the default has no `connect-src`, so `fetch` to any host with `<all_urls>` is allowed); `browser.cookies.getAll` is used by the background. Pages in the Downloads window have no `browser.*` APIs (WebView2): only `dmsWindow.send` to the engine.
- Checks that must hold: A page that already runs as the extension has the extension's permissions, so the manifest must keep the permission list minimal and the page CSP must block outbound `fetch` from extension pages (`connect-src`). Pages in the Downloads window have no `browser.*` APIs.
- Tests: must cover
  - A test that lists which `browser.*` calls each ui/*.js file uses and compares it with the permissions each page needs (`cookies`, `webRequest`, `proxy` are background-only: the pages cannot be given less, but the CSP can)
  - Decide if sensitive permissions can move to `optional_permissions` (X-MANIFEST-FF)

### X-CS-SURFACE: everything else a page can touch in the content scripts
- Attackers: 1, 8
- Entry: extension/content/magnet.js (only a `click` listener); extension/resolver-content.js (injected into resolver tabs only, listens to `runtime.onMessage` only, ).
- Checks that must hold: the page-to-content-script channel is the DOM only; no `message`, `postMessage`, `CustomEvent`, `MutationObserver` listener exists; the resolver bar is a closed shadow root.
- Covered now: extension/test/resolver-content-api.test.js: "the resolver page script needs only runtime.sendMessage and runtime.onMessage".
- Tests: must cover
  - A test that fails if any content script or resolver-content.js uses `addEventListener("message")`, `postMessage`, `dispatchEvent`, `CustomEvent` or reads `window.name`

### X-CS-COMPROMISED: what a compromised content-script renderer can send
- Attackers: 1, 8
- Entry: `browser.runtime.sendMessage` from a content script reaches `onMessage` in main.js (types `magnet`, `ftp`, unprivileged: X-MSG-CONTENT; every other type needs `fromUi`) and in resolver-messages.js (`msg.resolver` messages: accepted only when `sender.tab` is a tab in `tabJobs`, i.e. a job tab the resolver opened; then `clicked`, `notReady`, `effect`, `notFound`, `captcha`, `captchaDone`, `skip`, `recorded`); `browser.runtime.connect` to port "ui" needs a same-extension context (X-PORT-UI verified "needs a compromised content-script renderer": that is this attacker: the port then pushes the full state to the content script).
- Checks that must hold: `fromUi` (sender.id and sender.url under ui/); `tabJobs` membership for resolver messages; `takeFtp` re-checks `^ftps?:`.
- Covered now: background.test.js "privileged messages are taken from the extension's own pages only"; background-cost.test.js (content script cost).
- Tests: must cover
  - The X-MSG-CONTENT table
  - `{resolver:true,type:"recorded"}` from a tab that is a job tab but a different job than the sender's step
  - `onMessage` handlers throwing on a message with `msg.type` of an object or `__proto__`

### X-MAGNET: magnet:/ftp: click catcher (content script in every page and frame)
- Attackers: 1, 8
- Entry: extension/content/magnet.js (capture-phase `click` on document); sends `{type:"magnet"|"ftp", url: a.href}` at.
- Checks that must hold: kind by regex on `a.href`. Nothing checks where the click lands: a page can put an invisible or misleading `<a href="magnet:...">` or `ftp://attacker/...` under the user's real click (clickjacking). The URL goes to the engine unchanged.
- Covered now: extension/test/background-cost.test.js: "the magnet content script takes only the user's own clicks, never a page's a.click"; "the magnet content script waits for the page to be idle but stays in every frame".
- Tests: must cover
  - A click in a cross-origin iframe's link
  - `a.href` of `MAGNET:` in other case, a `ftps:` link, an `a` in shadow DOM, an SVG `<a>` (`a.href` is an SVGAnimatedString, so the regex tests "[object SVGAnimatedString]")

### X-MSG-UI: privileged runtime.onMessage types (call, startEngine, forgetRecipe, openSettings, pickFolderKeeping, takeDraft)
- Attackers: 8
- Entry: extension/background/main.js.
- Checks that must hold: `fromUi(sender)`: `sender.id === browser.runtime.id` and `sender.url` starts with `getURL("ui/")`; PRIVILEGED set at main.js; `{resolver:true}` messages bypass this listener. `Engine.call(msg.method, msg.params)` forwards ANY method and params: no allowlist (ADR 0009).
- Covered now: extension/test/background.test.js: "privileged messages are taken from the extension's own pages only" (type call, method pause, from a tab sender, a foreign id with a ui url, and the ui); "after the user quits the engine from its tray, the extension doesn't start it again until asked" (startEngine from the ui); extension/test/protocol.test.js: "every method the extension calls exists in the engine".
- Tests: must cover
  - Only "call"/"pause" is tried from a non-ui sender

### X-MSG-CONTENT: unprivileged runtime.onMessage types magnet and ftp
- Attackers: 1, 8
- Entry: extension/background/main.js -> extension/background/capture.js (takeMagnet), 316 (takeFtp).
- Checks that must hold: `sender.tab` may be undefined (takeMagnet accepts that). On engine failure it calls `browser.tabs.update(tab.id, {url})` with the sent url.
- Tests: must cover
  - Send `{type:"magnet", url:"https://x/"}`, `file:///C:/x`, `javascript:...` from a tab sender, from a sender with no tab, and from a foreign extension id
  - Expect nothing sent to the engine and no tabs.update

### X-PORT-UI: runtime.onConnect port "ui" (state broadcast)
- Attackers: 8
- Entry: extension/background/main.js.
- Checks that must hold: only `port.name !== "ui"`. `port.sender` is read only to detect popup.html/welcome.html, never to refuse. The port gets engine state, settings, recipes, autostart.
- Covered now: extension/test/host.test.js: "the extension's subscribe listens on the ui port"; extension/test/background.test.js: "a welcome page's ui port makes the engine retry within seconds, and its close restores the backoff".
- Tests: must cover
  - Connect with `{name:"ui"}` from a tab sender and from another extension id
  - Expect no state

### X-HEADERS: blocking webRequest.onHeadersReceived capture (main_frame, sub_frame)
- Attackers: 1
- Entry: extension/background/capture.js (registered, `blocking`, `responseHeaders`, `<all_urls>`), handler 109-134 (onHeaders) -> `handOff` 269-302 -> `Engine.call("add", {url, pageUrl, filename, cookie, referer, userAgent, torrent, metalink, cookieStore, checkDup, ask})`.
- Checks that must hold: GET and status 200/206 only; size >= threshold, or torrent/metalink by type, name or URL path at any size; `neverCapture` by page origin. The filename is `dispositionName`, sent raw; sanitising is the engine's. The response is cancelled (`{cancel:true}`, ).
- Covered now: extension/test/capture-rules.test.js: "headers are read case-insensitively"; "pages, images and PDFs stay in the browser; attachments and binaries don't"; "the full size comes from Content-Range on a partial response"; "filenames come from Content-Disposition, RFC 5987 first"; "a torrent file is recognised by type, name or path"; "a Metalink is recognised by type, name or path, and captured at any size"; "a response is captured at the threshold, a torrent at any size"; "a site on the never-capture list stays with the browser, with its sub-domains"; extension/test/background.test.js: "with no headers hook, every capture case hands off through downloads.onCreated"; "a capture raises no start notification".
- Tests: must cover
  - A sub_frame response that is a big file or .torrent from a cross-origin embed (rate of adds, `ask` prompts, `torrentAdded` opens the Downloads window each time)
  - Content-Disposition with CR/LF, NUL, very long, bidi or `..\` names
  - Content-Length negative, NaN or huge
  - `neverCaptured` when originUrl is undefined (typed URL)
  - Duplicate `content-type` headers

### X-SENDHEADERS: webRequest.onSendHeaders reading Cookie and Referer
- Attackers: 1
- Entry: extension/background/util.js (SentCookies.init); `Capture.noteReferer` capture.js.
- Checks that must hold: kept per requestId only when blocking is possible (`canBlock`, util.js), dropped on onErrorOccurred or when taken; referers kept only if http(s) and capped at 300.
- Covered now: extension/test/chromium-background.test.js: "Chromium: the referer hook asks for extraHeaders; "Chromium: a large download is handed off, and handed back, with no cookieStoreId or firstPartyDomain".
- Tests: must cover
  - A request that gets neither onHeadersReceived nor onErrorOccurred (check `byRequest` stays bounded)
  - A cookie value with newlines
  - A page-chosen Referer `referrerpolicy` reaching `referers` -> `pagesFor` -> `pageUrl` -> the resolver's window URL

### X-DLCREATED: downloads.onCreated interception (all downloads; the only capture in Chromium)
- Attackers: 1
- Entry: extension/background/capture.js (registered), 139-158 (onDownload).
- Checks that must hold: engine connected; `item.byExtensionId === browser.runtime.id` is skipped; `bypass` set for URLs given back; thresholds and neverCapture on the URL and `item.referrer` only; non-http(s) with kind "download" is left to the browser; non-http(s) torrent/metalink goes to takeSaved; filename sent is `(item.filename||"").split(/[\\/]/).pop`. The browser's download is cancelled and erased before the engine is asked; on engine failure it restarts via `downloads.download`.
- Covered now: extension/test/background.test.js: "with no headers hook, every capture case hands off through downloads.onCreated"; extension/test/chromium-background.test.js: "Chromium: a large download is handed off, and handed back, with no cookieStoreId or firstPartyDomain".
- Tests: must cover
  - Item with `url` of `blob:`/`data:`/`file:`/`ftp:`/`javascript:`
  - Empty `referrer` (neverCapture then tests only the download URL)
  - `byExtensionId` of another extension
  - `item.filename` with trailing dots or bidi

### X-TAKESAVED: a page-made .torrent or .meta4 (blob:/data:) saved by the browser, then read by the engine
- Attackers: 1
- Entry: extension/background/capture.js (takeSaved): waits for state `complete`, then `Engine.call("add", {filePath: saved.filename, userAgent, cookieStore})` at.
- Checks that must hold: The path is the browser's; the bytes and name are the page's.
- Tests: must cover
  - A blob download named `x.torrent` whose state ends `interrupted` or never completes (the onChanged listener loop stays until the state leaves in_progress)
  - A saved path with unusual characters
  - Two in parallel
  - A file saved outside Downloads

### X-CTXMENU: "Download with DMS²" context menu (link and page)
- Attackers: 1
- Entry: extension/background/capture.js (contextMenus.onClicked), menus created 77-92 (`menus.onShown` toggles the page entry).
- Checks that must hold: `info.linkUrl` must be an http(s), ftp(s), sftp or magnet URL before `handOff`. `cookieHeader(url, cookieStoreId)` is built for that URL and sent with it. `pageMenuFits` only shows or hides the page item. Recipe lookup by host must not match inherited object keys (`constructor`, `toString`).
- Covered now: extension/test/chromium-background.test.js: "Chromium: the context menu hands off a tab that has no cookieStoreId"; extension/test/background.test.js: "the page menu item shows only on a file's address or a learned site"; extension/test/route.test.js: "pageMenuFits: a file's address or a learned site's page".
- Tests: must cover
  - `linkUrl` of `javascript:`, `data:`, `file:///`, `blob:`, `about:`
  - `hostOf(url) in recipes` is true for a host named `constructor` or `toString`, since recipes is a plain object
  - `tab` undefined (capture.js reads `tab.url`)

### X-NAV: webNavigation, tabs and referer history (feeds "pages" and the landing page)
- Attackers: 1
- Entry: extension/background/capture.js (onCommitted, onHistoryStateUpdated, tabs.query, tabs.onCreated with openerTabId), 204-217 (recordPage/saveHistory into `storage.session.tabHistory`), 220-228.
- Checks that must hold: only http(s) top-frame URLs recorded; 15 pages per tab; `pagesFor` keeps http(s) and drops the download URL; a tab opened from another inherits its history.
- Covered now: extension/test/capture-rules.test.js: "pages for a download: the tab's history, hints, then referers back"; "the landing page steps back on the same site only"; "an unknown host starts one page back; a learned host as many as it learned"; extension/test/chromium-background.test.js: "Chromium: a tab's page history outlives the background going to sleep"; "Chromium: a download whose referrer is only the site's address uses the tab last on that site ".
- Tests: must cover
  - An attacker-controlled Referer making an off-site page the last of `pages` (is the landing page limited to the download's site?)
  - A pushState that makes `pages` end in another URL
  - Restored `tabHistory` with non-array values

### X-ENGINE-MSG: native port messages from the engine (events and replies)
- Attackers: 1, 8
- Entry: extension/background/engine.js (connect, onMessage), 73-99 (onMessage: chunk join, `event` switch, `rpc.answer`); lib/chunks.js; lib/rpc.js (answer by id).
- Checks that must hold: at most 4 half-joined lines; chunk index, `of` and duplicates checked; JSON.parse in try/catch; unknown events are emitted, unknown replies ignored. A null `msg` throws in `onMessage` (engine.js reads `msg.chunk`); `new Array(msg.of)` with a huge `of` allocates.
- Covered now: extension/test/chunks.test.js: "chunks in any order join to the message"; "a line with a missing chunk is forgotten once newer ones push it out"; "repeated, out of range or malformed chunks are ignored"; extension/test/rpc.test.js: "an answer settles its own call, by id, whatever the order"; extension/test/background.test.js: "a message too long for Firefox, dropped by dms-host, is said until a state comes through again".
- Tests: must cover
  - `null`, array or string messages to Engine.onMessage
  - Chunk `of` of 1e9 or fractional
  - An `event` named `__proto__`

### X-ENGINE-EVENTS: engine events that make the extension act in the browser (resolve, pageInfo, stepBack, openManager)
- Attackers: 1, 8
- Entry: extension/background/resolver.js (`resolve` -> request, see X-RESOLVER-OPEN); extension/background/capture.js (`pageInfo` -> `cookies.getAll` for `r.pageUrl` in store `r.cookieStore`, answered to the engine, 252-265; `stepBack`); extension/background/main.js (`openManager` opens `ui/popup.html?window` or settings with `hash`).
- Checks that must hold: pageInfo skips cookie stores "1" and "firefox-private"; `hash === "#settings"` mapping only; `openSettings(hash)` builds `SETTINGS_URL + hash` from the engine's string.
- Covered now: extension/test/chromium-background.test.js: "Chromium: pageInfo answers with the page's cookies, pages and accent; a private window's login stays"; "Chromium: a stepBack from the engine is learned as a recording in this browser would be".
- Tests: must cover
  - PageInfo for a pageUrl of a site no download is on
  - `openManager` with `hash` of `/../x`, `?x` or a very long string
  - Duplicate `resolve` events whose `${id}|${iface}` collide (`|` inside id or iface)

### X-RENDER: engine data drawn in the popup, settings and Downloads window
- Attackers: 1, 8
- Entry: element builder extension/ui/common.js (`el`: children via `e.append`, attributes via `setAttribute`, `on*` keys become listeners); builders in extension/ui/card.js, card-details.js, card-links.js, card-pick.js, asks.js, popup.js, settings.js; toast common.js `replaceChildren(text)`.
- Checks that must hold: Engine strings go in through text nodes and `title`/`aria-label` (e.g. card-links.js). Style values come only from `var(--c<int>)` or numbers (`style.flexGrow = speed`, card.js). `el` would set any attribute name its caller passes.
- Tests: must cover
  - A DOM test (jsdom or the dev harness) rendering a state whose names, URLs, errors, tracker, group and interface names are `<img src=x onerror=...>`, `"><svg onload=...>`, `javascript:`, bidi and very long strings, asserting only text nodes were created
  - A static test forbidding HTML sinks (see X-CSP)

### X-LINKS: links and URLs opened from the UI (tabs.create, href, target)
- Attackers: 1
- Entry: extension/ui/common.js (`link(url, text)`: https only, else plain text; click calls `Host.openUrl`); ui/card-details.js (`/^https?:/i.test(v) ? => Host.openUrl(v)` for a download's Link and Landing page); ui/popup.js (`link(u.url, "see the release")`, `u.url` from the engine's update info); ui/settings.js and ui/welcome.js (constants); ui/popup.js (`href: "welcome.html", target: "_blank"`, own page); openers extension/ui/host.js `browser.tabs.create({ url })`, 36, 140 (window bridge, engine side).
- Checks that must hold: click handlers `preventDefault` then call Host.openUrl; `link` rejects non-https (common.js, case-sensitive); card-details allows http and https; the extension's `openUrl` has no scheme check; links never set `rel`, but they open through tabs.create (no opener).
- Covered now: extension/test/host.test.js: "the extension opens settings, links and forgets recipes through the background and tabs"; "the window switches views by navigating, and opens links in the default browser".
- Tests: must cover
  - `link("javascript:alert(1)")`, `link("HTTPS://x")`, `link("https://x\n")`
  - `Host.openUrl("file:///C:/x")` in the extension host
  - Card-details with `http://` internal addresses and `https://user:pw@host`

### X-STORAGE: storage.local, storage.session and page localStorage
- Attackers: 8, 12
- Entry: storage.local keys `containers`, `recipes`, `recipesMoved`, `stepBacks`, `pagesById`, `vpnProvider`; storage.session keys `tabHistory`, `resolverJobs`; localStorage keys `dms.list`, `dms.settings` (ui/common.js; popup.js; settings.js); in memory: the Add-box draft (main.js minutes).
- Checks that must hold: `resolverJobs` read in try with `Array.isArray`; localStorage reads in try/catch; stored `recipes`/`stepBacks`/`pagesById` used without a schema. The pages that led to the last 50 downloads and recipes (element text) persist in storage.local; no cookies or passwords are stored.
- Covered now: extension/test/background.test.js: "a job reloaded from storage after a restart carries on"; "a deadline that passed while the background was away still fires"; "without storage.session the resolver still works, in memory"; extension/test/provider.test.js (handOverProvider).
- Tests: must cover
  - Stored `resolverJobs` with missing or non-array `tabs`
  - `pagesById` with non-array values
  - `recipes` as an array or string
  - LocalStorage `dms.list` with odd JSON

### X-UI-INPUT: user input into the popup and settings (paste, drag-drop, file picker, Add box)
- Attackers: 1, 9
- Entry: extension/ui/popup.js (document `paste` outside fields), 430-440 (document `drop`: files -> `addFiles` at 395-414, text -> Add box), 361 (Add submit: url, pageUrl, filename, checksum, FTP login, SFTP key path); extension/ui/settings.js (`.conf` picker -> `importTunnel{conf}`).
- Checks that must hold: `addFileCheck(f.name, f.size)` before reading a dropped file; `addLines` splits and classifies lines; the user must submit; dropped text only fills the box; `withLogin` puts credentials into the URL.
- Covered now: extension/test/list.test.js (addLines and addView at list.test.js); extension/test/folder.test.js.
- Tests: must cover
  - `addFileCheck` with `x.torrent.exe`, `X.TORRENT`, zero and maximum size
  - `addLines` with 100k lines, `\u2028`, URLs with credentials
  - The Add box `pageUrl` field is taken as typed (it becomes the resolver's landing page, any scheme)

### X-SHIM: Chromium browser shim and Chromium differences
- Attackers: 1, 8
- Entry: extension/lib/browser-shim.js `globalThis.browser ??= globalThis.chrome`, loaded first in background/sw.js, as first content script and first script of ui pages.
- Checks that must hold: assigns only when `browser` is undefined; no wrapper of chrome.* callbacks (MV3 returns promises). Chromium differences: no webRequestBlocking (capture after the download starts, `bypass` hand-back), no proxy/contextualIdentities (no resolves in the extension; the engine resolves in its own browser), `fromUi` depends on `sender.url` being present.
- Covered now: extension/test/chromium.test.js: "sw.js imports the shim, then background.scripts in order"; "shim comes first in content scripts and in pages"; extension/test/chromium-background.test.js tests listed under X-MANIFEST-CR.
- Tests: must cover
  - `fromUi` against Chromium-shaped senders (`sender.origin`, `chrome-extension://<id>/ui/popup.html`)

### X-THEME: theme and accent values sent to the engine and put into CSS
- Attackers: 1
- Entry: extension/background/main.js (sendThemeAccent -> `setSettings{themeAccent}`); lib/accent.js (parseColor), 67-81 (accentTokens, accentCSS); ui/common.js (applyAccent writes a `<style>`); resolver-content.js (BAR_CSS interpolates `tokens`).
- Checks that must hold: `parseColor` accepts only `#rgb`, `#rrggbb[aa]`, numeric `rgb(a)` and arrays; output is re-emitted as `#rrggbb` by `hex`, so only hex reaches the style text; `tint` is used as a number.
- Covered now: extension/test/accent.test.js: "colors are read in every form Firefox themes use"; "the stylesheet sets both schemes, or nothing for no color"; "a Firefox theme's accent is its tab line, else a highlight.
- Tests: must cover
  - `accentCSS` with `"#fff; } body { display:none"`, arrays with strings, NaN or Infinity, `tint` as a string

### X-NOTIFY: notifications and badge text built from web or engine strings
- Attackers: 1
- Entry: extension/background/util.js `notify`; call sites capture.js; resolver.js; badge main.js.
- Checks that must hold: the notifications API renders plain text; messages include `saved.filename`, `job.host`, `e.message` unmodified.
- Covered now: extension/test/background.test.js: "a capture raises no start notification".
- Tests: must cover
  - Notification text with newlines, bidi or 100 KB
  - Notification count per page-driven captcha toggle

### X-DOS-EXT: unbounded input in the extension background and pages
- Attackers: 1, 9
- Entry: `chunkJoiner`: keeps at most 4 half-joined lines, but `msg.of` is any number (`new Array(msg.of)` : a value of 2^32 or more throws RangeError inside the port handler, uncaught, background/engine.js) and `data` strings are joined without a size cap (the host caps a line at 64 MiB, E-HOST); per-tab history `h.slice(-15)` / `h.shift` but the `Map` of tabs (`this.history`, `this.pagesById`) is cleaned only on tab removal; resolver windows per site capped at `MAX_WINDOWS = 2`, clicks per step `MAX_CLICKS = 5`; `webRequest.onHeadersReceived` blocking handler runs on every main_frame and sub_frame response (X-HEADERS) so a slow handler slows every page; `downloads.onCreated` for every browser download (X-DLCREATED); `storage.session` job state (X-STORAGE); notifications and badge text (X-NOTIFY).
- Checks that must hold: the caps above; ready/route timers (X-RESOLVER-*).
- Tests: must cover
  - `chunkJoiner` with `of: 1e10`, `of: -1`, `of: "3"`, `chunk` NaN, 5 interleaved ids, 100 MB of `data` strings
  - 5000 `downloads.onCreated` events in a second against a stub engine that never answers
  - 10 000 tabs navigating (history Map growth, then removal)
  - A state event with 10^5 downloads rendered by popup.js (E-DOS-ENGINE side: how long a render takes; X-RENDER)

## Privacy: data at rest, data leaving, logs

What is stored, what is sent, what is passed between parts, and what logs and diagnostics keep. Each seam says what must hold; PRIVACY.md says what DMS² promises.

### P-REST-STATE: download and torrent state files (the history)
- Attackers: 6, 12
- Entry: `engine/internal/download/download.go` (State), `engine/internal/torrent/torrent.go`.
- Checks that must hold: only the `Secret` fields are DPAPI-sealed `engine/internal/download/secret.go`. Everything else is plain JSON, protected by the %APPDATA% ACL only. Retention: until the user removes the item (`queue.go` os.Remove); no age limit and no history pruning found.
- Covered now: engine/internal/engine/files_test.go:TestACompletedDownloadKeepsNoCookie, TestSetAsideDownloadFilesKeepNoCookies; engine/internal/download/secret_test.go:TestASavedStateHoldsNoReadableCookie.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-REST-COOKIE: a download's cookies
- Attackers: 6, 12
- Entry: `engine/internal/download/secret.go`; cleared on completion `engine/internal/download/download.go`; set-aside copies blanked `engine/internal/engine/settings.go` (withoutCookies), `engine/internal/engine/store.go`; a mirror's link gets no cookie `engine/internal/download/link.go`.
- Checks that must hold: DPAPI current user; saving fails rather than writing plain `secret.go`; plain values from old versions re-sealed at start `store.go`. A paused, failed or stalled download keeps its cookie until completion or removal.
- Covered now: engine/internal/download/secret_test.go:TestASavedStateHoldsNoReadableCookie, TestAPlainTextCookieFromAnOlderVersionStillLoads, TestACookieThatCantBeDecryptedCountsAsNone, TestACookieNeverPrintsInALog; engine/internal/engine/files_test.go:TestPlainCookiesFromAnOlderVersionAreEncryptedRightAway, TestACompletedDownloadKeepsNoCookie.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-FTPLOGIN: FTP login from a link
- Attackers: 12
- Entry: engine/internal/engine/add.go; engine/internal/download/download.go (completion).
- Checks that must hold: The login is DPAPI-sealed in the saved state, is never in the link kept, and is cleared when the download completes, as PRIVACY.md says.
- Tests: must cover
  - After a completed FTP download, the saved state JSON holds no `login`
  - A failed or paused download keeps the sealed login only until it completes or is removed

### P-HTTPCRED: user:password in an http(s) link
- Attackers: 12
- Entry: engine/internal/engine/add.go; engine/internal/engine/diagnostics.go; engine/internal/winutil/motw.go.
- Checks that must hold: A password in an http(s) link is sealed like an FTP login, or stripped from the saved URL, the Summary, notices and the list. Diagnostics and the Mark of the Web strip it already.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-TRACKERKEY: private-tracker passkeys inside a torrent's magnet
- Attackers: 12
- Entry: `engine/internal/torrent/file.go` (`mi.MagnetV2` keeps trackers), `engine/internal/torrent/torrent.go`, `engine/internal/engine/add.go`.
- Checks that must hold: A tracker passkey in a magnet or .torrent is sealed or stripped in the saved state, the Summary and logs. In logs the scrub cuts a URL to its host (P-LOG-SCRUB).
- Tests: must cover
  - Add a .torrent whose tracker URL holds `/PASSKEY/announce`

### P-REST-SECRETS: other sealed secrets (PIA, WireGuard, SFTP, archive password)
- Attackers: 5, 6, 12
- Entry: `engine/internal/vpn/pia.go`; `engine/internal/vpn/imported.go`; `engine/internal/download/sftpstore.go` (os.WriteFile 0o600; values are Secret); archive `engine/internal/download/folder.go`, cleared `extraction.go`, `set.go`.
- Checks that must hold: DPAPI user scope, written 0o600 and atomically. Archive password cleared when extraction ends. `sftp.json` keys `user@host:port` and trusted host keys are plain `sftpstore.go`; `tunnels\<hex adapter id>.json` (forwarded port) is plain.
- Covered now: engine/internal/download/folder7z_test.go:TestAnEncryptedArchiveAsksForItsPassword, engine/internal/download/extraction_test.go:TestAnExtractionAsksForThePassword (ask flow only).
- Tests: must cover
  - A state file saved after extraction ends holds no `password`
  - `pia.dat` and a tunnel `.conf` on disk hold no plain key or password

### P-REST-CONFIG: settings and learned-site files
- Attackers: 6, 12
- Entry: `engine/internal/engine/settings.go`, `engine/internal/engine/engine.go`, `engine/internal/engine/recipes.go`, `engine/internal/resolver/recipe.go`, `engine/internal/engine/speedbase.go`, `engine/internal/update/update.go`, `engine/internal/window/placement.go`.
- Checks that must hold: plain JSON, user ACL; indefinite. A recipe's `text` is the clicked button's text (can be a file name; the log writes it as `x.ext` through `stepText`, the file keeps it). The recorder reads tag, id, text, selector only `extension/resolver-content.js`, no typed values.
- Covered now: engine/internal/engine/files_test.go (state); none for recipe contents.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-REST-PROFILES: the engine's own browser profiles
- Attackers: 6, 12
- Entry: `engine/internal/engine/ownresolver.go`; `engine/internal/cdp/launch.go` (0o700); `engine/internal/window/window.go` `c.DataPath`.
- Checks that must hold: resolver pages run in `Target.createBrowserContext` contexts with `disposeOnDetach` `engine/internal/resolver/browser.go`, so cookies stay in memory; the browser's own profile files (Local State, caches, component data, crash reports) sit in the folder. WebView2: only DevTools and the status bar are turned off `window.go`.
- Tests: must cover
  - Manual check: type a PIA login in Settings, then look in `webview\` for autofill data

### P-REST-LOGS: engine.log, engine.log.old, crash.log
- Attackers: 6, 12
- Entry: `engine/cmd/dms-engine/logfile.go` (crash.log, 0o644) (rotate at 5 MiB into one `.old`).
- Checks that must hold: the line writer scrubs `logfile.go`. Lines written before a level change stay as they were (ADR 0014).
- Covered now: engine/cmd/dms-engine/logfile_test.go:TestLogLinesAreScrubbed, TestLogDedupe.
- Tests: must cover
  - Cap or rotation of crash.log
  - On what a panic value writes

### P-REST-EXT: what the extension stores in the browser
- Attackers: 12
- Entry: `extension/background/capture.js`; `extension/background/resolver.js`; `extension/background/resolver-routing.js`; `extension/ui/common.js` (localStorage: scroll position and a download id only).
- Checks that must hold: The extension keeps only the page history of recent downloads (capped at 50 entries) and a scroll position and download id in page localStorage. Nothing is kept for private windows. It is removed with the extension.
- Covered now: extension/test/capture-rules.test.js:"pages for a download: the tab's history, hints, then referers back"; extension/test/chromium-background.test.js:"Chromium: a tab's page history outlives the background going to sleep".
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-UNINSTALL: what stays after uninstall and after removal
- Attackers: 6, 12
- Entry: `engine/cmd/dms-engine/install.go` (`os.RemoveAll(data)` only when `wipe`), `engine/internal/install/install.go` (files, registry), `engine/internal/update/update.go` (temp dir removed only on failure).
- Checks that must hold: the uninstall window asks whether to wipe `setup.UninstallInfo{DataDir, Unfinished}`. Registry written and removed by `Unregister`: HKCU Run value, Uninstall key, Mozilla and Chromium native-host keys (paths only).
- Tests: must cover
  - `Remove(wipe=true)` leaves nothing under the data folder, including `webview\` and `resolver-profile\`

### P-MOTW: Zone.Identifier on every downloaded file
- Attackers: 12
- Entry: `engine/internal/winutil/motw.go`, `engine/internal/download/complete.go`.
- Checks that must hold: http(s) only, user:password removed; the query string (tokens in signed URLs) is kept, as browsers do.
- Covered now: engine/internal/winutil/motw_test.go:TestMarkFromInternet; engine/internal/engine/motw_test.go:TestMarkTorrentMarksEveryFile.
- Tests: must cover
  - A test that states whether the query string is kept on purpose

### P-XFER-COOKIE: cookies the extension hands to the engine
- Attackers: 12
- Entry: `extension/background/util.js` (SentCookies, Firefox only: `cookie !== undefined && canBlock` at) (copyCookies; a private store is never copied:) (cookieHeader), `extension/background/capture.js` (pageInfo skips store "1" and "firefox-private"), `engine/internal/download/http_fetcher.go` (header set on the request), `engine/internal/engine/ownresolver.go`.
- Checks that must hold: local, DPAPI at rest (P-REST-COOKIE); the resolver's container is removed with its cookies after use. A copy of the user's whole session for that site is sent from every line, including VPN exit addresses (PRIVACY.md says so).
- Covered now: extension/test/background.test.js:"a resolve's container starts with the user's cookies for the landing page, from the store the download came from", "a download with no known store uses the normal window's cookies, and a private window's never leave it"; extension/test/capture-rules.test.js:"the cookie fallback keeps only the download site's first-party cookies"; engine/internal/engine/ownresolver_test.go:TestPageCookiesOnlyForTheDownloadsSite.
- Tests: must cover
  - A redirect to another domain gets no Cookie

### P-XFER-REFERER: the Referer the engine sends
- Attackers: 4, 12
- Entry: `extension/background/capture.js` `referer = pages[pages.length - 1] || pageUrl`, `extension/background/util.js` (the real Referer header is only used to build the page chain), `engine/internal/download/http_fetcher.go`.
- Checks that must hold: The Referer the engine sends is the last page in the tab's history, or the page URL, and goes only to the source link. The real Referer header is used only to build the page chain.
- Covered now: extension/test/background-cost.test.js:"one request-header listener per document load keeps both the Cookie and the Referer"; extension/test/capture-rules.test.js:"pages for a download: the tab's history, hints, then referers back".
- Tests: must cover
  - A Referer sent to another origin follows the site's referrer policy (origin only) unless the site needs the full URL; decide the policy, then test it

### P-XFER-HISTORY: page history kept by the extension
- Attackers: 12
- Entry: `extension/background/capture.js`; `engine/internal/engine/ownresolver.go` (pageInfo returns the pages).
- Checks that must hold: capped; dropped with the tab (memory part). No filter on private windows (P-XFER-PRIVATE).
- Covered now: extension/test/capture-rules.test.js:"pages for a download: the tab's history, hints, then referers back".
- Tests: must cover
  - See P-REST-EXT

### P-XFER-PRIVATE: private windows
- Attackers: 12
- Entry: extension/background/capture.js, util.js (copyCookies), resolver.js; manifest.json (no `incognito` key: Firefox keeps the extension off in private windows until the user allows it).
- Checks that must hold: Cookies of a private store are never copied into a container. `rememberPages` keeps a private download's associated `pagesById` in memory and excludes it from browser local storage. Capture and protocol handlers flag private downloads (`private: true` in `add`). With both components at 1.2.0 or later, the engine writes no queue state for those downloads, torrents or Metalinks. Payload files still go to the selected destination.
- Covered now: extension/test/storage.test.js:"P-XFER-PRIVATE: a download from a private window tells the engine so, which keeps it in memory only"; engine/internal/torrent/hostile_info_test.go:TestAPrivateTorrentIsNotSaved; engine/internal/queue/queue_test.go:TestAnEntryWithNoKindIsNotSaved;  extension/test/background.test.js:"a download with no known store uses the normal window's cookies, and a private window's never leave it" (cookies only); extension/test/chromium-background.test.js:"Chromium: pageInfo answers with the page's cookies, pages and accent; a private window's login stays".
- Tests: must cover
  - The engine keeps nothing about the private window beyond the download itself

### P-XFER-UI: what the engine sends back to the extension and the window
- Attackers: 12
- Entry: `engine/internal/download/summary.go`, `engine/internal/engine/clients.go`, `engine/internal/engine/ownresolver.go`.
- Checks that must hold: the pipe's user check (others map it); a second browser's extension sees downloads of the first.
- Covered now: engine/internal/engine/browsers_test.go:TestAResolveCarriesTheDownloadsCookieStore.
- Tests: must cover
  - Summary and the state event contain no `cookie`/`login` field (assert on the marshalled JSON of a download added with both)

### P-XFER-RECIPE: recipes shared across browsers
- Attackers: 12
- Entry: `engine/internal/engine/recipes.go`, `extension/background/resolver.js`.
- Checks that must hold: Recipes are kept by the engine as one list for every browser, and contain hosts and click steps only, never form values or URLs with tokens.
- Tests: must cover
  - A recorded step never holds a form field's value, and a recipe never holds a URL query

### P-OUT-UPDATE: the daily GitHub check and Update now
- Attackers: 4, 12
- Entry: `engine/internal/engine/update.go`, `engine/internal/update/update.go`; scheduled from `engine/internal/engine/engine.go`.
- Checks that must hold: dev builds never ask `update.Release`. No setting to turn the daily check off. The check and install use the main path for the HTTP download VPN mode. Under VPN only, the check waits until a tunnel is available and a manual install needs one.
- Covered now: engine/internal/engine/update_test.go:TestUpdateNoticeOncePerDay, TestUpdateDevBuildNeverAsks; engine/internal/engine/updatenow_test.go:TestCheckUpdateNow.
- Tests: must cover
  - A way to disable the check (setting) and a test that it makes no request when off
  - A test that states which route the check uses

### P-OUT-PIA: PIA login, region list, latency probes
- Attackers: 4, 5, 12
- Entry: `engine/internal/pia/pia.go`; `engine/internal/vpn/pia.go` (Token over `b.HTTPClient`) (Regions, Fastest, Latencies over `b.DialContext`) (AddKey over `b.DialContext`) (Signature and BindPort over `f.tn.DialContext`) (PIARegions, run when the settings page lists regions).
- Checks that must hold: TLS with PIA's embedded CA for AddKey `pia.go`; the token API uses the system CAs. Only when the user sets a PIA login. Latency probes hit every region's meta server each connect (about the whole region list), from every line that has no tunnel yet.
- Covered now: engine/internal/vpn/pia_test.go:TestPIALoginGivesEveryInterfaceATunnel, TestPIATunnelsOfTwoInterfacesEachCarryTraffic.
- Tests: must cover
  - The probes use the line they were asked for (assert the dial counts per interface)

### P-OUT-STUN: Test if they are separate lines
- Attackers: 3, 4, 12
- Entry: `engine/internal/netif/stun.go`; `engine/internal/engine/interfaces.go` (CheckLines); API `engine/internal/engine/api.go`; UI callers `extension/ui/settings.js`, `extension/ui/popup.js`.
- Checks that must hold: 5 s timeout.
- Covered now: engine/internal/netif/*_test.go:TestStunOverIPv6ReadsTheIPv6AddressAndLinesCompareBy64.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-OUT-DNS: DNS lookups
- Attackers: 3, 4, 12
- Entry: `engine/internal/netif/binding.go` (resolver `PreferGo`, Dial pinned through `dialRaw`) (lookup), `engine/internal/netif/netif.go` (dnsServers); tunnel `engine/internal/tunnel/tunnel.go` (ErrNoDNS: a config without an IPv4 DNS is refused).
- Checks that must hold: each name is asked on the line that will carry the connection, so one line's ISP sees only that line's names; no DoH or DoT; `dnscache` shares answers per path `engine/internal/dnscache/dnscache.go`. The ISP of a line sees the host names.
- Covered now: engine/internal/netif/binding6_test.go:TestAnIPv6OnlyInterfaceWithoutDNSFallsBackToPublicIPv6Resolvers, TestLookupAsksOnlyForTheInterfacesFamilies; engine/internal/vpn/tunnels_test.go:TestAConfWithoutDNSIsRefusedSayingWhy.
- Tests: must cover
  - IPv4 fallback to 1.1.1.1/8.8.8.8 asserted
  - A lookup under a tunnel never sends a packet on the bare interface

### P-OUT-TORRENT: peers, trackers, DHT, PEX
- Attackers: 2, 4, 12
- Entry: `engine/internal/torrent/session.go` (per-line client: `DisableTCP/UTP/DHT`, `NoDefaultPortForwarding`, `DisableWebtorrent`, `TrackerDialContext`, `HTTPDialContext`, `TrackerListenPacket`, version strings at) (bootstrap) (private) (peerDialer); LPD is off by default (`LocalServiceDiscovery` nil in the library, `config.go`).
- Checks that must hold: private torrents: no DHT, no PEX, main line only (`session.go`, ADR 0013). A VPN-only session has no bare socket (ADR 0001, `engine/internal/engine/tunnels_test.go:TestVPNOnlyTorrentsGetNoBareSocket`). Torrents upload while seeding; the ratio target is a setting.
- Covered now: engine/internal/torrent/discovery_test.go:TestPrivateTorrentStaysOffTheDHT; engine/internal/torrent/lines_test.go:TestPrivateTorrentUsesOneLine; engine/internal/torrent/session_test.go:TestMagnetDownloadsThroughTheGivenInterfacesOnly; engine/internal/torrent/ssrf_test.go:TestPublicOnly.
- Tests: must cover
  - A test that one line's tracker announce leaves from that line's socket only (partly covered by the session test)

### P-OUT-PORTMAP: router port forwarding
- Attackers: 3, 4, 12
- Entry: `engine/internal/portmap/portmap.go`; `engine/internal/engine/interfaces.go`.
- Checks that must hold: only while the no-VPN session has a live torrent `interfaces.go`; no removal of the mapping on exit (the lease, one hour, runs out); no setting to turn it off found.
- Covered now: engine/internal/portmap/portmap_test.go:TestNATPMPMapsTCPAndUDP, TestUPnPAsksOnlyTheGatewayAndItsOwnScheme.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-OUT-CHROMIUM: the engine's own Chrome or Edge talks to its vendor
- Attackers: 4, 12
- Entry: flags `engine/internal/cdp/launch.go` (no `--disable-background-networking`, `--disable-component-update`, `--disable-domain-reliability`, `--disable-breakpad` or metrics flag); per-context proxy `engine/internal/resolver/browser.go`; started on the first resolve, lives up to 2 minutes idle `engine/internal/engine/ownresolver.go`.
- Checks that must hold: `--no-first-run`, `--disable-sync`; nothing else.
- Tests: must cover
  - Assert the launch flag list contains the background-network switches (a test on `cdp.flags`)

### P-OUT-WEBVIEW: the Downloads window (WebView2)
- Attackers: 4, 12
- Entry: `engine/internal/window/window.go`.
- Checks that must hold: DevTools off; external links open in the default browser (`onNewWindow`, `onNavigation`); no other WebView2 privacy setting is set.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-OUT-STORES: AMO, Chrome Web Store, GitHub release links
- Attackers: 4, 12
- Entry: `engine/internal/install/install.go`; `extension/ui/common.js`; `engine/cmd/dms-engine/main.go` (mozilla.org/firefox/new).
- Checks that must hold: the extension makes no `fetch`, XHR, WebSocket or beacon.
- Tests: must cover
  - A test that fails if a network API call is added to `extension/background` or `extension/lib`

### P-OUT-OPENURL: URLs handed to the default browser by the shell
- Attackers: 4, 12
- Entry: i/window/window.go (`openOutside`: http/https only); i/winutil/browser.go; cmd/dms-engine/main.go.
- Checks that must hold: only http(s); no DMS² code adds tracking parameters; no redaction of `user:password@` in a link before it is opened.
- Tests: must cover
  - `openOutside("https://u:p@h/")` with `ShellOpen` stubbed: decide whether to strip userinfo
  - The guide link and release link have no query string (assert)

### P-ENV-PPROF: the profiling listener the GOPPROF variable can open
- Attackers: 3, 4, 6, 12
- Entry: Fixed: `go.mod` replaces the module with an empty in-repo stub (`engine/third_party/envpprof`), and the engine does not link `net/http/pprof`; deps/deps_test.go:TestTheEnvpprofStubIsEmpty. Before that, module `github.com/anacrolix/envpprof` v1.4.0 `envpprof.go`, linked into `dms-engine.exe` through `github.com/anacrolix/torrent` -> `internal/testutil` (go list -deps); `net/http/pprof` and `expvar` also linked; see E-ENVHOOKS.
- Checks that must hold: The engine opens no profiling listener, whatever the environment says. PRIVACY.md and SECURITY.md name every listener: the pipe and the SOCKS proxies.
- Tests: must cover
  - `go list -deps ./cmd/dms-engine` contains neither `github.com/anacrolix/envpprof` nor `net/http/pprof`, or the engine started with `GOPPROF=http=127.0.0.1:0` opens no listener

### E-LOGS: engine.log, crash.log, Copy diagnostics, the Downloads window log lines: what leaves the machine
- Attackers: 6, 12
- Entry: 
- Checks that must hold: every engine.log line passes `Scrub` at the level in force (standard leaves out URLs' secrets, the user's own paths as %DATA% and shares, and in strict ("Increased" in the settings page) the sites and every file name: logprivacy tests); diagnostics redacts the URL's password, query and fragment, scrubs the activity text and log lines, then scrubs the whole report once more; log calls avoid printing the URL ("no URL: links are private", add.go) and `shortErr` strips the URL from net errors; the PIA token is stripped from error URLs; passwords for archives are never logged (passwordParams); a SOCKS refusal logs only the pid. The Log privacy setting itself can be lowered by any client through setSettings (E-RPC).
- Covered now: logprivacy/logprivacy_test.go:TestScrubKeepsTheUsersOwnOutOfTheLog, TestStrictScrubLeavesOutSitesAndNames, TestScrubOffLeavesTheLineAsItIs, TestScrubKeepsOwnCodeAndScrubsSharesAndDataInAnyCase; engine/diagnostics_test.go:TestDiagnosticsCarryNoSecrets; cmd/dms-engine/logfile_test.go; download/activity_test.go (activity has no cookie); pia/pia_test.go:TestFailedRequestsDontRevealTheToken; tunnel/tunnel_test.go:TestAConfLineWithoutEqualsDoesNotEchoItsKey.
- Tests: must cover
  - Raw `engine.log.old` rotation leaves the file unscrubbed content from an earlier "off" period
  - `Copy diagnostics` with a download whose name/URL contains patterns the scrubber misses (percent-encoded tokens, `Bearer`, userinfo in a mirror URL listed in Links)
  - Mirrors' URLs in `Summary.Links[].Mirror` are printed in diagnostics line 'mirror %s' - redacted only by the final Scrub

### P-LOG-SCRUB: engine.log scrub
- Attackers: 4, 12
- Entry: `engine/internal/logprivacy/scrub.go` and regexes; writer `engine/cmd/dms-engine/logfile.go`.
- Checks that must hold: Standard: URL cut to scheme and host; `key=value` secrets cut; paths on a drive or share cut to drive and file type; `name/with/slash.ext` cut; public IPv4 and IPv6 masked. Strict adds hosts and file names. at Strict only `x.smith@x.org` - at Strict a host whose last label is longer than 5 letters is kept (`secret-site.example`; `nameRE` allows 1 to 5 letters after the last dot, `scrub.go`) - `C:/Users/…` with forward slashes keeps the drive and the type only (ok) - Does the engine log these at all? Standard-kept host names are logged (`resolver: <host> via <iface>`, `engine/internal/resolver/loop.go`), interface name, description and addresses `engine/internal/engine/interfaces.go`, no SSID is read anywhere.
- Covered now: engine/internal/logprivacy/scrub_test.go:TestScrubKeepsTheUsersOwnOutOfTheLog, TestStrictScrubLeavesOutSitesAndNames, TestScrubOffLeavesTheLineAsItIs, TestScrubKeepsOwnCodeAndScrubsSharesAndDataInAnyCase; engine/cmd/dms-engine/logfile_test.go:TestLogLinesAreScrubbed.
- Tests: must cover
  - Add cases for a multi-cookie header, `Bearer <token>`, `"password":"x"` JSON, an e-mail address, a MAC address, a `/Users/<name>/dir` path, and a host with a long TLD at Strict

### P-LOG-DIAG: Copy diagnostics
- Attackers: 4, 12
- Entry: `engine/internal/engine/diagnostics.go`; engine.log lines are read raw from the file (`logLinesAbout`; they were scrubbed when written, so at Off they are raw) then `redactText` and `logprivacy.Scrub` at the chosen level ().
- Checks that must hold: at Off: URL keeps its path and the user name of `user@host` (`redactURL`), the query is cut.
- Tests: must cover
  - Same cases as P-LOG-SCRUB
  - Interface label with a personal name at Standard

### P-LOG-CRASH: crash.log
- Attackers: 4, 12
- Entry: `engine/cmd/dms-engine/logfile.go`.
- Checks that must hold: `crash.log` holds raw Go crash output until the next engine start, when the current Log privacy level is applied and an oversized log is rotated. Copy diagnostics reads matching engine log lines and excludes `crash.log`.
- Covered now: `engine/cmd/dms-engine/logfile_test.go`.

### P-NOTIFY: Windows notifications carry file names
- Attackers: 4, 12
- Entry: `engine/internal/engine/engine.go` (finishNotice); default on (`engine/internal/engine/settings.go`, `NotifyDone: true`).
- Checks that must hold: the setting `notifyDone` turns it off `engine/internal/engine/api_settings.go`.
- Covered now: engine/internal/engine/files_test.go:TestFinishNoticeSaysWhatEndedAndRespectsTheSetting, TestNotifyDoneSettingSilencesTheBalloons.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### P-CLAIM-SAMEUSER: Claims in SECURITY.md, PRIVACY.md and the store listings
- Attackers: 11, 12
- Entry: SECURITY.md (what DMS² keeps out, Updates); PRIVACY.md; docs/store-listing.md; docs/amo-reviewer-notes.md.
- Checks that must hold: Each sentence of these documents about same-user programs, the libraries, updates, listeners, logs and stored data matches the code and the threat model. When a seam in this file changes behaviour, the sentence that describes it changes in the same commit.
- Tests: must cover
  - A review step per change: when update signing ships, the Updates section says so; when a same-user case is defended or accepted, SECURITY.md says which; the scope text names the libraries line (govulncheck)

## Build, CI and release

Scripts, workflows, dependencies and the release pipeline.

### S-BUILD: build.ps1
- Attackers: 10, 11
- Entry: build.ps1
- Checks that must hold: `-Version` must be X.Y.Z; `CGO_ENABLED=0`; `-trimpath`; tests run unless -NoTests; bsdtar with forward-slash zips; zip magic check; THIRD-PARTY-NOTICES must exist.
- Covered now: extension/test/release-path.test.js: "build.ps1 takes only owner/repo for -Repo, before it builds anything", "check-dist.ps1 accepts the expected packages and names every stray file"; extension/test/release-contents.test.js: "CI checks the release packages and the engine exe's strings after the build".
- Tests: must cover
  - A check that `-Repo` matches `^[\w.-]+/[\w.-]+$`
  - A test that the zips' file lists hold nothing from `extension/dev/`, `*_test.go`, or leftover `bundle\files` entries

### S-TESTCHANGED: test-changed.ps1
- Attackers: 11
- Entry: test-changed.ps1
- Checks that must hold: Exit codes are checked. Go package names come from `go list` and are passed as arguments, not through a shell. `-Base` is passed to `git diff` after `--` or validated so a value that starts with `-` is not read as an option.
- Covered now: extension/test/release-tools.test.js: "test-changed.ps1 refuses a -Base that starts with a dash and writes no file", "test-changed.ps1 ends the git diff arguments with --".
- Tests: must cover
  - `-Base` with a value that starts with `-` is refused

### S-PREPUSH: .git/hooks/pre-push
- Attackers: 11
- Entry: .git/hooks/pre-push
- Checks that must hold: refuses `refs/heads/research/*` and `refs/heads/worktree-agent-*` (pre-push); commits with the private email (pre-push); commits touching CLAUDE.md or docs/agents (pre-push; this only sees tracked history, and CLAUDE.md is git-ignored per the repo CLAUDE.md); Co-Authored-By: Claude lines (pre-push); gofmt, go vet, staticcheck (pre-push).
- Covered now: extension/test/ci-workflows.test.js: "check-history.ps1 passes a clean range and refuses CLAUDE.md, docs/agents and a Claude co-author" (the same rules, in CI).
- Tests: must cover
  - `core.hooksPath` would fix that

### S-CI: .github/workflows/ci.yml
- Attackers: 10, 11
- Entry: .github/workflows/ci.yml
- Checks that must hold: go vet, staticcheck, go test, govulncheck fails only on reachable vulnerabilities, go-licenses allowlist, extension tests, web-ext lint, CGO disabled. No `pull_request_target` appears in any workflow. The top-level `permissions` is `contents: read` and checkouts keep no token. `check-history.ps1` refuses pushed commits that touch CLAUDE.md or docs/agents/ or credit Claude as co-author (after a force push whose old tip is not in the checkout, it checks against origin/main). gofmt, `go mod verify`, and `check-dist.ps1` on what the build put in dist\.
- Covered now: extension/test/ci-workflows.test.js: "ci.yml and every other workflow has a top-level permissions block, and ci.yml's is contents: read only", "every action is pinned to a 40-character commit, and no workflow uses pull_request_target", "web-ext, staticcheck, govulncheck and go-licenses have one version in every workflow, script and the pre-push hook", "CI runs gofmt and go mod verify, and uploads only the exes, zips and xpi", "check-history.ps1 passes a clean range and refuses CLAUDE.md, docs/agents and a Claude co-author"; extension/test/release-path.test.js: "the gate and ci workflows keep no token in the checkout".
- Tests: must cover
  - An explicit `permissions: contents: read`
  - A CI check that every `uses:` is a 40-hex SHA and no workflow uses `pull_request_target`
  - A check that the `@version` strings for web-ext, staticcheck, govulncheck and go-licenses match across ci.yml, release.yml and pre-push (they are kept in step by hand, dependabot.yml)

### S-FUZZ-CI: fuzz and sanitizer runs in CI
- Attackers: 9, 10
- Entry: .github/workflows/ci.yml; a scheduled fuzz workflow.
- Checks that must hold: CI runs go vet, staticcheck, govulncheck and the tests; a scheduled job runs each fuzz target for a few minutes and uploads a failing input; a job with CGO enabled runs `-race` for packages that start goroutines on hostile input.
- Covered now: `.github/workflows/fuzz.yml` runs weekly and on demand. The Windows jobs discover each Go target through `.github/scripts/fuzz-all.ps1`. The plain job defaults to three minutes per target. The race job uses CGO and runs one minute per target. Both upload any saved failing inputs. `extension/test/release-contents.test.js` checks discovery and the workflow configuration.

### S-GOMOD: engine/go.mod and engine/go.sum
- Attackers: 10, 11
- Entry: engine/go.mod and engine/go.sum
- Checks that must hold: go.sum hashes; govulncheck fails on reachable vulnerable code; go-licenses allowlist; dependabot for gomod monthly.
- Covered now: extension/test/ci-workflows.test.js: "every direct commit-pinned Go dependency is listed with a reason and an upstream tag" (.github/pseudo-versions.json), "pins-check.ps1 passes when the upstream tags are as listed and fails on a newer one" (run weekly by fuzz.yml's `pins` job).
- Tests: must cover
  - A note or check listing each pseudo-version dependency and why no release is used
  - A periodic check of the three pseudo-version pins against upstream release tags

### S-DEPENDABOT: .github/dependabot.yml
- Attackers: 10, 11
- Entry: .github/dependabot.yml
- Checks that must hold: humans review every PR; the action SHA pins sit in the workflow files.
- Covered now: extension/test/ci-workflows.test.js: "dependabot covers gomod and github-actions", "web-ext, staticcheck, govulncheck and go-licenses have one version in every workflow, script and the pre-push hook".
- Tests: must cover
  - Ecosystem for the `npx` and `go run` tool versions (dependabot.yml says so)
  - A check that each `@version` string matches across ci.yml, release.yml, release-signed.yml and pre-push

### S-NOTICES: .github/scripts/notices.ps1
- Attackers: 10, 11
- Entry: .github/scripts/notices.ps1
- Checks that must hold: `$ErrorActionPreference = 'Stop'`. Exit codes for install and report are checked. build.ps1 requires the notices file to exist.
- Covered now: extension/test/release-files.test.js: "notices.ps1 stops when the report lists no MPL-2.0 module".
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### S-RELEASE: .github/workflows/release.yml
- Attackers: 11
- Entry: .github/workflows/release.yml
- Checks that must hold: release notes must exist (`notes` job; release-notes.ps1); tests via `needs: ci`; the draft is never public before release-signed ( comment, ); the Chrome upload skips with a warning when secrets are missing, so the release stays a draft.
- Covered now: extension/test/release-path.test.js: "check-tag.ps1 passes a tag on main and refuses a side-branch tag, a bad name and a missing tag", "release.yml: tag must be on main before anything, checkouts keep no token, AMO secret is not in argv".
- Tests: must cover
  - A step that fails unless the tag's commit is an ancestor of `origin/main`

### S-RELSIGNED: .github/workflows/release-signed.yml
- Attackers: 11
- Entry: .github/workflows/release-signed.yml
- Checks that must hold: the release must still be a draft; Chrome must be staged or published first; AMO version must be `public`; the xpi's SHA-256 goes into the notes; `--draft=false --prerelease=false` then `--latest`.
- Covered now: extension/test/release-path.test.js: "release-signed.yml: tag form checked before checkout, tag on main, no cws-live after a failed attach".
- Tests: must cover
  - Check that the tag commit is on main
  - Asserts that cws-live.ps1 is skipped when attach.ps1 fails

### S-GATE: .github/workflows/release-gate.yml
- Attackers: 11
- Entry: .github/workflows/release-gate.yml
- Checks that must hold: tag pattern `^v\d+\.\d+\.\d+$` before use and before `-f tag=$tag`; once per tag via `gh run list`; both stores must agree; `$ErrorActionPreference = 'Stop'`; 25-day warning.
- Covered now: extension/test/release-path.test.js: "release-gate.ps1 starts release-signed.yml once per tag, only when AMO and Chrome both approved", "release-gate.ps1 without the read-only Chrome token starts nothing".
- Tests: must cover
  - CI test for release-gate.ps1
  - A test with a fake `gh` and fake store responses should assert that it starts nothing when either store is unapproved and starts exactly once per approved tag
  - A check that the repo-level CWS secrets are read only by this workflow

### S-GATEPS: .github/scripts/release-gate.ps1
- Attackers: 11
- Entry: .github/scripts/release-gate.ps1
- Checks that must hold: tag regex before the dispatch; AMO must show status public; Chrome must be staged or published; one run per tag; `$ErrorActionPreference = 'Stop'`; exit codes checked; 25-day warning.
- Covered now: extension/test/release-path.test.js: the two release-gate.ps1 tests under S-GATE.
- Tests: must cover
  - Each check above, as a test that fails when the check is removed

### S-LIVESETTINGS-CHECK: a scheduled check of the live GitHub protection settings
- Attackers: 11
- Entry: .github/workflows/live-settings.yml (weekly and by hand); .github/scripts/live-settings.ps1 (read-only `gh api` calls with the SETTINGS_READ_TOKEN secret).
- Checks that must hold: A scheduled check reads the live GitHub settings and fails when any of these is missing: a required reviewer on the `release` environment, deployments limited to tags `v*`, the default workflow token set to `read`, an active tag ruleset for `v*` with deletion and update rules and no bypass but the admin role, and no second collaborator with write that was not approved.
- Covered now: extension/test/release-contents.test.js: "live-settings.ps1 passes the expected GitHub state and fails on each broken protection"; extension/test/ci-workflows.test.js: "live-settings.yml runs weekly and by hand, with the read token from the SETTINGS_READ_TOKEN secret".
- Tests: must cover
  - It needs a token that can read these
  - A unit test of the parsing against saved API replies for the pass and each fail case
  - Also fail if a second collaborator with write appears (scripts.md note on "any writer")

### S-SIGNKEY: where the release signing key lives and how the build embeds the public half
- Attackers: 11
- Entry: build.ps1 (`-ldflags` with Version and Repo); .github/workflows/release.yml and release-signed.yml; .github/scripts/attach.ps1.
- Checks that must hold: The release signing key is an environment secret of `release`, used in a job that needs the reviewer approval. That job also builds and holds `contents: write` (release.yml `release`; accepted 2026-12-08): a compromised build step there holds both the key and write access, and the reviewer gate is the control. The public half is a committed file that the build embeds into the engine, never a workflow input. The built `dms-engine.exe` contains that key.
- Tests: must cover
  - The public key enters the engine only from a committed file (embed or ldflags from a committed constant), never from a workflow input
  - The signing step lives in a job that needs the `release` environment (reviewer approval); that job has `contents: write` and also builds (see above)
  - A CI check that the built `dms-engine.exe` contains the committed public key
  - A rotation plan test: an engine with key A accepts a release signed by key A only, and a release that ships key B is verified by A

### S-UPDJSON: .github/scripts/updates-json.ps1
- Attackers: 11
- Entry: .github/scripts/updates-json.ps1
- Checks that must hold: `$last = '0.12.0'` and `-ne $last` return; hash computed locally from the xpi; `Remove-Item` before writing.
- Covered now: extension/test/release-files.test.js: "updates-json.ps1 carries a previous updates.json only when it is ours", "updates-json.ps1 refuses a tag that is not vX.Y.Z before it goes into a URL", "updates-json.ps1 writes the 0.12.0 file with a github.com link of this repo and the xpi".
- Tests: must cover
  - Validate the carried JSON (parses, add-on id is `downloadmanagersquared@dms`, update_link host is github.com and matches this repo)

### S-ATTACH: .github/scripts/attach.ps1
- Attackers: 11
- Entry: .github/scripts/attach.ps1
- Checks that must hold: `$ErrorActionPreference = 'Stop'`; exit codes after upload, download and each edit; the draft check runs before this. The xpi must be this version of downloadmanagersquared@dms (xpi-check.ps1) before anything is uploaded; each run uses a fresh temp folder and lists only `downloadmanagersquared-*.zip` in the notes.
- Covered now: extension/test/release-files.test.js: "attach.ps1 reports in the notes the hash of what it uploads, and ignores a stale or foreign zip", "attach.ps1 uploads nothing for an xpi that is not this version".
- Tests: must cover
  - Compare the sha256 of `$asset` before upload with the hash the notes report, and check the xpi is a zip whose manifest id is `downloadmanagersquared@dms` and whose version is $Version. The temp folder is reused, so stale `*.zip` files from an earlier run would change the notes
  - Use a fresh folder per run

### S-AMOFETCH: .github/scripts/amo-fetch.ps1
- Attackers: 11
- Entry: .github/scripts/amo-fetch.ps1
- Checks that must hold: the version must exist and be `public`; `$ErrorActionPreference = 'Stop'`; exp of 240 s; guid escaped in the URL. The file URL must be https on addons.mozilla.org or addons.cdn.mozilla.net before the token is sent; the saved file must be this version of downloadmanagersquared@dms (xpi-check.ps1) and match the `sha256:` hash AMO gives.
- Covered now: extension/test/store-scripts.test.js: "amo-fetch.ps1 sends the AMO token only to AMO", "amo-fetch.ps1 keeps only a zip with the add-on id, the version and the hash AMO gave".
- Tests: must cover
  - Assert `$v.file.url` is https on addons.mozilla.org (or the expected CDN host) before the Authorization header is sent
  - Check the saved xpi is a zip with the expected manifest id and version
  - Compare its hash with any hash field the API returns

### S-CWSLIVE: .github/scripts/cws-live.ps1
- Attackers: 11
- Entry: .github/scripts/cws-live.ps1
- Checks that must hold: already published is a no-op; only `staged` is accepted, and the version must match crxVersion; polls 24 times at 5 s, then throws with a pointer to the dashboard.
- Covered now: extension/test/store-scripts.test.js: "cws-live.ps1 publishes only a staged version of this release, once", "cws-live.ps1 does nothing when the version is live already".
- Tests: must cover
  - Compare the staged revision's package (hash, or crxVersion plus size) with the release's chromium zip before calling :publish

### S-CWSUPLOAD: .github/scripts/cws-upload.ps1
- Attackers: 11
- Entry: .github/scripts/cws-upload.ps1
- Checks that must hold: the upload must reach SUCCEEDED, with up to 5 minutes of waiting; `-Staged` switch; `$ErrorActionPreference = 'Stop'`. A release run (a tag) refuses to upload without `-Staged`. The zip's manifest must have no `key` and, with `-Version`, the tag's version, checked before upload.
- Covered now: extension/test/store-scripts.test.js: "cws-upload.ps1 uploads only a zip with no manifest key and the tag".
- Tests: must cover
  - Assert in CI that the chromium zip's manifest has no `key` and that its version equals the tag before upload
  - An explicit refusal when -Staged is missing on release runs

### S-CWSCHECK: .github/scripts/cws-check.ps1
- Attackers: 11
- Entry: .github/scripts/cws-check.ps1
- Checks that must hold: PKCE S256 with a random verifier; state check; loopback-only listener; exit codes; no refresh token is an error; the store check runs before anything is stored. The wait for the browser ends after 5 minutes, and a client that connects and says nothing after 5 s; Google's `error` is HTML-escaped.
- Covered now: extension/test/store-scripts.test.js: "cws-check.ps1 times out waiting for the browser, escapes what it shows and takes no code for another state".
- Tests: must cover
  - A timeout on AcceptTcpClient
  - HTML-escape `$params.error`
  - The read-only path could store only the read token and the publisher ID if the gate never needs the client secret

### S-CWSLIB: .github/scripts/cws-lib.ps1
- Attackers: 11
- Entry: .github/scripts/cws-lib.ps1
- Checks that must hold: regex must match; CwsState requires the crxVersion to equal the version and maps staged, pending, rejected and cancelled states.
- Covered now: extension/test/store-scripts.test.js: "cws-lib.ps1 reads the extension ID from install.go, and the ID is the one reviewed", "cws-lib.ps1 maps recorded store replies to states".
- Tests: must cover
  - A test that install.go's ID equals a constant the release scripts expect, so an edit to the ID shows up in review
  - Assert the state mapping with recorded API responses

### S-RELNOTES: .github/scripts/release-notes.ps1
- Attackers: 11
- Entry: .github/scripts/release-notes.ps1
- Checks that must hold: A missing notes file throws, so no release goes out with commit subjects. `$ErrorActionPreference = 'Stop'`. The notes job runs before CI and blocks the release.
- Covered now: extension/test/release-files.test.js: "release-notes.ps1 lists exactly the attached files".
- Tests: must cover
  - The hash block lists exactly the attached file names

### S-SERVE: extension/dev/serve.py
- Attackers: 1, 6
- Entry: extension/dev/serve.py
- Checks that must hold: the branch fires only for `/ui/` paths ending in `.html`; the bind is loopback.
- Tests: must cover
  - Resolve with `os.path.realpath` and require the result to be under EXTENSION (before )
  - A test that `/ui/../` returns 404
  - A Host header check to block DNS rebinding

### S-LANDING: extension/dev/landing.py
- Attackers: 1, 6
- Entry: extension/dev/landing.py
- Checks that must hold: tokens are 96-bit random; a token works only from its IP and session cookie; `html.escape` is used only on the title.
- Tests: must cover
  - Bind 127.0.0.1 unless a flag asks for the LAN
  - HTML-escape `size`, `qs` and `get` before they go into the page
  - Trust CF-Connecting-IP only when behind the tunnel
  - Cap TOKENS

### S-BENCH: docs/benchmarks/bench.ps1
- Attackers: 11
- Entry: docs/benchmarks/bench.ps1
- Checks that must hold: `$ErrorActionPreference = 'Stop'`; the size comes from a range request; every tool's result must be the exact size; -Only is a ValidateSet; the Plexo window must be found before any call.
- Tests: must cover
  - Quote and validate `-Url` (http or https only, no cmd metacharacters) before it goes into the .cmd
  - A finally block that deletes the scheduled task
  - A check that Get-BenchName never returns `.`, `..` or a value with a path separator
  - Confirm Plexo's debugging bind address

### S-RENDER: docs/img/store/src/render.ps1
- Attackers: 11
- Entry: docs/img/store/src/render.ps1
- Checks that must hold: `$ErrorActionPreference = 'Stop'`. The Edge path must exist. The local server is stopped in `finally`.
- Tests: must cover
  - The generated PNGs are checked for size and hash before they are committed

### S-REMOVE: Local helper that removes a test install
- Attackers: 7
- Entry: Local helper that removes a test install (not part of a release).
- Checks that must hold: A backup is made before each removal. `$ErrorActionPreference = 'Stop'`. A leftover report is printed at the end.
- Tests: must cover
  - The backup of the data folder is encrypted or wiped, because it holds sealed secrets
  - A prompt before the forced stop of a running engine

### S-SWAP: Local elevated helper that swaps the engine on the test PC
- Attackers: 7
- Entry: Local elevated helper that swaps the engine on the test PC
- Checks that must hold: The helper runs elevated and copies engine files to the install folder on the test PC. It checks the SHA-256 of each source exe against the build output, sets `$ErrorActionPreference = 'Stop'` and refuses to run without elevation.
- Tests: must cover
  - Compare the SHA-256 of each source exe with the build output or the release's digest before copying
  - Set `$ErrorActionPreference = 'Stop'`
  - Refuse to run without elevation

### S-LIB: Local helper library for the test-PC tools
- Attackers: 7
- Entry: Local helper library for the test-PC tools (not part of a release).
- Checks that must hold: The engine pipe ACL protects the calls; a 20 s deadline and an 8 s connect timeout apply.
- Tests: must cover
  - The engine is idle before `Restart-Engine` kills it

### S-ALARM: Local sound alarm helper
- Attackers: 11
- Entry: Local sound alarm helper (not part of a release).
- Checks that must hold: `$ErrorActionPreference = 'Stop'`. The default playback device and volume are restored in `finally`. A missing device warns and uses the default.
- Tests: must cover
  - The device and volume are restored after a hard kill

### S-WIZARD: Local release-setup wizard (bash)
- Attackers: 11
- Entry: Local release-setup wizard (bash, not part of a release).
- Checks that must hold: It refuses a branch other than main and uncommitted changes, blocks `.claude` and `.env` in the history to be published, and confirms before the repository goes public and before the push.
- Tests: must cover
  - Check `git check-ignore .env` before writing it
  - Require a reviewer on the `release` environment, or change the gate notice
  - Compare the commit emails with the private address from the pre-push hook

## Coverage matrix

Attacker, then every seam that can be reached by it.

1. **Web servers and pages**: E-ADD, E-HTTP, E-NAME, E-REDIRECT-MIRROR, E-COOKIE, E-FTP, E-SFTP, E-METALINK, E-TORRENT, E-ARCHIVE-ZIP, E-ARCHIVE-DEFLATE64, E-ARCHIVE-7Z, E-ARCHIVE-RAR, E-ARCHIVE-VOLUMES, E-RESOLVER-BRIDGE, E-RESOLVER, E-ADD-FIELDS, E-MOTW, E-RPC-CODEEXEC, E-LAUNCH, E-DOS-ENGINE, E-GOROUTINE-PANIC, E-LIB-INVENTORY, E-FUZZ-TARGETS, X-CS-COMPROMISED, X-DOS-EXT, E-CAPTIVE-MITM, X-MANIFEST-FF, X-MANIFEST-CR, X-CSP, X-MAGNET, X-CS-SURFACE, X-MSG-CONTENT, X-MSG-RESOLVER, X-RESOLVER-INJECT, X-RESOLVER-OPEN, X-RESOLVER-LINK, X-RESOLVER-POPUP, X-HEADERS, X-SENDHEADERS, X-DLCREATED, X-TAKESAVED, X-CTXMENU, X-NAV, X-RECIPE, X-ENGINE-MSG, X-ENGINE-EVENTS, X-RENDER, X-LINKS, X-UI-INPUT, X-SHIM, X-THEME, X-NOTIFY, S-SERVE, S-LANDING

2. **Torrent peers, trackers, DHT, web seeds**: E-TORRENT, E-ARCHIVE-ZIP, E-ARCHIVE-DEFLATE64, E-ARCHIVE-7Z, E-ARCHIVE-RAR, E-ARCHIVE-VOLUMES, E-DNS, E-SOCKS, E-PORTMAP, E-ENVHOOKS, E-LISTENERS, E-DOS-ENGINE, E-GOROUTINE-PANIC, E-LIB-INVENTORY, E-FUZZ-TARGETS, P-OUT-TORRENT, P-VPN-LINEBIND

3. **LAN devices and hostile hotspots**: E-HTTP, E-REDIRECT-MIRROR, E-FTP, E-SFTP, E-DNS, E-SOCKS, E-VPN-CONF, E-PIA, E-PORTMAP, E-UPDATE, E-ENVHOOKS, E-RPC-PATHS, E-SOCKS-OWNER, E-LISTENERS, E-DOS-ENGINE, E-GOROUTINE-PANIC, E-FUZZ-TARGETS, P-ENV-PPROF, E-CAPTIVE-MITM, P-OUT-STUN, P-OUT-DNS, P-OUT-PORTMAP, P-VPN-LINEBIND, P-VPN-DNS, P-VPN-V6

4. **Path observers**: P-ENV-PPROF, P-CLIPBOARD, P-OUT-OPENURL, E-CAPTIVE-MITM, P-OUT-UPDATE, P-OUT-PIA, P-OUT-STUN, P-OUT-DNS, P-OUT-TORRENT, P-OUT-PORTMAP, P-OUT-CHROMIUM, P-OUT-WEBVIEW, P-OUT-STORES, P-VPN-LINEBIND, P-VPN-KILL, P-VPN-DNS, P-VPN-V6, P-VPN-BYPASS, P-XFER-REFERER, P-LOG-SCRUB, P-LOG-DIAG, P-LOG-CRASH, P-NOTIFY

5. **VPN provider**: E-DNS, E-SOCKS, E-VPN-CONF, E-PIA, E-PORTMAP, E-DOS-ENGINE, E-GOROUTINE-PANIC, E-LIB-INVENTORY, E-FUZZ-TARGETS, P-REST-SECRETS, P-OUT-PIA, P-VPN-LINEBIND, P-VPN-KILL, P-VPN-DNS, P-VPN-V6, P-VPN-BYPASS

6. **Other Windows users**: E-PIPE, E-SOCKS, E-INSTALL, E-STATE-FILES, E-LOGS, E-ENVHOOKS, E-INSTALLDIR-PLANT, E-PIPE-SQUAT, E-SOCKS-OWNER, E-LISTENERS, E-DEVBINS, P-ENV-PPROF, X-PROXY, S-SERVE, S-LANDING, P-REST-STATE, P-REST-COOKIE, P-REST-SECRETS, P-REST-CONFIG, P-REST-PROFILES, P-REST-LOGS, P-UNINSTALL

7. **Same-user programs (escalation)**: E-PIPE, E-HOST, E-UPDATE, E-INSTALL, E-STATE-FILES, E-DLLSEARCH, E-ENVHOOKS, E-ELEVATE, E-INSTALLDIR-PLANT, E-PIPE-SQUAT, E-HELLO-BROWSER, E-SOCKS-OWNER, E-LAUNCH, E-STATE-DELETE, E-DEVBINS, S-REMOVE, S-SWAP, S-LIB

8. **Compromised renderer or extension page**: E-RPC, E-ADD, E-RESOLVER-BRIDGE, E-ADD-FIELDS, E-WINDOW, E-HELLO-BROWSER, E-RPC-CODEEXEC, E-RPC-PATHS, E-RPC-READBACK, E-RPC-PROMPTS, E-LAUNCH, E-STATE-DELETE, X-RENDERER-APIS, X-CS-COMPROMISED, X-CSP, X-MAGNET, X-CS-SURFACE, X-MSG-UI, X-MSG-CONTENT, X-PORT-UI, X-MSG-RESOLVER, X-PROXY, X-RECIPE, X-ENGINE-MSG, X-ENGINE-EVENTS, X-RENDER, X-STORAGE, X-WINDOWHOST, X-SHIM

9. **Denial of service**: E-PIPE, E-HOST, E-HTTP, E-METALINK, E-TORRENT, E-ARCHIVE-ZIP, E-ARCHIVE-DEFLATE64, E-ARCHIVE-7Z, E-ARCHIVE-RAR, E-ARCHIVE-VOLUMES, E-WINDOW, E-CLIP-TRAY, E-PIPE-SQUAT, E-LISTENERS, E-DOS-ENGINE, E-GOROUTINE-PANIC, E-LIB-INVENTORY, E-FUZZ-TARGETS, X-DOS-EXT, S-FUZZ-CI, X-UI-INPUT

10. **Libraries**: E-TORRENT, E-ARCHIVE-DEFLATE64, E-ARCHIVE-7Z, E-ARCHIVE-RAR, E-DLLSEARCH, E-ENVHOOKS, E-LISTENERS, E-GOROUTINE-PANIC, E-LIB-INVENTORY, E-FUZZ-TARGETS, S-FUZZ-CI, S-BUILD, S-CI, S-DEPENDABOT, S-NOTICES, S-GOMOD

11. **Release and GitHub compromise**: E-UPDATE, E-UPDATE-SIG, S-LIVESETTINGS-CHECK, S-SIGNKEY, P-CLAIM-SAMEUSER, S-BUILD, S-TESTCHANGED, S-PREPUSH, S-CI, S-RELEASE, S-RELSIGNED, S-GATE, S-DEPENDABOT, S-GATEPS, S-UPDJSON, S-ATTACH, S-AMOFETCH, S-CWSLIVE, S-CWSUPLOAD, S-CWSCHECK, S-CWSLIB, S-NOTICES, S-RELNOTES, S-BENCH, S-RENDER, S-ALARM, S-GOMOD, S-WIZARD

12. **Privacy against everyone**: E-COOKIE, E-MOTW, E-LOGS, E-RPC-READBACK, E-LAUNCH, P-ENV-PPROF, P-CLIPBOARD, P-OUT-OPENURL, P-CLAIM-SAMEUSER, X-STORAGE, P-REST-STATE, P-REST-COOKIE, P-FTPLOGIN, P-HTTPCRED, P-TRACKERKEY, P-REST-SECRETS, P-REST-CONFIG, P-REST-PROFILES, P-REST-LOGS, P-REST-EXT, P-UNINSTALL, P-MOTW, P-OUT-UPDATE, P-OUT-PIA, P-OUT-STUN, P-OUT-DNS, P-OUT-TORRENT, P-OUT-PORTMAP, P-OUT-CHROMIUM, P-OUT-WEBVIEW, P-OUT-STORES, P-VPN-LINEBIND, P-VPN-KILL, P-VPN-DNS, P-VPN-V6, P-VPN-BYPASS, P-XFER-COOKIE, P-XFER-REFERER, P-XFER-HISTORY, P-XFER-PRIVATE, P-XFER-UI, P-XFER-RECIPE, P-LOG-SCRUB, P-LOG-DIAG, P-LOG-CRASH, P-NOTIFY

## How to use this doc

**A security review starts here.** Read the threat model, then the sections for the area that changed. For each seam the change touches, check that every item under "Checks that must hold" still holds and that every "Tests: must cover" item has a test.

**When code adds an input,** add a seam in the same commit. An input is anything that reads data an attacker can influence: a listener, an RPC method, a file read, a parsed format, an outbound call, a process start, a message handler, a manifest permission, a workflow step. Pick the area, take the next free id with the right prefix, and fill in the same fields: attackers (from the threat model), entry (file and function), checks, tests now, tests it must have. Add the id to the coverage matrix under each attacker it can reach. If a check changes, the test that covers it changes with it.

**To run the tests.**

- Engine: `cd engine && go test ./...` (one package: `go test ./internal/<pkg>/`).
- Extension: `node --test "extension/test/*.test.js"`.
- Fuzz targets: `go test -run '^$' -fuzz=FuzzName -fuzztime=3m ./internal/<pkg>/`.
- Before a commit that changes Go: `gofmt -l .`, `go vet ./...` and staticcheck, as in [CONTRIBUTING.md](../../CONTRIBUTING.md).
- Checks that need a second Windows user, a UAC prompt or a real WebView2 or Chromium window cannot run in CI. Write them as steps for a person and run them by hand before a release.

**Rules for what goes in this file.** List the vector and the tests that cover it. For a vector whose tests do not exist yet, write the tests it must have under "Tests: must cover". Do not write a bug report here: a bug goes to an issue.
