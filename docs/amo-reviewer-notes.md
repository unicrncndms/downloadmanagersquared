# Notes for AMO reviewers

downloadmanagersquared (DMS²) is the Firefox half of a Windows download manager. The other half is a native app, the engine (`dms-engine.exe`, with the native-messaging shim `dms-host.exe`). The engine downloads one file over several network connections at once (Ethernet, Wi-Fi, a tethered phone, VPN tunnels). The extension hands it the downloads it should take. Where a site gives each IP address its own download link, the extension also fetches one link per connection.

Both halves are MIT-licensed and live in one repository: `extension/` (this add-on) and `engine/` (Go). The add-on's source is the code as written: no bundler, minifier or transpiler. `build.ps1` stages `extension/`, stamps the version in `manifest.json` and packages the Firefox sources as an `.xpi`.

## What the add-on does

**Permissions are minimal at install.** The add-on installs with `nativeMessaging`, `downloads`, `storage`, `contextMenus`/`menus`, `notifications`, `theme` and `contextualIdentities`, with no host permission and no content script. Page-access grants are listed in `optional_permissions` and is requested at runtime by three switches on the welcome page and in the add-on's settings page, each from the click on it (`permissions.request`), and given back when the switch is turned off (`permissions.remove`): **Take over downloads before the browser starts them** (`<all_urls>`, `webRequest`, `webRequestBlocking`), **Sites you're logged in to** (`<all_urls>`, `cookies`, `webRequest`, data category `websiteActivity`) and **One link per connection** (`proxy`, `tabs`, `webNavigation`, data category `websiteContent`, together with the grants from both other switches). The resolver uses the blocking grant to fence its temporary containers. The code that decides which permission belongs to which switch is `extension/lib/permissions.js`. Each background feature starts and stops with `permissions.onAdded`/`onRemoved`. `magnet:` and `ftp:` links are caught with `protocol_handlers` (the handler is the extension page `ui/handler.html`), not a content script.

1. **Capture.** With *Take over downloads before the browser starts them* on, a blocking `webRequest.onHeadersReceived` listener looks at top-level and frame responses. An eligible download at or above the user's threshold (100 MB by default), a `.torrent` or a Metalink (`.meta4`) file is cancelled before Firefox creates a download and sent to the engine. Firefox still makes the initial request. With the switch off, and for downloads that bypass `webRequest`, `downloads.onCreated` takes the download over after the browser started it. A `magnet:` or `ftp:` link opens `ui/handler.html` through `protocol_handlers`, which hands a magnet link to the engine or asks for confirmation for FTP, then closes. If the engine can't take a download, it goes back to Firefox through `downloads.download`.
2. **Resolve** (only while *One link per connection* is on; otherwise the hello tells the engine this browser has no resolver, and the engine uses a browser of its own). For each connection, the engine asks (a `resolve` event) for a link fetched over that connection. The add-on opens the download's landing page in a temporary DMS² container proxied through that connection (see Proxy use), replays the clicks the user once recorded on that site, catches the download the site starts, hands the link to the engine and closes the window. With no recorded clicks yet, or when a replay gets stuck (a captcha, a changed page), it shows the window and asks the user in a notification to click through; those clicks are recorded. The card's **Record the site's clicks…** menu item starts the same recording on purpose, while the user is there. Resolve jobs are kept in `storage.session`, so they survive a background-page restart.
3. **UI.** The popup and the settings page show the engine's downloads and settings. Every action there is a call to the engine.

## Proxy use

- `proxy.onRequest` affects only requests from the add-on's own containers, named `DMS² · <connection>`. Every other request gets `{type: "direct"}`, which leaves the user's own proxy settings in charge (`background/resolver-routing.js`, `proxyFor`).
- A container request goes to `{type: "socks", host: "127.0.0.1", port: <the engine's port for that connection>, proxyDNS: true}`. The engine opens one SOCKS5 listener per connection, on loopback only.
- **No proxy authentication.** The add-on sends no credentials and handles no `onAuthRequired`. The engine accepts a connection only from a process of the same Windows user, and connects only to public internet addresses (never private, loopback, link-local or CGNAT), so a container page can't reach the user's LAN.
- **No requests of its own.** The add-on makes no `fetch`, `XMLHttpRequest` or WebSocket requests. Container traffic is only what the opened site loads.
- **Cancelled when the engine is gone.** A blocking `webRequest.onBeforeRequest` listener cancels every container request when the engine has no proxy for it, since Firefox would otherwise fall back to the user's own proxy. On disconnect, running resolves fail and their windows close. Containers are removed when their last resolve ends, and leftovers from a crash when the add-on starts.

## What goes to the native app

Messages go over `runtime.connectNative("downloadmanagersquared")` to `dms-host.exe`, which relays them over a named pipe only the same Windows user can open. Nothing goes anywhere else.

