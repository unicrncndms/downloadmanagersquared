# Engine RPC side effects

[RPC reference](rpc.md#who-may-call) describes client access and call syntax. This table covers the methods registered in `engine/internal/engine/api.go`. Effects include work a handler starts asynchronously. The evidence column links to the attack-surface entries, which distinguish existing tests from outstanding checks. Errors can include operation details.

| Method | Side effects and reads | Returned data or events | Coverage |
| --- | --- | --- | --- |
| `hello` | Keeps client metadata and browser identity | Engine settings and browser integration metadata | [E-HELLO-BROWSER](security/attack-surface.md#e-hello-browser-hello-names-a-browser-exe-that-the-engine-later-starts) |
| `frontBrowserWindow` | Verifies the calling browser against the native host pipe peer. Restores and raises the browser process's first visible non-tool top-level window in z-order. Limited to one attempt per second per connection | Ack only | `TestFrontBrowserWindowRequiresHelloAndLimitsRepeatCalls`, `TestFirstBrowserWindowUsesZOrderAndSkipsOtherWindows` |
| `getState` | Reads queue, paths, interfaces and provider status | Snapshot with filenames, paths and network metadata | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `watch` | Subscribes to state and sends a snapshot | Same snapshot as getState, in events | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `unwatch` | Switches client to badge events | Running count and IDs needing attention | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `extensionBrowsers` | Reads connected browser registrations | Local browser executable paths | [E-HELLO-BROWSER](security/attack-surface.md#e-hello-browser-hello-names-a-browser-exe-that-the-engine-later-starts) |
| `installedBrowsers` | Reads the registered browsers | Browser names and executable paths | [E-HELLO-BROWSER](security/attack-surface.md#e-hello-browser-hello-names-a-browser-exe-that-the-engine-later-starts) |
| `addExtension` | Starts or reuses a browser to open the extension's store page; only an `installedBrowsers` exe is accepted | — | [E-HELLO-BROWSER](security/attack-surface.md#e-hello-browser-hello-names-a-browser-exe-that-the-engine-later-starts) |
| `add` | Reads selected source, probes destination, creates queue state and can write payload. `private: true` keeps queue state in memory | ID, duplicate or pending question | [E-ADD](security/attack-surface.md#e-add-add-url-file-filepath-magnet-dir) |
| `answerAsk` | Consumes pending choice and may add or replace the download | Add result | [E-ADD](security/attack-surface.md#e-add-add-url-file-filepath-magnet-dir) |
| `startNow` | Changes queue preference and may start I/O | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `pause` | Stops active transfer and keeps state | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `resume` | Restarts eligible work and may write payload | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `remove` | Removes state and can delete owned output or partial data | — | [E-STATE-DELETE](security/attack-surface.md#e-state-delete-delete-rename-and-write-sinks-that-take-a-path-out-of-a-state-file-or-a-request) |
| `removeMany` | Batch form of remove, skipping missing IDs | Error names the IDs whose removal failed | [E-STATE-DELETE](security/attack-surface.md#e-state-delete-delete-rename-and-write-sinks-that-take-a-path-out-of-a-state-file-or-a-request) |
| `retryLink` | Resets a link and may resume transfer | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `showInFolder` | Opens Explorer at stored download path | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `open` | Opens finished output in shell. Prompts for program types | — | [E-RPC-CODEEXEC](security/attack-surface.md#e-rpc-codeexec-code-execution-by-rpc-write-anywhere-then-open) |
| `deleteFile` | Recycles finished output owned by the download and removes its queue row | — | [E-STATE-DELETE](security/attack-surface.md#e-state-delete-delete-rename-and-write-sinks-that-take-a-path-out-of-a-state-file-or-a-request) |
| `again` | Reads stored summary and creates a new download | New ID | [E-ADD](security/attack-surface.md#e-add-add-url-file-filepath-magnet-dir) |
| `setLimit` | Changes download rate limit | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `move` | Changes queue order | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `chooseFiles` | Chooses torrent files, destination and optional VPN mode. May start writes | — | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `setTorrentFiles` | Changes torrent file selection and subsequent writes | — | [E-TORRENT](security/attack-surface.md#e-torrent-torrent-files-magnet-links-trackers-web-seeds-dht-pex-peers-ut_metadata) |
| `torrentFiles` | Reads torrent file list | File paths, sizes and selection | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `downloadLog` | Reads in-memory download activity | Per-download event text | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `chooseVpn` | Changes torrent paths and may enable transfer | — | [E-TORRENT](security/attack-surface.md#e-torrent-torrent-files-magnet-links-trackers-web-seeds-dht-pex-peers-ut_metadata) |
| `pauseAll` | Pauses queue jobs | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `resumeAll` | Resumes queue jobs and associated I/O | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `setHashes` | Changes expected hashes and may read completed file to verify | — | [E-ADD-FIELDS](security/attack-surface.md#e-add-fields-raw-filename-cookie-referer-useragent-pageurl-cookiestore-checksum-from-the-extension-and-what-the-engine-hands-back) |
| `retryExtraction` | Retries reads and writes for extraction | — | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `diagnostics` | Reads job details, activity and matching engine log lines | Privacy-filtered report | [E-LOGS](security/attack-surface.md#e-logs-enginelog-crashlog-copy-diagnostics-the-downloads-window-log-lines-what-leaves-the-machine) |
| `setFolder` | Changes extraction mode, output and archive retention | — | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `trustHostKey` | Persists the pending SFTP host key | — | [E-SFTP](security/attack-surface.md#e-sftp-sftp-server-host-keys-saved-logins-key-files) |
| `sftpLogins` | Reads stored login metadata | Hosts and usernames | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `sftpHostKeys` | Reads trust store | Hosts and fingerprints | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `forgetSftpHostKey` | Removes a trusted key | — | [E-SFTP](security/attack-surface.md#e-sftp-sftp-server-host-keys-saved-logins-key-files) |
| `removeSftpLogin` | Removes a saved login | — | [E-SFTP](security/attack-surface.md#e-sftp-sftp-server-host-keys-saved-logins-key-files) |
| `setArchivePassword` | Sets secret for extraction and may restart it | — | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `pickFolder` | Prompts for an extraction destination and applies selection | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `pickSaveFolder` | Prompts for default destination and saves selection | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `renameFile` | Moves output or partial file under a validated name | — | [E-STATE-DELETE](security/attack-surface.md#e-state-delete-delete-rename-and-write-sinks-that-take-a-path-out-of-a-state-file-or-a-request) |
| `setDir` | Changes destination and may move stored files | — | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `pickDir` | Prompts for a job destination and applies selection | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `addFromFiles` | Prompts for source files, reads selected files and adds jobs | — | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `browseFolder` | Opens a native dialog and persists approval for a selected network share | Selected folder path | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `setPageUrl` | Changes stored landing page | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `checkLines` | Starts outbound STUN checks | Interface connectivity and address observations | [E-DNS](security/attack-surface.md#e-dns-dns-lookups-per-interface-the-cache-stun) |
| `recordRecipe` | Starts recording in browser resolver | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `learnEnded` | Clears learning state | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `pageInfo` | Consumes a pending page metadata reply including cookies | — | [E-COOKIE](security/attack-surface.md#e-cookie-cookies-referer-ua-login-sent-and-stored) |
| `recipes` | Reads learned recipes | Hosts, steps and browser metadata | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `setRecipe` | Validates and persists recipe changes | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `stepBacks` | Updates recorded step-back data | Step-back information | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `forgetRecipe` | Removes a stored recipe | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `resolved` | Consumes pending resolver result including URL and credentials | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `resolveFailed` | Consumes pending resolver failure and logs the error | — | [E-RESOLVER](security/attack-surface.md#e-resolver-engine-driven-chromium-launch-cdp-pipe-landing-page-navigation-recipes-store) |
| `getSettings` | Reads engine settings | Paths, rules, interface settings and preferences | [E-RPC-READBACK](security/attack-surface.md#e-rpc-readback-what-each-read-only-method-returns-to-a-hostile-caller) |
| `setSettings` | Checks approval for patched network destinations, validates a changed save directory, persists settings and updates live behavior. Forgetting a share clears saved destinations on it | Updated settings | [E-RPC-PATHS](security/attack-surface.md#e-rpc-paths-every-rpc-parameter-that-reaches-a-file-api) |
| `restoreSettings` | Resets settings and updates live behavior | Updated settings | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `openLog` | Opens fixed engine log in the shell | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `openDataFolder` | Opens fixed data directory in the shell | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `setInterface` | Persists line settings and changes live routing | Updated settings | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `importTunnel` | Parses supplied text, stores encrypted config and starts tunnel | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `setPia` | Persists region or protected credentials and updates tunnels | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `setPiaRules` | Saves the avoid and prefer region lists; a tunnel that picks its own region uses them from its next connect | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `clearPia` | Clears PIA credentials and updates tunnels | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `piaTunnelLimit` | Reads the supported per-interface tunnel count | Constant | |
| `piaRegions` | Reads or fetches region list | Provider and region metadata | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `setForwardedPort` | Persists imported tunnel port setting | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `removeTunnel` | Removes tunnel configuration and stops tunnel | — | [E-VPN-CONF](security/attack-surface.md#e-vpn-conf-wireguard-conf-import-and-saved-tunnel-configs) |
| `forgetInterface` | Removes absent interface settings | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `refreshInterfaces` | Enumerates interfaces and refreshes engine paths | — | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `keepAllConnections` | Prompts for UAC and changes Windows connection policy | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `getAutostart` | Reads current-user startup registration | Enabled flag | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `version` | Reads build version | Version string | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `checkUpdate` | Checks release metadata over the network | Release and update status | [E-UPDATE](security/attack-surface.md#e-update-update-check-and-self-update-github-api-zip-digest-start-of-the-new-engine) |
| `installUpdate` | Downloads and verifies signed asset, then launches installer. Installer asks if stopping would require downloading at least 1 GiB again | — | [E-UPDATE](security/attack-surface.md#e-update-update-check-and-self-update-github-api-zip-digest-start-of-the-new-engine) |
| `setAutostart` | Changes current-user startup registration | — | [E-RPC-PROMPTS](security/attack-surface.md#e-rpc-prompts-calls-that-put-prompts-or-system-changes-in-front-of-the-user) |
| `restartCost` | Reads restart impact. Extension callers refused | Active work summary | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `quit` | Requests engine exit. Extension callers refused | Engine PID | [E-RPC](security/attack-surface.md#e-rpc-rpc-dispatch-every-method) |
| `openManager` | Opens Downloads window or invokes browser fallback | — | [E-WINDOW](security/attack-surface.md#e-window-downloads-window-webview2-hosting-the-extension-pages-its-bridge-to-the-engine-navigation) |
