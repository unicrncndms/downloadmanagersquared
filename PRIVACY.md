# Privacy

DMS² has no server of its own and collects nothing. **It contacts the sites and torrent swarms you download from and the services listed under *Who else DMS² contacts* below**, through your own connections (and through your VPN, if you set one up). Landing pages DMS² opens can also load the site's other resources. There is no telemetry and no crash reporting. Release builds check GitHub for updates daily and fetch the update assets when you press *Update now* (see below). The developer receives no data of any kind, and nothing is sold or shared. Your browser updates the extension from its store (addons.mozilla.org or the Chrome Web Store), or from the project's GitHub releases if you installed it from there.

## What the extension tells the engine

The browser extension (Firefox, or Chrome and other Chromium browsers) sends download data to the DMS² engine on the same PC (through the browser's native messaging and a named pipe for your Windows user). For each download it takes over, it can send:

- the download's URL, file name and size, and the pages that led to it (the page you started it on and the ones before, to find the landing page);
- the Referer and your browser's User-Agent, so the site sees the same browser. The Referer is the one your browser sent for that download when the extension can see it (only while *Sites you're logged in to* is on, or from the browser's own download record), so a page's Referrer-Policy is kept; otherwise only the page's site (no path or query), and the whole page address only for a link DMS² resolved on a landing page that needs it;
- only while *Sites you're logged in to* is on (see *Extension permissions*): the cookies your browser sent for that download (or, failing that, the cookies it would send for that URL in that container). With it off the extension has no access to cookies and sends none. They go to the local engine only. The engine keeps them in your Windows profile, encrypted with Windows so only your user can read them, until the download completes or you remove it, and sends them only to that site and its subdomains.

The extension also keeps, in the browser's own storage, a copy of the sites DMS² learned (see *What the engine keeps*) and which pages led to recent downloads. Where the browser supports session storage, it keeps the pages each open tab showed in the browser's session storage, which the browser clears when it closes, so it still knows them if the browser pauses the extension in the background.

## Pages DMS² opens

In Firefox, with *One link per connection* on (Settings → Sites and logins → Needs your OK), pages DMS² opens to fetch a link run in a temporary container that only reaches the internet through the chosen connection, and is removed with its cookies when the link is fetched. It starts with a copy of the cookies your browser would send to that page, so you are logged in there too (never from a private window). That site then sees your session from that connection's IP address as well; a site that ties a login to one address may log you out. If the engine isn't running, those requests are blocked.

For downloads from Chrome and other Chromium browsers (and from Firefox while *One link per connection* is off, or while no Firefox extension is connected), the engine opens those pages itself, in Chrome or Edge, which it starts with a profile of its own (`resolver-profile` in the data folder), never your browser's. Each connection gets a private browsing context that reaches the internet only through that connection's proxy and keeps nothing on disk; it is closed, with its cookies, when the last page for that connection is done, and that browser closes a few minutes after the last one. It starts with a copy of the cookies your browser would send to that page, handed over by the extension as the page opens (never from a private window), so you are logged in there too; if the extension doesn't answer, with the cookies your browser sent with the download, for that same site only.

## What the engine keeps

In `%APPDATA%\downloadmanagersquared\`: your settings, the download list (with the URLs, landing pages and, until each download completes, its cookies, encrypted with Windows so only your user can read them; cookies an older version saved readable are encrypted as soon as the engine starts, and a download file that can't be read is set aside as `….broken` without its cookies), torrents, the log (see below), imported WireGuard configs (encrypted with Windows, as their private keys are in them), the login of an `ftp://user:password@…` link (encrypted with Windows, only until that download completes; the link itself is saved without it), the SFTP logins you gave (a password, or a key file's path and passphrase; encrypted with Windows, kept per host and user until you remove them in Settings) and the SSH host keys you trusted (public keys), the sites DMS² learned (`recipes.json`: each landing page's host, once for Firefox and once for Chrome and Edge, the clicks there as button texts and positions with how long each took, and the browser it was learned in; `stepbacks.json`: how many pages back each site's landing page is), the password you typed for an encrypted archive (encrypted with Windows, and only until that archive is extracted), and a PIA login if you use one, encrypted with Windows so only your user can read it. With both the engine and the extension at 1.2.0 or later, DMS² keeps the state of downloads, torrents and Metalinks it takes from private windows in memory. Those entries disappear from the list after an engine restart. The downloaded files still go to the chosen folder, and the log still follows the selected Log privacy level. The folder is readable only by your user and SYSTEM: at start the engine gives it an owner-only access list, nothing inherited from the profile. A state that was loading when the engine stopped, or that crashed it in the first 30 seconds, is also set aside as `<id>.json.broken` (with its cookies removed), and a link in place of the `downloads`, `torrents`, `webview`, `tunnels` or `resolver-profile` folder is moved aside as `<name>.link` (or removed when it can't be moved; the engine won't start on a link it can't clear). Uninstalling can delete all of it; your downloaded files are always kept.

**The log** (`engine.log`, and `crash.log` if the engine crashes) stays on your PC: DMS² never sends it anywhere. It leaves only when you attach it to an issue, or paste what *Copy diagnostics* puts on your clipboard. What both hold is up to *Settings → DMS² → Help and privacy → Log privacy*: *Standard*, the default, leaves out passwords, cookies and tokens, links' paths and queries, file and folder names in paths, and your public IP address, and keeps the sites you download from (a file's name written without its folder, as some errors do, can still show); *Increased* leaves out the sites and every file name too (a site whose ending is six or more letters, such as `.technology`, is only recognised after two name parts: `a.b.technology`); *Off* writes everything as it happens, links included. Changing it doesn't rewrite lines already in the log. The Go runtime writes crash traces directly to `crash.log`. At the next engine start, earlier traces are processed using the current Log privacy level. A new trace is raw until then and can contain URLs, file paths or other details from the crash. *Off* leaves it raw. Review raw traces before attaching them to a report. *Copy diagnostics* includes recent `engine.log` lines about the download and applies the current privacy level to the report. It strips secrets from the report even at *Off* and excludes crash traces.