- `hello`: the browser's User-Agent. The engine answers with its version, settings and state. The state can carry `update` (a newer release's version and GitHub release page), which the engine learns by asking `api.github.com` once a day; the popup shows it as a notice with a link and an "Update now" button. Nothing is downloaded unless the user presses it: then the engine (not the add-on) fetches the release zip from github.com, verifies the DMS² release signature and the zip's SHA-256, then starts its `dms-engine.exe` to upgrade the install. The add-on only sends the `checkUpdate` and `installUpdate` requests.
- `add`: a download's URL, file name, the page it was started on, its Referer, the User-Agent, the `cookieStoreId` it came from (sent back with each resolve, to copy that container's cookies for the landing page), and the `Cookie` header Firefox sent for it. With no request to read (context menu, `downloads.onCreated`), the cookies Firefox would send for that URL in that container, filtered to the download's own site.
- `resolved` / `resolveFailed` / `setPageUrl` / `learnEnded`: a link fetched for one connection (URL, the temporary container's cookies, Referer), or why it failed, the landing page the add-on found, and the end of a recording.
- Calls from the popup and settings page: pause, resume, remove, reorder, settings changes and the like, including a VPN login, a WireGuard config or an archive's password the user enters there. The add-on doesn't store those.

The engine keeps a download's cookies only until it completes or is removed, and sends them only to that site and its subdomains. With both components at 1.2.0 or later, queue state for downloads taken from a private window stays in memory. See `PRIVACY.md`.

## Permissions

Required at install: `nativeMessaging`, `downloads`, `storage`, `contextMenus`, `menus`, `theme`, `notifications`, `contextualIdentities` (Firefox doesn't allow it as optional, and it has no install warning). Optional (`optional_permissions`, requested by the switches): `webRequest`, `webRequestBlocking`, `webNavigation`, `proxy`, `cookies`, `tabs`, `<all_urls>`.

| Permission | Why |
| --- | --- |
| `nativeMessaging` | The only channel to the engine. |
| `downloads` | Cancel and erase a download the engine took over. Catch downloads `webRequest` doesn't see. Give one back to Firefox when the engine can't take it. |
| `webRequest`, `webRequestBlocking` | Read response headers to recognise large downloads and cancel them (blocking). Read the `Cookie` and `Referer` request headers to hand along. Cancel container requests when the engine is gone (blocking). |
| `webNavigation` | Track which pages a tab showed, including cache and in-page navigation, to find a download's landing page. |
| `proxy` | Route the add-on's own containers through the engine's per-connection SOCKS proxies. Nothing else is proxied. |
| `contextualIdentities` | Create, find and remove the temporary DMS² containers, one per connection. |
| `cookies` | Read a URL's cookies in its container when no request header is available, and the containers' cookies. Before a temporary container opens a landing page, copy into it the cookies the user's own container would send to that page (`cookies.getAll({url})`, then `cookies.set` with the temporary container's `storeId`), so the page opens logged in. Never from a private window; nothing is copied back. |
| `tabs` | Open and close resolve windows, inject the replay script with `tabs.executeScript`, and read the tabs open at startup for their pages. |
| `storage` | The recorded clicks per site, the pages that led to recent downloads, the container ids, and running resolve jobs (`storage.session`). All local. |
| `contextMenus`, `menus` | "Download with DMS²" on links and pages; `menus.onShown` hides the page entry where it doesn't apply. |
| `theme` | `theme.getCurrent` and `theme.onUpdated`: the browser theme's accent colour, sent to the engine for the pages' accent. |
| `notifications` | Say that DMS² took a download or torrent, that it couldn't (Firefox downloads it instead), or that a resolve window needs the user. |
| `<all_urls>` | Downloads and landing pages can be on any site: the `webRequest` listeners, the cookies, and script injection into resolve windows. Requested by each switch; released when no enabled switch needs it. |

## Data collection (`data_collection_permissions`)

`required`: `browsingActivity` (pages that led to a download go to the native app, so it is declared even with the switches off). `optional`: `websiteActivity` (with "Sites you're logged in to", for download headers and login access) and `websiteContent` (with "One link per connection", for landing-page recording and replay), requested in the same `permissions.request` call as the permissions. The data goes only to the native app on the same PC. The project has no server.

## Trying it

1. Download `downloadmanagersquared-windows.zip` from the GitHub release and run `dms-engine.exe` on Windows 10 or 11. Setup installs the engine, registers the native host and starts the engine in the tray. Its **Add to …** step opens this add-on's page on addons.mozilla.org; skip it if you install it another way.
2. Install the add-on. The popup lists the PC's network connections.
3. Download an eligible file at or above the threshold (lower it in the settings page to test with a small one). The engine takes it over and the popup opens by default to show it.

Without the engine, the popup says "Engine not installed" and the add-on does nothing else.

## Required native app and the welcome page

The add-on needs the free Windows engine from GitHub, and the AMO listing text says so up front (it does nothing without it). On first install only (`runtime.onInstalled`, reason `install`) it opens its own page `ui/welcome.html`. The page explains the engine and has one button that opens the stable asset URL of the latest release zip in a tab, so the browser downloads it. The add-on never runs or installs the file: the user opens it. The page loads no remote code. While it is open, the background retries the native connection every few seconds, so the page can say "Connected"; the popup's "Engine not installed" state links to the same page. Nothing else nags.
