# Using DMS²

DMS² splits each download across every internet connection your PC has (Ethernet, Wi-Fi, a phone hotspot, a USB tether, VPN tunnels) and adds their speeds up. It is two parts: the **engine**, a Windows program that does the downloading and runs in the tray, and a **browser extension** (Firefox and its relatives, Chrome, Edge) that hands it your downloads. Install both as the [README](../README.md#install) says.

- [Adding downloads](#adding-downloads)
- [The download list](#the-download-list)
- [Connections](#connections)
- [Sites with a link per IP](#sites-with-a-link-per-ip)
- [Download as folder](#download-as-folder)
- [Torrents](#torrents)
- [Mirrors and Metalink](#mirrors-and-metalink)
- [FTP and FTPS](#ftp-and-ftps) · [SFTP](#sftp) · [Checksums](#checksums)
- [Settings](#settings) · [VPN](#vpn)
- [Several browsers](#several-browsers)
- [Upgrade and uninstall](#upgrade-and-uninstall)
- [When something goes wrong](#when-something-goes-wrong)

## Adding downloads

- **As usual.** Download a file in the browser: files of 100 MB or more (Settings → Browser) go to DMS² by themselves, and so do `.torrent` and Metalink (`.meta4`) files. Smaller files stay in the browser. Sites under *Never from* stay in the browser. *Always from* takes downloads whatever their size, unless *Never from* applies.
- **The right-click menu.** *Download with DMS²* on a link sends it whatever its size. *Download this page's file with DMS²* on a page sends the page's own address, for a page that is the download.
- **Paste.** Copy one or more links (http, https, ftp, ftps, sftp, magnet) and press **Ctrl+V** anywhere in the list, or use *Add link from clipboard* in the tray icon's menu. The links open the Add box with them in it, and nothing is added until you confirm; a link already in the list is asked about, not skipped.
- **The Add box.** **+ Add** in the list takes links, a save folder, *Download as folder* for archives, and Options (a checksum, an SFTP key file). *Or add a .torrent or Metalink file from this PC…* there opens Windows' file picker.

In Firefox, choose **DMS² (Firefox extension)** if asked what opens a magnet link. To change it later, find **Applications** in Firefox Settings (under **Downloads** in newer versions). In Chrome and Edge, turn on *Magnet and ftp links in pages* under Settings → Browser to catch clicks on those links. You can paste a magnet link into **+ Add** in any browser.

When DMS² takes a download or torrent from the browser, it opens the popup by default. Turn off *Show the DMS² popup when it takes a download* under Settings → Browser. Chrome and Edge can open the list in a separate browser window if the toolbar popup can't stay open.

With both the extension and the engine at 1.2.0 or later, DMS² keeps the state of downloads, torrents and Metalinks it takes from private windows in memory. Those entries disappear from the list when the engine restarts. Files it downloads still go to the chosen folder.

## The download list

The extension's toolbar icon shows the list. A left click on the tray icon opens the same list in its own **Downloads window**, with **Settings** as a second tab; the toolbar popup opens the settings from the gear at the top right.

- Active download cards show the file's parts as coloured squares, with progress and time left. Finished downloads and resting states such as *Paused*, *Waiting for VPN*, *Waiting for drive*, *Failed*, *Extraction failed*, *Checksum mismatch*, *Finished: waiting for extract location* and *Seeding* use compact cards. A finished split-archive part kept until its set is extracted is compact too.
- The connection strip stays on one line in the popup. Names give way before speeds as space runs out. With more than four connections, the strip shows only colours.
- **Details** has the rest: the map of the whole file, each connection's requests and speed, the source and landing page, checksums, mirrors, archive extraction and the log.
- The **…** menu: *Start now*, *Move to top*, *Move to bottom*, *Record the site's clicks…* (below), *Download as a file instead* (for Download as folder), *Remove…*.
- **The queue.** *Downloads at once* (Settings → Queue and limits, 1 by default) controls how many run. The rest wait in order. Drag a download to move it, or drop a waiting one on a running one to take its place.
- Unfinished files end in `.dms.part`. Progress is saved every few seconds, so a saved download can carry on after a crash, sleep or reboot.
- Opening a finished `.exe`, `.bat` or other file type Windows runs asks first. **Cancel** is the default.
- *Pause all* and *Resume all* are in the list and in the tray menu. *Quit* in the tray menu stops all downloads.

## Connections

**Settings → Connections** lists every connection Windows has. Each one you switch on downloads its share: a faster connection takes over more of the work, and nothing is fetched twice.

- **Main connection:** used alone for servers that can't split a file. *Automatic* follows Windows' choice.
- **Options** per connection: its name, parallel requests (4), a download and an upload limit, whether it seeds torrents, and with Private Internet Access its number of VPN tunnels. Click a connection's tile to pick its colour.
- **Hide** folds a connection you never use away under *Hidden connections*, where *Unhide* brings it back.
- VPN adapters (a VPN program running in Windows) start off; switch one on to use it as an extra connection.
- **Test if they are separate lines** checks which connections reach the internet through the same line, by asking each for its public IP address (stun.cloudflare.com). Two that share a line don't add speed.
- **Use IPv6 (experimental)** (off) uses IPv6 too; each connection shows a badge with what it has.

### Keep Wi-Fi connected next to a cable

Windows is set by default to *minimize the number of simultaneous connections*: while a cable or a phone tethered over USB is connected, it may drop Wi-Fi, and DMS² loses that connection. When this can happen, Connections shows a note with **Keep all connected**. It asks for administrator rights and sets Windows to keep every connection; your connections drop for a few seconds while Windows applies it.

By hand, in PowerShell as administrator (this works on Windows Home too, which has no Group Policy editor):

```powershell
New-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WcmSvc\GroupPolicy' -Name fMinimizeConnections -PropertyType DWord -Value 0 -Force; Restart-Service WcmSvc -Force
```

On Pro, the same setting is in the Group Policy editor: *Computer Configuration → Administrative Templates → Network → Windows Connection Manager → Minimize the number of simultaneous connections to the Internet or a Windows Domain*, set to *Enabled* with *0 = Allow simultaneous connections*. To undo it, delete the `fMinimizeConnections` value (or set the policy back to *Not configured*) and restart Windows.

## Sites with a link per IP

Some file hosts hand out download links that only work from the IP address that asked for them. For those, DMS² opens the site once per connection, through that connection only, and takes each connection's own link. Your browser's own download keeps its link and goes on the main connection.

**The first time:** a window opens with a bar at the top, "DMS² is watching". Click through the site until the download starts. DMS² remembers those clicks (the site's *recipe*) and repeats them by itself from then on.

- **Start on the file's own page**, not on a list of files: the clicks are repeated for every download from that site. If the window opened on the wrong page, **◀ Back** and **Forward ▶** go through the pages you visited on the way to this download.
- **?** explains the bar. **Skip this connection** closes the window; that connection's download fails, the others go on.
- In Firefox these pages open in a temporary container once you have turned on *One link per connection* (see [Browser permissions](#browser-permissions)); with it off, and for Chrome and Edge, DMS² opens them in a Chrome or Edge window of its own, never your browser's profile. With *Sites you're logged in to* on they start with a copy of your cookies for that site, so you are logged in there too (never from a private window); with it off they start logged out.

**Later downloads** from the site replay the clicks out of sight, a few seconds per connection, while the site's countdowns run as usual. You see nothing unless something needs you:

- **A captcha** that doesn't pass by itself within about 12 seconds brings its window up with a notification. Solve it, and the window goes back out of sight and carries on.
- **A click that no longer works** (the site changed) brings the window up with the record bar from that step: click through once more, and the recipe is updated.

**Learned sites** are listed under **Settings → Sites and logins**, with where each was learned. Firefox keeps its own clicks for a site; Chrome and Edge share theirs. A site learned in Firefox is asked for once more in Chrome or Edge, and the other way round. *Forget* removes one at once (*Undo* in the message puts it back).

**Record the site's clicks** (a download's … menu, or Details) records a site's recipe ahead of time, while you are there, so a link that expires later can be renewed without you.

Replayed clicks are synthetic: a site that only accepts real clicks asks every time. Many file hosts limit free downloads per IP address, and their terms may not allow getting around that. Following each host's terms is up to you.

## Download as folder

Switch it on with the box when adding an archive link, with the switch on a download's card, or for every new archive in the settings.

- It asks where to extract, starting at the save folder; the download waits under *Needs you* until you answer.
- DMS² fetches the archive's list of files first, then downloads front to back and extracts each file as soon as its bytes are there. A second bar on the card shows the extraction, what it waits for, and the time left.
- Every file is checked against the archive's own checksum. One that comes out wrong is downloaded again.
- You can change the folder it extracts into while it runs, on the same drive or another.
- **Split archives:** add all the parts. They share one switch, ask where to extract once, on part 1 (the other parts follow that answer), download in the order that keeps the least on disk, and extract as one archive. A part that isn't added stops extraction there: "Part 2 missing". *Split archives: all parts at once* is on by default. Turn it off to favour disk space over speed.
- **Passwords:** an encrypted 7z or RAR asks for its password on the card and keeps downloading meanwhile. An encrypted ZIP is downloaded as a normal file.
- It needs a server that allows split downloads. A ZIP must be compressed with Stored, Deflate, Deflate64 or Zstandard. Anything it can't extract is downloaded as a normal file, with the reason in Details.
- **Keeping the archive:** by default (*Automatic*) the archive is kept until it is extracted when the drive has room for it, so an update, reboot or crash while extracting downloads nothing again; on a nearly full drive its space is freed as it extracts. Details can set it per download: *Free while extracting*, *Keep until extracted*, or *Keep the archive* to have the archive file too ([ADR 0007](adr/0007-keeping-the-archive-for-interruption-recovery.md)).
- There is no whole archive to check at the end, so a checksum you entered turns the mode off.

## Torrents

Magnet links and `.torrent` files download over all your connections too.

- A torrent with several files shows *Choose files* first; untick the ones you don't want.
- When it finishes, it seeds (uploads to other peers) until it reaches the seed ratio (Settings → Torrents, 1 by default), then stops. *Seeding and metadata torrents at once* caps the number that can seed or fetch their file list at the same time (50 by default). Those torrents take no place in *Downloads at once*.
- **Your IP address:** peers and trackers see the IP address of every connection a torrent uses. With the VPN set to Off, DMS² asks before such a torrent starts. With *VPN only*, they see only the tunnels' addresses.
- For incoming peers, DMS² asks your router to forward its port (UPnP or NAT-PMP), or the VPN provider for one; each connection shows whether peers can reach it.

## Mirrors and Metalink

A Metalink file, or a server that names mirrors with a checksum, lets each connection fetch from its own mirror, so one slow mirror doesn't hold back the rest. A mirror serving a different file is dropped. Details lists the mirrors and which connection uses which.

## FTP and FTPS

Paste an `ftp://` or `ftps://` link into **+ Add**. In Firefox, an `ftp://` link opened with the DMS² handler asks for confirmation before downloading. In Chrome and Edge, *Magnet and ftp links in pages* also catches clicks on `ftp://` and `ftps://` links. The server's `SIZE` and `MDTM` give the size and version, and each connection logs in on its own and fetches a part with `REST` and `RETR`, over the connections you switched on (and the VPN, as set). Login is anonymous unless the link has one (`ftp://name:password@host/file`): the password is kept encrypted with Windows and is not shown or logged. A server that allows only one login at a time, or does not support `REST`, is downloaded over one connection. `ftp://` sends the password and the file unencrypted; `ftps://` is encrypted, with a certificate that must be trusted (port 990 is implicit TLS, any other port asks for it with `AUTH TLS`). The data connection always goes to the address the server was reached at, whatever it names in its passive reply.

## SFTP

Paste an `sftp://user@host/path` link into **+ Add**, with the password in it (`sftp://user:password@host/path`) or, under Options, the path of a private key file and its passphrase. Each connection opens an SSH session of its own and reads its part of the file, over the connections you switched on (and the VPN, as set); the file's size and modification time are its version. The login is kept encrypted with Windows per host and user, so a later link `sftp://user@host/other` needs none; **Settings → Sites and logins → SFTP logins** lists them (never the secret) and removes them. The first time a server is met, its row asks whether to trust the key's SHA256 fingerprint (**Trust**, or remove the download): nothing, not even the login, is sent before that. A server whose key later differs fails the link with a warning and is never accepted by itself: if you are sure the key really changed, **Settings → Sites and logins → Trusted SFTP servers** lists the trusted keys and **Forget** removes one, so the next link asks again. A server that refuses more sessions or connections costs a connection, not the link.

## Checksums

A download's **Details → Checks → Edit** takes a SHA-256 or MD5. DMS² checks the file when it finishes (or right away if it already has), and a download that doesn't match is kept as `.dms.part` instead of finishing. Files from Google Cloud Storage (and sites served from it) carry their MD5, which is checked the same way when you haven't entered one.

## Settings

The sections are in the side bar; *Find a setting* searches all of them.

- **Connections:** see [Connections](#connections): the main connection and, under *Advanced*, default requests per connection and IPv6 (experimental, off). VPN adapters start off.
- **VPN** and, with Private Internet Access, **Server selection:** see below.
- **Files:** download folder, folders by file type or site, and what to do if the file already exists. Under *Archives*: *Download archives as folders* (off). Under *Advanced*: *Keep the archive* (Automatic) and *Split archives: all parts at once* (on). For a network share, use the folder picker to approve the share once before saving or moving downloads there. An unresolved mapped drive stays in settings. Approval is checked when you use it. Under *Approved network shares*, *Forget* also clears the saved destinations on that share.
- **Browser:** takeover size (100 MB), whether to open the popup on takeover (on), *Never from* and *Always from*, and browser permissions (below).
- **Queue and limits:** downloads at once (1); the queue window: optionally, per weekday, the hours the queue runs (an end before the start runs past midnight). Outside it nothing starts, running downloads pause and seeding torrents stop; they resume when it begins. A download you start or resume yourself still runs. No day set: no limit. Then a download and an upload limit for all connections together (none). Each connection can have its own in *Options*.
- **Torrents:** seed ratio (1), port for incoming peers, peers per torrent for each connection (100), and seeding and metadata torrents at once (50).
- **Sites and logins:** the learned sites, with where each was learned (*Forget* makes DMS² ask again), and the SFTP logins and trusted server keys, removable.
- **DMS²:** start with Windows, notifications, keep the PC awake, theme, accent colour and tint (off), speed units and time-left averaging. *Help and privacy* has the versions, *Check for updates*, the release notes, *Log privacy* and *Restore defaults*. *Keyboard, in the downloads list* lists the shortcuts.

### Browser permissions

The extension installs with the permissions the basics need, and asks the browser for more only when you turn a switch on, under *Needs your OK* in **Browser** or **Sites and logins**. Turning it off gives the permissions back. A switch shows what the browser has granted, so it also follows a change you make in the browser's add-on page. Turn them on from the toolbar popup's Settings in the browser: the Downloads window can't ask the browser.

- **Take over downloads before the browser starts them** (Firefox, under **Browser**). Keeps eligible downloads out of Firefox’s Downloads panel. Firefox still makes the first request. With the switch off, DMS² takes over after Firefox starts the download. Chrome and Edge always take over after the browser starts it.
- **Sites you're logged in to** (under **Sites and logins**). Downloads can carry the cookies and Referer your browser sent. Asks for access to all websites. Without it, a site that needs a login can fail or give you a web page.
- **One link per connection.** The sites with a link per IP open in this browser, in a container for each connection, and DMS² follows which page a download came from. Turning it on also turns on *Sites you're logged in to* and, in Firefox, *Take over downloads before the browser starts them*. Turning off either required switch turns it off too. Without it, those pages open in a Chrome or Edge window of DMS²'s own, with login cookies only if *Sites you're logged in to* is on.
- **Magnet and ftp links in pages** (Chrome and Edge only). Without it, those links open the program Windows has set for them. Firefox needs no switch: it opens magnet and ftp links in DMS² directly, and may ask you once which program should open them.

After an update from a version that asked for everything at install, the browser may have kept the permissions or taken them away. If it took them away, the toolbar popup says so once; turn the switches on to get the features back.

### VPN

Each connection can get its own WireGuard tunnel, for downloads, torrents or both. Choose **Off** (the connections without a tunnel only), **VPN and direct** (the tunnels too) or **VPN only** (the tunnels only). The tunnels run inside DMS²: no driver is installed and your other programs aren't affected.

- **Private Internet Access:** sign in, and every connection without its own `.conf` gets a tunnel. Under **Tunnels**, each can have a region of its own, or *Spread automatically*: the nearest region no other tunnel is in, those with port forwarding first. Click a tunnel's tile to pick its colour. A connection can have up to 32 tunnels: set *VPN tunnels* in its *Options* under **Connections**. The extra ones carry downloads; torrents use the first.
- **Server selection** (PIA only) applies to every tunnel that picks its own region: a default region, regions to prefer and regions to avoid. A region set for one connection under **Tunnels** overrides it.
- **Other providers:** import a `.conf` per connection (it is kept encrypted with Windows). It must be plain WireGuard with an IPv4 address and an IPv4 DNS server (`DNS =`; IPv6 ones aren't used), one config per connection (a separate device or key at your provider). Obfuscated AmneziaWG configs don't work. If the provider forwards ports by NAT-PMP (Proton VPN on P2P servers, with NAT-PMP on when you make the config), DMS² gets a port for torrents by itself (not yet tested with Proton's servers). For a fixed port from your provider's panel (AirVPN), type it in the **Forwarded port** box next to the `.conf`.
- For sites with a link per IP, use a different server for each connection, or they may share one address.
- Which providers offer `.conf` files, and why PIA works differently: [vpn-providers.md](vpn-providers.md).

## Several browsers

The extension works in Firefox and its relatives (LibreWolf, Waterfox, Floorp), and in Chrome and Edge. Install it in as many as you use: each connects to the same engine. Settings and the download list live in DMS² itself, so every browser shares them. The learned sites are in one list too, but Firefox and Chrome or Edge each use the clicks learned in their own kind of browser.

**Without the extension:** the engine works alone: add links from the Downloads window (**+ Add**) or by pasting them. While no browser has the extension, the Downloads window shows a note, *No browser is connected to DMS²*, with an *Add to* button for each browser installed here (it opens that browser on the extension's page). Once an extension has connected, the note stays away, except after an update to a new version, when it asks again until one connects. *Don't ask again* on the note, or the switch *Use DMS² without a browser extension* in Settings → DMS² → Help and privacy, turns it off for good; the same page has the *Add to* buttons.

## Upgrade and uninstall

**Upgrade:** when a newer release is out, the list says so ("DMS² v… is available") and Settings → DMS² → Help and privacy has *Check for updates*; *Update now* checks the DMS² release signature and the downloaded zip's SHA-256, then runs the installer. Or run `dms-engine.exe` from a newer zip. The browser updates the extension from its store (addons.mozilla.org or the Chrome Web Store); in Firefox you can set **Allow automatic updates** to **Off** for it in `about:addons`.

**Uninstall:** *Settings → Apps → Installed apps → downloadmanagersquared*. Downloaded files are always kept; you choose whether settings and the download list go. Then remove the extension in your browser.

## When something goes wrong

- **"Engine offline" or "Engine not installed"** in the popup: start DMS² from the Start menu (the popup's *Start DMS²* tries it), or install it from the [latest release](https://github.com/unicrncndms/downloadmanagersquared/releases/latest).
- **A download isn't taken over:** it is smaller than the takeover size, its site is under *Never from*, or the engine isn't running. Use *Download with DMS²* on its link.
- **"Needs the page"** on a download: its link stopped working and DMS² doesn't know the page it came from. Click it and paste the page's address.
- **A site asks you to click through every time:** it only accepts real clicks, or its buttons change from visit to visit. *Forget* it in Sites and logins and record it again, starting on the file's own page.
- **Only one connection is used:** the server can't split a file (it is downloaded over the main connection), or the other connections are switched off or share one line (*Test if they are separate lines*), or Windows dropped Wi-Fi for a cable ([Keep Wi-Fi connected next to a cable](#keep-wi-fi-connected-next-to-a-cable)).
- **The speed doesn't add up:** two connections may share one router or uplink, and then they are no faster together than one. Click *Test if they are separate lines* in Settings → Connections: connections that show the same public address are one line, and a warning says so. Or one slow connection pulls the total down: a download's *Connections* section in its Details shows each connection's share of the speed as a bar, and the row's speed. Untick *Use* for the slow one in Settings → Connections, or lower its requests.
- **A connection is listed but never used:** its row says *Ready* but no speed shows. Usually nothing is behind it: no internet on that network, a login page of a hotspot (a captive portal) you have not passed, or Windows dropped it for a cable ([Keep Wi-Fi connected next to a cable](#keep-wi-fi-connected-next-to-a-cable)). Open any site over that network in the browser to see which. A download that fails on one connection shows the reason on that connection's row, with *Retry*.
- **A VPN tunnel doesn't start or keeps restarting:** the tunnel's row in Settings → Connections says *VPN retrying* and gives the reason. Check the `.conf` (plain WireGuard, an IPv4 address and an IPv4 `DNS =`, one per connection), that your network doesn't block UDP to the provider's port, and for a config that worked before, that your provider hasn't expired or revoked it: make a new one and import it again. With Private Internet Access, "PIA refused the username or password" means you enter them again under Settings → VPN.
- **A site answers 403 or a captcha on one connection:** the site blocks that IP address or that VPN server. The connection's row shows it (*link not valid on this connection (HTTP 403)*). Pick another region for that tunnel under Settings → VPN → Tunnels (*Spread automatically* gives each tunnel its own), or untick *Use* for that connection. A site that sends each IP its own link is handled by [Sites with a link per IP](#sites-with-a-link-per-ip).
- **Torrents don't connect, or only slowly:** a connection's badge says *Torrents: Outgoing only* when the router didn't open a port (UPnP or NAT-PMP is off on the router), so only peers you connect to can be used. Switch UPnP or NAT-PMP on in the router, or forward the port in *Port for incoming peers* (Settings → Torrents) to this PC by hand. For a tunnel, type the port your provider forwards in *Forwarded port*. A network that blocks torrent traffic needs a VPN tunnel.
- **IPv6:** *Use IPv6 (experimental)* is off by default and applies to torrents after DMS² restarts. If a connection has IPv6 in its badge but downloads over it fail, switch the setting off; a note under the connections says which adapters are left out while it is off. IPv6-only connections (some phone tethers) work only with it on.
- **The log:** `%APPDATA%\downloadmanagersquared\engine.log` (*Settings → DMS² → Help and privacy → Open log*), and *Copy diagnostics* in a download's Details. Review what you share in an [issue](https://github.com/unicrncndms/downloadmanagersquared/issues). *Log privacy* in *Help and privacy* controls what is filtered. *Standard* (the default) leaves out passwords, links' paths, file and folder names in paths and public IP addresses. It keeps site names, and a bare file name can still appear. *Increased* also filters site names and bare file names. *Off* writes everything. Existing `engine.log` lines stay as written. *Copy diagnostics* applies the current level and excludes `crash.log`. New crash traces are raw until the next engine start, when the current level is applied.