## Other users of the PC

The engine accepts requests only from processes of your Windows user, and its proxies connect only to public internet addresses. Programs running as your own user, and administrators of the PC, are not kept out.

## Who else DMS² contacts

Each of these sees the public IP address of the connection used, as any site you visit does.

- **Torrent swarms.** Torrents upload as well as download: while a torrent downloads, and while it seeds afterwards, DMS² sends pieces of it to other peers. Peers, trackers and the DHT see your IP address and which torrent you share. For private torrents DMS² stays off the DHT and peer exchange.
- **Your router.** For torrents, DMS² may ask your router (UPnP or NAT-PMP) to forward a port to your PC.
- **Private Internet Access**, only if you set it up: your login, the server list and the tunnels go to PIA.
- **Public DNS resolvers**, only for a connection that has no DNS server of its own: Cloudflare (1.1.1.1) and Google (8.8.8.8), or over IPv6 2606:4700:4700::1111 and 2001:4860:4860::8888. They see the names that connection looks up.
- **stun.cloudflare.com**, only when you use *Test if they are separate lines*: one request per connection, to learn its public IP address and find connections that share one.
- **Cloudflare (1.1.1.1)**, once per new Chromium resolver context, DMS² checks the public IP address seen from that context and from its assigned SOCKS proxy. It logs whether the addresses match.
- **GitHub**, once a day: the engine asks `api.github.com` for the latest release's version, to show *Update available*. The request carries no data about you or your downloads. Setup's *Add to …* opens the browser's extension store. When you press *Update now*, the engine verifies the DMS² release signature over the version, zip name and SHA-256 listed by GitHub, then downloads the zip and checks it against that digest. See [SECURITY.md](SECURITY.md).

