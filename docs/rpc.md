# The engine's protocol

Every client talks to the engine in the same way: one JSON object per line, a request in and an answer back, and events the engine sends by itself. This page lists every method. `engine/internal/engine/api.go` (the `methods` table) is the source; `TestEveryMethodIsInRPCDoc` in `engine/internal/engine/rpcdoc_test.go` fails when a method is missing here, or listed here and not in the table. The descriptions are written by hand: when you change a method, change its line.

Who sends what to whom, for a bug report or a new client: the terms are in [CONTEXT.md](../CONTEXT.md), the reasons in [ADR 0009](adr/0009-the-extension-may-call-nearly-every-engine-method.md).

## The frame

Three hops carry a request from a page to the engine:

```
page / background  ──native messaging──>  dms-host.exe  ──named pipe──>  dms-engine.exe
  (extension)        4-byte length + JSON    (relay)       JSON line
```

- **Request:** `{"id": 1, "method": "add", "params": {...}}`. `params` may be left out for a method with none. `id` is any integer the client picks; the answer carries it back.
- **Answer:** `{"id": 1, "result": ...}` or `{"id": 1, "error": "text"}`. A method with nothing to answer sends neither `result` nor `error` (`result` is left out when empty). The error is a sentence for the user or the log, not a code. A client matches answers by `id`: `extension/lib/rpc.js` fails a call that gets none within 60 s (`engine did not answer`), except `browseFolder` and `keepAllConnections`, which wait for the user.
- **Event:** `{"event": "state", "data": ...}`, no `id`. See [What the engine pushes](#what-the-engine-pushes).
- **Order:** the engine answers each request on its own, so two calls may be answered in either order. A client has at most 64 calls running at once (`maxInflight` in `engine/internal/ipc/ipc.go`); the engine reads no further line from that client until one is answered. A call that takes over 10 s is logged as `ipc: <method> took <time>`. A method that panics answers `internal error` and the engine goes on.

### Pipe and users

The pipe is `\\.\pipe\downloadmanagersquared-<SID of the user>`, open to that user only (`ipc.Listen`). A client checks the pipe server's Windows user and verifies that the server image is the `dms-engine.exe` beside the client before it talks (`ipc.Dial`). The Downloads window is served on an in-memory pipe in the engine's own process (`Engine.Dial`), the same way as the named pipe.

### Size limits

- A line from a client to the engine may be at most `MaxMessage`, 4 MiB (`ipc.MaxMessage`). A longer one is answered `message too long` when the line starts `{"id":N,` and is skipped.
- A browser takes at most 1 MiB from a native app. `dms-host` cuts a longer engine line into `{"chunk": i, "of": n, "id": id, "data": "..."}` messages, 256 KiB each (`chunks` in `engine/cmd/dms-host/main.go`), and `extension/lib/chunks.js` joins them. An engine line over 64 MiB is dropped, and the host sends the extension `{"event": "tooLong"}`.
- The engine queues at most 4096 lines for a client that does not read; it then hangs the client up. A write that takes 10 s hangs it up too (`ipc.go`). The extension connects again.

### Hello, and the version check

The extension's background sends `hello` first (`extension/background/engine.js`). The Downloads window never does (`extension/ui/host.js`): it asks for `getState`, `getSettings`, `getAutostart`, `version` and `recipes` instead, and so it is not "the extension" for the rest of this page. `dms-host` supplies `params.browser` and `params.browserPID` from the process that started it. It strips any values for those fields supplied by the extension (`withBrowser` in `engine/cmd/dms-host/main.go`).

The native host advertises wait-only reconnect with its `nativeHost` event (data `{"waitForEngine":true}`). After tray Quit, the extension opens a new port with `{"waitForEngine":true}` as its first frame. The host waits for a pipe without spawning the engine. When it sends `engineReady`, the extension sends `hello`. Start DMS² replaces that port with a normal one. An older host that does not advertise the capability keeps the previous behavior.

`hello` answers the settings, the state, the autostart switch, the engine's version and `clash`. `clash` is true when the extension's version and the engine's may not work together: a different major version, before 1.0 a different minor version, except an extension one minor ahead or on the next major's first minor (`relver.Clash`, `engine/internal/relver/relver.go`; the rule is in CONTRIBUTING). A development build skips the check. The engine only logs it, and the popup shows the notice (`extension/lib/version.js` has the same rule).

An older engine answers `unknown method "<name>"` to a method it does not have. The extension's fallbacks for that are in the ADR addenda for `watch`, `unwatch` and `removeMany`.

## Who may call

See [Engine RPC side effects](rpc-side-effects.md) for the read, write, launch, prompt and response audit.

`quit` and `restartCost` answer `not for the browser extension` to a connection that has said `hello` (ADR 0009, `errNotForExtension`); the installer and the tray call them over the pipe (`engine/cmd/dms-engine/install.go`). `frontBrowserWindow` requires a hello whose browser exe and PID match the parent browser of the native host on that named pipe connection.

The last column of each table says who calls the method today:

- **pages**: the popup, the settings page and the Downloads window, which share `extension/ui/`.
- **background**: `extension/background/` (capturing, the Firefox resolver, the toolbar badge).
- **window**: the Downloads window's own start (`extension/ui/host.js`).
- **exe**: `dms-engine.exe` itself, over the pipe (`ipc.Call`): the installer, the uninstaller, and a second start.
- **none**: no client in the repo; kept for older ones, or for the engine's tests.

`extension/test/protocol.test.js` checks the same list from the extension's side: every method it calls must be in the table, and every method in the table must be called or named there as one for other clients.

A download destination on a network share needs prior approval. The native folder picker approves the chosen share root for future destinations. Mapped drives use their resolved share root. Upgrading approves identifiable share roots already saved in settings or folder rules. Unresolved mapped drives stay in settings and are checked when used. The settings page lists approved shares. Its Forget action passes `forgetNetworkShare` to `setSettings`, which removes the approval and clears saved destinations on that share from settings. Existing downloads retain their stored destinations.

## Downloads and the list

Ids are the ids in the state's `downloads`. An id that is in no row answers `no download "<id>"`. A method that needs an HTTP download (not a torrent) answers `"<id>" is not an HTTP download` for a torrent.

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `add` | `url`, `pageUrl`, `filename`, `cookie`, `referer`, `userAgent`, `torrent`, `metalink`, `vpn` (`off`, `alongside`, `vpn`), `folder` (bool, or left out for the default), `dir`, `checksum`, `file` (a .torrent or .meta4's bytes, base64), `fileName`, `filePath`, `keyFile`, `keyPass`, `checkDup`, `ask`, `cookieStore`, `private` (bool, keeps queue state in memory) (`AddRequest`, `engine/internal/engine/add.go`) | `{"id"}` when added; `{"ask": id}` when held for the user's answer; `{"skipped": text}` when the setting *If the file already exists* says not to add it; `{"id", "duplicate": true}` for a link already in the list, from an extension that sets `checkDup` without `ask` | `not a folder: <dir>`; the add's own errors, as text | background, pages |
| `answerAsk` | `id` (the `ask` id), `choice` (a key from that question's `choices`) | for `rename`, `replace` and `again` the answer of `add`; nothing for the others, which drop the download | `that question was already answered`, `not an answer to that question` | pages |
| `startNow` | `id` | nothing | no download | pages |
| `pause` | `id` | nothing | no download | pages |
| `resume` | `id` | nothing | no download | pages |
| `pauseAll` | none | nothing | | pages |
| `resumeAll` | none | nothing | | pages |
| `remove` | `id`, `deleteFile` (bool) | nothing | no download | pages |
| `removeMany` | `ids` (list), `deleteFile` (bool) | nothing; an id that is gone is skipped | reports each id that stayed because removal failed | pages |
| `retryLink` | `id`, `iface` | nothing | no download | pages |
| `showInFolder` | `id` | nothing | no download | pages |
| `open` | `id` | nothing; program file types ask for confirmation | `only a finished download can be opened` | pages |
| `deleteFile` | `id` | nothing; the download's own output goes to the Recycle Bin and the row goes | `only a finished download's file can be deleted` | pages |
| `again` | `id` | `{"id"}` of the new download | `only a finished download can be downloaded again` | pages |
| `setLimit` | `id`, `limit` (bytes per second, 0 for none) | nothing | not an HTTP download | pages |
| `move` | `id`, `before` (an id; `""` puts it last) | nothing | | pages |
| `setHashes` | `id`, `sha256`, `md5` | nothing | not an HTTP download; `a SHA-256 checksum is 64 hex characters (0-9, a-f)` (or MD5, 32); `the archive is being extracted as it downloads, so there won't be a whole file to check` | pages |
| `setPageUrl` | `id`, `pageUrl` | nothing | not an HTTP download | background, pages |
| `renameFile` | `id`, `name` | nothing; a running download is paused and resumed around it | not an HTTP download; a name that is not valid | pages |
| `setDir` | `id`, `dir` (an absolute path on a drive or approved network share) | nothing | `not a folder` | pages |
| `pickDir` | `id` | nothing, at once; the folder picker opens and the new folder shows in the state | no download | pages |
| `setArchivePassword` | `id`, `password` (never logged) | nothing | not an HTTP download | pages |
| `setFolder` | `id`, `on` (bool, Download as folder), `into` (the folder to extract into), `keep` (`auto`, `free`, `untilExtracted`, `keep`: the archive keeping, `download.KeepAuto` and the others in `engine/internal/download/folder.go`) | nothing; the other parts of a split archive take the same | no download; a switch the download refuses | pages |
| `pickFolder` | `id` | nothing, at once; the picker opens and the folder shows in the state | `this download isn't being extracted as a folder` | pages |
| `retryExtraction` | `id` | nothing | no download | pages |
| `diagnostics` | `id` | the *Copy diagnostics* text (a string) | no download | pages |
| `downloadLog` | `id` | the activity log: a list of `{time, iface, text}`; empty for a torrent | no download | pages |
| `trustHostKey` | `id` | nothing; trusts the SFTP server's key that stopped the download | not an HTTP download | pages |
| `sftpLogins` | none | the saved SFTP logins, without their secrets | | pages |
| `sftpHostKeys` | none | the trusted host keys: a list of `{host, fingerprint}` | | pages |
| `forgetSftpHostKey` | `host` | nothing | | pages |
| `removeSftpLogin` | `host`, `user` | nothing | | pages |
| `addFromFiles` | `vpn`, `dir` (as for `add`) | nothing, at once; the file picker opens and what it adds shows in the list | | pages |
| `checkLines` | none | one `{id, name, ip, line, error}` per enabled interface: its public IP, found with a STUN server. | | pages |

Most of these end with a state push within about 75 ms instead of waiting for the next one-second tick: `add`, `startNow`, `pause`, `resume`, `remove`, `removeMany`, `retryLink`, `deleteFile`, `again`, `setLimit`, `move`, `chooseFiles`, `setTorrentFiles`, `pauseAll`, `resumeAll`, `setHashes`, `retryExtraction`, `setFolder`, `setDir`, `renameFile`, `setPageUrl`, `setArchivePassword`, `answerAsk` (`changesList` in `api.go`).

## Folders

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `browseFolder` | `start` (a folder, or `""` for the download folder) | `{"dir"}`, `""` when cancelled. Waits for the picker and approves the selected share, if any | an invalid or unapproved starting path | background, pages |
| `pickSaveFolder` | none | nothing, at once; the picker opens and the chosen folder becomes the *Download folder* setting | | pages |

`dms-host` lets the engine come to the front for `pickFolder`, `pickSaveFolder`, `pickDir` and `browseFolder`, so the picker is not hidden behind the browser (`relayIn`).

## Torrents

A torrent is an id in the same list. `chooseFiles` and `chooseVpn` answer the two questions a new torrent waits on.

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `chooseFiles` | `id`, `files` (a bool per file), `dir`, `vpn` (answers the VPN question too, when it was asked with the files) | nothing | `"<id>" is not a torrent`; `not a folder: <dir>` | pages |
| `setTorrentFiles` | `id`, `files` (a bool per file) | nothing | `"<id>" is not a torrent` | pages |
| `torrentFiles` | `id` | a list of `{path, size, selected, done}`; empty for a download that is not a torrent | no download | pages |
| `chooseVpn` | `id`, `vpn` (`off`, `alongside`, `vpn`) | nothing | `"<id>" isn't waiting for a VPN choice` | pages |

## Settings

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `getSettings` | none | all the settings (`Settings`, `engine/internal/engine/settings.go`) | | window |
| `setSettings` | any of the fields of `settingsPatch` (`engine/internal/engine/api_settings.go`): a field that is left out stays | the settings now | `Enter a folder`, `That folder does not exist`, `DMS² cannot write to that folder` (for `saveDir`); an approval error for unapproved network destinations | background, pages |
| `restoreSettings` | none | the settings now, after restoring defaults while keeping connection, VPN, IPv6, torrent port and approved-share settings | | pages |
| `getAutostart` | none | bool: DMS² starts with Windows | | window |
| `setAutostart` | `on` (bool) | nothing | the registry's error | pages |
| `openLog` | none | nothing; opens `engine.log` | | pages |
| `openDataFolder` | none | nothing; opens the data folder | | pages |
| `version` | none | the engine's version (a string) | | window |
| `checkUpdate` | none | the notice (`{version, url, installing, error}`), or `null` when this is the newest | `This is a development build, which does not check for updates.`; `A check is already running. Try again in a moment.`; `Could not reach GitHub to look for an update.` | pages |
| `installUpdate` | none | nothing, at once; progress and failure show in the state's `update` | the development build error above; `An update is already being downloaded.` | pages |

Every change to the settings is pushed to all clients as a `settings` event.

## Interfaces (the Connections page)

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `setInterface` | `id`, and any of `enabled`, `connections`, `upload`, `uploadLimit`, `downloadLimit`, `color`, `label`, `piaRegion`, `piaTunnels`, `tunnelColor`, `hidden` (`ifacePatch`) | the settings now | | pages |
| `forgetInterface` | `id` | nothing; drops what is saved about an interface that is not connected, with its tunnel | `that connection is in use now` | pages |
| `refreshInterfaces` | none | nothing; lists the interfaces again | | pages |
| `keepAllConnections` | none | nothing; Windows asks for administrator rights. Waits for the user | the error from Windows | pages |

## Tunnels

Each tunnel belongs to a physical interface. The management methods below take that interface's ID as `iface`.
Set `piaTunnels` through `setInterface` on a physical interface. An omitted or null count leaves the preference alone. The engine clamps counts to the range from 1 through `piaTunnelLimit` and omits the saved field for 1. An imported `.conf` supplies one tunnel and takes precedence over PIA. The saved PIA preference applies when PIA serves the interface again.

Tunnel path IDs in state, saved download links and resolve requests are `<iface>~vpn` for the first tunnel and `<iface>~vpn2` onward for additional PIA tunnels. A tunnel view's `of` is the physical interface ID and `ip` is its WireGuard address. Numbered paths also have `tunnelSlot`. When several tunnels are configured, their views include `tunnelServer` once the server is known. Each up path has its own SOCKS proxy. Downloads can use every up tunnel according to their VPN mode. Torrents and torrent file fetches can use the first tunnel on each interface.

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `importTunnel` | `iface`, `conf` (the .conf's text) | nothing | `no connection to carry the tunnel`; the .conf's problem | pages |
| `removeTunnel` | `iface` | nothing; takes the tunnel down and forgets it, with the forwarded port typed in for it | | pages |
| `setForwardedPort` | `iface`, `port` (0 clears it) | nothing; the tunnel's torrent listener moves to the port | the tunnel's error | pages |
| `setPia` | `user`, `pass`, `region` (a region id; `region` may be sent alone) | nothing; with a `user`, logs in to PIA with it | PIA's error | pages |
| `clearPia` | none | nothing; forgets the PIA login | | pages |
| `piaTunnelLimit` | none | maximum PIA count per interface | | pages |
| `piaRegions` | none | a list of `{id, name, portForward, country, ms}`, `ms` being the latency when it was measured. Asked through the main interface | `no connection`; PIA's error | pages |
| `setPiaRules` | `avoid`, `prefer` (lists of region ids or two-letter countries) | nothing; a tunnel that picks its own region skips the avoided and tries the preferred first, from its next connect | `not a PIA region`; `too many regions in the list` | pages |

## Resolver

The extension that resolves links (Firefox) and the engine's own resolver (Chromium) share one store of recipes. A recipe is how to get from a landing page to the file. The engine asks the browser with the `resolve` event and the browser answers `resolved` or `resolveFailed`.

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `resolved` | `id`, `iface`, `url`, `cookie`, `referer` | nothing; the download takes the link for that interface | no download | background |
| `resolveFailed` | `id`, `iface`, `error` | nothing | no download | background |
| `recordRecipe` | `id` | nothing; has the download's browser record its landing page now | `<name> has no landing page`; `the browser this download came from isn't running` | pages |
| `learnEnded` | `id` | nothing; the browser says a recording is over | | background |
| `pageInfo` | `id`, `error` (the browser could not say) | nothing. The browser's answer to the `pageInfo` event below; the cookies, `pages` and `tokens` of `pageInfo` (`ownresolver.go`) go in it too | | background |
| `recipes` | none | all the recipes: a map from host | | background, window |
| `setRecipe` | `host`, `recipe` (`null` forgets the host's) | nothing; `recipe.from` is the caller's browser when it is empty | | background, pages |
| `forgetRecipe` | `host` | nothing | | background, pages |
| `stepBacks` | `stepBacks` (a map from host to how many pages back the landing page is), `set` (overwrite; else only new hosts are added) | all the step-backs | | background |

## The window and the app

| Method | Arguments | Answer | Errors | Called by |
|---|---|---|---|---|
| `hello` | `userAgent`, `version` (the extension's), `resolves` (bool: can resolve; left out means yes), and `browser` and `browserPID` from dms-host | `{settings, state, autostart, version, clash}` | | background |
| `frontBrowserWindow` | none | nothing; repeated calls within one second on the same connection are acknowledged without raising again | browser identity could not be verified, no browser window was found, or the window could not be restored or focused | background |
| `getState` | none | the state (below) | | window |
| `watch` | none | nothing; the whole `state` event follows at once | | background |
| `unwatch` | none | nothing; from now on the client gets `badge` events | | background |
| `extensionBrowsers` | none | the exes of the browsers whose extension has said hello | | exe |
| `installedBrowsers` | none | `[{name, exe, chromium}]`: the browsers installed here | `not for the browser extension` | window |
| `addExtension` | `exe` (one of `installedBrowsers`) | nothing; opens the extension's store page in that browser, error `not an installed browser` for any other exe | `not for the browser extension` | window |
| `openManager` | `hash` (`""` the downloads, `#settings` the settings page) | nothing; shows that view in the Downloads window. The name is from before the window | | background, exe |
| `restartCost` | none | `{bytes, names}`: what stopping the engine would download again | `not for the browser extension` | exe |
| `quit` | none | `{"pid"}` of the engine, which then quits. The caller waits for that process to exit | `not for the browser extension` | exe |

## What the engine pushes

All events are lines like `{"event": name, "data": ...}`. A client that did not ask for a thing is not sent it twice; `dms-host` passes them all to the extension.

| Event | Data | Sent when | To |
|---|---|---|---|
| `state` | the state, `StateEvent` (`engine/internal/engine/snapshot.go`): `downloads`, `groups`, `interfaces`, `pia`, `speed`, `eta`, `active`, and when they apply `update`, `ipv6Only`, `vpnDown`, `dropsWifi`, `asks` | after a change, at most once a second, and within about 75 ms after a call in the list above. Never twice with the same content | every client that watches: all, until it says `unwatch` |
| `badge` | `{running, needs}`: how many downloads run, and the ids that need the user or failed | when it changes | clients that said `unwatch` |
| `settings` | the settings | after any change to them | every client |
| `recipes` | all the recipes | after one is set, forgotten or merged | every client |
| `stepBacks` | the step-backs map | when one is added | every client |
| `quit` | none | the user quit the engine from the tray. The extension waits for a new engine without starting one. An update's quit does not send it | every client |
| `resolve` | `{id, iface, ifaceName, pageUrl, socksPort, learn, cookieStore}` | a link needs resolving through an interface, or a recipe is to be recorded (`learn`). Sent to the extension of the browser the download came from; the ones the engine's resolver runs are not sent | one extension |
| `pageInfo` | `{id, pageUrl, cookieStore}` | the engine's resolver needs what the browser knows (cookies, page history) | one extension |
| `stepBack` | `{id, url}` | the engine's resolver found a step-back | one extension |
| `openManager` | `{hash}` | the Downloads window cannot be created (WebView2 is missing): the extension shows the view in the browser | one extension |
| `engineUnavailable` | the error text | `dms-host` could not reach or start the engine. It is sent by the host, not the engine | the extension |
| `tooLong` | none | `dms-host` skipped an engine line over 64 MiB | the extension |

The Downloads window takes only `state`, `settings` and `recipes` (`extension/ui/host.js`).

Where `state` and `badge` are written: `push` in `engine/internal/engine/engine.go`. `state` and `badge` are the latest picture, not a queue: one that the client has not taken when the next comes is dropped, so a slow client sees fewer of them but never an old one after a new one.