## Contact

Questions about privacy: open an issue at https://github.com/unicrncndms/downloadmanagersquared/issues. Security problems: see [SECURITY.md](SECURITY.md).

## Extension permissions

DMS² installs with the permissions it needs for the basics, and asks your browser for the rest only when you turn on a switch on the welcome page or under *Needs your OK* in Settings. Turning a switch off gives back the permissions that no other enabled switch needs. The switches show what your browser has granted, so they follow a change you make in the browser's own add-on page too.

**Always on (asked at install):**

| Permission | What DMS² uses it for |
|---|---|
| `nativeMessaging` | Talking to the engine through `dms-host.exe` |
| `downloads` | Taking over downloads from the browser, and handing back ones the engine can't take |
| `storage` | Keeping a copy of the learned sites, and the containers, in this browser |
| `contextMenus`, `menus` | The *Download with DMS²* entries on links and pages, hidden where they don't apply |
| `theme` | Reading your browser theme's accent colour, to colour the pages |
| `notifications` | Telling you when a download is taken over or can't be, and when a site needs your clicks or a captcha |
| `contextualIdentities` | Creating the temporary containers that open a site through one connection (Firefox only; used only while *One link per connection* is on) |

Firefox also registers handlers for `magnet:` and `ftp:` links. Firefox may ask which handler to use. The FTP handler asks before sending the link to the engine.

With only these, DMS² takes over downloads when the browser starts them (and cancels the browser's copy a moment later), sends no cookies, and reads no page's address except the one you right-click. Torrents, `.torrent` files, the context menu and the lists work as usual.

**Take over downloads before the browser starts them** (Firefox switch under *Browser*). Asks for `<all_urls>`, `webRequest` and `webRequestBlocking` to recognise eligible downloads from response headers and cancel them before Firefox creates a download. Firefox still makes the first request on its own connection, outside any DMS² tunnel. Chrome takes over after the browser creates the download.

**Sites you're logged in to** (switch under *Sites and logins*). Asks for access to all websites (`<all_urls>`), `cookies` and `webRequest`:

| Permission | What DMS² uses it for |
|---|---|
| `<all_urls>` | Downloads can be on any site, and nobody knows which in advance |
| `webRequest` | Reading the request's `Cookie` and `Referer` headers |
| `cookies` | Reading the cookies a download needs when the browser didn't send any with it, and, with *One link per connection*, copying your cookies for a landing page into the temporary container so it opens logged in |

Firefox also asks for the data category *Website activity* with it.

**One link per connection** (switch under *Sites and logins*). It also turns on *Sites you're logged in to*. In Firefox, it turns on early takeover because the resolver uses the same blocking access to keep its temporary containers on their assigned connections. The switch asks for `tabs` and `webNavigation`, and in Firefox also `proxy` and the data category *Website content*:

| Permission | What DMS² uses it for |
|---|---|
| `proxy` | Sending each temporary container's traffic through its connection's proxy (Firefox only; the Chrome build doesn't ask) |
| `tabs` | Opening and closing the windows that click through landing pages, recording and replaying the clicks in them, and reading a tab's address for its page history |
| `webNavigation` | Following which page a download came from (its landing page) |

Without it, the engine opens those pages itself in Chrome or Edge (see *Pages DMS² opens*), without your logins unless *Sites you're logged in to* is on.

**Magnet and ftp links in pages** (switch; the Chrome build only, because Chromium extensions can't register protocol handlers). Asks for `scripting` and access to all websites, and registers a small script that looks only for clicks on `magnet:` and `ftp:` links. Without it, those links open the program Windows has set for them.

In Firefox the manifest also declares the data categories `browsingActivity` (always: the pages that led to a download go to the local engine), and, optional, `websiteActivity` and `websiteContent`, which the two switches ask for. All of it goes only to the engine on your PC.
